// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package accountablehq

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

// --- Stub Client ---

type stubAHQClient struct {
	policies  []AHQPolicy
	connErr   error
	listErr   error
	getErr    error
	createErr error
	updateErr error
	deleteErr error
	created   []AHQPolicy
	updated   map[string]*AHQPolicy
	deleted   []string

	evidenceTasks []AHQEvidenceTask
	listTasksErr  error
	getTaskErr    error
	createTaskErr error
	updateTaskErr error
	deleteTaskErr error
	createdTasks  []AHQEvidenceTask
	updatedTasks  map[string]*AHQEvidenceTask
	deletedTasks  []string

	controls         []AHQControl
	listControlsErr  error
	getControlErr    error
	createControlErr error
	updateControlErr error
	deleteControlErr error
	createdControls  []AHQControl
	updatedControls  map[string]*AHQControl
	deletedControls  []string
}

func newStubClient() *stubAHQClient {
	return &stubAHQClient{
		updated:         make(map[string]*AHQPolicy),
		updatedTasks:    make(map[string]*AHQEvidenceTask),
		updatedControls: make(map[string]*AHQControl),
	}
}

func (c *stubAHQClient) TestConnection(ctx context.Context) error { return c.connErr }

func (c *stubAHQClient) ListPolicies(ctx context.Context, page, pageSize int) ([]AHQPolicy, int, error) {
	if c.listErr != nil {
		return nil, 0, c.listErr
	}
	total := len(c.policies)
	if pageSize <= 0 {
		return c.policies, total, nil
	}
	start := page * pageSize
	if start >= total {
		return nil, total, nil
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	return c.policies[start:end], total, nil
}

func (c *stubAHQClient) GetPolicy(ctx context.Context, id string) (*AHQPolicy, error) {
	if c.getErr != nil {
		return nil, c.getErr
	}
	for _, p := range c.policies {
		if p.ID == id {
			return &p, nil
		}
	}
	return nil, fmt.Errorf("policy not found: %s", id)
}

func (c *stubAHQClient) CreatePolicy(ctx context.Context, policy *AHQPolicy) (string, error) {
	if c.createErr != nil {
		return "", c.createErr
	}
	id := fmt.Sprintf("ahq-new-%d", len(c.created)+1)
	c.created = append(c.created, *policy)
	return id, nil
}

func (c *stubAHQClient) UpdatePolicy(ctx context.Context, id string, policy *AHQPolicy) error {
	if c.updateErr != nil {
		return c.updateErr
	}
	c.updated[id] = policy
	return nil
}

func (c *stubAHQClient) DeletePolicy(ctx context.Context, id string) error {
	if c.deleteErr != nil {
		return c.deleteErr
	}
	c.deleted = append(c.deleted, id)
	return nil
}

func (c *stubAHQClient) ListEvidenceTasks(ctx context.Context, page, pageSize int) ([]AHQEvidenceTask, int, error) {
	if c.listTasksErr != nil {
		return nil, 0, c.listTasksErr
	}
	total := len(c.evidenceTasks)
	if pageSize <= 0 {
		return c.evidenceTasks, total, nil
	}
	start := page * pageSize
	if start >= total {
		return nil, total, nil
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	return c.evidenceTasks[start:end], total, nil
}

func (c *stubAHQClient) GetEvidenceTask(ctx context.Context, id string) (*AHQEvidenceTask, error) {
	if c.getTaskErr != nil {
		return nil, c.getTaskErr
	}
	for _, t := range c.evidenceTasks {
		if t.ID == id {
			return &t, nil
		}
	}
	return nil, fmt.Errorf("evidence task not found: %s", id)
}

func (c *stubAHQClient) CreateEvidenceTask(ctx context.Context, task *AHQEvidenceTask) (string, error) {
	if c.createTaskErr != nil {
		return "", c.createTaskErr
	}
	id := fmt.Sprintf("ahq-task-new-%d", len(c.createdTasks)+1)
	c.createdTasks = append(c.createdTasks, *task)
	return id, nil
}

func (c *stubAHQClient) UpdateEvidenceTask(ctx context.Context, id string, task *AHQEvidenceTask) error {
	if c.updateTaskErr != nil {
		return c.updateTaskErr
	}
	c.updatedTasks[id] = task
	return nil
}

func (c *stubAHQClient) DeleteEvidenceTask(ctx context.Context, id string) error {
	if c.deleteTaskErr != nil {
		return c.deleteTaskErr
	}
	c.deletedTasks = append(c.deletedTasks, id)
	return nil
}

func (c *stubAHQClient) Patch(_ context.Context, _, _ string, _ map[string]any) error {
	return nil
}

func (c *stubAHQClient) Record(_ context.Context, _, _ string) (map[string]any, error) {
	return map[string]any{}, nil
}

func (c *stubAHQClient) Replace(_ context.Context, _, _ string, _ map[string]any) error {
	return nil
}

func (c *stubAHQClient) ListControls(ctx context.Context, page, pageSize int) ([]AHQControl, int, error) {
	if c.listControlsErr != nil {
		return nil, 0, c.listControlsErr
	}
	total := len(c.controls)
	if pageSize <= 0 {
		return c.controls, total, nil
	}
	start := page * pageSize
	if start >= total {
		return nil, total, nil
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	return c.controls[start:end], total, nil
}

func (c *stubAHQClient) GetControl(ctx context.Context, id string) (*AHQControl, error) {
	if c.getControlErr != nil {
		return nil, c.getControlErr
	}
	for _, ctrl := range c.controls {
		if ctrl.ID == id {
			return &ctrl, nil
		}
	}
	return nil, fmt.Errorf("control not found: %s", id)
}

func (c *stubAHQClient) CreateControl(ctx context.Context, control *AHQControl) (string, error) {
	if c.createControlErr != nil {
		return "", c.createControlErr
	}
	id := fmt.Sprintf("ahq-control-new-%d", len(c.createdControls)+1)
	c.createdControls = append(c.createdControls, *control)
	return id, nil
}

func (c *stubAHQClient) UpdateControl(ctx context.Context, id string, control *AHQControl) error {
	if c.updateControlErr != nil {
		return c.updateControlErr
	}
	c.updatedControls[id] = control
	return nil
}

func (c *stubAHQClient) DeleteControl(ctx context.Context, id string) error {
	if c.deleteControlErr != nil {
		return c.deleteControlErr
	}
	c.deletedControls = append(c.deletedControls, id)
	return nil
}

// --- Tests ---

func TestAccountableHQ_Name(t *testing.T) {
	t.Parallel()
	p := NewAccountableHQSyncProvider(newStubClient(), testhelpers.NewStubLogger())
	assert.Equal(t, "accountablehq", p.Name())
}

func TestAccountableHQ_TestConnection(t *testing.T) {
	t.Parallel()
	t.Run("success", func(t *testing.T) {
		p := NewAccountableHQSyncProvider(newStubClient(), testhelpers.NewStubLogger())
		assert.NoError(t, p.TestConnection(context.Background()))
	})
	t.Run("failure", func(t *testing.T) {
		c := newStubClient()
		c.connErr = fmt.Errorf("unauthorized")
		p := NewAccountableHQSyncProvider(c, testhelpers.NewStubLogger())
		assert.Error(t, p.TestConnection(context.Background()))
	})
}

func TestAccountableHQ_ListPolicies(t *testing.T) {
	t.Parallel()
	c := newStubClient()
	c.policies = []AHQPolicy{
		{ID: "ahq-1", Title: "Access Control", Content: "Policy text", Status: "active", Version: 3},
		{ID: "ahq-2", Title: "Data Protection", Content: "Another policy", Status: "draft", Version: 1},
	}
	p := NewAccountableHQSyncProvider(c, testhelpers.NewStubLogger())

	policies, total, err := p.ListPolicies(context.Background(), interfaces.ListOptions{})
	require.NoError(t, err)
	assert.Equal(t, 2, total)
	assert.Len(t, policies, 2)
	assert.Equal(t, "Access Control", policies[0].Name)
	assert.Equal(t, "ahq-1", policies[0].ExternalIDs["accountablehq"])
	assert.NotNil(t, policies[0].SyncMetadata)
}

func TestAccountableHQ_ListPolicies_Pagination(t *testing.T) {
	t.Parallel()
	c := newStubClient()
	for i := 0; i < 5; i++ {
		c.policies = append(c.policies, AHQPolicy{ID: fmt.Sprintf("ahq-%d", i), Title: fmt.Sprintf("Policy %d", i)})
	}
	p := NewAccountableHQSyncProvider(c, testhelpers.NewStubLogger())

	policies, total, err := p.ListPolicies(context.Background(), interfaces.ListOptions{Page: 0, PageSize: 2})
	require.NoError(t, err)
	assert.Equal(t, 5, total)
	assert.Len(t, policies, 2)
}

func TestAccountableHQ_ListPolicies_Error(t *testing.T) {
	t.Parallel()
	c := newStubClient()
	c.listErr = fmt.Errorf("rate limited")
	p := NewAccountableHQSyncProvider(c, testhelpers.NewStubLogger())

	_, _, err := p.ListPolicies(context.Background(), interfaces.ListOptions{})
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "rate limited")
}

func TestAccountableHQ_GetPolicy(t *testing.T) {
	t.Parallel()
	c := newStubClient()
	c.policies = []AHQPolicy{{ID: "ahq-1", Title: "Test Policy", Content: "Content", Version: 2}}
	p := NewAccountableHQSyncProvider(c, testhelpers.NewStubLogger())

	policy, err := p.GetPolicy(context.Background(), "ahq-1")
	require.NoError(t, err)
	assert.Equal(t, "ahq-1", policy.ID)
	assert.Equal(t, "Test Policy", policy.Name)
	assert.Equal(t, "ahq-1", policy.ExternalIDs["accountablehq"])
}

func TestAccountableHQ_GetPolicy_NotFound(t *testing.T) {
	t.Parallel()
	p := NewAccountableHQSyncProvider(newStubClient(), testhelpers.NewStubLogger())
	_, err := p.GetPolicy(context.Background(), "nonexistent")
	assert.Error(t, err)
}

func TestAccountableHQ_PushPolicy_Create(t *testing.T) {
	t.Parallel()
	c := newStubClient()
	p := NewAccountableHQSyncProvider(c, testhelpers.NewStubLogger())

	policy := &domain.Policy{ID: "POL-001", Name: "New Policy", Content: "# New Policy"}
	err := p.PushPolicy(context.Background(), policy)
	require.NoError(t, err)
	assert.Len(t, c.created, 1)
	assert.Equal(t, "ahq-new-1", policy.ExternalIDs["accountablehq"])
}

func TestAccountableHQ_PushPolicy_Update(t *testing.T) {
	t.Parallel()
	c := newStubClient()
	p := NewAccountableHQSyncProvider(c, testhelpers.NewStubLogger())

	policy := &domain.Policy{
		ID:          "POL-001",
		Name:        "Updated Policy",
		Content:     "# Updated",
		ExternalIDs: map[string]string{"accountablehq": "ahq-existing"},
	}
	err := p.PushPolicy(context.Background(), policy)
	require.NoError(t, err)
	assert.Contains(t, c.updated, "ahq-existing")
}

func TestAccountableHQ_PushPolicy_CreateError(t *testing.T) {
	t.Parallel()
	c := newStubClient()
	c.createErr = fmt.Errorf("quota exceeded")
	p := NewAccountableHQSyncProvider(c, testhelpers.NewStubLogger())

	err := p.PushPolicy(context.Background(), &domain.Policy{Name: "Test"})
	assert.Error(t, err)
}

func TestAccountableHQ_PushPolicy_UpdateError(t *testing.T) {
	t.Parallel()
	c := newStubClient()
	c.updateErr = fmt.Errorf("forbidden")
	p := NewAccountableHQSyncProvider(c, testhelpers.NewStubLogger())

	err := p.PushPolicy(context.Background(), &domain.Policy{ExternalIDs: map[string]string{"accountablehq": "ahq-1"}})
	assert.Error(t, err)
}

func TestAccountableHQ_DeletePolicy(t *testing.T) {
	t.Parallel()
	c := newStubClient()
	p := NewAccountableHQSyncProvider(c, testhelpers.NewStubLogger())

	err := p.DeletePolicy(context.Background(), "ahq-delete-me")
	require.NoError(t, err)
	assert.Contains(t, c.deleted, "ahq-delete-me")
}

func TestAccountableHQ_DetectChanges(t *testing.T) {
	t.Parallel()
	now := time.Now()
	c := newStubClient()
	c.policies = []AHQPolicy{
		{ID: "ahq-1", Title: "Changed", Version: 5, UpdatedAt: now},
		{ID: "ahq-2", Title: "Old", Version: 1, UpdatedAt: now.Add(-2 * time.Hour)},
	}
	p := NewAccountableHQSyncProvider(c, testhelpers.NewStubLogger())

	changes, err := p.DetectChanges(context.Background(), now.Add(-1*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, "accountablehq", changes.Provider)
	assert.Len(t, changes.Changes, 1)
	assert.Equal(t, "ahq-1", changes.Changes[0].EntityID)
}

func TestAccountableHQ_DetectChanges_Error(t *testing.T) {
	t.Parallel()
	c := newStubClient()
	c.listErr = fmt.Errorf("timeout")
	p := NewAccountableHQSyncProvider(c, testhelpers.NewStubLogger())

	_, err := p.DetectChanges(context.Background(), time.Now())
	assert.Error(t, err)
}

func TestAccountableHQ_ListControls(t *testing.T) {
	t.Parallel()
	c := newStubClient()
	c.controls = []AHQControl{
		{ID: "ahq-ctrl-1", Name: "Access Control", Description: "Restrict access", Status: "implemented", Framework: "SOC2"},
		{ID: "ahq-ctrl-2", Name: "Data Protection", Description: "Protect data", Status: "not_applicable", Framework: "SOC2"},
	}
	p := NewAccountableHQSyncProvider(c, testhelpers.NewStubLogger())

	controls, total, err := p.ListControls(context.Background(), interfaces.ListOptions{})
	require.NoError(t, err)
	assert.Equal(t, 2, total)
	assert.Len(t, controls, 2)
	assert.Equal(t, "Access Control", controls[0].Name)
	assert.Equal(t, "ahq-ctrl-1", controls[0].ExternalIDs["accountablehq"])
	assert.Empty(t, controls[0].ReferenceID) // native ReferenceID is allocated only by NativeIdentity
	assert.NotNil(t, controls[0].SyncMetadata)
}

func TestAccountableHQ_GetControl(t *testing.T) {
	t.Parallel()
	c := newStubClient()
	c.controls = []AHQControl{{ID: "ahq-ctrl-1", Name: "Access Control"}}
	p := NewAccountableHQSyncProvider(c, testhelpers.NewStubLogger())

	ctrl, err := p.GetControl(context.Background(), "ahq-ctrl-1")
	require.NoError(t, err)
	assert.Equal(t, "ahq-ctrl-1", ctrl.ID)
	assert.Equal(t, "Access Control", ctrl.Name)
	assert.Equal(t, "ahq-ctrl-1", ctrl.ExternalIDs["accountablehq"])
}

func TestAccountableHQ_GetControl_NotFound(t *testing.T) {
	t.Parallel()
	p := NewAccountableHQSyncProvider(newStubClient(), testhelpers.NewStubLogger())
	_, err := p.GetControl(context.Background(), "nonexistent")
	assert.Error(t, err)
}

func TestAccountableHQ_PushControl_Create(t *testing.T) {
	t.Parallel()
	c := newStubClient()
	p := NewAccountableHQSyncProvider(c, testhelpers.NewStubLogger())

	ctrl := &domain.Control{ID: "CC-01", Name: "New Control"}
	err := p.PushControl(context.Background(), ctrl)
	require.NoError(t, err)
	assert.Len(t, c.createdControls, 1)
	assert.Equal(t, "ahq-control-new-1", ctrl.ExternalIDs["accountablehq"])
}

func TestAccountableHQ_PushControl_Update(t *testing.T) {
	t.Parallel()
	c := newStubClient()
	p := NewAccountableHQSyncProvider(c, testhelpers.NewStubLogger())

	ctrl := &domain.Control{
		ID:          "CC-01",
		Name:        "Updated Control",
		ExternalIDs: map[string]string{"accountablehq": "ahq-control-existing"},
	}
	err := p.PushControl(context.Background(), ctrl)
	require.NoError(t, err)
	assert.Contains(t, c.updatedControls, "ahq-control-existing")
}

func TestAccountableHQ_DeleteControl(t *testing.T) {
	t.Parallel()
	c := newStubClient()
	p := NewAccountableHQSyncProvider(c, testhelpers.NewStubLogger())

	err := p.DeleteControl(context.Background(), "ahq-control-delete-me")
	require.NoError(t, err)
	assert.Contains(t, c.deletedControls, "ahq-control-delete-me")
}

func TestAccountableHQ_DetectChanges_Controls(t *testing.T) {
	t.Parallel()
	now := time.Now()
	c := newStubClient()
	c.controls = []AHQControl{
		{ID: "ahq-ctrl-1", Name: "Changed", UpdatedAt: now},
		{ID: "ahq-ctrl-2", Name: "Old", UpdatedAt: now.Add(-2 * time.Hour)},
	}
	p := NewAccountableHQSyncProvider(c, testhelpers.NewStubLogger())

	changes, err := p.DetectChanges(context.Background(), now.Add(-1*time.Hour))
	require.NoError(t, err)

	var controlChanges []interfaces.ChangeEntry
	for _, ch := range changes.Changes {
		if ch.EntityType == "control" {
			controlChanges = append(controlChanges, ch)
		}
	}
	require.Len(t, controlChanges, 1)
	assert.Equal(t, "ahq-ctrl-1", controlChanges[0].EntityID)
}

func TestAccountableHQ_Capabilities_Controls(t *testing.T) {
	t.Parallel()
	p := NewAccountableHQSyncProvider(newStubClient(), testhelpers.NewStubLogger())
	assert.True(t, p.Capabilities().SupportsControls)
}

func TestAccountableHQ_Capabilities_EvidenceTasks(t *testing.T) {
	t.Parallel()
	p := NewAccountableHQSyncProvider(newStubClient(), testhelpers.NewStubLogger())
	assert.True(t, p.Capabilities().SupportsEvidenceTasks)
}

func TestAccountableHQ_ListEvidenceTasks(t *testing.T) {
	t.Parallel()
	c := newStubClient()
	c.evidenceTasks = []AHQEvidenceTask{
		{ID: "ahq-task-1", Title: "Access Review", Status: "active"},
		{ID: "ahq-task-2", Title: "Backup Verification", Status: "draft"},
	}
	p := NewAccountableHQSyncProvider(c, testhelpers.NewStubLogger())

	tasks, total, err := p.ListEvidenceTasks(context.Background(), interfaces.ListOptions{})
	require.NoError(t, err)
	assert.Equal(t, 2, total)
	assert.Len(t, tasks, 2)
	assert.Equal(t, "Access Review", tasks[0].Name)
	assert.Equal(t, "ahq-task-1", tasks[0].ExternalIDs["accountablehq"])
	assert.Empty(t, tasks[0].ReferenceID) // native ReferenceID is allocated only by NativeIdentity
	assert.NotNil(t, tasks[0].SyncMetadata)
}

func TestAccountableHQ_GetEvidenceTask(t *testing.T) {
	t.Parallel()
	c := newStubClient()
	c.evidenceTasks = []AHQEvidenceTask{{ID: "ahq-task-1", Title: "Access Review"}}
	p := NewAccountableHQSyncProvider(c, testhelpers.NewStubLogger())

	task, err := p.GetEvidenceTask(context.Background(), "ahq-task-1")
	require.NoError(t, err)
	assert.Equal(t, "ahq-task-1", task.ID)
	assert.Equal(t, "Access Review", task.Name)
	assert.Equal(t, "ahq-task-1", task.ExternalIDs["accountablehq"])
}

func TestAccountableHQ_GetEvidenceTask_NotFound(t *testing.T) {
	t.Parallel()
	p := NewAccountableHQSyncProvider(newStubClient(), testhelpers.NewStubLogger())
	_, err := p.GetEvidenceTask(context.Background(), "nonexistent")
	assert.Error(t, err)
}

func TestAccountableHQ_PushEvidenceTask_Create(t *testing.T) {
	t.Parallel()
	c := newStubClient()
	p := NewAccountableHQSyncProvider(c, testhelpers.NewStubLogger())

	task := &domain.EvidenceTask{ID: "ET-0001", Name: "New Task"}
	err := p.PushEvidenceTask(context.Background(), task)
	require.NoError(t, err)
	assert.Len(t, c.createdTasks, 1)
	assert.Equal(t, "ahq-task-new-1", task.ExternalIDs["accountablehq"])
}

func TestAccountableHQ_PushEvidenceTask_Update(t *testing.T) {
	t.Parallel()
	c := newStubClient()
	p := NewAccountableHQSyncProvider(c, testhelpers.NewStubLogger())

	task := &domain.EvidenceTask{
		ID:          "ET-0001",
		Name:        "Updated Task",
		ExternalIDs: map[string]string{"accountablehq": "ahq-task-existing"},
	}
	err := p.PushEvidenceTask(context.Background(), task)
	require.NoError(t, err)
	assert.Contains(t, c.updatedTasks, "ahq-task-existing")
}

func TestAccountableHQ_DeleteEvidenceTask(t *testing.T) {
	t.Parallel()
	c := newStubClient()
	p := NewAccountableHQSyncProvider(c, testhelpers.NewStubLogger())

	err := p.DeleteEvidenceTask(context.Background(), "ahq-task-delete-me")
	require.NoError(t, err)
	assert.Contains(t, c.deletedTasks, "ahq-task-delete-me")
}

func TestAccountableHQ_DetectChanges_EvidenceTasks(t *testing.T) {
	t.Parallel()
	now := time.Now()
	c := newStubClient()
	c.evidenceTasks = []AHQEvidenceTask{
		{ID: "ahq-task-1", Title: "Changed", UpdatedAt: now},
		{ID: "ahq-task-2", Title: "Old", UpdatedAt: now.Add(-2 * time.Hour)},
	}
	p := NewAccountableHQSyncProvider(c, testhelpers.NewStubLogger())

	changes, err := p.DetectChanges(context.Background(), now.Add(-1*time.Hour))
	require.NoError(t, err)

	var taskChanges []interfaces.ChangeEntry
	for _, ch := range changes.Changes {
		if ch.EntityType == "evidence_task" {
			taskChanges = append(taskChanges, ch)
		}
	}
	require.Len(t, taskChanges, 1)
	assert.Equal(t, "ahq-task-1", taskChanges[0].EntityID)
}

func TestAccountableHQ_RegisterWith(t *testing.T) {
	t.Parallel()
	reg := providers.NewProviderRegistry()
	p := NewAccountableHQSyncProvider(newStubClient(), testhelpers.NewStubLogger())

	require.NoError(t, p.RegisterWith(reg))
	assert.True(t, reg.Has("accountablehq"))

	sp, err := reg.GetSyncProvider("accountablehq")
	require.NoError(t, err)
	assert.Equal(t, "accountablehq", sp.Name())
}

func TestAccountableHQ_CompileTimeInterface(t *testing.T) {
	var _ interfaces.SyncProvider = (*AccountableHQSyncProvider)(nil)
}

func TestConvertToDomain(t *testing.T) {
	t.Parallel()
	ap := AHQPolicy{
		ID:        "ahq-99",
		Title:     "Test Policy",
		Content:   "# Test",
		Status:    "active",
		Version:   7,
		Category:  "Security",
		CreatedAt: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
		UpdatedAt: time.Date(2026, 3, 18, 0, 0, 0, 0, time.UTC),
	}
	pol := convertToDomain(ap)
	assert.Equal(t, "ahq-99", pol.ID)
	assert.Equal(t, "Test Policy", pol.Name)
	assert.Equal(t, "active", pol.Status)
	assert.Equal(t, "Security", pol.Category)
	assert.Equal(t, "ahq-99", pol.ExternalIDs["accountablehq"])
	// convertToDomain initializes SyncMetadata with LastSyncTime but not ContentHash.
	// ContentHash is set separately by setContentHash after conversion.
	assert.NotNil(t, pol.SyncMetadata)
	assert.NotNil(t, pol.SyncMetadata.LastSyncTime["accountablehq"])
}

func TestConvertFromDomain(t *testing.T) {
	t.Parallel()
	pol := &domain.Policy{Name: "My Policy", Content: "# Content", Status: "draft", Category: "Compliance"}
	ahq := convertFromDomain(pol)
	assert.Equal(t, "My Policy", ahq.Title)
	assert.Equal(t, "# Content", ahq.Content)
	assert.Equal(t, "draft", ahq.Status)
	assert.Equal(t, "Compliance", ahq.Category)
}

func TestListPolicies_SetsContentHash(t *testing.T) {
	t.Parallel()
	stub := &stubAHQClient{
		policies: []AHQPolicy{
			{ID: "p1", Title: "Policy One", Content: "Content A", Version: 1,
				CreatedAt: time.Now(), UpdatedAt: time.Now()},
		},
	}
	log := testhelpers.NewStubLogger()
	p := NewAccountableHQSyncProvider(stub, log)

	policies, _, err := p.ListPolicies(context.Background(), interfaces.ListOptions{PageSize: 10})
	require.NoError(t, err)
	require.Len(t, policies, 1)

	// ContentHash should be a 64-char SHA-256 hex from domain.ComputeContentHash
	hash := policies[0].SyncMetadata.ContentHash["accountablehq"]
	assert.NotEmpty(t, hash, "ContentHash should be set")
	assert.Len(t, hash, 64, "ContentHash should be SHA-256 hex (64 chars)")

	// Determinism: same input should produce same hash
	policies2, _, _ := p.ListPolicies(context.Background(), interfaces.ListOptions{PageSize: 10})
	assert.Equal(t, hash, policies2[0].SyncMetadata.ContentHash["accountablehq"],
		"ContentHash should be deterministic")
}

func TestDetectChanges_UsesContentHash(t *testing.T) {
	t.Parallel()
	now := time.Now()
	stub := &stubAHQClient{
		policies: []AHQPolicy{
			{ID: "p1", Title: "Changed Policy", Content: "New content", Version: 2,
				UpdatedAt: now, CreatedAt: now.Add(-time.Hour)},
		},
	}
	log := testhelpers.NewStubLogger()
	p := NewAccountableHQSyncProvider(stub, log)

	changes, err := p.DetectChanges(context.Background(), now.Add(-time.Minute))
	require.NoError(t, err)
	require.Len(t, changes.Changes, 1)

	// Hash should be a proper SHA-256 hex, not the old "v2" format
	assert.Len(t, changes.Changes[0].Hash, 64, "ChangeEntry.Hash should be SHA-256 hex")
	assert.NotEqual(t, "2", changes.Changes[0].Hash, "Hash should not be plain version number")
}

func TestResolveConflict_AllStrategies(t *testing.T) {
	t.Parallel()
	log := testhelpers.NewStubLogger()
	p := NewAccountableHQSyncProvider(&stubAHQClient{}, log)

	conflict := interfaces.Conflict{
		EntityType: "policy",
		EntityID:   "POL-0001",
		Provider:   "accountablehq",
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

func TestResolveConflict_RejectsUnsupportedEntityType(t *testing.T) {
	t.Parallel()
	log := testhelpers.NewStubLogger()
	p := NewAccountableHQSyncProvider(&stubAHQClient{}, log)

	conflict := interfaces.Conflict{EntityType: "widget", EntityID: "W1"}
	err := p.ResolveConflict(context.Background(), conflict, interfaces.ConflictResolutionLocalWins)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "only policy, control, and evidence_task conflicts")
}

func TestAuditLog_RecordsEntries(t *testing.T) {
	t.Parallel()
	stub := newStubClient()
	log := testhelpers.NewStubLogger()
	p := NewAccountableHQSyncProvider(stub, log)

	// PushPolicy should record an audit entry
	pol := &domain.Policy{ID: "POL-0001", Name: "Test"}
	require.NoError(t, p.PushPolicy(context.Background(), pol))

	entries := p.AuditLog()
	require.Len(t, entries, 1)
	assert.Equal(t, "exported", entries[0].Action)
	assert.Equal(t, "outbound", entries[0].Direction)
	assert.Equal(t, "POL-0001", entries[0].PolicyID)

	// ClearAuditLog resets
	p.ClearAuditLog()
	assert.Empty(t, p.AuditLog())
}

// A server that mints a fresh ID on every page cannot be followed forever:
// listAll stops at maxListPages and reports the listing as incomplete.
func TestListAllStopsAtTheCeiling(t *testing.T) {
	t.Parallel()
	type thing struct{ ID string }
	calls := 0
	fetch := func(_ context.Context, page, _ int) ([]thing, int, error) {
		calls++
		if calls > 2*(maxListPages+1) {
			return nil, 0, fmt.Errorf("runaway stub")
		}
		return []thing{{ID: fmt.Sprintf("thing-%d", page)}}, 0, nil
	}
	all, complete, err := listAll(t.Context(), "things", fetch, func(th thing) string { return th.ID })
	require.ErrorIs(t, err, interfaces.ErrListIncomplete)
	assert.False(t, complete)
	assert.Nil(t, all)
	assert.Equal(t, maxListPages, calls)
	assert.ErrorContains(t, err, fmt.Sprint(maxListPages))
}
