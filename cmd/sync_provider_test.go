// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/interfaces"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/providers"
	"github.com/grctool/grctool/internal/providers/gdrive"
	"github.com/grctool/grctool/internal/storage"
	syncengine "github.com/grctool/grctool/internal/sync"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ---------------------------------------------------------------------------
// Fake Drive client
// ---------------------------------------------------------------------------

// fakeDriveClient is an in-memory gdrive.DriveClient. It models folders,
// documents, and sharing grants well enough to drive a full sync cycle plus an
// auditor-folder refresh without touching Google.
type fakeDriveClient struct {
	files       map[string][]gdrive.DriveFile // folderID → files
	contents    map[string]string             // fileID → markdown
	permissions map[string][]gdrive.Permission
	nextID      int

	createdFolders []string
	createdDocs    []string
	updatedDocs    []string
	trashed        []string
	grants         []gdrive.Permission
	revoked        []string
}

func newFakeDriveClient() *fakeDriveClient {
	return &fakeDriveClient{
		files:       map[string][]gdrive.DriveFile{"root": {}},
		contents:    map[string]string{},
		permissions: map[string][]gdrive.Permission{},
	}
}

func (f *fakeDriveClient) id(prefix string) string {
	f.nextID++
	return fmt.Sprintf("%s-%d", prefix, f.nextID)
}

func (f *fakeDriveClient) TestConnection(ctx context.Context) error { return nil }

func (f *fakeDriveClient) ListFiles(ctx context.Context, folderID, mimeType string) ([]gdrive.DriveFile, error) {
	if mimeType == "" {
		return f.files[folderID], nil
	}
	var out []gdrive.DriveFile
	for _, file := range f.files[folderID] {
		if file.MimeType == mimeType {
			out = append(out, file)
		}
	}
	return out, nil
}

func (f *fakeDriveClient) GetFileContent(ctx context.Context, fileID string) (string, error) {
	content, ok := f.contents[fileID]
	if !ok {
		return "", fmt.Errorf("file not found: %s", fileID)
	}
	return content, nil
}

func (f *fakeDriveClient) CreateDoc(ctx context.Context, folderID, title, content string) (string, error) {
	id := f.id("doc")
	f.createdDocs = append(f.createdDocs, title)
	f.contents[id] = content
	f.files[folderID] = append(f.files[folderID], gdrive.DriveFile{
		ID: id, Name: title, MimeType: "application/vnd.google-apps.document", Modified: time.Now(),
	})
	return id, nil
}

func (f *fakeDriveClient) UpdateDoc(ctx context.Context, fileID, content string) error {
	f.updatedDocs = append(f.updatedDocs, fileID)
	f.contents[fileID] = content
	return nil
}

func (f *fakeDriveClient) DeleteFile(ctx context.Context, fileID string) error {
	f.trashed = append(f.trashed, fileID)
	for folder, files := range f.files {
		kept := make([]gdrive.DriveFile, 0, len(files))
		for _, file := range files {
			if file.ID != fileID {
				kept = append(kept, file)
			}
		}
		f.files[folder] = kept
	}
	return nil
}

func (f *fakeDriveClient) GetRevisions(ctx context.Context, fileID string, since time.Time) ([]gdrive.Revision, error) {
	return nil, nil
}

func (f *fakeDriveClient) GetSheetData(ctx context.Context, fileID string) (*gdrive.SheetData, error) {
	return nil, fmt.Errorf("sheet not found: %s", fileID)
}

func (f *fakeDriveClient) UpdateSheetData(ctx context.Context, fileID string, data *gdrive.SheetData) error {
	return nil
}

func (f *fakeDriveClient) CreateSheet(ctx context.Context, folderID, title string, data *gdrive.SheetData) (string, error) {
	return f.id("sheet"), nil
}

func (f *fakeDriveClient) CreateFolder(ctx context.Context, parentID, name string) (string, error) {
	id := f.id("folder")
	f.createdFolders = append(f.createdFolders, name)
	f.files[parentID] = append(f.files[parentID], gdrive.DriveFile{
		ID: id, Name: name, MimeType: "application/vnd.google-apps.folder",
	})
	return id, nil
}

func (f *fakeDriveClient) ListPermissions(ctx context.Context, fileID string) ([]gdrive.Permission, error) {
	return f.permissions[fileID], nil
}

func (f *fakeDriveClient) CreatePermission(ctx context.Context, fileID string, perm gdrive.Permission, notify bool) (string, error) {
	perm.ID = f.id("perm")
	f.permissions[fileID] = append(f.permissions[fileID], perm)
	f.grants = append(f.grants, perm)
	return perm.ID, nil
}

func (f *fakeDriveClient) DeletePermission(ctx context.Context, fileID, permissionID string) error {
	f.revoked = append(f.revoked, permissionID)
	kept := make([]gdrive.Permission, 0, len(f.permissions[fileID]))
	for _, p := range f.permissions[fileID] {
		if p.ID != permissionID {
			kept = append(kept, p)
		}
	}
	f.permissions[fileID] = kept
	return nil
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func newSyncProviderTestStore(t *testing.T) *storage.Storage {
	t.Helper()
	store, err := storage.NewStorage(config.StorageConfig{DataDir: t.TempDir()})
	require.NoError(t, err)
	return store
}

// newTestSyncRequest wires a registry holding one GDrive provider backed by the
// fake Drive client.
func newTestSyncRequest(t *testing.T, client *fakeDriveClient, settings map[string]string) (providerSyncRequest, *gdrive.GDriveSyncProvider) {
	t.Helper()

	provider := gdrive.NewGDriveSyncProvider(client, "root", logger.NewMultiLogger())
	registry := providers.NewProviderRegistry()
	require.NoError(t, registry.Register(provider))

	cfg := &config.Config{}
	cfg.Providers.Providers = []config.ProviderConfig{
		{Name: "gdrive", Type: "gdrive", Enabled: true, Settings: settings},
	}

	return providerSyncRequest{
		name:     "gdrive",
		cfg:      cfg,
		log:      logger.NewMultiLogger(),
		registry: registry,
		store:    newSyncProviderTestStore(t),
	}, provider
}

func newSyncProviderTestCmd() (*cobra.Command, *bytes.Buffer) {
	buf := &bytes.Buffer{}
	c := &cobra.Command{}
	c.SetOut(buf)
	c.SetErr(buf)
	return c, buf
}

// ---------------------------------------------------------------------------
// Command wiring
// ---------------------------------------------------------------------------

func TestSyncProviderCmd_IsRegisteredUnderSync(t *testing.T) {
	t.Parallel()

	var found *cobra.Command
	for _, c := range syncCmd.Commands() {
		if c.Name() == "provider" {
			found = c
		}
	}
	require.NotNil(t, found, "sync provider must be a subcommand of sync")
	assert.Equal(t, syncProviderCmd, found)

	for _, flag := range []string{"all", "since", "conflict-policy", "direction", "dry-run", "skip-auditor", "json"} {
		assert.NotNil(t, syncProviderCmd.Flags().Lookup(flag), "missing flag %q", flag)
	}
}

// ---------------------------------------------------------------------------
// Sync cycle
// ---------------------------------------------------------------------------

func TestRunOneProviderSync_PullsRemoteChanges(t *testing.T) {
	t.Parallel()

	client := newFakeDriveClient()
	docID := "doc-remote"
	client.files["root"] = []gdrive.DriveFile{
		{ID: docID, Name: "Access Control Policy", MimeType: "application/vnd.google-apps.document", Modified: time.Now()},
	}
	client.contents[docID] = "# Access Control Policy\n\nRemote content."

	req, _ := newTestSyncRequest(t, client, nil)

	report, err := runOneProviderSync(context.Background(), req)
	require.NoError(t, err)
	require.NotNil(t, report.Result)
	assert.Equal(t, 1, report.Result.PullCount, "the remote-only doc is pulled into local storage")
	assert.Empty(t, report.Result.Errors)

	// The pulled policy landed in storage and the sync time was recorded.
	policies, err := req.store.GetAllPolicies()
	require.NoError(t, err)
	require.Len(t, policies, 1)
	assert.Equal(t, docID, policies[0].ExternalIDs["gdrive"])

	last, err := req.store.GetSyncTime("provider_gdrive")
	require.NoError(t, err)
	assert.False(t, last.IsZero())
}

func TestRunOneProviderSync_HonorsScopeFromProviderSettings(t *testing.T) {
	t.Parallel()

	client := newFakeDriveClient()
	client.files["root"] = []gdrive.DriveFile{
		{ID: "doc-1", Name: "Policy", MimeType: "application/vnd.google-apps.document", Modified: time.Now()},
	}
	client.contents["doc-1"] = "# Policy\n\nContent."

	req, provider := newTestSyncRequest(t, client, nil)
	// Policies switched off: the scope must suppress the pull entirely.
	require.NoError(t, provider.SetScope(gdrive.SyncScope{
		Controls:      gdrive.EntityScope{Enabled: true},
		EvidenceTasks: gdrive.EntityScope{Enabled: true},
	}))

	report, err := runOneProviderSync(context.Background(), req)
	require.NoError(t, err)

	require.NotNil(t, report.Scope, "the effective scope is reported for the audit trail")
	assert.False(t, report.Scope.Policies.Enabled)
	require.NotNil(t, report.Result)
	assert.Zero(t, report.Result.PullCount)

	policies, err := req.store.GetAllPolicies()
	require.NoError(t, err)
	assert.Empty(t, policies)
}

func TestRunOneProviderSync_DryRunWritesNothing(t *testing.T) {
	t.Parallel()

	client := newFakeDriveClient()
	client.files["root"] = []gdrive.DriveFile{
		{ID: "doc-1", Name: "Policy", MimeType: "application/vnd.google-apps.document", Modified: time.Now()},
	}
	client.contents["doc-1"] = "# Policy\n\nContent."

	req, _ := newTestSyncRequest(t, client, map[string]string{
		"auditor_folder": "true",
		"auditor_emails": "auditor@external.example",
	})
	req.dryRun = true

	report, err := runOneProviderSync(context.Background(), req)
	require.NoError(t, err)

	require.NotNil(t, report.Detected)
	assert.Equal(t, 1, report.Detected.Total)
	assert.Equal(t, map[string]int{"policy": 1}, report.Detected.ByType)
	assert.Nil(t, report.Result)

	// Nothing was written, locally or in Drive.
	policies, err := req.store.GetAllPolicies()
	require.NoError(t, err)
	assert.Empty(t, policies)
	assert.Empty(t, client.createdFolders)
	assert.Empty(t, client.grants)
	_, err = req.store.GetSyncTime("provider_gdrive")
	assert.Error(t, err, "a dry run must not record a sync time")

	// ... but the auditor refresh is still previewed.
	require.NotNil(t, report.AuditorPlan)
	assert.Equal(t, "Auditor (Read-Only)", report.AuditorPlan.FolderName)
	assert.Equal(t, []string{"auditor@external.example"}, report.AuditorPlan.Viewers)
}

func TestRunOneProviderSync_UnknownProvider(t *testing.T) {
	t.Parallel()

	req, _ := newTestSyncRequest(t, newFakeDriveClient(), nil)
	req.name = "nope"

	_, err := runOneProviderSync(context.Background(), req)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "provider not found")
}

func TestRunOneProviderSync_InvalidConflictPolicy(t *testing.T) {
	t.Parallel()

	req, _ := newTestSyncRequest(t, newFakeDriveClient(), nil)
	req.policy = "coin_flip"

	_, err := runOneProviderSync(context.Background(), req)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid conflict policy")
}

// ---------------------------------------------------------------------------
// Auditor folder
// ---------------------------------------------------------------------------

func TestRunOneProviderSync_ProvisionsAuditorFolder(t *testing.T) {
	t.Parallel()

	client := newFakeDriveClient()
	req, _ := newTestSyncRequest(t, client, map[string]string{
		"auditor_folder":  "true",
		"auditor_emails":  "auditor@external.example",
		"auditor_exclude": "POL-9*",
		"auditor_notify":  "true",
	})

	require.NoError(t, req.store.SavePolicy(&domain.Policy{
		ID: "p1", ReferenceID: "POL-0001", Name: "Access Control Policy", Content: "# Access Control",
		ExternalIDs: map[string]string{"gdrive": "doc-p1"},
	}))
	require.NoError(t, req.store.SavePolicy(&domain.Policy{
		ID: "p2", ReferenceID: "POL-9001", Name: "Internal Draft", Content: "# Draft",
		ExternalIDs: map[string]string{"gdrive": "doc-p2"},
	}))

	report, err := runOneProviderSync(context.Background(), req)
	require.NoError(t, err)

	require.NotNil(t, report.Auditor)
	assert.True(t, report.Auditor.FolderCreated)
	assert.Equal(t, []string{"Auditor (Read-Only)"}, client.createdFolders)
	assert.Equal(t, []string{"POL-0001"}, report.Auditor.Published)
	assert.Equal(t, []string{"POL-9001"}, report.Auditor.Excluded)
	assert.Equal(t, []string{"POL-0001 - Access Control Policy"}, client.createdDocs)

	require.Len(t, client.grants, 1)
	assert.Equal(t, "reader", client.grants[0].Role)
	assert.Equal(t, "auditor@external.example", client.grants[0].EmailAddress)
	assert.Equal(t, []string{"auditor@external.example"}, report.Auditor.ViewersAdded)
}

func TestRunOneProviderSync_SkipsAuditorWhenDisabledOrSuppressed(t *testing.T) {
	t.Parallel()

	t.Run("not configured", func(t *testing.T) {
		t.Parallel()
		client := newFakeDriveClient()
		req, _ := newTestSyncRequest(t, client, nil)

		report, err := runOneProviderSync(context.Background(), req)
		require.NoError(t, err)
		assert.Nil(t, report.Auditor)
		assert.Empty(t, client.createdFolders)
	})

	t.Run("suppressed by flag", func(t *testing.T) {
		t.Parallel()
		client := newFakeDriveClient()
		req, _ := newTestSyncRequest(t, client, map[string]string{"auditor_folder": "true"})
		req.skipAuditor = true

		report, err := runOneProviderSync(context.Background(), req)
		require.NoError(t, err)
		assert.Nil(t, report.Auditor)
		assert.Empty(t, client.createdFolders)
	})
}

func TestRunOneProviderSync_InvalidAuditorSettings(t *testing.T) {
	t.Parallel()

	req, _ := newTestSyncRequest(t, newFakeDriveClient(), map[string]string{
		"auditor_folder": "yes-please",
	})

	_, err := runOneProviderSync(context.Background(), req)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `invalid boolean "yes-please"`)
}

func TestRunOneProviderSync_AuditorFolderMirrorsEvidenceSummaries(t *testing.T) {
	t.Parallel()

	client := newFakeDriveClient()
	req, _ := newTestSyncRequest(t, client, map[string]string{
		"auditor_folder":  "true",
		"auditor_exclude": "ET-9*",
	})

	require.NoError(t, req.store.SavePolicy(&domain.Policy{
		ID: "p1", ReferenceID: "POL-0001", Name: "Access Control Policy", Content: "# Access Control",
		ExternalIDs: map[string]string{"gdrive": "doc-p1"},
	}))
	require.NoError(t, req.store.SaveEvidenceTask(&domain.EvidenceTask{
		ID: "t1", ReferenceID: "ET-0001", Name: "Access Reviews", Framework: "SOC2",
		ExternalIDs: map[string]string{"gdrive": "sheet-t1"},
	}))
	require.NoError(t, req.store.SaveEvidenceTask(&domain.EvidenceTask{
		ID: "t2", ReferenceID: "ET-9001", Name: "Internal Only",
		ExternalIDs: map[string]string{"gdrive": "sheet-t2"},
	}))

	report, err := runOneProviderSync(context.Background(), req)
	require.NoError(t, err)

	require.NotNil(t, report.Auditor)
	assert.Equal(t, []string{"POL-0001", "ET-0001"}, report.Auditor.Published)
	assert.Equal(t, []string{"ET-9001"}, report.Auditor.Excluded)
	assert.Equal(t, []string{
		"POL-0001 - Access Control Policy",
		"ET-0001 - Access Reviews - Evidence Summary",
	}, client.createdDocs)
}

// ---------------------------------------------------------------------------
// Direction (FEAT-002 US-6)
// ---------------------------------------------------------------------------

func TestRunOneProviderSync_InboundLeavesTheAuditorFolderAlone(t *testing.T) {
	t.Parallel()

	client := newFakeDriveClient()
	req, _ := newTestSyncRequest(t, client, map[string]string{
		"auditor_folder": "true",
		"auditor_emails": "auditor@external.example",
	})
	req.direction = syncengine.SyncDirectionInbound

	require.NoError(t, req.store.SavePolicy(&domain.Policy{
		ID: "p1", ReferenceID: "POL-0001", Name: "Access Control Policy", Content: "# Access Control",
	}))

	report, err := runOneProviderSync(context.Background(), req)
	require.NoError(t, err)

	assert.Equal(t, "inbound", report.Direction)
	assert.Nil(t, report.Auditor, "publishing to Drive is an outbound write")
	assert.Empty(t, client.createdFolders)
	assert.Empty(t, client.createdDocs)
	assert.Empty(t, client.grants)
}

func TestRunOneProviderSync_OutboundPublishesLocalPolicies(t *testing.T) {
	t.Parallel()

	client := newFakeDriveClient()
	req, _ := newTestSyncRequest(t, client, nil)
	req.direction = syncengine.SyncDirectionOutbound

	require.NoError(t, req.store.SavePolicy(&domain.Policy{
		ID: "p1", ReferenceID: "POL-0001", Name: "Access Control Policy", Content: "# Access Control",
	}))

	report, err := runOneProviderSync(context.Background(), req)
	require.NoError(t, err)

	require.NotNil(t, report.Result)
	assert.Equal(t, "outbound", report.Direction)
	assert.Positive(t, report.Result.PushCount, "a local policy with no remote copy is published")
	assert.Contains(t, client.createdDocs, "Access Control Policy")
}

// ---------------------------------------------------------------------------
// Settings and flag parsing
// ---------------------------------------------------------------------------

func TestAuditorConfigFromSettings(t *testing.T) {
	t.Parallel()

	t.Run("full settings", func(t *testing.T) {
		t.Parallel()
		cfg, err := auditorConfigFromSettings(config.ProviderConfig{Settings: map[string]string{
			"auditor_folder":          "true",
			"auditor_folder_name":     "External Review",
			"auditor_emails":          "a@example.com, b@example.com",
			"auditor_exclude":         "POL-9*, DRAFT-*",
			"auditor_notify":          "yes",
			"auditor_revoke_unlisted": "1",
		}})
		require.NoError(t, err)
		assert.True(t, cfg.Enabled)
		assert.Equal(t, "External Review", cfg.FolderName)
		assert.Equal(t, []string{"a@example.com", "b@example.com"}, cfg.Viewers)
		assert.Equal(t, []string{"POL-9*", "DRAFT-*"}, cfg.Exclude)
		assert.True(t, cfg.Notify)
		assert.True(t, cfg.RevokeUnlisted)
	})

	t.Run("empty settings are disabled", func(t *testing.T) {
		t.Parallel()
		cfg, err := auditorConfigFromSettings(config.ProviderConfig{})
		require.NoError(t, err)
		assert.False(t, cfg.Enabled)
		assert.Empty(t, cfg.Viewers)
	})

	t.Run("listing viewers opts in", func(t *testing.T) {
		t.Parallel()
		cfg, err := auditorConfigFromSettings(config.ProviderConfig{Settings: map[string]string{
			"auditor_emails": "auditor@external.example",
		}})
		require.NoError(t, err)
		assert.True(t, cfg.Enabled)
	})

	t.Run("explicitly off", func(t *testing.T) {
		t.Parallel()
		cfg, err := auditorConfigFromSettings(config.ProviderConfig{Settings: map[string]string{
			"auditor_folder": "off",
		}})
		require.NoError(t, err)
		assert.False(t, cfg.Enabled)
	})

	t.Run("invalid viewer", func(t *testing.T) {
		t.Parallel()
		_, err := auditorConfigFromSettings(config.ProviderConfig{Settings: map[string]string{
			"auditor_emails": "not-an-email",
		}})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "expected an email address")
	})

	t.Run("invalid exclude glob", func(t *testing.T) {
		t.Parallel()
		_, err := auditorConfigFromSettings(config.ProviderConfig{Settings: map[string]string{
			"auditor_folder":  "true",
			"auditor_exclude": "POL-[0001",
		}})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid auditor exclude pattern")
	})
}

func TestResolveSyncSince(t *testing.T) {
	t.Parallel()

	store := newSyncProviderTestStore(t)

	t.Run("no flag, no recorded sync", func(t *testing.T) {
		since, err := resolveSyncSince("", store, "gdrive")
		require.NoError(t, err)
		assert.True(t, since.IsZero(), "a first run scans everything")
	})

	t.Run("no flag, recorded sync", func(t *testing.T) {
		recorded := time.Now().Add(-3 * time.Hour).Truncate(time.Second)
		require.NoError(t, store.SetSyncTime("provider_recorded", recorded))

		since, err := resolveSyncSince("", store, "recorded")
		require.NoError(t, err)
		assert.WithinDuration(t, recorded, since, time.Second)
	})

	t.Run("duration", func(t *testing.T) {
		since, err := resolveSyncSince("24h", store, "gdrive")
		require.NoError(t, err)
		assert.WithinDuration(t, time.Now().Add(-24*time.Hour), since, time.Minute)
	})

	t.Run("negative duration is treated as a lookback", func(t *testing.T) {
		since, err := resolveSyncSince("-24h", store, "gdrive")
		require.NoError(t, err)
		assert.WithinDuration(t, time.Now().Add(-24*time.Hour), since, time.Minute)
	})

	t.Run("rfc3339", func(t *testing.T) {
		since, err := resolveSyncSince("2026-01-02T15:04:05Z", store, "gdrive")
		require.NoError(t, err)
		assert.Equal(t, 2026, since.Year())
	})

	t.Run("garbage", func(t *testing.T) {
		_, err := resolveSyncSince("last tuesday", store, "gdrive")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid --since")
	})
}

func TestResolveConflictPolicy(t *testing.T) {
	t.Parallel()

	t.Run("defaults to manual", func(t *testing.T) {
		p, err := resolveConflictPolicy("", config.ProviderConfig{}, false)
		require.NoError(t, err)
		assert.Equal(t, syncengine.ConflictPolicyManual, p)
	})

	t.Run("from provider settings", func(t *testing.T) {
		pc := config.ProviderConfig{Settings: map[string]string{"conflict_policy": "newest_wins"}}
		p, err := resolveConflictPolicy("", pc, true)
		require.NoError(t, err)
		assert.Equal(t, syncengine.ConflictPolicyNewestWins, p)
	})

	t.Run("flag overrides settings", func(t *testing.T) {
		pc := config.ProviderConfig{Settings: map[string]string{"conflict_policy": "newest_wins"}}
		p, err := resolveConflictPolicy("local_wins", pc, true)
		require.NoError(t, err)
		assert.Equal(t, syncengine.ConflictPolicyLocalWins, p)
	})

	t.Run("invalid", func(t *testing.T) {
		_, err := resolveConflictPolicy("whatever", config.ProviderConfig{}, false)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid conflict policy")
	})
}

func TestProviderConfigFor(t *testing.T) {
	t.Parallel()

	cfg := &config.Config{}
	cfg.Providers.Providers = []config.ProviderConfig{
		{Name: "drive-prod", Type: "gdrive"},
		{Name: "tugboat", Type: "tugboat"},
	}

	pc, ok := providerConfigFor(cfg, "drive-prod")
	require.True(t, ok)
	assert.Equal(t, "gdrive", pc.Type)

	// Providers register under their own Name(), so the type is the fallback key.
	pc, ok = providerConfigFor(cfg, "gdrive")
	require.True(t, ok)
	assert.Equal(t, "drive-prod", pc.Name)

	_, ok = providerConfigFor(cfg, "missing")
	assert.False(t, ok)

	_, ok = providerConfigFor(nil, "gdrive")
	assert.False(t, ok)
}

func TestSyncProviderNames(t *testing.T) {
	t.Parallel()

	registry := providers.NewProviderRegistry()
	require.NoError(t, registry.Register(
		gdrive.NewGDriveSyncProvider(newFakeDriveClient(), "root", logger.NewMultiLogger())))

	names, err := syncProviderNames(registry, []string{"gdrive"}, false)
	require.NoError(t, err)
	assert.Equal(t, []string{"gdrive"}, names)

	names, err = syncProviderNames(registry, nil, true)
	require.NoError(t, err)
	assert.Equal(t, []string{"gdrive"}, names)

	_, err = syncProviderNames(registry, nil, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "provider name is required")
	assert.Contains(t, err.Error(), "gdrive")

	_, err = syncProviderNames(providers.NewProviderRegistry(), nil, true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no sync providers are registered")

	assert.Equal(t, "none", describeProviderList(nil))
}

// ---------------------------------------------------------------------------
// Output
// ---------------------------------------------------------------------------

func TestSummarizeChanges(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 0, summarizeChanges(nil).Total)

	preview := summarizeChanges(&interfaces.ChangeSet{
		DetectedAt: time.Now(),
		Changes: []interfaces.ChangeEntry{
			{EntityType: "policy", EntityID: "b"},
			{EntityType: "policy", EntityID: "a"},
			{EntityType: "control", EntityID: "c"},
		},
	})
	assert.Equal(t, 3, preview.Total)
	assert.Equal(t, map[string]int{"policy": 2, "control": 1}, preview.ByType)
	assert.Equal(t, []string{"a", "b", "c"}, preview.EntityIDs, "entity IDs are sorted for stable output")
}

func TestDescribeEntityScope(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "off", describeEntityScope(gdrive.EntityScope{}))
	assert.Equal(t, "on", describeEntityScope(gdrive.EntityScope{Enabled: true}))
	assert.Equal(t, "on,include=POL-00*|POL-01*,exclude=POL-9*",
		describeEntityScope(gdrive.EntityScope{
			Enabled: true,
			Include: []string{"POL-00*", "POL-01*"},
			Exclude: []string{"POL-9*"},
		}))
}

func TestPrintSyncProviderReport(t *testing.T) {
	t.Parallel()

	t.Run("applied run", func(t *testing.T) {
		t.Parallel()
		cmd, buf := newSyncProviderTestCmd()
		scope := gdrive.DefaultSyncScope()
		printSyncProviderReport(cmd, &syncProviderReport{
			Provider: "gdrive",
			Since:    "2026-01-01T00:00:00Z",
			Scope:    &scope,
			Result: &syncengine.OrchestratorResult{
				PullCount: 2, PushCount: 1, ConflictCount: 1, ResolvedCount: 1,
				Errors: []string{"boom"}, Duration: time.Second,
			},
			Auditor: &gdrive.AuditorFolderResult{
				FolderID: "f1", FolderName: "Auditor (Read-Only)", FolderCreated: true,
				Published:      []string{"POL-0001"},
				ViewersAdded:   []string{"auditor@external.example"},
				ViewersRevoked: []string{"former@external.example"},
				Errors:         []string{"share failed"},
			},
			Errors: []string{"could not record sync time"},
		})

		out := buf.String()
		assert.Contains(t, out, "Provider: gdrive (since 2026-01-01T00:00:00Z, direction bidirectional)")
		assert.Contains(t, out, "Scope: policies=on controls=on evidence_tasks=on")
		assert.Contains(t, out, "Pulled: 2  Pushed: 1")
		assert.Contains(t, out, "error: boom")
		assert.Contains(t, out, `Auditor folder "Auditor (Read-Only)" created (f1)`)
		assert.Contains(t, out, "shared read-only with: auditor@external.example")
		assert.Contains(t, out, "revoked access for: former@external.example")
		assert.Contains(t, out, "error: share failed")
		assert.Contains(t, out, "warning: could not record sync time")
	})

	t.Run("dry run", func(t *testing.T) {
		t.Parallel()
		cmd, buf := newSyncProviderTestCmd()
		printSyncProviderReport(cmd, &syncProviderReport{
			Provider: "gdrive",
			DryRun:   true,
			Since:    "2026-01-01T00:00:00Z",
			Detected: &syncChangePreview{Total: 3, ByType: map[string]int{"policy": 2, "control": 1}},
			AuditorPlan: &auditorPlan{
				AuditorRefreshPlan: gdrive.AuditorRefreshPlan{
					FolderName: "Auditor (Read-Only)",
					Publish:    []string{"POL-0001"},
					Exclude:    []string{"POL-9001"},
				},
				Viewers: []string{"auditor@external.example"},
			},
		})

		out := buf.String()
		assert.Contains(t, out, "[dry run]")
		assert.Contains(t, out, "Would sync 3 change(s)")
		assert.Contains(t, out, "control        1")
		assert.Contains(t, out, "policy         2")
		assert.Contains(t, out, "would publish 1 document(s), exclude 1")
		assert.Contains(t, out, "viewers: auditor@external.example")
	})

	t.Run("refreshed folder", func(t *testing.T) {
		t.Parallel()
		cmd, buf := newSyncProviderTestCmd()
		printSyncProviderReport(cmd, &syncProviderReport{
			Provider: "gdrive",
			Auditor:  &gdrive.AuditorFolderResult{FolderID: "f1", FolderName: "Auditor (Read-Only)"},
		})
		assert.Contains(t, buf.String(), `Auditor folder "Auditor (Read-Only)" refreshed (f1)`)
	})
}

func TestSyncProviderReport_JSONShape(t *testing.T) {
	t.Parallel()

	scope := gdrive.DefaultSyncScope()
	data, err := json.Marshal([]*syncProviderReport{{
		Provider: "gdrive",
		Since:    "2026-01-01T00:00:00Z",
		Scope:    &scope,
		Result:   &syncengine.OrchestratorResult{Provider: "gdrive", PullCount: 1},
		Auditor:  &gdrive.AuditorFolderResult{FolderID: "f1", Published: []string{"POL-0001"}},
	}})
	require.NoError(t, err)

	var decoded []map[string]interface{}
	require.NoError(t, json.Unmarshal(data, &decoded))
	require.Len(t, decoded, 1)
	assert.Equal(t, "gdrive", decoded[0]["provider"])
	assert.Contains(t, decoded[0], "scope")
	assert.Contains(t, decoded[0], "result")
	assert.Contains(t, decoded[0], "auditor")
}

func TestSortedKeys(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"a", "b", "c"}, sortedKeys(map[string]int{"c": 1, "a": 2, "b": 3}))
	assert.Empty(t, sortedKeys(nil))
}

func TestSettingBooleanAndCSV(t *testing.T) {
	t.Parallel()

	pc := config.ProviderConfig{Settings: map[string]string{
		"on":    "TRUE",
		"off":   "No",
		"blank": "",
		"bad":   "maybe",
		"list":  " a , , b ",
	}}

	v, err := settingBoolean(pc, "on")
	require.NoError(t, err)
	assert.True(t, v)

	v, err = settingBoolean(pc, "off")
	require.NoError(t, err)
	assert.False(t, v)

	v, err = settingBoolean(pc, "blank")
	require.NoError(t, err)
	assert.False(t, v)

	v, err = settingBoolean(pc, "absent")
	require.NoError(t, err)
	assert.False(t, v)

	_, err = settingBoolean(pc, "bad")
	require.Error(t, err)

	assert.Equal(t, []string{"a", "b"}, settingCSV(pc, "list"))
	assert.Nil(t, settingCSV(pc, "absent"))
}

// withSyncProviderRegistry points the command at a registry the test owns, so
// that assertions do not depend on whether anything else in this binary has
// initialized the process-global one.
func withSyncProviderRegistry(t *testing.T, resolve func() *providers.ProviderRegistry) {
	t.Helper()
	saved := syncProviderRegistry
	syncProviderRegistry = resolve
	t.Cleanup(func() { syncProviderRegistry = saved })
}

// TestRunSyncProvider_CommandLevel exercises the command entry point end to
// end. It is not parallel: setupTestConfig resets the global viper state and
// the test swaps the command's registry resolver.
func TestRunSyncProvider_CommandLevel(t *testing.T) {
	setupTestConfig(t)

	newCmd := func() *cobra.Command {
		cmd, _ := newSyncProviderTestCmd()
		cmd.Flags().Bool("all", false, "")
		cmd.Flags().Bool("dry-run", false, "")
		cmd.Flags().Bool("skip-auditor", false, "")
		cmd.Flags().Bool("json", false, "")
		cmd.Flags().String("since", "", "")
		cmd.Flags().String("conflict-policy", "", "")
		cmd.Flags().String("direction", "", "")
		return cmd
	}

	t.Run("registry not initialized", func(t *testing.T) {
		withSyncProviderRegistry(t, func() *providers.ProviderRegistry { return nil })

		err := runSyncProvider(newCmd(), []string{"gdrive"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "provider registry is not initialized")
	})

	t.Run("provider not registered", func(t *testing.T) {
		registry := providers.NewProviderRegistry()
		require.NoError(t, registry.Register(
			gdrive.NewGDriveSyncProvider(newFakeDriveClient(), "root", logger.NewMultiLogger())))
		withSyncProviderRegistry(t, func() *providers.ProviderRegistry { return registry })

		err := runSyncProvider(newCmd(), []string{"no-such-provider"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "provider not found")
	})

	t.Run("invalid direction is rejected before anything runs", func(t *testing.T) {
		withSyncProviderRegistry(t, func() *providers.ProviderRegistry { return providers.NewProviderRegistry() })

		cmd := newCmd()
		require.NoError(t, cmd.Flags().Set("direction", "sideways"))
		err := runSyncProvider(cmd, []string{"gdrive"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid sync direction")
	})
}
