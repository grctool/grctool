// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package integration

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/providers"
	"github.com/grctool/grctool/internal/providers/accountablehq"
	"github.com/grctool/grctool/internal/registry"
	"github.com/grctool/grctool/internal/storage"
	grcsync "github.com/grctool/grctool/internal/sync"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeAHQClient is an in-memory accountablehq.AccountableHQClient used to
// drive the real SyncOrchestrator + AccountableHQSyncProvider + LedgerBinder
// pipeline without any live AccountableHQ API calls (FEAT-001, ADR-010).
type fakeAHQClient struct {
	controls []accountablehq.AHQControl
	tasks    []accountablehq.AHQEvidenceTask

	createdControls []accountablehq.AHQControl
	createdTasks    []accountablehq.AHQEvidenceTask
	nextControlID   int
	nextTaskID      int
}

func newFakeAHQClient() *fakeAHQClient {
	return &fakeAHQClient{}
}

func (c *fakeAHQClient) TestConnection(_ context.Context) error { return nil }

func (c *fakeAHQClient) ListPolicies(_ context.Context, _, _ int) ([]accountablehq.AHQPolicy, int, error) {
	return nil, 0, nil
}
func (c *fakeAHQClient) GetPolicy(_ context.Context, id string) (*accountablehq.AHQPolicy, error) {
	return nil, fmt.Errorf("policy not found: %s", id)
}
func (c *fakeAHQClient) CreatePolicy(_ context.Context, _ *accountablehq.AHQPolicy) (string, error) {
	return "", fmt.Errorf("not supported by fake client")
}
func (c *fakeAHQClient) UpdatePolicy(_ context.Context, _ string, _ *accountablehq.AHQPolicy) error {
	return fmt.Errorf("not supported by fake client")
}
func (c *fakeAHQClient) DeletePolicy(_ context.Context, _ string) error { return nil }

func (c *fakeAHQClient) Patch(_ context.Context, _, _ string, _ map[string]any) error {
	return fmt.Errorf("not supported by fake client")
}

func (c *fakeAHQClient) Record(_ context.Context, _, _ string) (map[string]any, error) {
	return nil, fmt.Errorf("not supported by fake client")
}

func (c *fakeAHQClient) Replace(_ context.Context, _, _ string, _ map[string]any) error {
	return fmt.Errorf("not supported by fake client")
}

func (c *fakeAHQClient) ListControls(_ context.Context, _, _ int) ([]accountablehq.AHQControl, int, error) {
	return c.controls, len(c.controls), nil
}

func (c *fakeAHQClient) GetControl(_ context.Context, id string) (*accountablehq.AHQControl, error) {
	for _, ctrl := range c.controls {
		if ctrl.ID == id {
			return &ctrl, nil
		}
	}
	return nil, fmt.Errorf("control not found: %s", id)
}

func (c *fakeAHQClient) CreateControl(_ context.Context, control *accountablehq.AHQControl) (string, error) {
	c.nextControlID++
	id := fmt.Sprintf("ahq-ctrl-new-%d", c.nextControlID)
	created := *control
	created.ID = id
	created.CreatedAt = time.Now()
	created.UpdatedAt = time.Now()
	c.controls = append(c.controls, created)
	c.createdControls = append(c.createdControls, created)
	return id, nil
}

func (c *fakeAHQClient) UpdateControl(_ context.Context, id string, control *accountablehq.AHQControl) error {
	for i := range c.controls {
		if c.controls[i].ID == id {
			updated := *control
			updated.ID = id
			updated.UpdatedAt = time.Now()
			c.controls[i] = updated
			return nil
		}
	}
	return fmt.Errorf("control not found: %s", id)
}

func (c *fakeAHQClient) DeleteControl(_ context.Context, _ string) error { return nil }

func (c *fakeAHQClient) ListEvidenceTasks(_ context.Context, _, _ int) ([]accountablehq.AHQEvidenceTask, int, error) {
	return c.tasks, len(c.tasks), nil
}

func (c *fakeAHQClient) GetEvidenceTask(_ context.Context, id string) (*accountablehq.AHQEvidenceTask, error) {
	for _, task := range c.tasks {
		if task.ID == id {
			return &task, nil
		}
	}
	return nil, fmt.Errorf("evidence task not found: %s", id)
}

func (c *fakeAHQClient) CreateEvidenceTask(_ context.Context, task *accountablehq.AHQEvidenceTask) (string, error) {
	c.nextTaskID++
	id := fmt.Sprintf("ahq-task-new-%d", c.nextTaskID)
	created := *task
	created.ID = id
	created.CreatedAt = time.Now()
	created.UpdatedAt = time.Now()
	c.tasks = append(c.tasks, created)
	c.createdTasks = append(c.createdTasks, created)
	return id, nil
}

func (c *fakeAHQClient) UpdateEvidenceTask(_ context.Context, id string, task *accountablehq.AHQEvidenceTask) error {
	for i := range c.tasks {
		if c.tasks[i].ID == id {
			updated := *task
			updated.ID = id
			updated.UpdatedAt = time.Now()
			c.tasks[i] = updated
			return nil
		}
	}
	return fmt.Errorf("evidence task not found: %s", id)
}

func (c *fakeAHQClient) DeleteEvidenceTask(_ context.Context, _ string) error { return nil }

// newAHQOrchestrator wires a real SyncOrchestrator around the real
// AccountableHQSyncProvider, a temp-dir-backed storage.Storage, and a real
// registry.LedgerBinder, so native reference allocation is exercised exactly
// as it is under `grctool sync provider accountablehq`.
func newAHQOrchestrator(t *testing.T, client *fakeAHQClient) (*grcsync.SyncOrchestrator, *storage.Storage) {
	t.Helper()

	dataDir := t.TempDir()
	store, err := storage.NewStorage(config.StorageConfig{DataDir: dataDir})
	require.NoError(t, err)

	log := logger.NewMultiLogger()

	provider := accountablehq.NewAccountableHQSyncProvider(client, log)
	reg := providers.NewProviderRegistry()
	require.NoError(t, reg.Register(provider))

	binder, err := registry.LoadLedgerBinder(dataDir, log)
	require.NoError(t, err)

	orch := grcsync.NewSyncOrchestrator(reg, store, grcsync.ConflictPolicyRemoteWins, log)
	orch.SetNativeIdentity(binder)

	return orch, store
}

// ---------------------------------------------------------------------------
// Pull: controls
// ---------------------------------------------------------------------------

func TestAccountableHQRoundTrip_ControlsPull(t *testing.T) {
	t.Parallel()

	client := newFakeAHQClient()
	client.controls = []accountablehq.AHQControl{
		{ID: "ahq-ctrl-1", Name: "Access Control", Status: "implemented", Framework: "SOC2", UpdatedAt: time.Now()},
		{ID: "ahq-ctrl-2", Name: "Change Management", Status: "implemented", Framework: "SOC2", UpdatedAt: time.Now()},
	}

	orch, store := newAHQOrchestrator(t, client)

	result, err := orch.SyncProvider(context.Background(), "accountablehq", time.Time{})
	require.NoError(t, err)
	require.Empty(t, result.Errors)
	assert.Equal(t, 2, result.PullCount)

	got1, err := store.GetControlByExternalID("accountablehq", "ahq-ctrl-1")
	require.NoError(t, err)
	assert.Equal(t, "ahq-ctrl-1", got1.ExternalIDs["accountablehq"])
	assert.NotEmpty(t, got1.ReferenceID)
	assert.NotEqual(t, "ahq-ctrl-1", got1.ReferenceID, "native reference must be GRCTool-allocated, not the AHQ id")
	assert.Regexp(t, `^C\d+$`, got1.ReferenceID)

	got2, err := store.GetControlByExternalID("accountablehq", "ahq-ctrl-2")
	require.NoError(t, err)
	assert.NotEqual(t, got1.ReferenceID, got2.ReferenceID, "each control must get its own native reference")
	assert.Regexp(t, `^C\d+$`, got2.ReferenceID)

	all, err := store.GetAllControls()
	require.NoError(t, err)
	assert.Len(t, all, 2)
}

// ---------------------------------------------------------------------------
// Pull: evidence tasks
// ---------------------------------------------------------------------------

func TestAccountableHQRoundTrip_EvidenceTasksPull(t *testing.T) {
	t.Parallel()

	client := newFakeAHQClient()
	client.tasks = []accountablehq.AHQEvidenceTask{
		{ID: "ahq-task-1", Title: "GitHub Access Review", Status: "pending", UpdatedAt: time.Now()},
		{ID: "ahq-task-2", Title: "Backup Verification", Status: "pending", UpdatedAt: time.Now()},
	}

	orch, store := newAHQOrchestrator(t, client)

	result, err := orch.SyncProvider(context.Background(), "accountablehq", time.Time{})
	require.NoError(t, err)
	require.Empty(t, result.Errors)
	assert.Equal(t, 2, result.PullCount)

	got1, err := store.GetEvidenceTaskByExternalID("accountablehq", "ahq-task-1")
	require.NoError(t, err)
	assert.Equal(t, "ahq-task-1", got1.ExternalIDs["accountablehq"])
	assert.NotEmpty(t, got1.ReferenceID)
	assert.NotEqual(t, "ahq-task-1", got1.ReferenceID, "native reference must be GRCTool-allocated, not the AHQ id")
	assert.Regexp(t, `^ET-\d+$`, got1.ReferenceID)

	got2, err := store.GetEvidenceTaskByExternalID("accountablehq", "ahq-task-2")
	require.NoError(t, err)
	assert.NotEqual(t, got1.ReferenceID, got2.ReferenceID, "each task must get its own native reference")

	all, err := store.GetAllEvidenceTasks()
	require.NoError(t, err)
	assert.Len(t, all, 2)
}

// ---------------------------------------------------------------------------
// Idempotency
// ---------------------------------------------------------------------------

func TestAccountableHQRoundTrip_Idempotent(t *testing.T) {
	t.Parallel()

	client := newFakeAHQClient()
	client.controls = []accountablehq.AHQControl{
		{ID: "ahq-ctrl-1", Name: "Access Control", Status: "implemented", Framework: "SOC2", UpdatedAt: time.Now()},
	}
	client.tasks = []accountablehq.AHQEvidenceTask{
		{ID: "ahq-task-1", Title: "GitHub Access Review", Status: "pending", UpdatedAt: time.Now()},
	}

	orch, store := newAHQOrchestrator(t, client)

	first, err := orch.SyncProvider(context.Background(), "accountablehq", time.Time{})
	require.NoError(t, err)
	assert.Equal(t, 2, first.PullCount)

	beforeControl, err := store.GetControlByExternalID("accountablehq", "ahq-ctrl-1")
	require.NoError(t, err)
	beforeTask, err := store.GetEvidenceTaskByExternalID("accountablehq", "ahq-task-1")
	require.NoError(t, err)

	second, err := orch.SyncProvider(context.Background(), "accountablehq", time.Time{})
	require.NoError(t, err)
	assert.Equal(t, 0, second.PullCount, "unchanged remote content must not be re-pulled")
	assert.Empty(t, second.Errors)

	allControls, err := store.GetAllControls()
	require.NoError(t, err)
	assert.Len(t, allControls, 1, "second sync must not create a duplicate control")

	allTasks, err := store.GetAllEvidenceTasks()
	require.NoError(t, err)
	assert.Len(t, allTasks, 1, "second sync must not create a duplicate evidence task")

	afterControl, err := store.GetControlByExternalID("accountablehq", "ahq-ctrl-1")
	require.NoError(t, err)
	assert.Equal(t, beforeControl.ReferenceID, afterControl.ReferenceID, "native reference must not change across re-syncs")

	afterTask, err := store.GetEvidenceTaskByExternalID("accountablehq", "ahq-task-1")
	require.NoError(t, err)
	assert.Equal(t, beforeTask.ReferenceID, afterTask.ReferenceID, "native reference must not change across re-syncs")
}

// ---------------------------------------------------------------------------
// Push: controls
// ---------------------------------------------------------------------------

func TestAccountableHQRoundTrip_ControlsPush(t *testing.T) {
	t.Parallel()

	client := newFakeAHQClient()
	orch, store := newAHQOrchestrator(t, client)

	local := &domain.Control{
		ID:          "local-ctrl-1",
		ReferenceID: "C100",
		Name:        "Locally Authored Control",
		Status:      "implemented",
		Framework:   "SOC2",
	}
	require.NoError(t, store.SaveControl(local))

	result, err := orch.SyncProvider(context.Background(), "accountablehq", time.Time{})
	require.NoError(t, err)
	require.Empty(t, result.Errors)
	assert.Equal(t, 1, result.PushCount)

	require.Len(t, client.createdControls, 1)
	newAHQID := client.createdControls[0].ID
	assert.NotEmpty(t, newAHQID)
	assert.Equal(t, "Locally Authored Control", client.createdControls[0].Name)

	saved, err := store.GetControlByExternalID("accountablehq", newAHQID)
	require.NoError(t, err)
	assert.Equal(t, "C100", saved.ReferenceID, "native reference must not change on push")
	assert.Equal(t, "local-ctrl-1", saved.ID, "native ID must not change on push")
}

// ---------------------------------------------------------------------------
// Push: evidence tasks
// ---------------------------------------------------------------------------

func TestAccountableHQRoundTrip_EvidenceTasksPush(t *testing.T) {
	t.Parallel()

	client := newFakeAHQClient()
	orch, store := newAHQOrchestrator(t, client)

	local := &domain.EvidenceTask{
		ID:          "local-task-1",
		ReferenceID: "ET-0500",
		Name:        "Locally Authored Task",
		Status:      "pending",
	}
	require.NoError(t, store.SaveEvidenceTask(local))

	result, err := orch.SyncProvider(context.Background(), "accountablehq", time.Time{})
	require.NoError(t, err)
	require.Empty(t, result.Errors)
	assert.Equal(t, 1, result.PushCount)

	require.Len(t, client.createdTasks, 1)
	newAHQID := client.createdTasks[0].ID
	assert.NotEmpty(t, newAHQID)
	assert.Equal(t, "Locally Authored Task", client.createdTasks[0].Title)

	saved, err := store.GetEvidenceTaskByExternalID("accountablehq", newAHQID)
	require.NoError(t, err)
	assert.Equal(t, "ET-0500", saved.ReferenceID, "native reference must not change on push")
	assert.Equal(t, "local-task-1", saved.ID, "native ID must not change on push")
}

// ---------------------------------------------------------------------------
// Remote update merges onto the same native entity
// ---------------------------------------------------------------------------

func TestAccountableHQRoundTrip_RemoteUpdateMerges(t *testing.T) {
	t.Parallel()

	client := newFakeAHQClient()
	client.controls = []accountablehq.AHQControl{
		{ID: "ahq-ctrl-1", Name: "Access Control", Status: "implemented", Framework: "SOC2", UpdatedAt: time.Now()},
	}
	client.tasks = []accountablehq.AHQEvidenceTask{
		{ID: "ahq-task-1", Title: "GitHub Access Review", Status: "pending", UpdatedAt: time.Now()},
	}

	orch, store := newAHQOrchestrator(t, client)

	first, err := orch.SyncProvider(context.Background(), "accountablehq", time.Time{})
	require.NoError(t, err)
	assert.Equal(t, 2, first.PullCount)

	beforeControl, err := store.GetControlByExternalID("accountablehq", "ahq-ctrl-1")
	require.NoError(t, err)
	beforeTask, err := store.GetEvidenceTaskByExternalID("accountablehq", "ahq-task-1")
	require.NoError(t, err)

	// Simulate a remote-side edit: same AHQ id, changed content.
	client.controls[0].Status = "remediation_in_progress"
	client.controls[0].UpdatedAt = time.Now().Add(time.Minute)
	client.tasks[0].Status = "completed"
	client.tasks[0].UpdatedAt = time.Now().Add(time.Minute)

	second, err := orch.SyncProvider(context.Background(), "accountablehq", time.Time{})
	require.NoError(t, err)
	require.Empty(t, second.Errors)
	assert.Equal(t, 2, second.PullCount, "the remote edits must be pulled")

	afterControl, err := store.GetControlByExternalID("accountablehq", "ahq-ctrl-1")
	require.NoError(t, err)
	assert.Equal(t, beforeControl.ID, afterControl.ID, "native ID must be unchanged across the update")
	assert.Equal(t, beforeControl.ReferenceID, afterControl.ReferenceID, "native reference must be unchanged across the update")
	assert.Equal(t, "remediation_in_progress", afterControl.Status)

	afterTask, err := store.GetEvidenceTaskByExternalID("accountablehq", "ahq-task-1")
	require.NoError(t, err)
	assert.Equal(t, beforeTask.ID, afterTask.ID, "native ID must be unchanged across the update")
	assert.Equal(t, beforeTask.ReferenceID, afterTask.ReferenceID, "native reference must be unchanged across the update")
	assert.Equal(t, "completed", afterTask.Status)

	allControls, err := store.GetAllControls()
	require.NoError(t, err)
	assert.Len(t, allControls, 1, "the update must merge onto the same control, not create a second one")

	allTasks, err := store.GetAllEvidenceTasks()
	require.NoError(t, err)
	assert.Len(t, allTasks, 1, "the update must merge onto the same evidence task, not create a second one")
}
