// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package gdrive

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/httpretry"
	"github.com/grctool/grctool/internal/logger"
)

// AuditorConfig configures the read-only auditor folder described by FEAT-002
// US-4: a Drive folder holding the currently published policies, shared with
// external reviewers at Viewer level and refreshed on every sync cycle.
type AuditorConfig struct {
	// Enabled opts the installation in to auditor-folder provisioning.
	// Callers decide whether to act on it; RefreshAuditorFolder itself runs
	// whenever it is invoked so that an explicit CLI request still works.
	Enabled bool `json:"enabled" yaml:"enabled"`
	// FolderName overrides the default auditor subfolder name.
	FolderName string `json:"folder_name,omitempty" yaml:"folder_name,omitempty"`
	// Viewers are the email addresses granted read-only access.
	Viewers []string `json:"viewers,omitempty" yaml:"viewers,omitempty"`
	// Exclude holds glob patterns on policy reference IDs that must stay out
	// of the auditor folder (draft, internal-only, or sensitive policies).
	Exclude []string `json:"exclude,omitempty" yaml:"exclude,omitempty"`
	// ExcludeStatuses matches either the policy status or lifecycle state.
	ExcludeStatuses []string `json:"exclude_statuses,omitempty" yaml:"exclude_statuses,omitempty"`
	ExcludeTags     []string `json:"exclude_tags,omitempty" yaml:"exclude_tags,omitempty"`
	// Notify sends Drive's sharing notification email to new viewers.
	Notify bool `json:"notify,omitempty" yaml:"notify,omitempty"`
	// RevokeUnlisted removes reader grants held by principals that are no
	// longer listed in Viewers. Off by default so that provisioning never
	// silently removes access an operator granted by hand.
	RevokeUnlisted bool `json:"revoke_unlisted,omitempty" yaml:"revoke_unlisted,omitempty"`
}

// auditorRole is the Drive role granted to auditors: read-only.
const auditorRole = "reader"

// FolderName returns the configured auditor folder name, or the default.
func (c AuditorConfig) folderName() string {
	if strings.TrimSpace(c.FolderName) != "" {
		return strings.TrimSpace(c.FolderName)
	}
	return DefaultFolderNames["auditor"]
}

// Validate checks the exclude globs and viewer addresses.
func (c AuditorConfig) Validate() error {
	for _, p := range c.Exclude {
		if _, err := filepath.Match(p, ""); err != nil {
			return fmt.Errorf("invalid auditor exclude pattern %q: %w", p, err)
		}
	}
	for _, v := range c.Viewers {
		if !strings.Contains(v, "@") {
			return fmt.Errorf("invalid auditor viewer %q: expected an email address", v)
		}
	}
	return nil
}

// AuditorContent is the local material an auditor folder mirrors (FEAT-002
// US-4): the published policies and the evidence summaries that show what has
// been collected against them. Both are passed in by the caller so the provider
// stays free of a storage dependency, and both are filtered and withdrawn by
// the same rules.
type AuditorContent struct {
	Policies      []domain.Policy
	EvidenceTasks []domain.EvidenceTask
}

// AuditorFolderResult reports what a refresh cycle did to the auditor folder.
type AuditorFolderResult struct {
	FolderID       string   `json:"folder_id"`
	FolderName     string   `json:"folder_name"`
	FolderCreated  bool     `json:"folder_created"`
	Published      []string `json:"published,omitempty"`
	Excluded       []string `json:"excluded,omitempty"`
	Removed        []string `json:"removed,omitempty"`
	ViewersAdded   []string `json:"viewers_added,omitempty"`
	ViewersRevoked []string `json:"viewers_revoked,omitempty"`
	Errors         []string `json:"errors,omitempty"`
}

// RefreshAuditorFolder creates the auditor folder when it is missing, reconciles
// its read-only sharing grants, and republishes the in-scope policies into it.
//
// The content argument is the local material to mirror — policies and evidence
// summaries — which the caller supplies from storage so that the provider stays
// free of a storage dependency. Entities filtered out by the sync scope (US-5)
// or by the auditor exclude patterns (US-4) are not published, and any document
// left behind by an entity that has since dropped out of scope is trashed so
// that the folder never keeps serving content the operator has withdrawn. The
// withdrawal rule is one rule over the whole folder: an evidence summary whose
// task falls out of scope is withdrawn exactly as a policy document is.
func (p *GDriveSyncProvider) RefreshAuditorFolder(ctx context.Context, cfg AuditorConfig, content AuditorContent) (*AuditorFolderResult, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	folderID, created, err := p.ensureAuditorFolder(ctx, cfg)
	if err != nil {
		return nil, err
	}

	result := &AuditorFolderResult{
		FolderID:      folderID,
		FolderName:    cfg.folderName(),
		FolderCreated: created,
	}

	if err := p.refreshAuditorContent(ctx, cfg, folderID, content, result); err != nil {
		return result, err
	}
	if err := p.reconcileAuditorSharing(ctx, cfg, folderID, result); err != nil {
		return result, err
	}

	p.logger.Info("auditor folder refreshed",
		logger.String("folder_id", folderID),
		logger.Field{Key: "created", Value: created},
		logger.Field{Key: "published", Value: len(result.Published)},
		logger.Field{Key: "excluded", Value: len(result.Excluded)},
		logger.Field{Key: "removed", Value: len(result.Removed)},
	)

	return result, nil
}

// ensureAuditorFolder resolves the auditor folder under the root, creating it
// when it does not exist yet.
func (p *GDriveSyncProvider) ensureAuditorFolder(ctx context.Context, cfg AuditorConfig) (string, bool, error) {
	files, err := p.driveClient.ListFiles(ctx, p.rootFolderID, folderMIMEType)
	if err != nil {
		return "", false, fmt.Errorf("list subfolders under root %s: %w", p.rootFolderID, err)
	}

	name := cfg.folderName()
	for _, f := range files {
		if f.Name == name {
			return f.ID, false, nil
		}
	}

	id, err := p.driveClient.CreateFolder(ctx, p.rootFolderID, name)
	if err != nil {
		p.recordAudit("auditor_folder", name, "", "exported", "", "", err.Error())
		return "", false, fmt.Errorf("create auditor folder %q: %w", name, err)
	}
	p.recordAudit("auditor_folder", name, id, "exported", "", "", "")
	return id, true, nil
}

// reconcileAuditorSharing brings the folder's permissions in line with the
// configured viewer list. Grants for configured viewers that carry a role other
// than reader are replaced, so the folder stays read-only. Grants held by
// anyone else are left alone unless RevokeUnlisted is set, and owner, organizer,
// and writer grants are never touched.
func (p *GDriveSyncProvider) reconcileAuditorSharing(ctx context.Context, cfg AuditorConfig, folderID string, result *AuditorFolderResult) error {
	existing, err := p.driveClient.ListPermissions(ctx, folderID)
	if err != nil {
		return fmt.Errorf("list permissions on auditor folder %s: %w", folderID, err)
	}

	desired := make(map[string]string, len(cfg.Viewers)) // lowercased → original
	for _, v := range cfg.Viewers {
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			continue
		}
		desired[strings.ToLower(trimmed)] = trimmed
	}

	granted := make(map[string]bool, len(existing))
	for _, perm := range existing {
		email := strings.ToLower(strings.TrimSpace(perm.EmailAddress))
		if email == "" {
			continue
		}
		_, wanted := desired[email]

		switch {
		case wanted && perm.Role == auditorRole:
			granted[email] = true
		case wanted:
			// Over-privileged grant for an auditor: drop it and re-add as reader.
			if err := p.revokeAuditorPermission(ctx, folderID, perm, result); err != nil {
				result.Errors = append(result.Errors, err.Error())
			}
		case cfg.RevokeUnlisted && perm.Role == auditorRole:
			if err := p.revokeAuditorPermission(ctx, folderID, perm, result); err != nil {
				result.Errors = append(result.Errors, err.Error())
			}
		}
	}

	for _, email := range sortedValues(desired) {
		if granted[strings.ToLower(email)] {
			continue
		}
		perm := Permission{Type: "user", Role: auditorRole, EmailAddress: email}
		id, err := p.driveClient.CreatePermission(ctx, folderID, perm, cfg.Notify)
		if err != nil {
			wrapped := fmt.Errorf("share auditor folder with %s: %w", email, err)
			result.Errors = append(result.Errors, wrapped.Error())
			p.recordAudit("auditor_share", email, folderID, "exported", "", "", err.Error())
			continue
		}
		result.ViewersAdded = append(result.ViewersAdded, email)
		p.recordAudit("auditor_share", email, id, "exported", "", "", "")
	}

	return nil
}

// revokeAuditorPermission removes a single sharing grant and records it.
func (p *GDriveSyncProvider) revokeAuditorPermission(ctx context.Context, folderID string, perm Permission, result *AuditorFolderResult) error {
	if err := p.driveClient.DeletePermission(ctx, folderID, perm.ID); err != nil {
		p.recordAudit("auditor_share", perm.EmailAddress, perm.ID, "error", "", "", err.Error())
		return fmt.Errorf("revoke %s access for %s: %w", perm.Role, perm.EmailAddress, err)
	}
	result.ViewersRevoked = append(result.ViewersRevoked, perm.EmailAddress)
	p.recordAudit("auditor_share", perm.EmailAddress, perm.ID, "conflict_resolved", "revoked", "", "")
	return nil
}

// auditorDoc is one document the auditor folder should hold: the Drive title
// it lives under, the label used in results and logs, its rendered content, and
// the entity it came from.
type auditorDoc struct {
	title      string
	label      string
	content    string
	policy     *domain.Policy
	entityType string
	entityID   string
}

const auditorOwnerProperty = "grctool_auditor_folder"
const auditorKindProperty = "grctool_auditor_kind"

// refreshAuditorContent republishes the in-scope auditor documents and trashes
// documents the folder should no longer be serving.
func (p *GDriveSyncProvider) refreshAuditorContent(ctx context.Context, cfg AuditorConfig, folderID string, content AuditorContent, result *AuditorFolderResult) error {
	existing, err := p.driveClient.ListFiles(ctx, folderID, mimeDocument)
	if err != nil {
		return fmt.Errorf("list auditor folder %s: %w", folderID, err)
	}
	byTitle := make(map[string]string, len(existing))
	unmanagedTitles := make(map[string]bool)
	for _, f := range existing {
		if f.Properties[auditorOwnerProperty] != folderID {
			unmanagedTitles[f.Name] = true
			continue
		}
		if byTitle[f.Name] != "" {
			return fmt.Errorf("multiple auditor documents are named %q; resolve the duplicate before refreshing", f.Name)
		}
		byTitle[f.Name] = f.ID
	}

	docs := p.auditorDocuments(cfg, content, result)

	wanted := make(map[string]bool, len(docs))
	for _, doc := range docs {
		if doc.policy != nil {
			title, err := p.renderPolicyText(doc.policy, doc.title)
			if err != nil {
				wanted[doc.title] = true
				result.Errors = append(result.Errors, err.Error())
				continue
			}
			doc.title = title
			content, err := p.renderPolicy(doc.policy)
			if err != nil {
				wanted[doc.title] = true
				result.Errors = append(result.Errors, err.Error())
				continue
			}
			doc.content = content
		}
		wanted[doc.title] = true

		if fileID, ok := byTitle[doc.title]; ok {
			current, err := p.driveClient.GetFileContent(ctx, fileID)
			if err == nil && !equivalentMarkdown(current, doc.content) {
				err = p.updateAuditorDoc(ctx, fileID, current, doc.content)
			}
			if err != nil {
				wrapped := fmt.Errorf("refresh auditor copy of %s: %w", doc.label, err)
				result.Errors = append(result.Errors, wrapped.Error())
				p.recordAudit(doc.entityType, doc.entityID, fileID, "exported", "", "", err.Error())
				continue
			}
			result.Published = append(result.Published, doc.label)
			p.recordAudit(doc.entityType, doc.entityID, fileID, "exported", "", "", "")
			continue
		}

		if unmanagedTitles[doc.title] {
			result.Errors = append(result.Errors, fmt.Sprintf("cannot publish %s: an unmanaged document already has this title", doc.label))
			continue
		}
		var newID string
		var err error
		if client, ok := p.driveClient.(interface {
			createDoc(context.Context, string, string, string, map[string]string) (string, error)
		}); ok {
			newID, err = client.createDoc(ctx, folderID, doc.title, doc.content, map[string]string{
				auditorOwnerProperty: folderID, auditorKindProperty: doc.entityType,
			})
		} else {
			newID, err = p.driveClient.CreateDoc(ctx, folderID, doc.title, doc.content)
		}
		if err != nil {
			wrapped := fmt.Errorf("publish %s to auditor folder: %w", doc.label, err)
			result.Errors = append(result.Errors, wrapped.Error())
			p.recordAudit(doc.entityType, doc.entityID, "", "exported", "", "", err.Error())
			continue
		}
		result.Published = append(result.Published, doc.label)
		p.recordAudit(doc.entityType, doc.entityID, newID, "exported", "", "", "")
	}

	// Withdraw anything the auditor folder should no longer be serving. One
	// rule covers policies and evidence summaries alike: a document whose
	// source entity is no longer published is trashed.
	var withdrawalFailures []error
	for _, f := range existing {
		kind := f.Properties[auditorKindProperty]
		if kind == "" {
			kind = auditorEntityTypeForTitle(f.Name)
		}
		if f.Properties[auditorOwnerProperty] != folderID || wanted[f.Name] || p.scope.preservesAuditorCopy(kind) {
			continue
		}
		if err := p.driveClient.DeleteFile(ctx, f.ID); err != nil {
			wrapped := fmt.Errorf("withdraw %q from auditor folder: %w", f.Name, err)
			withdrawalFailures = append(withdrawalFailures, wrapped)
			result.Errors = append(result.Errors, wrapped.Error())
			p.recordAudit(kind, f.Name, f.ID, "error", "", "", err.Error())
			continue
		}
		result.Removed = append(result.Removed, f.Name)
		p.recordAudit(kind, f.Name, f.ID, "exported", "withdrawn", "", "")
	}

	// Do not grant anyone access while the folder contains withdrawn content.
	return errors.Join(withdrawalFailures...)
}

func (p *GDriveSyncProvider) updateAuditorDoc(ctx context.Context, id, before, content string) error {
	applied := errors.New("the auditor document already holds the change")
	writeCtx := httpretry.WithRetryCheck(ctx, func() error {
		current, err := p.driveClient.GetFileContent(ctx, id)
		switch {
		case err != nil:
			return err
		case equivalentMarkdown(current, content):
			return applied
		case current != before:
			return fmt.Errorf("auditor document %s changed before it could be sent again", id)
		}
		return nil
	})
	err := p.driveClient.UpdateDoc(writeCtx, id, content)
	if errors.Is(err, applied) {
		return nil
	}
	return err
}

// auditorDocuments selects the documents the folder should hold, recording
// everything filtered out in result.Excluded. Policies and evidence summaries
// pass through the same two gates: the sync scope (US-5) and the auditor
// exclude patterns (US-4).
func (p *GDriveSyncProvider) auditorDocuments(cfg AuditorConfig, content AuditorContent, result *AuditorFolderResult) []auditorDoc {
	docs := make([]auditorDoc, 0, len(content.Policies)+len(content.EvidenceTasks))

	for i := range content.Policies {
		policy := &content.Policies[i]
		label := auditorPolicyLabel(policy)
		if !p.scope.PolicyInScope(policy) || matchesAnyPattern(policy.ReferenceID, cfg.Exclude) ||
			hasAnyTag([]string{policy.Status, policy.LifecycleState}, cfg.ExcludeStatuses) ||
			hasAnyTag(tagNames(policy.Tags), cfg.ExcludeTags) {
			result.Excluded = append(result.Excluded, label)
			continue
		}
		docs = append(docs, auditorDoc{
			title:      auditorDocTitle(policy),
			label:      label,
			policy:     policy,
			entityType: "auditor_policy",
			entityID:   policy.ID,
		})
	}

	for i := range content.EvidenceTasks {
		task := &content.EvidenceTasks[i]
		label := auditorEvidenceLabel(task)
		if !p.scope.EvidenceTaskInScope(task) || matchesAnyPattern(task.ReferenceID, cfg.Exclude) {
			result.Excluded = append(result.Excluded, label)
			continue
		}
		docs = append(docs, auditorDoc{
			title:      auditorEvidenceDocTitle(task),
			label:      label,
			content:    auditorEvidenceSummary(task),
			entityType: "auditor_evidence",
			entityID:   task.ID,
		})
	}

	return docs
}

// auditorDocTitle builds a stable document title so that a refresh updates the
// existing copy instead of creating a duplicate.
func auditorDocTitle(policy *domain.Policy) string {
	return auditorTitleFor(policy.ReferenceID, policy.Name, policy.ID)
}

// evidenceSummarySuffix distinguishes an evidence summary from a policy
// document sharing the same reference, and lets a withdrawal name the kind of
// document it trashed without reloading the source entity.
const evidenceSummarySuffix = " - Evidence Summary"

// auditorEvidenceDocTitle builds the stable title of a task's evidence summary.
func auditorEvidenceDocTitle(task *domain.EvidenceTask) string {
	return auditorTitleFor(task.ReferenceID, task.Name, task.ID) + evidenceSummarySuffix
}

// auditorTitleFor renders a document title from an entity's reference, name,
// and fallback ID.
func auditorTitleFor(referenceID, name, id string) string {
	ref := strings.TrimSpace(referenceID)
	trimmedName := strings.TrimSpace(name)
	switch {
	case ref != "" && trimmedName != "":
		return ref + " - " + trimmedName
	case ref != "":
		return ref
	case trimmedName != "":
		return trimmedName
	default:
		return id
	}
}

// auditorEntityTypeForTitle classifies a document already in the folder, so a
// withdrawal is recorded against the right entity type.
func auditorEntityTypeForTitle(title string) string {
	if strings.HasSuffix(title, evidenceSummarySuffix) {
		return "auditor_evidence"
	}
	return "auditor_policy"
}

// auditorPolicyLabel identifies a policy in result and log output.
func auditorPolicyLabel(policy *domain.Policy) string {
	return auditorLabelFor(policy.ReferenceID, policy.Name, policy.ID)
}

// auditorEvidenceLabel identifies an evidence task in result and log output.
func auditorEvidenceLabel(task *domain.EvidenceTask) string {
	return auditorLabelFor(task.ReferenceID, task.Name, task.ID)
}

// auditorLabelFor prefers a reference ID, then a name, then the raw ID.
func auditorLabelFor(referenceID, name, id string) string {
	if ref := strings.TrimSpace(referenceID); ref != "" {
		return ref
	}
	if trimmed := strings.TrimSpace(name); trimmed != "" {
		return trimmed
	}
	return id
}

// auditorEvidenceSummary renders the auditor-facing summary of an evidence
// task: what the evidence is, which controls and policies it supports, and when
// it was last collected and is next due.
//
// It deliberately omits the task's internal collection guidance: an auditor
// needs to see that evidence exists and is current, not the runbook the team
// follows to gather it.
func auditorEvidenceSummary(task *domain.EvidenceTask) string {
	var b strings.Builder

	fmt.Fprintf(&b, "# %s\n\n", auditorTitleFor(task.ReferenceID, task.Name, task.ID))

	rows := [][2]string{
		{"Reference", strings.TrimSpace(task.ReferenceID)},
		{"Framework", strings.TrimSpace(task.Framework)},
		{"Status", strings.TrimSpace(task.Status)},
		{"Collection interval", strings.TrimSpace(task.CollectionInterval)},
		{"Collection type", strings.TrimSpace(task.CollectionType)},
		{"Last collected", formatAuditorDate(task.LastCollected)},
		{"Next due", formatAuditorDate(task.NextDue)},
	}
	b.WriteString("| Field | Value |\n| --- | --- |\n")
	for _, row := range rows {
		if row[1] == "" {
			continue
		}
		fmt.Fprintf(&b, "| %s | %s |\n", row[0], row[1])
	}

	if desc := strings.TrimSpace(task.Description); desc != "" {
		fmt.Fprintf(&b, "\n## Description\n\n%s\n", desc)
	}

	if controls := auditorRelatedControls(task); len(controls) > 0 {
		b.WriteString("\n## Controls\n\n")
		for _, c := range controls {
			fmt.Fprintf(&b, "- %s\n", c)
		}
	}

	if policies := auditorRelatedPolicies(task); len(policies) > 0 {
		b.WriteString("\n## Policies\n\n")
		for _, name := range policies {
			fmt.Fprintf(&b, "- %s\n", name)
		}
	}

	return b.String()
}

// auditorRelatedControls lists the controls an evidence task supports,
// preferring resolved control details over bare IDs.
func auditorRelatedControls(task *domain.EvidenceTask) []string {
	if len(task.RelatedControls) > 0 {
		out := make([]string, 0, len(task.RelatedControls))
		for i := range task.RelatedControls {
			control := &task.RelatedControls[i]
			out = append(out, auditorTitleFor(control.ReferenceID, control.Name, control.ID))
		}
		return out
	}
	return task.Controls
}

// auditorRelatedPolicies lists the policies an evidence task supports.
func auditorRelatedPolicies(task *domain.EvidenceTask) []string {
	if len(task.RelatedPolicies) > 0 {
		out := make([]string, 0, len(task.RelatedPolicies))
		for i := range task.RelatedPolicies {
			policy := &task.RelatedPolicies[i]
			out = append(out, auditorTitleFor(policy.ReferenceID, policy.Name, policy.ID))
		}
		return out
	}
	return task.Policies
}

// formatAuditorDate renders an optional timestamp as a plain date.
func formatAuditorDate(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.Format("2006-01-02")
}

// sortedValues returns a map's values in a deterministic order.
func sortedValues(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

// AuditorRefreshPlan is the dry-run view of a refresh: what the folder would
// publish and what it would leave out.
type AuditorRefreshPlan struct {
	FolderName string   `json:"folder_name"`
	Publish    []string `json:"publish,omitempty"`
	Exclude    []string `json:"exclude,omitempty"`
}

// PlanAuditorRefresh reports what RefreshAuditorFolder would publish and
// exclude, without issuing a single Drive call. It runs the same selection the
// refresh does, so a dry run cannot disagree with the run it previews.
func (p *GDriveSyncProvider) PlanAuditorRefresh(cfg AuditorConfig, content AuditorContent) AuditorRefreshPlan {
	var selection AuditorFolderResult
	docs := p.auditorDocuments(cfg, content, &selection)

	plan := AuditorRefreshPlan{
		FolderName: cfg.folderName(),
		Exclude:    selection.Excluded,
	}
	for _, doc := range docs {
		plan.Publish = append(plan.Publish, doc.label)
	}
	return plan
}
