// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package gdrive

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/gdocs"
	"github.com/grctool/grctool/internal/logger"
	grcsync "github.com/grctool/grctool/internal/sync"
	"github.com/spf13/viper"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/renderer/html"
	"google.golang.org/api/drive/v3"
)

var _ grcsync.FieldProvider = (*GDriveSyncProvider)(nil)

// ConfigureDocuments supplies the variables and the synced policies for this run.
func (p *GDriveSyncProvider) ConfigureDocuments(variables map[string]string, policies map[string]*domain.Policy) {
	p.variables = variables
	// Config validation supplies the default, so read the explicit override
	// from the loaded settings before expanding templates.
	if viper.InConfig("interpolation.enabled") && !viper.GetBool("interpolation.enabled") {
		p.variables = nil
	}
	p.localPolicies = policies
}

func (p *GDriveSyncProvider) renderPolicy(policy *domain.Policy) (string, error) {
	return p.renderPolicyText(policy, policy.Content)
}

func (p *GDriveSyncProvider) renderPolicyText(policy *domain.Policy, text string) (string, error) {
	content, _, err := p.expandTemplate(text)
	if err != nil {
		return "", nothingSent{fmt.Errorf("interpolate policy %s: %w", auditorPolicyLabel(policy), err)}
	}
	return content, nil
}

func (p *GDriveSyncProvider) IncludesRemote(kind string) bool {
	return p.entityTypeInScope(kind)
}

// IncludesRemoteRecord applies record filters before importing an unlinked
// remote record. The engine should use local scope for a record already linked.
func (p *GDriveSyncProvider) IncludesRemoteRecord(entity any) bool {
	return p.IncludesLocal(entity)
}

func (p *GDriveSyncProvider) IncludesLocal(entity any) bool {
	switch item := entity.(type) {
	case *domain.Policy:
		return p.scope.PolicyInScope(item) && !p.auditorScope.excludes(item)
	case *domain.Control:
		return p.scope.ControlInScope(item)
	case *domain.EvidenceTask:
		return p.scope.EvidenceTaskInScope(item)
	}
	return false
}

func (p *GDriveSyncProvider) SyncFields(entity any) map[string]string {
	policy, ok := entity.(*domain.Policy)
	if !ok {
		fields := sheetFields(entity)
		if control, ok := entity.(*domain.Control); ok {
			fields["mapped_policies"] = p.mappedPolicies(control)
			fields["mapped_evidence_tasks"] = p.mappedTasks(control)
		}
		return fields
	}
	content, err := p.renderPolicy(policy)
	if err != nil {
		content = policy.Content
	}
	title, err := p.renderPolicyText(policy, policy.Name)
	if err != nil {
		title = policy.Name
	}
	return policyFields(title, content)
}

// ConfirmsPolicyText: Google may change text on the way back, so no pull
// changes an existing policy's name or content until the operator accepts it.
func (p *GDriveSyncProvider) ConfirmsPolicyText() bool { return true }

// NormalizeSyncedFields upgrades snapshots written before Drive tracked titles.
func (p *GDriveSyncProvider) NormalizeSyncedFields(entity any, fields map[string]string, record *grcsync.RemoteRecord) map[string]string {
	if policy, ok := entity.(*domain.Policy); ok {
		title := p.SyncFields(policy)["title"]
		if _, known := fields["title"]; !known && record.Fields["title"] == title {
			return policyFields(title, fields["content"])
		}
	}
	return fields
}

func policyFields(title, content string) map[string]string {
	return map[string]string{"title": title, "content": content}
}

func fieldsHash(fields map[string]string) string {
	data, _ := json.Marshal(fields)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func (p *GDriveSyncProvider) RemoteRecord(ctx context.Context, kind, id string) (*grcsync.RemoteRecord, error) {
	if kind != "policy" {
		return p.remoteRow(ctx, kind, id)
	}
	f, err := p.policyFile(ctx, id)
	if err != nil {
		return nil, err
	}
	written, verifyWrite := p.policyWrites[id]
	delete(p.policyWrites, id)
	revision := p.latestRevision(ctx, id)
	policy, err := p.GetPolicy(ctx, id)
	if err != nil {
		return nil, err
	}
	currentRevision := p.latestRevision(ctx, id)
	if revision.ID != currentRevision.ID {
		return nil, fmt.Errorf("document %s changed in Drive while reading it; retry sync", id)
	}
	current, readErr := p.policyFile(ctx, id)
	if readErr != nil {
		return nil, readErr
	}
	if !f.Modified.Equal(current.Modified) || f.Name != current.Name ||
		f.Version != current.Version || f.HeadRevision != current.HeadRevision {
		return nil, fmt.Errorf("document %s changed in Drive while reading it; retry sync", id)
	}
	if verifyWrite && !written.matches(current, revision, policy.Content) {
		return nil, fmt.Errorf("Drive document %s changed after our write: %w", id, grcsync.ErrRecordChanged) //nolint:staticcheck // ST1005: Drive is the product name.
	}
	if f.Name != "" {
		policy.Name = f.Name
	}
	attributes := scopedDrivePolicy(f)
	policy.ReferenceID, policy.Tags, policy.Status, policy.LifecycleState = attributes.ReferenceID, attributes.Tags, attributes.Status, attributes.LifecycleState
	fields := policyFields(policy.Name, policy.Content)
	return &grcsync.RemoteRecord{
		Fields: fields, Hash: fieldsHash(fields),
		PulledHash: policy.SyncMetadata.ContentHash["gdrive"],
		Version:    revision.ID, Modified: maxTime(f.Modified, revision.Modified), Entity: policy,
		Unreported: []string{"owner", "approval_status"},
		Converted:  []string{"content"},
	}, nil
}

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// CreateSyncRecord creates a document or inserts a uniquely identified row.
func (p *GDriveSyncProvider) CreateSyncRecord(ctx context.Context, entity any) error {
	if policy, ok := entity.(*domain.Policy); ok {
		return p.PushPolicy(ctx, policy)
	}
	return p.publishRow(ctx, entity)
}

func (p *GDriveSyncProvider) UpdateFields(ctx context.Context, entity any, id string, names []string) (string, error) {
	policy, ok := entity.(*domain.Policy)
	if !ok {
		return "", p.updateRow(ctx, entity, id, names)
	}
	title, content := "", ""
	var err error
	if slices.Contains(names, "title") {
		title, err = p.renderPolicyText(policy, policy.Name)
		if err != nil {
			return "", err
		}
	}
	if slices.Contains(names, "content") {
		content, err = p.renderPolicy(policy)
		if err != nil {
			return "", err
		}
	}
	if client, canRename := p.driveClient.(*APIClient); canRename {
		var titleChange, bodyChange *string
		if slices.Contains(names, "title") {
			titleChange = &title
		}
		if slices.Contains(names, "content") {
			bodyChange = &content
		}
		updated, err := client.updatePolicyWithVersion(ctx, id, titleChange, bodyChange)
		if err == nil {
			p.trackPolicyWrite(id, updated, bodyChange)
		}
		return "", err
	}
	if slices.Contains(names, "content") {
		return "", p.driveClient.UpdateDoc(ctx, id, content)
	}
	return "", fmt.Errorf("cannot rename Drive document %s with this client", id)
}

func (p *GDriveSyncProvider) policyFile(ctx context.Context, id string) (DriveFile, error) {
	if client, ok := p.driveClient.(interface {
		getFile(context.Context, string) (DriveFile, error)
	}); ok {
		return client.getFile(ctx, id)
	}
	files, err := p.driveClient.ListFiles(ctx, p.rootFolderID, "")
	if err != nil {
		return DriveFile{}, err
	}
	for _, file := range files {
		if file.ID == id {
			return file, nil
		}
	}
	return DriveFile{ID: id}, nil
}

func (p *GDriveSyncProvider) PulledHash(entity any, id string, _ time.Time) string {
	policy, ok := entity.(*domain.Policy)
	if !ok {
		return ""
	}
	// Older policies were hashed with their provider ID before the sync
	// engine assigned the local ID and reference.
	doc, err := gdocs.MarkdownToDoc(policy.Content)
	if err != nil {
		return ""
	}
	hash, _ := domain.ComputeContentHash(&domain.Policy{ID: id, Name: doc.Title, Content: policy.Content})
	return hash
}

// LegacyLocalUnchanged checks the last remotely available copy of a policy
// from before the engine kept snapshots. With incomplete revision history,
// a differing policy needs a conflict decision.
func (p *GDriveSyncProvider) LegacyLocalUnchanged(ctx context.Context, entity any, id string) bool {
	policy, ok := entity.(*domain.Policy)
	if !ok || policy.SyncMetadata == nil {
		return false
	}
	lastSync := policy.SyncMetadata.LastSyncTime["gdrive"]
	client, ok := p.driveClient.(interface {
		getRevisionContent(context.Context, string, string) (string, error)
	})
	if !ok || lastSync.IsZero() {
		return false
	}
	title, err := p.renderPolicyText(policy, policy.Name)
	if err != nil {
		return false
	}
	file, err := p.policyFile(ctx, id)
	if err != nil || file.Name != title {
		return false
	}
	revisions, err := p.driveClient.GetRevisions(ctx, id, time.Time{})
	if err != nil {
		return false
	}
	var base Revision
	for _, revision := range revisions {
		if revision.ID != "" && !revision.Modified.IsZero() && !revision.Modified.After(lastSync) &&
			!revision.Modified.Before(base.Modified) {
			base = revision
		}
	}
	if base.ID == "" {
		return false
	}
	content, err := client.getRevisionContent(ctx, id, base.ID)
	if err != nil {
		p.logger.Debug("could not read legacy policy revision", logger.String("file_id", id), logger.String("revision_id", base.ID))
		return false
	}
	rendered, err := p.renderPolicy(policy)
	return err == nil && rendered == content
}

func (p *GDriveSyncProvider) latestRevision(ctx context.Context, id string) Revision {
	revisions, err := p.driveClient.GetRevisions(ctx, id, time.Time{})
	if err != nil {
		p.logger.Debug("using Drive timestamp for change detection", logger.String("file_id", id), logger.Error(err))
		return Revision{}
	}
	var latest Revision
	for _, revision := range revisions {
		if revision.ID != "" && !revision.Modified.Before(latest.Modified) {
			latest = revision
		}
	}
	return latest
}

func policyVersionHash(f DriveFile, revision Revision) string {
	if revision.ID == "" {
		return driveChangeHash(f)
	}
	return "revision:" + revision.ID
}

func equivalentMarkdown(a, b string) bool {
	if a == b {
		return true
	}
	md := goldmark.New(goldmark.WithExtensions(extension.GFM), goldmark.WithRendererOptions(html.WithUnsafe()))
	var left, right bytes.Buffer
	return md.Convert([]byte(a), &left) == nil && md.Convert([]byte(b), &right) == nil && bytes.Equal(left.Bytes(), right.Bytes())
}

type nothingSent struct{ error }

func (e nothingSent) Error() string   { return "nothing was sent: " + e.error.Error() }
func (e nothingSent) Unwrap() []error { return []error{grcsync.ErrNothingSent, e.error} }

func policyChanged(f DriveFile, revision Revision, local *domain.Policy, since time.Time) bool {
	if local != nil {
		if meta := local.SyncMetadata; meta != nil {
			if previous := meta.RemoteVersion["gdrive"]; previous != "" && revision.ID != "" {
				return previous != revision.ID
			}
			if revision.ID == "" && !meta.RemoteModified["gdrive"].IsZero() {
				return f.Modified.After(meta.RemoteModified["gdrive"])
			}
		}
		// Read older mapped policies once to establish a synced copy.
		return true
	}
	return f.Modified.After(since) || revision.Modified.After(since)
}

func (p *GDriveSyncProvider) MergePullWithBaseline(local, remote any, previous map[string]string) (any, []string, error) {
	if policy, ok := local.(*domain.Policy); ok {
		return p.MergeExportedPolicy(policy, remote.(*domain.Policy), previous)
	}
	merged, lost := p.MergePull(local, remote)
	return merged, lost, nil
}

// Drive returns a head revision for some files and the monotonic file version
// for native Docs. Capture the token from the write response itself.
type policyWrite struct {
	version int64
	head    string
	content *string
}

func (p *GDriveSyncProvider) trackPolicyWrite(id string, file *drive.File, content *string) {
	if id == "" {
		return
	}
	if p.policyWrites == nil {
		p.policyWrites = make(map[string]policyWrite)
	}
	p.policyWrites[id] = policyWrite{file.Version, file.HeadRevisionId, content}
}

func (w policyWrite) matches(file DriveFile, revision Revision, exported string) bool {
	if w.head != "" && file.HeadRevision != "" {
		return w.head == file.HeadRevision
	}
	if w.head != "" && revision.ID != "" {
		return w.head == revision.ID
	}
	if w.version != 0 {
		return w.version == file.Version
	}
	return w.content == nil || matchesExportedBlock(*w.content, exported)
}

func (p *GDriveSyncProvider) ConfigurePolicyMappings(policies []domain.Policy) {
	p.mappingPolicies = policies
}

// ConfigureTaskMappings supplies the evidence tasks, which hold their own links
// to controls, for the control sheet's task column.
func (p *GDriveSyncProvider) ConfigureTaskMappings(tasks []domain.EvidenceTask) {
	p.mappingTasks = tasks
}

func (p *GDriveSyncProvider) ConfigureStoredSheets(controls []domain.Control, tasks []domain.EvidenceTask) {
	p.storedSheets = make(map[string]string)
	for _, control := range controls {
		if id, _, _ := strings.Cut(domain.ExternalID(control.ExternalIDs, "gdrive"), "#"); id != "" {
			p.storedSheets[id] = "control"
		}
	}
	for _, task := range tasks {
		if id, _, _ := strings.Cut(domain.ExternalID(task.ExternalIDs, "gdrive"), "#"); id != "" {
			p.storedSheets[id] = "evidence_task"
		}
	}
}
