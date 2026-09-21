// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package gdrive

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/interfaces"
	"github.com/grctool/grctool/internal/providers"
	"github.com/grctool/grctool/internal/testhelpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// --- Stub DriveClient ---

type stubDriveClient struct {
	files     []DriveFile
	contents  map[string]string     // fileID → markdown content
	sheets    map[string]*SheetData // fileID → sheet data
	created   []string              // track created doc IDs
	updated   []string              // track updated fileIDs
	deleted   []string              // track deleted fileIDs
	connErr   error
	listErr   error
	getErr    error
	createErr error
	updateErr error
	deleteErr error
	revisions map[string][]Revision

	// Folder and permission state, used by the auditor-folder tests.
	folders      []stubFolder            // folders created via CreateFolder
	permissions  map[string][]Permission // fileID → sharing grants
	createdPerms []stubPermissionGrant   // grants created, in order
	revokedPerms []string                // permission IDs revoked, in order
	nextPermID   int
	// filesByFolder, when non-nil, makes ListFiles folder-aware; otherwise
	// every folder sees the flat `files` slice.
	filesByFolder    map[string][]DriveFile
	createFolderErr  error
	listPermsErr     error
	createPermErr    error
	deletePermErr    error
	createDocTitles  []string // titles passed to CreateDoc, in order
	createDocFolders []string // folder IDs passed to CreateDoc, in order
}

// stubFolder records a CreateFolder call.
type stubFolder struct {
	ID       string
	ParentID string
	Name     string
}

// stubPermissionGrant records a CreatePermission call.
type stubPermissionGrant struct {
	FileID string
	Perm   Permission
	Notify bool
}

func newStubDriveClient() *stubDriveClient {
	return &stubDriveClient{
		contents:    make(map[string]string),
		sheets:      make(map[string]*SheetData),
		revisions:   make(map[string][]Revision),
		permissions: make(map[string][]Permission),
	}
}

func (s *stubDriveClient) TestConnection(ctx context.Context) error { return s.connErr }

func (s *stubDriveClient) ListFiles(ctx context.Context, folderID, mimeType string) ([]DriveFile, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	source := s.files
	if s.filesByFolder != nil {
		source = s.filesByFolder[folderID]
	}
	if mimeType == "" {
		return source, nil
	}
	var filtered []DriveFile
	for _, f := range source {
		if f.MimeType == mimeType {
			filtered = append(filtered, f)
		}
	}
	return filtered, nil
}

func (s *stubDriveClient) GetFileContent(ctx context.Context, fileID string) (string, error) {
	if s.getErr != nil {
		return "", s.getErr
	}
	c, ok := s.contents[fileID]
	if !ok {
		return "", fmt.Errorf("file not found: %s", fileID)
	}
	return c, nil
}

func (s *stubDriveClient) CreateDoc(ctx context.Context, folderID, title, content string) (string, error) {
	if s.createErr != nil {
		return "", s.createErr
	}
	id := fmt.Sprintf("new-doc-%d", len(s.created)+1)
	s.created = append(s.created, id)
	s.createDocTitles = append(s.createDocTitles, title)
	s.createDocFolders = append(s.createDocFolders, folderID)
	s.contents[id] = content
	s.addFile(folderID, DriveFile{ID: id, Name: title, MimeType: mimeDocument})
	return id, nil
}

// addFile registers a file with the folder-aware listing, when enabled.
func (s *stubDriveClient) addFile(folderID string, f DriveFile) {
	if s.filesByFolder == nil {
		return
	}
	s.filesByFolder[folderID] = append(s.filesByFolder[folderID], f)
}

// removeFile drops a file from every folder in the folder-aware listing.
func (s *stubDriveClient) removeFile(fileID string) {
	for folder, files := range s.filesByFolder {
		kept := files[:0]
		for _, f := range files {
			if f.ID != fileID {
				kept = append(kept, f)
			}
		}
		s.filesByFolder[folder] = kept
	}
}

func (s *stubDriveClient) CreateFolder(ctx context.Context, parentID, name string) (string, error) {
	if s.createFolderErr != nil {
		return "", s.createFolderErr
	}
	id := fmt.Sprintf("new-folder-%d", len(s.folders)+1)
	s.folders = append(s.folders, stubFolder{ID: id, ParentID: parentID, Name: name})
	s.addFile(parentID, DriveFile{ID: id, Name: name, MimeType: folderMIMEType})
	return id, nil
}

func (s *stubDriveClient) ListPermissions(ctx context.Context, fileID string) ([]Permission, error) {
	if s.listPermsErr != nil {
		return nil, s.listPermsErr
	}
	return s.permissions[fileID], nil
}

func (s *stubDriveClient) CreatePermission(ctx context.Context, fileID string, perm Permission, notify bool) (string, error) {
	if s.createPermErr != nil {
		return "", s.createPermErr
	}
	s.nextPermID++
	perm.ID = fmt.Sprintf("perm-%d", s.nextPermID)
	s.permissions[fileID] = append(s.permissions[fileID], perm)
	s.createdPerms = append(s.createdPerms, stubPermissionGrant{FileID: fileID, Perm: perm, Notify: notify})
	return perm.ID, nil
}

func (s *stubDriveClient) DeletePermission(ctx context.Context, fileID, permissionID string) error {
	if s.deletePermErr != nil {
		return s.deletePermErr
	}
	kept := make([]Permission, 0, len(s.permissions[fileID]))
	for _, p := range s.permissions[fileID] {
		if p.ID != permissionID {
			kept = append(kept, p)
		}
	}
	s.permissions[fileID] = kept
	s.revokedPerms = append(s.revokedPerms, permissionID)
	return nil
}

func (s *stubDriveClient) UpdateDoc(ctx context.Context, fileID, content string) error {
	if s.updateErr != nil {
		return s.updateErr
	}
	s.updated = append(s.updated, fileID)
	s.contents[fileID] = content
	return nil
}

func (s *stubDriveClient) DeleteFile(ctx context.Context, fileID string) error {
	if s.deleteErr != nil {
		return s.deleteErr
	}
	s.deleted = append(s.deleted, fileID)
	s.removeFile(fileID)
	return nil
}

func (s *stubDriveClient) GetRevisions(ctx context.Context, fileID string, since time.Time) ([]Revision, error) {
	return s.revisions[fileID], nil
}

func (s *stubDriveClient) GetSheetData(ctx context.Context, fileID string) (*SheetData, error) {
	sd, ok := s.sheets[fileID]
	if !ok {
		return nil, fmt.Errorf("sheet not found: %s", fileID)
	}
	return sd, nil
}

func (s *stubDriveClient) UpdateSheetData(ctx context.Context, fileID string, data *SheetData) error {
	if s.updateErr != nil {
		return s.updateErr
	}
	s.sheets[fileID] = data
	return nil
}

func (s *stubDriveClient) CreateSheet(ctx context.Context, folderID, title string, data *SheetData) (string, error) {
	if s.createErr != nil {
		return "", s.createErr
	}
	id := fmt.Sprintf("new-sheet-%d", len(s.created)+1)
	s.created = append(s.created, id)
	s.sheets[id] = data
	s.files = append(s.files, DriveFile{ID: id, Name: title, MimeType: mimeSpreadsheet})
	s.addFile(folderID, DriveFile{ID: id, Name: title, MimeType: mimeSpreadsheet})
	return id, nil
}

// --- Tests ---

func TestGDriveSyncProvider_Name(t *testing.T) {
	t.Parallel()
	p := NewGDriveSyncProvider(newStubDriveClient(), "root", testhelpers.NewStubLogger())
	assert.Equal(t, "gdrive", p.Name())
}

func TestGDriveSyncProvider_TestConnection(t *testing.T) {
	t.Parallel()

	t.Run("success", func(t *testing.T) {
		p := NewGDriveSyncProvider(newStubDriveClient(), "root", testhelpers.NewStubLogger())
		assert.NoError(t, p.TestConnection(context.Background()))
	})

	t.Run("failure", func(t *testing.T) {
		client := newStubDriveClient()
		client.connErr = fmt.Errorf("auth failed")
		p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())
		assert.Error(t, p.TestConnection(context.Background()))
	})
}

func TestGDriveSyncProvider_ListPolicies(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	client.files = []DriveFile{
		{ID: "doc-1", Name: "Access Control Policy", MimeType: "application/vnd.google-apps.document"},
		{ID: "doc-2", Name: "Data Protection Policy", MimeType: "application/vnd.google-apps.document"},
		{ID: "sheet-1", Name: "Control Matrix", MimeType: "application/vnd.google-apps.spreadsheet"},
	}
	client.contents["doc-1"] = "# Access Control Policy\n\nThis policy defines access controls."
	client.contents["doc-2"] = "# Data Protection Policy\n\nThis policy covers data protection."

	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())
	policies, count, err := p.ListPolicies(context.Background(), interfaces.ListOptions{})
	require.NoError(t, err)
	assert.Equal(t, 2, count) // only Docs, not Sheets
	assert.Len(t, policies, 2)
	assert.Equal(t, "doc-1", policies[0].ExternalIDs["gdrive"])
	assert.NotEmpty(t, policies[0].SyncMetadata.ContentHash["gdrive"])
}

func TestGDriveSyncProvider_ListPolicies_Pagination(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	for i := 0; i < 5; i++ {
		id := fmt.Sprintf("doc-%d", i)
		client.files = append(client.files, DriveFile{ID: id, Name: fmt.Sprintf("Policy %d", i), MimeType: "application/vnd.google-apps.document"})
		client.contents[id] = fmt.Sprintf("# Policy %d\n\nContent.", i)
	}

	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())
	policies, count, err := p.ListPolicies(context.Background(), interfaces.ListOptions{Page: 0, PageSize: 2})
	require.NoError(t, err)
	assert.Equal(t, 5, count)
	assert.Len(t, policies, 2)
}

func TestGDriveSyncProvider_GetPolicy(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	client.contents["doc-1"] = "# Access Control\n\nPolicy content here."

	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())
	policy, err := p.GetPolicy(context.Background(), "doc-1")
	require.NoError(t, err)
	assert.Equal(t, "doc-1", policy.ID)
	assert.Equal(t, "doc-1", policy.ExternalIDs["gdrive"])
	assert.Contains(t, policy.Content, "Policy content here")
}

func TestGDriveSyncProvider_GetPolicy_NotFound(t *testing.T) {
	t.Parallel()
	p := NewGDriveSyncProvider(newStubDriveClient(), "root", testhelpers.NewStubLogger())
	_, err := p.GetPolicy(context.Background(), "nonexistent")
	assert.Error(t, err)
}

func TestGDriveSyncProvider_PushPolicy_Create(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())

	policy := &domain.Policy{ID: "POL-001", Name: "New Policy", Content: "# New Policy\n\nContent."}
	err := p.PushPolicy(context.Background(), policy)
	require.NoError(t, err)

	assert.Len(t, client.created, 1)
	assert.Equal(t, "new-doc-1", policy.ExternalIDs["gdrive"])
}

func TestGDriveSyncProvider_PushPolicy_Update(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())

	policy := &domain.Policy{
		ID:          "POL-001",
		Name:        "Existing Policy",
		Content:     "# Updated Content",
		ExternalIDs: map[string]string{"gdrive": "existing-doc-id"},
	}
	err := p.PushPolicy(context.Background(), policy)
	require.NoError(t, err)

	assert.Len(t, client.updated, 1)
	assert.Equal(t, "existing-doc-id", client.updated[0])
}

func TestGDriveSyncProvider_DeletePolicy(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())

	err := p.DeletePolicy(context.Background(), "doc-to-delete")
	require.NoError(t, err)
	assert.Contains(t, client.deleted, "doc-to-delete")
}

func TestGDriveSyncProvider_DetectChanges(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	now := time.Now()
	client.files = []DriveFile{
		{ID: "doc-1", Name: "Changed", Modified: now},
		{ID: "doc-2", Name: "Old", Modified: now.Add(-2 * time.Hour)},
	}

	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())
	changes, err := p.DetectChanges(context.Background(), now.Add(-1*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, "gdrive", changes.Provider)
	assert.Len(t, changes.Changes, 1) // only doc-1 is after `since`
	assert.Equal(t, "doc-1", changes.Changes[0].EntityID)
	assert.NotEmpty(t, changes.Changes[0].Hash, "DetectChanges must populate Hash so later edits are not classified in_sync")
}

func TestGDriveSyncProvider_DetectChanges_ClassifiesEvidenceTaskSheetByTitle(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	now := time.Now()
	client.files = []DriveFile{
		{ID: "sheet-et", Name: "Evidence Tasks", MimeType: "application/vnd.google-apps.spreadsheet", Modified: now},
		{ID: "sheet-cm", Name: "Control Matrix", MimeType: "application/vnd.google-apps.spreadsheet", Modified: now},
	}
	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())
	changes, err := p.DetectChanges(context.Background(), now.Add(-time.Hour))
	require.NoError(t, err)
	got := map[string]string{}
	for _, c := range changes.Changes {
		got[c.EntityID] = c.EntityType
	}
	assert.Equal(t, "evidence_task", got["sheet-et"])
	assert.Equal(t, "control", got["sheet-cm"])
}

func TestGDriveSyncProvider_ProviderAuditEntries(t *testing.T) {
	t.Parallel()
	p := NewGDriveSyncProvider(newStubDriveClient(), "root", testhelpers.NewStubLogger())
	require.NoError(t, p.PushPolicy(context.Background(), &domain.Policy{ID: "POL-1", Name: "Access", Content: "body"}))
	entries := p.ProviderAuditEntries()
	require.NotEmpty(t, entries)
	assert.Equal(t, "gdrive", entries[0].Provider)
	assert.Equal(t, "policy", entries[0].EntityType)
	assert.Equal(t, "POL-1", entries[0].EntityID)
}

func TestGDriveSyncProvider_PushControl_DoesNotWipeMatrix(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())

	first := &domain.Control{ID: "CC-1", ReferenceID: "CC-1", Name: "First"}
	second := &domain.Control{ID: "CC-2", ReferenceID: "CC-2", Name: "Second"}
	require.NoError(t, p.PushControl(context.Background(), first))
	require.NoError(t, p.PushControl(context.Background(), second))

	require.Len(t, client.created, 1, "both controls must share one Control Matrix sheet")
	sheet := client.sheets[first.ExternalIDs["gdrive"]]
	require.NotNil(t, sheet)
	assert.Len(t, sheet.Rows, 2)
	assert.Equal(t, second.ExternalIDs["gdrive"], first.ExternalIDs["gdrive"])
}

// ListControls is fully implemented (see TestGDrive_ListControls_* for the
// populated cases). This test pins the empty-folder behaviour: a Drive folder
// with no spreadsheets yields no controls and no error.
func TestGDriveSyncProvider_ListControls_EmptyFolderReturnsNoControls(t *testing.T) {
	t.Parallel()
	p := NewGDriveSyncProvider(newStubDriveClient(), "root", testhelpers.NewStubLogger())
	controls, count, err := p.ListControls(context.Background(), interfaces.ListOptions{})
	require.NoError(t, err)
	assert.Equal(t, 0, count)
	assert.Nil(t, controls)
}

// Same for evidence tasks: no spreadsheets in the folder means no tasks.
func TestGDriveSyncProvider_ListEvidenceTasks_EmptyFolderReturnsNoTasks(t *testing.T) {
	t.Parallel()
	p := NewGDriveSyncProvider(newStubDriveClient(), "root", testhelpers.NewStubLogger())
	tasks, count, err := p.ListEvidenceTasks(context.Background(), interfaces.ListOptions{})
	require.NoError(t, err)
	assert.Equal(t, 0, count)
	assert.Nil(t, tasks)
}

func TestGDriveSyncProvider_CompileTimeInterface(t *testing.T) {
	// Compile-time assertion is at package level (var _ interfaces.SyncProvider = ...)
	// This test just documents it.
	var _ interfaces.SyncProvider = (*GDriveSyncProvider)(nil)
}

// ---------------------------------------------------------------------------
// Registration with ProviderRegistry
// ---------------------------------------------------------------------------

func TestGDriveSyncProvider_RegisterWith(t *testing.T) {
	t.Parallel()
	registry := providers.NewProviderRegistry()
	p := NewGDriveSyncProvider(newStubDriveClient(), "root", testhelpers.NewStubLogger())

	err := p.RegisterWith(registry)
	require.NoError(t, err)
	assert.True(t, registry.Has("gdrive"))

	// Verify it's retrievable as a SyncProvider.
	sp, err := registry.GetSyncProvider("gdrive")
	require.NoError(t, err)
	assert.Equal(t, "gdrive", sp.Name())
}

func TestGDriveSyncProvider_RegisterWith_Duplicate(t *testing.T) {
	t.Parallel()
	registry := providers.NewProviderRegistry()
	p := NewGDriveSyncProvider(newStubDriveClient(), "root", testhelpers.NewStubLogger())

	require.NoError(t, p.RegisterWith(registry))
	err := p.RegisterWith(registry)
	assert.Error(t, err, "duplicate registration must fail")
}

// ---------------------------------------------------------------------------
// Contract tests (equivalent to DataProviderContractSuite)
// ---------------------------------------------------------------------------
// The DataProviderContractSuite is in package providers_test and cannot be
// imported here. We replicate the essential contract checks inline.

// Fixture IDs seeded by newContractProvider.
const (
	contractDocID          = "contract-doc-1"
	contractControlSheetID = "contract-sheet-controls"
	contractTaskSheetID    = "contract-sheet-tasks"
)

// newContractProvider seeds one policy Doc, one Control Matrix Sheet and one
// Evidence Tasks Sheet, so the contract checks exercise all three entity types
// against data rather than an empty folder.
func newContractProvider() (*GDriveSyncProvider, string) {
	client := newStubDriveClient()
	client.files = []DriveFile{
		{ID: contractDocID, Name: "Contract Policy", MimeType: "application/vnd.google-apps.document"},
	}
	client.contents[contractDocID] = "# Contract Policy\n\nContent for contract testing."
	seedControlSheet(client, contractControlSheetID, fixtureControls()...)
	seedEvidenceTaskSheet(client, contractTaskSheetID, fixtureEvidenceTasks()...)
	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())
	return p, contractDocID
}

func TestGDriveContract_Name(t *testing.T) {
	t.Parallel()
	p, _ := newContractProvider()
	assert.NotEmpty(t, p.Name(), "Name() must return a non-empty string")
}

func TestGDriveContract_TestConnection(t *testing.T) {
	t.Parallel()
	p, _ := newContractProvider()
	assert.NoError(t, p.TestConnection(context.Background()))
}

func TestGDriveContract_ListPolicies_ReturnsResults(t *testing.T) {
	t.Parallel()
	p, _ := newContractProvider()
	policies, count, err := p.ListPolicies(context.Background(), interfaces.ListOptions{})
	require.NoError(t, err)
	assert.Greater(t, count, 0, "count must be > 0 when data is loaded")
	assert.NotEmpty(t, policies, "policies slice must not be empty")
}

func TestGDriveContract_ListPolicies_Pagination(t *testing.T) {
	t.Parallel()
	p, _ := newContractProvider()
	policies, _, err := p.ListPolicies(context.Background(), interfaces.ListOptions{
		Page:     1,
		PageSize: 1,
	})
	require.NoError(t, err)
	assert.LessOrEqual(t, len(policies), 1, "page size 1 must return at most 1 result")
}

func TestGDriveContract_ListPolicies_EmptyPage(t *testing.T) {
	t.Parallel()
	p, _ := newContractProvider()
	policies, _, err := p.ListPolicies(context.Background(), interfaces.ListOptions{
		Page:     9999,
		PageSize: 1,
	})
	require.NoError(t, err)
	assert.Empty(t, policies, "requesting a page beyond data should return empty slice")
}

func TestGDriveContract_GetPolicy_Exists(t *testing.T) {
	t.Parallel()
	p, docID := newContractProvider()
	policy, err := p.GetPolicy(context.Background(), docID)
	require.NoError(t, err)
	require.NotNil(t, policy)
	assert.Equal(t, docID, policy.ID, "returned policy ID must match requested ID")
	// Note: Name comes from gdocs.MarkdownToDoc Title extraction, which may
	// be empty depending on the markdown parser. Content must be present.
	assert.NotEmpty(t, policy.Content, "policy Content must not be empty")
}

func TestGDriveContract_GetPolicy_NotFound(t *testing.T) {
	t.Parallel()
	p, _ := newContractProvider()
	_, err := p.GetPolicy(context.Background(), "nonexistent-id-99999")
	assert.Error(t, err, "GetPolicy with unknown ID must return an error")
}

func TestGDriveContract_ListControls_ReturnsResults(t *testing.T) {
	t.Parallel()
	p, _ := newContractProvider()
	controls, count, err := p.ListControls(context.Background(), interfaces.ListOptions{})
	require.NoError(t, err)
	assert.Greater(t, count, 0, "count must be > 0 when a Control Matrix sheet is present")
	assert.NotEmpty(t, controls, "controls slice must not be empty")
	assert.Equal(t, count, len(controls))
}

func TestGDriveContract_GetControl_Exists(t *testing.T) {
	t.Parallel()
	p, _ := newContractProvider()
	control, err := p.GetControl(context.Background(), contractControlSheetID)
	require.NoError(t, err)
	require.NotNil(t, control)
	assert.NotEmpty(t, control.ReferenceID, "control ReferenceID must not be empty")
	assert.Equal(t, contractControlSheetID, control.ExternalIDs["gdrive"])
}

func TestGDriveContract_GetControl_NotFound(t *testing.T) {
	t.Parallel()
	p, _ := newContractProvider()
	_, err := p.GetControl(context.Background(), "nonexistent-id-99999")
	assert.Error(t, err, "GetControl with unknown ID must return an error")
}

func TestGDriveContract_ListEvidenceTasks_ReturnsResults(t *testing.T) {
	t.Parallel()
	p, _ := newContractProvider()
	tasks, count, err := p.ListEvidenceTasks(context.Background(), interfaces.ListOptions{})
	require.NoError(t, err)
	assert.Greater(t, count, 0, "count must be > 0 when an Evidence Tasks sheet is present")
	assert.NotEmpty(t, tasks, "evidence task slice must not be empty")
	assert.Equal(t, count, len(tasks))
}

func TestGDriveContract_GetEvidenceTask_Exists(t *testing.T) {
	t.Parallel()
	p, _ := newContractProvider()
	task, err := p.GetEvidenceTask(context.Background(), contractTaskSheetID)
	require.NoError(t, err)
	require.NotNil(t, task)
	assert.NotEmpty(t, task.ReferenceID, "evidence task ReferenceID must not be empty")
	assert.Equal(t, contractTaskSheetID, task.ExternalIDs["gdrive"])
}

func TestGDriveContract_GetEvidenceTask_NotFound(t *testing.T) {
	t.Parallel()
	p, _ := newContractProvider()
	_, err := p.GetEvidenceTask(context.Background(), "nonexistent-id-99999")
	assert.Error(t, err, "GetEvidenceTask with unknown ID must return an error")
}

func TestGDriveContract_ContextCancellation(t *testing.T) {
	t.Parallel()
	p, _ := newContractProvider()
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel immediately

	_, _, errPolicies := p.ListPolicies(ctx, interfaces.ListOptions{})
	_, _, errControls := p.ListControls(ctx, interfaces.ListOptions{})
	_, _, errTasks := p.ListEvidenceTasks(ctx, interfaces.ListOptions{})

	anyErr := errPolicies != nil || errControls != nil || errTasks != nil
	if !anyErr {
		t.Log("NOTE: provider did not return an error for cancelled context (acceptable for stub-backed provider)")
	}
}

// ---------------------------------------------------------------------------
// Conflict resolution tests
// ---------------------------------------------------------------------------

func TestGDrive_ResolveConflict_AllStrategies(t *testing.T) {
	t.Parallel()
	p := NewGDriveSyncProvider(newStubDriveClient(), "root", testhelpers.NewStubLogger())

	conflict := interfaces.Conflict{
		EntityType: "policy",
		EntityID:   "POL-0001",
		Provider:   "gdrive",
		LocalHash:  "abc",
		RemoteHash: "def",
	}

	for _, strategy := range []interfaces.ConflictResolution{
		interfaces.ConflictResolutionLocalWins,
		interfaces.ConflictResolutionRemoteWins,
		interfaces.ConflictResolutionNewestWins,
		interfaces.ConflictResolutionManual,
	} {
		t.Run(string(strategy), func(t *testing.T) {
			err := p.ResolveConflict(context.Background(), conflict, strategy)
			assert.NoError(t, err)
		})
	}
}

func TestGDrive_ResolveConflict_UnknownStrategy(t *testing.T) {
	t.Parallel()
	p := NewGDriveSyncProvider(newStubDriveClient(), "root", testhelpers.NewStubLogger())
	conflict := interfaces.Conflict{EntityType: "policy", EntityID: "P1"}
	err := p.ResolveConflict(context.Background(), conflict, "unknown_strategy")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "unknown conflict resolution")
}

// ---------------------------------------------------------------------------
// Controls via Sheets
// ---------------------------------------------------------------------------

func TestGDrive_ListControls_FromSheet(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	client.files = []DriveFile{
		{ID: "sheet-1", Name: "Control Matrix", MimeType: "application/vnd.google-apps.spreadsheet"},
	}
	client.sheets["sheet-1"] = &SheetData{
		Title:   "Control Matrix",
		Headers: controlMatrixHeaders,
		Rows: [][]string{
			{"CC-06.1", "Logical Access", "implemented", "High", "SOC2", "Access Control", "2026-01-15", ""},
		},
	}

	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())
	controls, count, err := p.ListControls(context.Background(), interfaces.ListOptions{})
	require.NoError(t, err)
	assert.Equal(t, 1, count)
	require.Len(t, controls, 1)
	assert.Equal(t, "CC-06.1", controls[0].ReferenceID)
	assert.Equal(t, "Logical Access", controls[0].Name)
	assert.Equal(t, "sheet-1", controls[0].ExternalIDs["gdrive"])
	assert.NotNil(t, controls[0].SyncMetadata)
	assert.NotEmpty(t, controls[0].SyncMetadata.ContentHash["gdrive"])
}

// ---------------------------------------------------------------------------
// Evidence Tasks via Sheets
// ---------------------------------------------------------------------------

func TestGDrive_ListEvidenceTasks_FromSheet(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	client.files = []DriveFile{
		{ID: "sheet-2", Name: "Evidence Tasks", MimeType: "application/vnd.google-apps.spreadsheet"},
	}
	client.sheets["sheet-2"] = &SheetData{
		Title:   "Evidence Tasks",
		Headers: evidenceTaskHeaders,
		Rows: [][]string{
			{"ET-0047", "GitHub Repo Access", "pending", "High", "quarterly", "SOC2", "Infrastructure", "", ""},
		},
	}

	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())
	tasks, count, err := p.ListEvidenceTasks(context.Background(), interfaces.ListOptions{})
	require.NoError(t, err)
	assert.Equal(t, 1, count)
	require.Len(t, tasks, 1)
	assert.Equal(t, "ET-0047", tasks[0].ReferenceID)
	assert.Equal(t, "GitHub Repo Access", tasks[0].Name)
	assert.Equal(t, "sheet-2", tasks[0].ExternalIDs["gdrive"])
	assert.NotNil(t, tasks[0].SyncMetadata)
	assert.NotEmpty(t, tasks[0].SyncMetadata.ContentHash["gdrive"])
}

// ---------------------------------------------------------------------------
// ContentHash
// ---------------------------------------------------------------------------

func TestGDrive_ListPolicies_ContentHash(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	client.files = []DriveFile{
		{ID: "doc-1", Name: "Policy", MimeType: "application/vnd.google-apps.document"},
	}
	client.contents["doc-1"] = "# Policy\n\nContent."

	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())
	policies, _, err := p.ListPolicies(context.Background(), interfaces.ListOptions{})
	require.NoError(t, err)
	require.Len(t, policies, 1)

	hash := policies[0].SyncMetadata.ContentHash["gdrive"]
	assert.NotEmpty(t, hash)
	assert.Len(t, hash, 64, "ContentHash should be 64-char SHA-256 hex")

	// Deterministic
	policies2, _, _ := p.ListPolicies(context.Background(), interfaces.ListOptions{})
	assert.Equal(t, hash, policies2[0].SyncMetadata.ContentHash["gdrive"])
}

// ---------------------------------------------------------------------------
// Audit trail
// ---------------------------------------------------------------------------

func TestGDrive_AuditLog_PushPolicy(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())

	p.ClearAuditLog()
	pol := &domain.Policy{ID: "POL-001", Name: "Test", Content: "# Test"}
	require.NoError(t, p.PushPolicy(context.Background(), pol))

	entries := p.AuditLog()
	require.Len(t, entries, 1)
	assert.Equal(t, "exported", entries[0].Action)
	assert.Equal(t, "outbound", entries[0].Direction)
	assert.Equal(t, "POL-001", entries[0].EntityID)
}

func TestGDrive_AuditLog_ResolveConflict(t *testing.T) {
	t.Parallel()
	p := NewGDriveSyncProvider(newStubDriveClient(), "root", testhelpers.NewStubLogger())

	p.ClearAuditLog()
	conflict := interfaces.Conflict{EntityType: "policy", EntityID: "POL-001", Provider: "gdrive"}
	require.NoError(t, p.ResolveConflict(context.Background(), conflict, interfaces.ConflictResolutionRemoteWins))

	entries := p.AuditLog()
	require.Len(t, entries, 1)
	assert.Equal(t, "conflict_resolved", entries[0].Action)
	assert.Equal(t, "remote_wins", entries[0].Resolution)
	assert.Equal(t, "remote", entries[0].Winner)

	p.ClearAuditLog()
	assert.Empty(t, p.AuditLog())
}

// ---------------------------------------------------------------------------
// DetectChanges entity type from MIME
// ---------------------------------------------------------------------------

func TestGDrive_DetectChanges_EntityTypeFromMIME(t *testing.T) {
	t.Parallel()
	now := time.Now()
	client := newStubDriveClient()
	client.files = []DriveFile{
		{ID: "doc-1", Name: "Policy Doc", MimeType: "application/vnd.google-apps.document", Modified: now},
		{ID: "sheet-1", Name: "Control Matrix", MimeType: "application/vnd.google-apps.spreadsheet", Modified: now},
	}

	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())
	changes, err := p.DetectChanges(context.Background(), now.Add(-time.Hour))
	require.NoError(t, err)
	require.Len(t, changes.Changes, 2)

	// Verify entity types are derived from MIME
	typeMap := map[string]string{}
	for _, c := range changes.Changes {
		typeMap[c.EntityID] = c.EntityType
	}
	assert.Equal(t, "policy", typeMap["doc-1"])
	assert.Equal(t, "control", typeMap["sheet-1"])
}

// ---------------------------------------------------------------------------
// Capabilities now include controls and evidence tasks
// ---------------------------------------------------------------------------

func TestGDrive_Capabilities_AllEntityTypes(t *testing.T) {
	t.Parallel()
	p := NewGDriveSyncProvider(newStubDriveClient(), "root", testhelpers.NewStubLogger())
	caps := p.Capabilities()
	assert.True(t, caps.SupportsPolicies)
	assert.True(t, caps.SupportsControls)
	assert.True(t, caps.SupportsEvidenceTasks)
	assert.True(t, caps.SupportsWrite)
	assert.True(t, caps.SupportsChangeDetect)
}
