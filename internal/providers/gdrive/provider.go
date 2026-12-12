// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

// Package gdrive implements a SyncProvider for Google Drive bidirectional sync.
// Policies are stored as Google Docs, controls as Sheets, evidence tasks as Sheets.
package gdrive

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"strings"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/gdocs"
	"github.com/grctool/grctool/internal/interfaces"
	"github.com/grctool/grctool/internal/logger"
	grcsync "github.com/grctool/grctool/internal/sync"
)

// Compile-time interface assertions.
var (
	_ interfaces.SyncProvider     = (*GDriveSyncProvider)(nil)
	_ grcsync.ProviderAuditSource = (*GDriveSyncProvider)(nil)
)

// GDriveSyncProvider implements interfaces.SyncProvider for Google Drive.
type GDriveSyncProvider struct {
	name         string
	rootFolderID string
	logger       logger.Logger
	auditLog     []SyncAuditEntry

	// driveClient abstracts Google Drive API calls for testability.
	driveClient DriveClient

	// scope defines selective-sync filters per FEAT-002 US-5.
	scope             SyncScope
	variables         map[string]string
	localPolicies     map[string]*domain.Policy
	scopeAuditPath    string
	auditorScope      *auditorScope
	inventoryErrors   []error
	describedRows     map[string]bool
	batchSheets       map[string]bool
	inventorySheets   map[string]sheetInventory
	inventoryPolicies map[string]rowReadback
	batchReadbacks    map[string]rowReadback
	policyWrites      map[string]policyWrite
	mappingPolicies   []domain.Policy
	mappingTasks      []domain.EvidenceTask
	storedSheets      map[string]string
}

// DriveClient abstracts the Google Drive/Docs/Sheets API operations.
// Implementations: real Google API client, or stub for testing.
type DriveClient interface {
	// ListFiles returns files in a folder, optionally filtered by MIME type.
	ListFiles(ctx context.Context, folderID string, mimeType string) ([]DriveFile, error)
	// GetFileContent returns the text content of a Google Doc.
	GetFileContent(ctx context.Context, fileID string) (string, error)
	// CreateDoc creates a new Google Doc with the given content.
	CreateDoc(ctx context.Context, folderID, title, markdownContent string) (string, error)
	// UpdateDoc updates an existing Google Doc's content.
	UpdateDoc(ctx context.Context, fileID, markdownContent string) error
	// DeleteFile moves a file to trash.
	DeleteFile(ctx context.Context, fileID string) error
	// GetRevisions returns file revisions since a given time.
	GetRevisions(ctx context.Context, fileID string, since time.Time) ([]Revision, error)
	// TestConnection verifies API access.
	TestConnection(ctx context.Context) error
	// GetSheetData returns parsed spreadsheet data.
	GetSheetData(ctx context.Context, fileID string) (*SheetData, error)
	// UpdateSheetData writes spreadsheet data.
	UpdateSheetData(ctx context.Context, fileID string, data *SheetData) error
	// CreateSheet creates a new spreadsheet.
	CreateSheet(ctx context.Context, folderID, title string, data *SheetData) (string, error)
	// CreateFolder creates a subfolder under parentID and returns its ID.
	CreateFolder(ctx context.Context, parentID, name string) (string, error)
	// ListPermissions returns the sharing permissions on a file or folder.
	ListPermissions(ctx context.Context, fileID string) ([]Permission, error)
	// CreatePermission grants a sharing permission and returns its ID.
	// When notify is true Drive emails the grantee.
	CreatePermission(ctx context.Context, fileID string, perm Permission, notify bool) (string, error)
	// DeletePermission revokes a sharing permission by ID.
	DeletePermission(ctx context.Context, fileID, permissionID string) error
}

// Permission describes a Google Drive sharing grant on a file or folder.
type Permission struct {
	ID string `json:"id,omitempty"`
	// Type is the principal kind: "user", "group", "domain", or "anyone".
	Type string `json:"type"`
	// Role is the access level: "reader", "commenter", "writer", "owner", ...
	Role string `json:"role"`
	// EmailAddress identifies user and group principals.
	EmailAddress string `json:"email_address,omitempty"`
	// Domain identifies domain principals.
	Domain string `json:"domain,omitempty"`
}

// DriveFile represents a file in Google Drive.
type DriveFile struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	MimeType     string            `json:"mime_type"`
	Modified     time.Time         `json:"modified"`
	Parents      []string          `json:"parents,omitempty"`
	Properties   map[string]string `json:"app_properties,omitempty"`
	Version      int64
	HeadRevision string
}

// Revision represents a file revision.
type Revision struct {
	ID       string    `json:"id"`
	Modified time.Time `json:"modified"`
}

// SyncAuditEntry records a single sync operation for audit trail purposes.
type SyncAuditEntry struct {
	Timestamp  time.Time `json:"timestamp"`
	Provider   string    `json:"provider"`
	Direction  string    `json:"direction"` // "inbound", "outbound", "bidirectional"
	EntityType string    `json:"entity_type"`
	EntityID   string    `json:"entity_id"`
	ExternalID string    `json:"external_id,omitempty"`
	Action     string    `json:"action"` // "imported", "exported", "conflict_detected", "conflict_resolved", "unchanged", "error"
	Resolution string    `json:"resolution,omitempty"`
	Winner     string    `json:"winner,omitempty"`
	Error      string    `json:"error,omitempty"`
	Details    string    `json:"details,omitempty"`
}

// NewGDriveSyncProvider creates a GDrive sync provider with all entity types enabled by default.
func NewGDriveSyncProvider(client DriveClient, rootFolderID string, log logger.Logger) *GDriveSyncProvider {
	return &GDriveSyncProvider{
		rootFolderID: rootFolderID,
		logger:       log,
		driveClient:  client,
		scope:        DefaultSyncScope(),
	}
}

// SetScope configures the selective-sync scope for this provider.
// Returns an error if any glob pattern in the scope is invalid.
func (p *GDriveSyncProvider) SetScope(scope SyncScope) error {
	if err := scope.ValidatePatterns(); err != nil {
		return fmt.Errorf("invalid sync scope: %w", err)
	}
	p.scope = scope
	return nil
}

// Scope returns the current sync scope configuration.
func (p *GDriveSyncProvider) Scope() SyncScope {
	return p.scope
}

// Name returns the provider type. Instances are keyed by type.
func (p *GDriveSyncProvider) Name() string {
	if p.name == "" {
		return "gdrive"
	}
	return p.name
}

// Capabilities reports that GDrive supports policies (as Docs) and controls
// and evidence tasks (as Sheets), with write and change detection.
func (p *GDriveSyncProvider) Capabilities() interfaces.ProviderCapabilities {
	return interfaces.ProviderCapabilities{
		SupportsPolicies:      true,
		SupportsControls:      true,
		SupportsEvidenceTasks: true,
		SupportsWrite:         true,
		SupportsChangeDetect:  true,
	}
}

func (p *GDriveSyncProvider) TestConnection(ctx context.Context) error {
	return p.driveClient.TestConnection(ctx)
}

// ---------------------------------------------------------------------------
// Policies (Google Docs)
// ---------------------------------------------------------------------------

func (p *GDriveSyncProvider) ListPolicies(ctx context.Context, opts interfaces.ListOptions) ([]domain.Policy, int, error) {
	files, err := p.driveClient.ListFiles(ctx, p.rootFolderID, "application/vnd.google-apps.document")
	if err != nil {
		return nil, 0, fmt.Errorf("list policy docs: %w", err)
	}

	var policies []domain.Policy
	for _, f := range files {
		content, err := p.driveClient.GetFileContent(ctx, f.ID)
		if err != nil {
			p.logger.Warn("skip policy doc", logger.Field{Key: "file_id", Value: f.ID}, logger.Field{Key: "error", Value: err.Error()})
			continue
		}
		doc, err := gdocs.MarkdownToDoc(content)
		if err != nil {
			p.logger.Warn("skip malformed doc", logger.Field{Key: "file_id", Value: f.ID}, logger.Field{Key: "error", Value: err.Error()})
			continue
		}
		pol := domain.Policy{
			ID:          f.ID,
			Name:        f.Name,
			Content:     content,
			ExternalIDs: map[string]string{"gdrive": f.ID},
			SyncMetadata: &domain.SyncMetadata{
				ContentHash:  map[string]string{"gdrive": gdocs.ContentHash(doc)},
				LastSyncTime: map[string]time.Time{"gdrive": time.Now()},
			},
		}
		setContentHash(&pol, p.logger)
		policies = append(policies, pol)
	}

	// Pagination
	if opts.PageSize > 0 {
		start := opts.Page * opts.PageSize
		if start >= len(policies) {
			return nil, len(policies), nil
		}
		end := start + opts.PageSize
		if end > len(policies) {
			end = len(policies)
		}
		return policies[start:end], len(policies), nil
	}
	return policies, len(policies), nil
}

func (p *GDriveSyncProvider) GetPolicy(ctx context.Context, id string) (*domain.Policy, error) {
	content, err := p.driveClient.GetFileContent(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get policy doc %s: %w", id, err)
	}
	doc, err := gdocs.MarkdownToDoc(content)
	if err != nil {
		return nil, fmt.Errorf("parse policy doc %s: %w", id, err)
	}
	pol := &domain.Policy{
		ID:          id,
		Name:        doc.Title,
		Content:     content,
		ExternalIDs: map[string]string{"gdrive": id},
		SyncMetadata: &domain.SyncMetadata{
			ContentHash: map[string]string{"gdrive": gdocs.ContentHash(doc)},
		},
	}
	setContentHash(pol, p.logger)
	return pol, nil
}

// ---------------------------------------------------------------------------
// Controls (Google Sheets — "Control Matrix")
// ---------------------------------------------------------------------------

func (p *GDriveSyncProvider) ListControls(ctx context.Context, opts interfaces.ListOptions) ([]domain.Control, int, error) {
	files, err := p.driveClient.ListFiles(ctx, p.rootFolderID, "application/vnd.google-apps.spreadsheet")
	if err != nil {
		return nil, 0, fmt.Errorf("list control sheets: %w", err)
	}

	builder := &ControlMatrixBuilder{}
	var allControls []domain.Control

	for _, f := range files {
		sheet, err := p.driveClient.GetSheetData(ctx, f.ID)
		if err != nil {
			p.logger.Warn("skip sheet", logger.Field{Key: "file_id", Value: f.ID}, logger.Field{Key: "error", Value: err.Error()})
			continue
		}
		if sheet.Title != "Control Matrix" {
			continue
		}
		controls, err := builder.ParseControlMatrix(sheet)
		if err != nil {
			p.logger.Warn("skip malformed control matrix", logger.Field{Key: "file_id", Value: f.ID}, logger.Field{Key: "error", Value: err.Error()})
			continue
		}
		for i := range controls {
			controls[i].ExternalIDs = map[string]string{"gdrive": f.ID}
			controls[i].SyncMetadata = &domain.SyncMetadata{
				LastSyncTime: map[string]time.Time{"gdrive": time.Now()},
			}
			setControlContentHash(&controls[i], p.logger)
		}
		allControls = append(allControls, controls...)
	}

	return allControls, len(allControls), nil
}

func (p *GDriveSyncProvider) GetControl(ctx context.Context, id string) (*domain.Control, error) {
	sheet, err := p.driveClient.GetSheetData(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get control sheet %s: %w", id, err)
	}
	builder := &ControlMatrixBuilder{}
	controls, err := builder.ParseControlMatrix(sheet)
	if err != nil {
		return nil, fmt.Errorf("parse control sheet %s: %w", id, err)
	}
	if len(controls) == 0 {
		return nil, fmt.Errorf("no controls found in sheet %s", id)
	}
	controls[0].ExternalIDs = map[string]string{"gdrive": id}
	setControlContentHash(&controls[0], p.logger)
	return &controls[0], nil
}

// ---------------------------------------------------------------------------
// Evidence Tasks (Google Sheets — "Evidence Tasks")
// ---------------------------------------------------------------------------

func (p *GDriveSyncProvider) ListEvidenceTasks(ctx context.Context, opts interfaces.ListOptions) ([]domain.EvidenceTask, int, error) {
	files, err := p.driveClient.ListFiles(ctx, p.rootFolderID, "application/vnd.google-apps.spreadsheet")
	if err != nil {
		return nil, 0, fmt.Errorf("list evidence task sheets: %w", err)
	}

	builder := &ControlMatrixBuilder{}
	var allTasks []domain.EvidenceTask

	for _, f := range files {
		sheet, err := p.driveClient.GetSheetData(ctx, f.ID)
		if err != nil {
			p.logger.Warn("skip sheet", logger.Field{Key: "file_id", Value: f.ID}, logger.Field{Key: "error", Value: err.Error()})
			continue
		}
		if sheet.Title != "Evidence Tasks" {
			continue
		}
		tasks, err := builder.ParseEvidenceTaskSheet(sheet)
		if err != nil {
			p.logger.Warn("skip malformed evidence task sheet", logger.Field{Key: "file_id", Value: f.ID}, logger.Field{Key: "error", Value: err.Error()})
			continue
		}
		for i := range tasks {
			tasks[i].ExternalIDs = map[string]string{"gdrive": f.ID}
			tasks[i].SyncMetadata = &domain.SyncMetadata{
				LastSyncTime: map[string]time.Time{"gdrive": time.Now()},
			}
			setTaskContentHash(&tasks[i], p.logger)
		}
		allTasks = append(allTasks, tasks...)
	}

	return allTasks, len(allTasks), nil
}

func (p *GDriveSyncProvider) GetEvidenceTask(ctx context.Context, id string) (*domain.EvidenceTask, error) {
	sheet, err := p.driveClient.GetSheetData(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get evidence task sheet %s: %w", id, err)
	}
	builder := &ControlMatrixBuilder{}
	tasks, err := builder.ParseEvidenceTaskSheet(sheet)
	if err != nil {
		return nil, fmt.Errorf("parse evidence task sheet %s: %w", id, err)
	}
	if len(tasks) == 0 {
		return nil, fmt.Errorf("no evidence tasks found in sheet %s", id)
	}
	tasks[0].ExternalIDs = map[string]string{"gdrive": id}
	setTaskContentHash(&tasks[0], p.logger)
	return &tasks[0], nil
}

// ---------------------------------------------------------------------------
// Write operations
// ---------------------------------------------------------------------------

func (p *GDriveSyncProvider) PushPolicy(ctx context.Context, policy *domain.Policy) error {
	if !p.IncludesLocal(policy) {
		p.recordAudit("policy", policy.ID, "", "unchanged", "", "", "filtered by sync scope")
		return nil
	}

	content, err := p.renderPolicy(policy)
	if err != nil {
		return err
	}

	gdID := ""
	if policy.ExternalIDs != nil {
		gdID = policy.ExternalIDs["gdrive"]
	}

	if gdID != "" {
		if updateErr := p.driveClient.UpdateDoc(ctx, gdID, content); updateErr != nil {
			p.recordAudit("policy", policy.ID, gdID, "exported", "error", "", updateErr.Error())
			return updateErr
		}
		p.recordAudit("policy", policy.ID, gdID, "exported", "", "", "")
		return nil
	}
	title, err := p.renderPolicyText(policy, policy.Name)
	if err != nil {
		return err
	}
	var newID string
	if client, ok := p.driveClient.(*APIClient); ok {
		tags, _ := json.Marshal(tagNames(policy.Tags))
		properties := map[string]string{
			"grctool_reference": policy.ReferenceID, "grctool_tags": string(tags),
			"grctool_status": policy.Status, "grctool_lifecycle": policy.LifecycleState,
		}
		// Drive limits the combined key and value to 124 bytes.
		for key, value := range properties {
			if len(key)+len(value) > 124 {
				delete(properties, key)
			}
		}
		created, createErr := client.createDocWithVersion(ctx, p.rootFolderID, title, content, properties)
		err = createErr
		if created != nil {
			newID = created.Id
			p.trackPolicyWrite(newID, created, &content)
		}
	} else {
		newID, err = p.driveClient.CreateDoc(ctx, p.rootFolderID, title, content)
	}
	if err != nil {
		p.recordAudit("policy", policy.ID, newID, "exported", "error", "", err.Error())
		if newID == "" {
			return err
		}
		err = fmt.Errorf("%w: %w", grcsync.ErrCreated, err)
	}
	if policy.ExternalIDs == nil {
		policy.ExternalIDs = make(map[string]string)
	}
	policy.ExternalIDs["gdrive"] = newID
	if err == nil {
		p.recordAudit("policy", policy.ID, newID, "exported", "", "", "")
	}
	return err
}

func (p *GDriveSyncProvider) PushControl(ctx context.Context, control *domain.Control) error {
	if !p.scope.ControlInScope(control) {
		p.recordAudit("control", control.ID, "", "unchanged", "", "", "filtered by sync scope")
		return nil
	}

	sheetID, err := p.resolveSheetID(ctx, control.ExternalIDs, "Control Matrix")
	if err != nil {
		p.recordAudit("control", control.ID, "", "exported", "error", "", err.Error())
		return err
	}

	builder := &ControlMatrixBuilder{}
	var existing []domain.Control
	if sheetID != "" {
		data, getErr := p.driveClient.GetSheetData(ctx, sheetID)
		if getErr != nil {
			p.recordAudit("control", control.ID, sheetID, "exported", "error", "", getErr.Error())
			return fmt.Errorf("read control sheet %s: %w", sheetID, getErr)
		}
		parsed, parseErr := builder.ParseControlMatrix(data)
		if parseErr != nil {
			p.recordAudit("control", control.ID, sheetID, "exported", "error", "", parseErr.Error())
			return fmt.Errorf("parse control sheet %s: %w", sheetID, parseErr)
		}
		existing = parsed
	}
	sheet := builder.BuildControlMatrix(upsertControl(existing, *control))
	return p.writeSheet(ctx, "control", control.ID, &control.ExternalIDs, "Control Matrix", sheetID, sheet)
}

func (p *GDriveSyncProvider) PushEvidenceTask(ctx context.Context, task *domain.EvidenceTask) error {
	if !p.scope.EvidenceTaskInScope(task) {
		p.recordAudit("evidence_task", task.ID, "", "unchanged", "", "", "filtered by sync scope")
		return nil
	}

	sheetID, err := p.resolveSheetID(ctx, task.ExternalIDs, "Evidence Tasks")
	if err != nil {
		p.recordAudit("evidence_task", task.ID, "", "exported", "error", "", err.Error())
		return err
	}

	builder := &ControlMatrixBuilder{}
	var existing []domain.EvidenceTask
	if sheetID != "" {
		data, getErr := p.driveClient.GetSheetData(ctx, sheetID)
		if getErr != nil {
			p.recordAudit("evidence_task", task.ID, sheetID, "exported", "error", "", getErr.Error())
			return fmt.Errorf("read evidence task sheet %s: %w", sheetID, getErr)
		}
		parsed, parseErr := builder.ParseEvidenceTaskSheet(data)
		if parseErr != nil {
			p.recordAudit("evidence_task", task.ID, sheetID, "exported", "error", "", parseErr.Error())
			return fmt.Errorf("parse evidence task sheet %s: %w", sheetID, parseErr)
		}
		existing = parsed
	}
	sheet := builder.BuildEvidenceTaskSheet(upsertEvidenceTask(existing, *task))
	return p.writeSheet(ctx, "evidence_task", task.ID, &task.ExternalIDs, "Evidence Tasks", sheetID, sheet)
}

func (p *GDriveSyncProvider) DeletePolicy(ctx context.Context, id string) error {
	return p.driveClient.DeleteFile(ctx, id)
}

func (p *GDriveSyncProvider) DeleteControl(ctx context.Context, id string) error {
	return p.driveClient.DeleteFile(ctx, id)
}

func (p *GDriveSyncProvider) DeleteEvidenceTask(ctx context.Context, id string) error {
	return p.driveClient.DeleteFile(ctx, id)
}

// ---------------------------------------------------------------------------
// Conflict resolution
// ---------------------------------------------------------------------------

// ResolveConflict applies a conflict resolution strategy.
// Per FEAT-002 US-003: configurable per-policy or globally.
func (p *GDriveSyncProvider) ResolveConflict(ctx context.Context, conflict interfaces.Conflict, resolution interfaces.ConflictResolution) error {
	switch resolution {
	case interfaces.ConflictResolutionLocalWins:
		p.logger.Info("resolving conflict: local wins",
			logger.String("entity", conflict.EntityID),
			logger.String("provider", conflict.Provider))
		p.recordAudit(conflict.EntityType, conflict.EntityID, "", "conflict_resolved", string(resolution), "local", "")
		return nil

	case interfaces.ConflictResolutionRemoteWins:
		p.logger.Info("resolving conflict: remote wins",
			logger.String("entity", conflict.EntityID),
			logger.String("provider", conflict.Provider))
		p.recordAudit(conflict.EntityType, conflict.EntityID, "", "conflict_resolved", string(resolution), "remote", "")
		return nil

	case interfaces.ConflictResolutionNewestWins:
		p.logger.Info("resolving conflict: newest wins",
			logger.String("entity", conflict.EntityID),
			logger.String("provider", conflict.Provider))
		p.recordAudit(conflict.EntityType, conflict.EntityID, "", "conflict_resolved", string(resolution), "", "")
		return nil

	case interfaces.ConflictResolutionManual:
		p.logger.Info("conflict flagged for manual resolution",
			logger.String("entity", conflict.EntityID),
			logger.String("provider", conflict.Provider))
		p.recordAudit(conflict.EntityType, conflict.EntityID, "", "conflict_detected", string(resolution), "", "")
		return nil

	default:
		return fmt.Errorf("gdrive: unknown conflict resolution strategy: %s", resolution)
	}
}

// ---------------------------------------------------------------------------
// Change detection
// ---------------------------------------------------------------------------

func (p *GDriveSyncProvider) DetectChanges(ctx context.Context, since time.Time) (*interfaces.ChangeSet, error) {
	p.inventoryErrors = nil
	p.batchReadbacks = nil
	p.inventorySheets = make(map[string]sheetInventory)
	p.inventoryPolicies = make(map[string]rowReadback)
	p.batchSheets = nil
	p.policyWrites = nil
	p.describedRows = make(map[string]bool)
	var changes []interfaces.ChangeEntry
	var partial []string
	files, err := p.driveClient.ListFiles(ctx, p.rootFolderID, "")
	if err != nil {
		listErr := fmt.Errorf("list files for change detection: %w", err)
		partial = []string{"policy", "control", "evidence_task"}
		if files == nil {
			return &interfaces.ChangeSet{Provider: "gdrive", Partial: partial}, listErr
		}
		p.inventoryErrors = append(p.inventoryErrors, listErr)
	}

	seen := make(map[string]bool, len(files))
	for _, f := range files {
		seen[f.ID] = true
	}
	for _, sheet := range []struct{ kind, id string }{
		{"control", p.scope.Controls.sheetID}, {"evidence_task", p.scope.EvidenceTasks.sheetID},
	} {
		if sheet.id != "" && !seen[sheet.id] {
			files = append(files, DriveFile{ID: sheet.id, MimeType: mimeSpreadsheet})
			seen[sheet.id] = true
		}
	}
	for id := range p.storedSheets {
		if !seen[id] {
			files = append(files, DriveFile{ID: id, MimeType: mimeSpreadsheet})
			seen[id] = true
		}
	}
	for _, f := range files {
		if f.MimeType == folderMIMEType {
			continue
		}
		if f.MimeType == mimeSpreadsheet && since.IsZero() {
			kinds := []string{p.fileEntityType(f)}
			if p.scope.Controls.sheetID == f.ID && p.scope.EvidenceTasks.sheetID == f.ID {
				kinds = []string{"control", "evidence_task"}
			}
			for _, kind := range kinds {
				if kind == "unknown" || !p.entityTypeInScope(kind) {
					continue
				}
				rows, err := p.listSheetRecords(ctx, kind, f.ID, f.Modified)
				if err != nil {
					p.inventoryErrors = append(p.inventoryErrors, err)
					if !slices.Contains(partial, kind) {
						partial = append(partial, kind)
					}
					p.logger.Warn("cannot sync Drive sheet", logger.Error(err))
				}
				changes = append(changes, rows...)
			}
			continue
		}
		entityType := p.fileEntityType(f)
		if !p.entityTypeInScope(entityType) {
			continue
		}
		hash, changed := driveChangeHash(f), f.Modified.After(since)
		if since.IsZero() {
			switch entityType {
			case "policy":
				local := p.localPolicies[f.ID]
				if local == nil && !p.includesUnlinkedPolicy(f) {
					continue
				}
				hash, changed = "", true // compare the unfiltered document body
				if local == nil && p.localPolicies != nil {
					record, readErr := p.RemoteRecord(ctx, "policy", f.ID)
					p.inventoryPolicies[f.ID] = rowReadback{record, readErr}
					if readErr == nil {
						hash = record.Hash
					}
				}
			default:
				continue
			}
		} else if entityType == "policy" {
			local := p.localPolicies[f.ID]
			if local != nil && !p.IncludesLocal(local) {
				continue
			}
			revision := p.latestRevision(ctx, f.ID)
			hash, changed = policyVersionHash(f, revision), policyChanged(f, revision, local, since)
			if revision.Modified.After(f.Modified) {
				f.Modified = revision.Modified
			}
		}
		if changed {
			changes = append(changes, interfaces.ChangeEntry{
				EntityType: entityType,
				EntityID:   f.ID,
				ChangeType: "updated",
				Hash:       hash,
				ModifiedAt: f.Modified,
			})
		}
	}

	return &interfaces.ChangeSet{
		Provider:   "gdrive",
		Since:      since,
		DetectedAt: time.Now(),
		Changes:    changes,
		Partial:    partial,
	}, nil
}

// CheckRemotePresence asks Drive directly about a linked policy omitted by its folder.
func (p *GDriveSyncProvider) CheckRemotePresence(ctx context.Context, kind, id string) (string, bool, error) {
	if kind != "policy" {
		return "", false, nil
	}
	file, err := p.policyFile(ctx, id)
	if err != nil {
		var status documentPresenceError
		if errors.As(err, &status) {
			return status.RemotePresence(), false, nil
		}
		return "", false, err
	}
	if !slices.Contains(file.Parents, p.rootFolderID) {
		p.logger.Warn("linked document moved outside the Drive sync folder; syncing by ID", logger.String("file_id", id))
	}
	return "", true, nil
}

// SyncInventoryErrors returns sheet and row errors alongside the partial inventory.
func (p *GDriveSyncProvider) SyncInventoryErrors() []error {
	return slices.Clone(p.inventoryErrors)
}

func (p *GDriveSyncProvider) fileEntityType(f DriveFile) string {
	if f.MimeType == mimeSpreadsheet {
		if p.scope.Controls.sheetID == f.ID && f.ID != "" {
			return "control"
		}
		if p.scope.EvidenceTasks.sheetID == f.ID && f.ID != "" {
			return "evidence_task"
		}
		if kind := p.storedSheets[f.ID]; kind != "" {
			return kind
		}
		kind := f.Properties["grctool_sheet"]
		if kind == "" {
			kind = entityTypeFromFile(f)
		}
		switch kind {
		case "control":
			if p.scope.Controls.sheetID == "" {
				return kind
			}
		case "evidence_task":
			if p.scope.EvidenceTasks.sheetID == "" {
				return kind
			}
		}
		return "unknown"
	}
	return entityTypeFromFile(f)
}

func (p *GDriveSyncProvider) includesUnlinkedPolicy(f DriveFile) bool {
	return p.IncludesLocal(scopedDrivePolicy(f))
}

func scopedDrivePolicy(f DriveFile) *domain.Policy {
	var tags []string
	_ = json.Unmarshal([]byte(f.Properties["grctool_tags"]), &tags)
	policy := &domain.Policy{
		ReferenceID: f.Properties["grctool_reference"], Status: f.Properties["grctool_status"],
		LifecycleState: f.Properties["grctool_lifecycle"],
	}
	for _, name := range tags {
		policy.Tags = append(policy.Tags, domain.Tag{Name: name})
	}
	return policy
}

// ---------------------------------------------------------------------------
// Audit trail
// ---------------------------------------------------------------------------

// AuditLog returns the accumulated audit entries for the current sync cycle.
func (p *GDriveSyncProvider) AuditLog() []SyncAuditEntry {
	return p.auditLog
}

// ClearAuditLog resets the audit log for the next sync cycle.
func (p *GDriveSyncProvider) ClearAuditLog() {
	p.auditLog = nil
}

// ProviderAuditEntries exposes this cycle's audit entries in the
// provider-neutral shape the sync orchestrator persists.
func (p *GDriveSyncProvider) ProviderAuditEntries() []grcsync.ProviderAuditEntry {
	entries := make([]grcsync.ProviderAuditEntry, 0, len(p.auditLog))
	for _, e := range p.auditLog {
		entries = append(entries, grcsync.ProviderAuditEntry{
			Timestamp:  e.Timestamp,
			Provider:   e.Provider,
			Direction:  e.Direction,
			EntityType: e.EntityType,
			EntityID:   e.EntityID,
			ExternalID: e.ExternalID,
			Action:     e.Action,
			Resolution: e.Resolution,
			Winner:     e.Winner,
			Error:      e.Error,
			Details:    e.Details,
		})
	}
	return entries
}

func (p *GDriveSyncProvider) recordAudit(entityType, entityID, externalID, action, resolution, winner, errMsg string) {
	p.auditLog = append(p.auditLog, SyncAuditEntry{
		Timestamp:  time.Now(),
		Provider:   "gdrive",
		Direction:  directionForAction(action),
		EntityType: entityType,
		EntityID:   entityID,
		ExternalID: externalID,
		Action:     action,
		Resolution: resolution,
		Winner:     winner,
		Error:      errMsg,
	})
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func directionForAction(action string) string {
	switch action {
	case "exported":
		return "outbound"
	case "imported":
		return "inbound"
	case "conflict_detected", "conflict_resolved", "scope_changed":
		return "bidirectional"
	default:
		return "unknown"
	}
}

// entityTypeInScope reports whether an entity type is enabled by the current
// sync scope. Spreadsheets carry both controls and evidence tasks, so a
// spreadsheet is tracked according to the entity type it carries.
func (p *GDriveSyncProvider) entityTypeInScope(entityType string) bool {
	switch entityType {
	case "policy":
		return p.scope.Policies.Enabled
	case "control":
		return p.scope.Controls.Enabled
	case "evidence_task":
		return p.scope.EvidenceTasks.Enabled
	default:
		return true
	}
}

// driveChangeHash is a stable fingerprint of a Drive file's identity and
// modification time. DetectChanges must populate ChangeEntry.Hash: an empty
// hash is stored on pull and then classifies every later edit as in_sync.
func driveChangeHash(f DriveFile) string {
	sum := sha256.Sum256([]byte(f.ID + "\n" + f.Modified.UTC().Format(time.RFC3339Nano)))
	return hex.EncodeToString(sum[:])
}

func entityTypeFromFile(f DriveFile) string {
	switch f.MimeType {
	case "application/vnd.google-apps.document":
		return "policy"
	case "application/vnd.google-apps.spreadsheet":
		if strings.EqualFold(strings.TrimSpace(f.Name), "Evidence Tasks") {
			return "evidence_task"
		}
		if strings.EqualFold(strings.TrimSpace(f.Name), "Control Matrix") {
			return "control"
		}
		return "unknown"
	default:
		return "unknown"
	}
}

func (p *GDriveSyncProvider) resolveSheetID(ctx context.Context, externalIDs map[string]string, title string) (string, error) {
	if externalIDs != nil {
		if id := externalIDs["gdrive"]; id != "" {
			return id, nil
		}
	}
	kind := "control"
	if title == "Evidence Tasks" {
		kind = "evidence_task"
	}
	if id := p.rowScope(kind).sheetID; id != "" {
		return id, nil
	}
	var linkedID string
	for id, linkedKind := range p.storedSheets {
		if linkedKind != kind {
			continue
		}
		if linkedID != "" {
			return "", fmt.Errorf("multiple Drive spreadsheets are linked for %q; configure its managed spreadsheet ID", title)
		}
		linkedID = id
	}
	if linkedID != "" {
		return linkedID, nil
	}

	files, err := p.driveClient.ListFiles(ctx, p.rootFolderID, "application/vnd.google-apps.spreadsheet")
	if err != nil {
		return "", fmt.Errorf("list sheets for %q: %w", title, err)
	}
	var id string
	for _, f := range files {
		managedKind := f.Properties["grctool_sheet"]
		if managedKind != kind && (managedKind != "" || !strings.EqualFold(strings.TrimSpace(f.Name), title)) {
			continue
		}
		if id != "" {
			return "", fmt.Errorf("more than one Drive spreadsheet is named %q", title)
		}
		id = f.ID
	}
	return id, nil
}

func (p *GDriveSyncProvider) writeSheet(ctx context.Context, entityType, entityID string, externalIDs *map[string]string, title, sheetID string, sheet *SheetData) error {
	if sheetID != "" {
		if err := p.driveClient.UpdateSheetData(ctx, sheetID, sheet); err != nil {
			p.recordAudit(entityType, entityID, sheetID, "exported", "error", "", err.Error())
			return fmt.Errorf("update %s sheet %s: %w", entityType, sheetID, err)
		}
		if *externalIDs == nil {
			*externalIDs = make(map[string]string)
		}
		(*externalIDs)["gdrive"] = sheetID
		p.recordAudit(entityType, entityID, sheetID, "exported", "", "", "")
		return nil
	}
	newID, err := p.driveClient.CreateSheet(ctx, p.rootFolderID, title, sheet)
	if err != nil {
		p.recordAudit(entityType, entityID, "", "exported", "error", "", err.Error())
		return fmt.Errorf("create %s sheet: %w", entityType, err)
	}
	if *externalIDs == nil {
		*externalIDs = make(map[string]string)
	}
	(*externalIDs)["gdrive"] = newID
	p.recordAudit(entityType, entityID, newID, "exported", "", "", "")
	return nil
}

func upsertControl(existing []domain.Control, incoming domain.Control) []domain.Control {
	for i, c := range existing {
		if sameSheetRow(c.ID, incoming.ID, c.ReferenceID, incoming.ReferenceID) {
			existing[i] = incoming
			return existing
		}
	}
	return append(existing, incoming)
}

func upsertEvidenceTask(existing []domain.EvidenceTask, incoming domain.EvidenceTask) []domain.EvidenceTask {
	for i, t := range existing {
		if sameSheetRow(t.ID, incoming.ID, t.ReferenceID, incoming.ReferenceID) {
			existing[i] = incoming
			return existing
		}
	}
	return append(existing, incoming)
}

func sameSheetRow(idA, idB, refA, refB string) bool {
	if refA != "" && refA == refB {
		return true
	}
	if idA != "" && idA == idB {
		return true
	}
	return false
}

// setContentHash computes and stores the SHA-256 content hash on a domain policy.
func setContentHash(policy *domain.Policy, log logger.Logger) {
	if policy.SyncMetadata == nil {
		policy.SyncMetadata = &domain.SyncMetadata{}
	}
	if policy.SyncMetadata.ContentHash == nil {
		policy.SyncMetadata.ContentHash = make(map[string]string)
	}
	if policy.SyncMetadata.LastSyncTime == nil {
		policy.SyncMetadata.LastSyncTime = make(map[string]time.Time)
	}
	hash, err := domain.ComputeContentHash(policy)
	if err != nil {
		log.Warn("failed to compute content hash for GDrive policy",
			logger.String("id", policy.ID), logger.String("error", err.Error()))
		return
	}
	policy.SyncMetadata.ContentHash["gdrive"] = hash
	policy.SyncMetadata.LastSyncTime["gdrive"] = time.Now()
}

func setControlContentHash(control *domain.Control, log logger.Logger) {
	if control.SyncMetadata == nil {
		control.SyncMetadata = &domain.SyncMetadata{}
	}
	if control.SyncMetadata.ContentHash == nil {
		control.SyncMetadata.ContentHash = make(map[string]string)
	}
	if control.SyncMetadata.LastSyncTime == nil {
		control.SyncMetadata.LastSyncTime = make(map[string]time.Time)
	}
	hash, err := domain.ComputeContentHash(control)
	if err != nil {
		log.Warn("failed to compute content hash for GDrive control",
			logger.String("id", control.ID), logger.String("error", err.Error()))
		return
	}
	control.SyncMetadata.ContentHash["gdrive"] = hash
	control.SyncMetadata.LastSyncTime["gdrive"] = time.Now()
}

func setTaskContentHash(task *domain.EvidenceTask, log logger.Logger) {
	if task.SyncMetadata == nil {
		task.SyncMetadata = &domain.SyncMetadata{}
	}
	if task.SyncMetadata.ContentHash == nil {
		task.SyncMetadata.ContentHash = make(map[string]string)
	}
	if task.SyncMetadata.LastSyncTime == nil {
		task.SyncMetadata.LastSyncTime = make(map[string]time.Time)
	}
	hash, err := domain.ComputeContentHash(task)
	if err != nil {
		log.Warn("failed to compute content hash for GDrive task",
			logger.String("id", task.ID), logger.String("error", err.Error()))
		return
	}
	task.SyncMetadata.ContentHash["gdrive"] = hash
	task.SyncMetadata.LastSyncTime["gdrive"] = time.Now()
}
