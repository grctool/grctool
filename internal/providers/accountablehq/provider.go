// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

// Package accountablehq implements a SyncProvider for AccountableHQ
// bidirectional policy synchronization.
package accountablehq

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/interfaces"
	"github.com/grctool/grctool/internal/logger"
)

// Compile-time interface assertion.
var _ interfaces.SyncProvider = (*AccountableHQSyncProvider)(nil)

// AccountableHQClient abstracts the AccountableHQ REST API.
// Implementations: real HTTP client, or stub for testing.
type AccountableHQClient interface {
	// TestConnection verifies API access.
	TestConnection(ctx context.Context) error
	// ListPolicies returns all policies, optionally filtered.
	ListPolicies(ctx context.Context, page, pageSize int) ([]AHQPolicy, int, error)
	// GetPolicy returns a single policy by ID.
	GetPolicy(ctx context.Context, id string) (*AHQPolicy, error)
	// CreatePolicy creates a new policy.
	CreatePolicy(ctx context.Context, policy *AHQPolicy) (string, error)
	// UpdatePolicy updates an existing policy.
	UpdatePolicy(ctx context.Context, id string, policy *AHQPolicy) error
	// DeletePolicy deletes a policy.
	DeletePolicy(ctx context.Context, id string) error
	// ListControls returns all controls, optionally filtered.
	ListControls(ctx context.Context, page, pageSize int) ([]AHQControl, int, error)
	// GetControl returns a single control by ID.
	GetControl(ctx context.Context, id string) (*AHQControl, error)
	// CreateControl creates a new control.
	CreateControl(ctx context.Context, control *AHQControl) (string, error)
	// UpdateControl updates an existing control.
	UpdateControl(ctx context.Context, id string, control *AHQControl) error
	// DeleteControl deletes a control.
	DeleteControl(ctx context.Context, id string) error
	// ListEvidenceTasks returns all evidence tasks, optionally filtered.
	ListEvidenceTasks(ctx context.Context, page, pageSize int) ([]AHQEvidenceTask, int, error)
	// GetEvidenceTask returns a single evidence task by ID.
	GetEvidenceTask(ctx context.Context, id string) (*AHQEvidenceTask, error)
	// CreateEvidenceTask creates a new evidence task.
	CreateEvidenceTask(ctx context.Context, task *AHQEvidenceTask) (string, error)
	// UpdateEvidenceTask updates an existing evidence task.
	UpdateEvidenceTask(ctx context.Context, id string, task *AHQEvidenceTask) error
	// DeleteEvidenceTask deletes an evidence task.
	DeleteEvidenceTask(ctx context.Context, id string) error
	// Patch changes only the given fields of a record in a collection
	// ("policies", "controls" or "evidence_tasks").
	Patch(ctx context.Context, collection, id string, fields map[string]any) error
	// Record returns a record as the server holds it, including fields this
	// package does not model.
	Record(ctx context.Context, collection, id string) (map[string]any, error)
	// Replace sends a whole record, for servers without partial updates.
	Replace(ctx context.Context, collection, id string, record map[string]any) error
}

// AHQPolicy represents a policy in AccountableHQ's data model.
type AHQPolicy struct {
	// An empty value is left out of what is sent: there is nothing to confirm.
	ID         string    `json:"id,omitempty"`
	Title      string    `json:"title,omitempty"`
	Content    string    `json:"content,omitempty"`
	Status     string    `json:"status,omitempty"`
	Version    int       `json:"version,omitempty"`
	UpdatedAt  time.Time `json:"updated_at,omitzero"`
	CreatedAt  time.Time `json:"created_at,omitzero"`
	Category   string    `json:"category,omitempty"`
	Owner      string    `json:"owner,omitempty"`
	ReviewDate string    `json:"review_date,omitempty"`
	// Approval fields are read when the API returns them and never sent:
	// approval is AccountableHQ's workflow.
	ApprovalStatus string     `json:"approval_status,omitempty"`
	ApprovedAt     *time.Time `json:"approved_at,omitempty"`

	// absent names the fields the server's answer left out, as opposed to
	// sending them empty.
	absent []string
}

// UnmarshalJSON records which fields the answer carried, so that a cleared
// value can be told from one the server does not report.
func (p *AHQPolicy) UnmarshalJSON(data []byte) error {
	type plain AHQPolicy
	if err := json.Unmarshal(data, (*plain)(p)); err != nil {
		return err
	}
	return absentKeys(data, &p.absent, append(slices.Clone(policyFields), "approval_status", "approved_at")...)
}

// absentKeys sets absent to the names the object in data does not have.
func absentKeys(data []byte, absent *[]string, names ...string) error {
	var present map[string]json.RawMessage
	if err := json.Unmarshal(data, &present); err != nil {
		return err
	}
	*absent = nil
	for _, name := range names {
		if _, ok := present[name]; !ok {
			*absent = append(*absent, name)
		}
	}
	return nil
}

// AHQControl represents a control in AccountableHQ's data model.
type AHQControl struct {
	ID          string    `json:"id,omitempty"`
	Name        string    `json:"name,omitempty"`
	Description string    `json:"description,omitempty"`
	Status      string    `json:"status,omitempty"`
	Category    string    `json:"category,omitempty"`
	Framework   string    `json:"framework,omitempty"`
	UpdatedAt   time.Time `json:"updated_at,omitzero"`
	CreatedAt   time.Time `json:"created_at,omitzero"`
	absent      []string
}

// UnmarshalJSON records which fields the answer carried.
func (c *AHQControl) UnmarshalJSON(data []byte) error {
	type plain AHQControl
	if err := json.Unmarshal(data, (*plain)(c)); err != nil {
		return err
	}
	return absentKeys(data, &c.absent, controlFields...)
}

// AHQEvidenceTask represents an evidence task in AccountableHQ's data model.
type AHQEvidenceTask struct {
	ID          string    `json:"id,omitempty"`
	Title       string    `json:"title,omitempty"`
	Description string    `json:"description,omitempty"`
	Status      string    `json:"status,omitempty"`
	Category    string    `json:"category,omitempty"`
	UpdatedAt   time.Time `json:"updated_at,omitzero"`
	CreatedAt   time.Time `json:"created_at,omitzero"`
	absent      []string
}

// UnmarshalJSON records which fields the answer carried.
func (t *AHQEvidenceTask) UnmarshalJSON(data []byte) error {
	type plain AHQEvidenceTask
	if err := json.Unmarshal(data, (*plain)(t)); err != nil {
		return err
	}
	return absentKeys(data, &t.absent, taskFields...)
}

// SyncAuditEntry records a single sync operation for audit trail purposes.
type SyncAuditEntry struct {
	Timestamp  time.Time `json:"timestamp"`
	Provider   string    `json:"provider"`
	Direction  string    `json:"direction"` // "inbound", "outbound", "bidirectional"
	PolicyID   string    `json:"policy_id"`
	ExternalID string    `json:"external_id,omitempty"`
	Action     string    `json:"action"` // "imported", "exported", "conflict_detected", "conflict_resolved", "unchanged", "error"
	Resolution string    `json:"resolution,omitempty"`
	Winner     string    `json:"winner,omitempty"` // "local", "remote", ""
	Error      string    `json:"error,omitempty"`
}

// AccountableHQSyncProvider implements interfaces.SyncProvider.
type AccountableHQSyncProvider struct {
	name     string
	client   AccountableHQClient
	logger   logger.Logger
	auditLog []SyncAuditEntry // In-memory audit entries for the current sync cycle.
}

// NewAccountableHQSyncProvider creates a new provider.
func NewAccountableHQSyncProvider(client AccountableHQClient, log logger.Logger) *AccountableHQSyncProvider {
	return &AccountableHQSyncProvider{client: client, logger: log}
}

// RegisterWith registers this provider with a ProviderRegistry.
func (p *AccountableHQSyncProvider) RegisterWith(reg interfaces.ProviderRegistry) error {
	return reg.Register(p)
}

// Name returns the provider type. Instances are keyed by type.
func (p *AccountableHQSyncProvider) Name() string {
	if p.name == "" {
		return "accountablehq"
	}
	return p.name
}

// Capabilities reports that AccountableHQ supports policies, controls, and
// evidence tasks, with write and change detection.
func (p *AccountableHQSyncProvider) Capabilities() interfaces.ProviderCapabilities {
	return interfaces.ProviderCapabilities{
		SupportsPolicies:      true,
		SupportsControls:      true,
		SupportsEvidenceTasks: true,
		SupportsWrite:         true,
		SupportsChangeDetect:  true,
	}
}

func (p *AccountableHQSyncProvider) TestConnection(ctx context.Context) error {
	return p.client.TestConnection(ctx)
}

func (p *AccountableHQSyncProvider) ListPolicies(ctx context.Context, opts interfaces.ListOptions) ([]domain.Policy, int, error) {
	page := opts.Page
	pageSize := opts.PageSize
	if pageSize == 0 {
		pageSize = 100
	}

	ahqPolicies, total, err := p.client.ListPolicies(ctx, page, pageSize)
	if err != nil {
		return nil, 0, fmt.Errorf("list AccountableHQ policies: %w", err)
	}

	policies := make([]domain.Policy, 0, len(ahqPolicies))
	for _, ap := range ahqPolicies {
		pol := convertToDomain(ap)
		setContentHash(&pol, ap.absent, p.logger)
		policies = append(policies, pol)
	}
	return policies, total, nil
}

func (p *AccountableHQSyncProvider) GetPolicy(ctx context.Context, id string) (*domain.Policy, error) {
	ap, err := p.client.GetPolicy(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get AccountableHQ policy %s: %w", id, err)
	}
	pol := convertToDomain(*ap)
	setContentHash(&pol, ap.absent, p.logger)
	return &pol, nil
}

func (p *AccountableHQSyncProvider) ListControls(ctx context.Context, opts interfaces.ListOptions) ([]domain.Control, int, error) {
	page := opts.Page
	pageSize := opts.PageSize
	if pageSize == 0 {
		pageSize = 100
	}

	ahqControls, total, err := p.client.ListControls(ctx, page, pageSize)
	if err != nil {
		return nil, 0, fmt.Errorf("list AccountableHQ controls: %w", err)
	}

	controls := make([]domain.Control, 0, len(ahqControls))
	for _, ac := range ahqControls {
		ctrl := convertControlToDomain(ac)
		setControlContentHash(&ctrl, ac.absent, p.logger)
		controls = append(controls, ctrl)
	}
	return controls, total, nil
}

func (p *AccountableHQSyncProvider) GetControl(ctx context.Context, id string) (*domain.Control, error) {
	ac, err := p.client.GetControl(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get AccountableHQ control %s: %w", id, err)
	}
	ctrl := convertControlToDomain(*ac)
	setControlContentHash(&ctrl, ac.absent, p.logger)
	return &ctrl, nil
}

func (p *AccountableHQSyncProvider) ListEvidenceTasks(ctx context.Context, opts interfaces.ListOptions) ([]domain.EvidenceTask, int, error) {
	page := opts.Page
	pageSize := opts.PageSize
	if pageSize == 0 {
		pageSize = 100
	}

	ahqTasks, total, err := p.client.ListEvidenceTasks(ctx, page, pageSize)
	if err != nil {
		return nil, 0, fmt.Errorf("list AccountableHQ evidence tasks: %w", err)
	}

	tasks := make([]domain.EvidenceTask, 0, len(ahqTasks))
	for _, at := range ahqTasks {
		task := convertTaskToDomain(at)
		setTaskContentHash(&task, at.absent, p.logger)
		tasks = append(tasks, task)
	}
	return tasks, total, nil
}

func (p *AccountableHQSyncProvider) GetEvidenceTask(ctx context.Context, id string) (*domain.EvidenceTask, error) {
	at, err := p.client.GetEvidenceTask(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get AccountableHQ evidence task %s: %w", id, err)
	}
	task := convertTaskToDomain(*at)
	setTaskContentHash(&task, at.absent, p.logger)
	return &task, nil
}

func (p *AccountableHQSyncProvider) PushPolicy(ctx context.Context, policy *domain.Policy) error {
	ahqID := domain.ExternalID(policy.ExternalIDs, "accountablehq")

	ahqPolicy := convertFromDomain(policy)

	if ahqID != "" {
		if err := p.client.UpdatePolicy(ctx, ahqID, ahqPolicy); err != nil {
			p.recordAudit(policy.ID, ahqID, "exported", "error", "", err.Error())
			return err
		}
		p.recordAudit(policy.ID, ahqID, "exported", "", "", "")
		return nil
	}

	newID, err := p.client.CreatePolicy(ctx, ahqPolicy)
	if err != nil {
		p.recordAudit(policy.ID, "", "exported", "error", "", err.Error())
		return err
	}
	if policy.ExternalIDs == nil {
		policy.ExternalIDs = make(map[string]string)
	}
	policy.ExternalIDs["accountablehq"] = newID
	p.recordAudit(policy.ID, newID, "exported", "", "", "")
	return nil
}

func (p *AccountableHQSyncProvider) PushControl(ctx context.Context, control *domain.Control) error {
	ahqID := domain.ExternalID(control.ExternalIDs, "accountablehq")

	ahqControl := convertControlFromDomain(control)

	if ahqID != "" {
		if err := p.client.UpdateControl(ctx, ahqID, ahqControl); err != nil {
			p.recordAudit(control.ID, ahqID, "exported", "error", "", err.Error())
			return err
		}
		p.recordAudit(control.ID, ahqID, "exported", "", "", "")
		return nil
	}

	newID, err := p.client.CreateControl(ctx, ahqControl)
	if err != nil {
		p.recordAudit(control.ID, "", "exported", "error", "", err.Error())
		return err
	}
	if control.ExternalIDs == nil {
		control.ExternalIDs = make(map[string]string)
	}
	control.ExternalIDs["accountablehq"] = newID
	p.recordAudit(control.ID, newID, "exported", "", "", "")
	return nil
}

func (p *AccountableHQSyncProvider) PushEvidenceTask(ctx context.Context, task *domain.EvidenceTask) error {
	ahqID := domain.ExternalID(task.ExternalIDs, "accountablehq")

	ahqTask := convertTaskFromDomain(task)

	if ahqID != "" {
		if err := p.client.UpdateEvidenceTask(ctx, ahqID, ahqTask); err != nil {
			p.recordAudit(task.ID, ahqID, "exported", "error", "", err.Error())
			return err
		}
		p.recordAudit(task.ID, ahqID, "exported", "", "", "")
		return nil
	}

	newID, err := p.client.CreateEvidenceTask(ctx, ahqTask)
	if err != nil {
		p.recordAudit(task.ID, "", "exported", "error", "", err.Error())
		return err
	}
	if task.ExternalIDs == nil {
		task.ExternalIDs = make(map[string]string)
	}
	task.ExternalIDs["accountablehq"] = newID
	p.recordAudit(task.ID, newID, "exported", "", "", "")
	return nil
}

func (p *AccountableHQSyncProvider) DeletePolicy(ctx context.Context, id string) error {
	return p.client.DeletePolicy(ctx, id)
}

func (p *AccountableHQSyncProvider) DeleteControl(ctx context.Context, id string) error {
	return p.client.DeleteControl(ctx, id)
}

func (p *AccountableHQSyncProvider) DeleteEvidenceTask(ctx context.Context, id string) error {
	return p.client.DeleteEvidenceTask(ctx, id)
}

// ResolveConflict applies a conflict resolution strategy for a detected conflict.
// Per FEAT-001 US-003 and SD-001, the strategies are:
//   - local_wins:  GRCTool version is authoritative; push to AccountableHQ
//   - remote_wins: AccountableHQ version is authoritative; pull to GRCTool
//   - newest_wins: Compare timestamps; most recently modified version wins
//   - manual:      Flag conflict as unresolved; skip until user resolves
func (p *AccountableHQSyncProvider) ResolveConflict(ctx context.Context, conflict interfaces.Conflict, resolution interfaces.ConflictResolution) error {
	if conflict.EntityType != "policy" && conflict.EntityType != "control" && conflict.EntityType != "evidence_task" {
		return fmt.Errorf("accountablehq: only policy, control, and evidence_task conflicts are supported, got %s", conflict.EntityType)
	}

	switch resolution {
	case interfaces.ConflictResolutionLocalWins:
		p.logger.Info("resolving conflict: local wins",
			logger.String("entity", conflict.EntityID),
			logger.String("provider", conflict.Provider))
		p.recordAudit(conflict.EntityID, "", "conflict_resolved", string(resolution), "local", "")
		return nil

	case interfaces.ConflictResolutionRemoteWins:
		p.logger.Info("resolving conflict: remote wins",
			logger.String("entity", conflict.EntityID),
			logger.String("provider", conflict.Provider))
		p.recordAudit(conflict.EntityID, "", "conflict_resolved", string(resolution), "remote", "")
		return nil

	case interfaces.ConflictResolutionNewestWins:
		p.logger.Info("resolving conflict: newest wins",
			logger.String("entity", conflict.EntityID),
			logger.String("provider", conflict.Provider))
		// The orchestrator determines the winner based on timestamps before
		// calling ResolveConflict. We record the decision for audit.
		p.recordAudit(conflict.EntityID, "", "conflict_resolved", string(resolution), "", "")
		return nil

	case interfaces.ConflictResolutionManual:
		p.logger.Info("conflict flagged for manual resolution",
			logger.String("entity", conflict.EntityID),
			logger.String("provider", conflict.Provider))
		p.recordAudit(conflict.EntityID, "", "conflict_detected", string(resolution), "", "")
		return nil

	default:
		return fmt.Errorf("accountablehq: unknown conflict resolution strategy: %s", resolution)
	}
}

// DetectChanges returns every record updated after since, or, when since is
// zero, every record. Every page of each listing is read.
func (p *AccountableHQSyncProvider) DetectChanges(ctx context.Context, since time.Time) (*interfaces.ChangeSet, error) {
	wanted := func(updated time.Time) bool { return since.IsZero() || updated.After(since) }
	var changes []interfaces.ChangeEntry
	var partial []string
	add := func(entityType, id string, meta *domain.SyncMetadata, updated time.Time) {
		hash := ""
		if meta != nil {
			hash = meta.ContentHash["accountablehq"]
		}
		changes = append(changes, interfaces.ChangeEntry{
			EntityType: entityType, EntityID: id, ChangeType: "updated", Hash: hash, ModifiedAt: updated,
		})
	}

	reasons := map[string]string{}
	policies, complete, err := listAll(ctx, "policies", p.client.ListPolicies, func(a AHQPolicy) string { return a.ID })
	if err != nil {
		return nil, fmt.Errorf("detect changes: %w", err)
	}
	if !complete {
		partial = append(partial, "policy")
		reasons["policy"] = "accountablehq ignores paging and gives no total"
	}
	for _, ap := range policies {
		if wanted(ap.UpdatedAt) {
			pol := convertToDomain(ap)
			setContentHash(&pol, ap.absent, p.logger)
			add("policy", ap.ID, pol.SyncMetadata, ap.UpdatedAt)
		}
	}

	controls, complete, err := listAll(ctx, "controls", p.client.ListControls, func(a AHQControl) string { return a.ID })
	if err != nil {
		return nil, fmt.Errorf("detect changes: %w", err)
	}
	if !complete {
		partial = append(partial, "control")
		reasons["control"] = "accountablehq ignores paging and gives no total"
	}
	for _, ac := range controls {
		if wanted(ac.UpdatedAt) {
			ctrl := convertControlToDomain(ac)
			setControlContentHash(&ctrl, ac.absent, p.logger)
			add("control", ac.ID, ctrl.SyncMetadata, ac.UpdatedAt)
		}
	}

	tasks, complete, err := listAll(ctx, "evidence tasks", p.client.ListEvidenceTasks, func(a AHQEvidenceTask) string { return a.ID })
	if err != nil {
		return nil, fmt.Errorf("detect changes: %w", err)
	}
	if !complete {
		partial = append(partial, "evidence_task")
		reasons["evidence_task"] = "accountablehq ignores paging and gives no total"
	}
	for _, at := range tasks {
		if wanted(at.UpdatedAt) {
			task := convertTaskToDomain(at)
			setTaskContentHash(&task, at.absent, p.logger)
			add("evidence_task", at.ID, task.SyncMetadata, at.UpdatedAt)
		}
	}

	return &interfaces.ChangeSet{
		Provider:   "accountablehq",
		Since:      since,
		DetectedAt: time.Now(),
		Changes:    changes,
		Partial:    partial,

		PartialReasons: reasons,
	}, nil
}

// listPageSize is the page size asked for; a server may send less.
const listPageSize = 1000

// maxListPages is how far a listing is followed before it is given up on, so
// that a server minting endless records cannot exhaust the process.
const maxListPages = 1000

// listAll reads every page of a listing, until one brings nothing new: a
// server may send shorter pages than asked for, with or without saying how many
// records there are. A total the pages do not add up to is an error, because a
// short result would hide records from change detection. A server that answers
// a later page with records already read, and gives no total, ignores paging:
// the listing is then returned as possibly incomplete. No listing is followed
// past maxListPages.
func listAll[T any](ctx context.Context, what string,
	fetch func(context.Context, int, int) ([]T, int, error), id func(T) string) ([]T, bool, error) {
	var all []T
	seen := map[string]bool{}
	total := 0
	for page := 0; ; page++ {
		if page >= maxListPages {
			return nil, false, fmt.Errorf("list %s: the list has more than %d pages: %w",
				what, maxListPages, interfaces.ErrListIncomplete)
		}
		items, reported, err := fetch(ctx, page, listPageSize)
		if err != nil {
			// A server may refuse the page past the last one.
			var status interface{ HTTPStatus() int }
			if page > 0 && len(all) >= total && errors.As(err, &status) &&
				(status.HTTPStatus() == http.StatusNotFound || status.HTTPStatus() == http.StatusBadRequest) {
				return all, true, nil
			}
			return nil, false, fmt.Errorf("list %s, page %d: %w", what, page+1, err)
		}
		total = max(total, reported)
		added := 0
		for _, item := range items {
			key := id(item)
			if key == "" {
				return nil, false, fmt.Errorf("list %s: the server listed a record without an ID", what)
			}
			if !seen[key] {
				seen[key] = true
				all = append(all, item)
				added++
			}
		}
		if added > 0 {
			continue
		}
		if len(all) < total {
			return nil, false, fmt.Errorf("list %s: the server reports %d records but only %d could be read", what, total, len(all))
		}
		return all, total > 0 || len(items) == 0, nil
	}
}

// AuditLog returns the accumulated audit entries for the current sync cycle.
// Callers should retrieve and persist these after sync completes.
func (p *AccountableHQSyncProvider) AuditLog() []SyncAuditEntry {
	return p.auditLog
}

// ClearAuditLog resets the audit log for the next sync cycle.
func (p *AccountableHQSyncProvider) ClearAuditLog() {
	p.auditLog = nil
}

// recordAudit appends an audit trail entry.
func (p *AccountableHQSyncProvider) recordAudit(policyID, externalID, action, resolution, winner, errMsg string) {
	p.auditLog = append(p.auditLog, SyncAuditEntry{
		Timestamp:  time.Now(),
		Provider:   "accountablehq",
		Direction:  directionForAction(action),
		PolicyID:   policyID,
		ExternalID: externalID,
		Action:     action,
		Resolution: resolution,
		Winner:     winner,
		Error:      errMsg,
	})
}

// directionForAction infers sync direction from the action type.
func directionForAction(action string) string {
	switch action {
	case "exported":
		return "outbound"
	case "imported":
		return "inbound"
	case "conflict_detected", "conflict_resolved":
		return "bidirectional"
	default:
		return "unknown"
	}
}

// setContentHash computes and stores the SHA-256 content hash on a domain policy.
func setContentHash(policy *domain.Policy, absent []string, log logger.Logger) {
	if policy.SyncMetadata == nil {
		policy.SyncMetadata = &domain.SyncMetadata{}
	}
	if policy.SyncMetadata.ContentHash == nil {
		policy.SyncMetadata.ContentHash = make(map[string]string)
	}
	if policy.SyncMetadata.LastSyncTime == nil {
		policy.SyncMetadata.LastSyncTime = make(map[string]time.Time)
	}

	hash, err := recordHash(policy, absent)
	if err != nil {
		log.Warn("failed to compute content hash for AccountableHQ policy",
			logger.String("id", policy.ID), logger.String("error", err.Error()))
		return
	}
	policy.SyncMetadata.ContentHash["accountablehq"] = hash
	policy.SyncMetadata.LastSyncTime["accountablehq"] = time.Now()
}

// recordHash hashes a record with the names of the fields the answer left out,
// so that a field that is sent empty after it was left out counts as a change.
func recordHash(entity any, absent []string) (string, error) {
	hash, err := domain.ComputeContentHash(entity)
	if err != nil || len(absent) == 0 {
		return hash, err
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(hash+" without "+strings.Join(absent, ",")))), nil
}

// answered names the fields an answer carried.
func answered(absent []string, names ...string) map[string]bool {
	out := map[string]bool{}
	for _, name := range names {
		if !slices.Contains(absent, name) {
			out[name] = true
		}
	}
	return out
}

// The fields of each record that are synced.
var (
	policyFields  = []string{"title", "content", "status", "category", "owner"}
	controlFields = []string{"name", "description", "status", "category", "framework"}
	taskFields    = []string{"title", "description", "status", "category"}
)

// convertToDomain converts an AccountableHQ policy to a domain policy.
func convertToDomain(ap AHQPolicy) domain.Policy {
	version := ""
	if ap.Version > 0 {
		version = strconv.Itoa(ap.Version)
	}
	return domain.Policy{
		ID:         ap.ID,
		Name:       ap.Title,
		Content:    ap.Content,
		Status:     ap.Status,
		Category:   ap.Category,
		VersionNum: ap.Version,
		Version:    version,
		Owner:      ap.Owner,
		CreatedAt:  ap.CreatedAt,
		UpdatedAt:  ap.UpdatedAt,

		ApprovalStatus: ap.ApprovalStatus,
		LastApprovedAt: ap.ApprovedAt,

		ExternalIDs: map[string]string{"accountablehq": ap.ID},
		Answered:    answered(ap.absent, policyFields...),
		SyncMetadata: &domain.SyncMetadata{
			LastSyncTime: map[string]time.Time{"accountablehq": time.Now()},
		},
	}
}

// convertFromDomain converts a domain policy to an AccountableHQ policy.
func convertFromDomain(p *domain.Policy) *AHQPolicy {
	return &AHQPolicy{
		Title:    p.Name,
		Content:  p.Content,
		Status:   p.Status,
		Category: p.Category,
		Owner:    p.Owner,
	}
}

// setTaskContentHash computes and stores the SHA-256 content hash on a domain evidence task.
func setTaskContentHash(task *domain.EvidenceTask, absent []string, log logger.Logger) {
	if task.SyncMetadata == nil {
		task.SyncMetadata = &domain.SyncMetadata{}
	}
	if task.SyncMetadata.ContentHash == nil {
		task.SyncMetadata.ContentHash = make(map[string]string)
	}
	if task.SyncMetadata.LastSyncTime == nil {
		task.SyncMetadata.LastSyncTime = make(map[string]time.Time)
	}

	hash, err := recordHash(task, absent)
	if err != nil {
		log.Warn("failed to compute content hash for AccountableHQ evidence task",
			logger.String("id", task.ID), logger.String("error", err.Error()))
		return
	}
	task.SyncMetadata.ContentHash["accountablehq"] = hash
	task.SyncMetadata.LastSyncTime["accountablehq"] = time.Now()
}

// convertTaskToDomain converts an AccountableHQ evidence task to a domain
// evidence task. The AHQ id becomes the native ID and is recorded in
// ExternalIDs; it is never used as the native ReferenceID, which is
// allocated only by NativeIdentity.
func convertTaskToDomain(at AHQEvidenceTask) domain.EvidenceTask {
	return domain.EvidenceTask{
		ID:          at.ID,
		Name:        at.Title,
		Description: at.Description,
		Status:      at.Status,
		Category:    at.Category,
		CreatedAt:   at.CreatedAt,
		UpdatedAt:   at.UpdatedAt,
		ExternalIDs: map[string]string{"accountablehq": at.ID},
		Answered:    answered(at.absent, taskFields...),
		SyncMetadata: &domain.SyncMetadata{
			LastSyncTime: map[string]time.Time{"accountablehq": time.Now()},
		},
	}
}

// convertTaskFromDomain converts a domain evidence task to an AccountableHQ evidence task.
func convertTaskFromDomain(t *domain.EvidenceTask) *AHQEvidenceTask {
	return &AHQEvidenceTask{
		Title:       t.Name,
		Description: t.Description,
		Status:      t.Status,
		Category:    t.Category,
	}
}

// setControlContentHash computes and stores the SHA-256 content hash on a domain control.
func setControlContentHash(control *domain.Control, absent []string, log logger.Logger) {
	if control.SyncMetadata == nil {
		control.SyncMetadata = &domain.SyncMetadata{}
	}
	if control.SyncMetadata.ContentHash == nil {
		control.SyncMetadata.ContentHash = make(map[string]string)
	}
	if control.SyncMetadata.LastSyncTime == nil {
		control.SyncMetadata.LastSyncTime = make(map[string]time.Time)
	}

	hash, err := recordHash(control, absent)
	if err != nil {
		log.Warn("failed to compute content hash for AccountableHQ control",
			logger.String("id", control.ID), logger.String("error", err.Error()))
		return
	}
	control.SyncMetadata.ContentHash["accountablehq"] = hash
	control.SyncMetadata.LastSyncTime["accountablehq"] = time.Now()
}

// convertControlToDomain converts an AccountableHQ control to a domain
// control. The AHQ id becomes the native ID and is recorded in
// ExternalIDs; it is never used as the native ReferenceID, which is
// allocated only by NativeIdentity.
func convertControlToDomain(ac AHQControl) domain.Control {
	return domain.Control{
		ID:          ac.ID,
		Name:        ac.Name,
		Description: ac.Description,
		Status:      ac.Status,
		Category:    ac.Category,
		Framework:   ac.Framework,
		ExternalIDs: map[string]string{"accountablehq": ac.ID},
		Answered:    answered(ac.absent, controlFields...),
		SyncMetadata: &domain.SyncMetadata{
			LastSyncTime: map[string]time.Time{"accountablehq": time.Now()},
		},
	}
}

// convertControlFromDomain converts a domain control to an AccountableHQ control.
func convertControlFromDomain(c *domain.Control) *AHQControl {
	return &AHQControl{
		Name:        c.Name,
		Description: c.Description,
		Status:      c.Status,
		Category:    c.Category,
		Framework:   c.Framework,
	}
}
