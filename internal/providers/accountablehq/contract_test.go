// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package accountablehq

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/interfaces"
	"github.com/grctool/grctool/internal/testhelpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ---------------------------------------------------------------------------
// Contract tests: verify AccountableHQSyncProvider satisfies DataProvider
// contract with a real HTTP client backed by httptest.
// ---------------------------------------------------------------------------

func newContractSetup(t *testing.T) (*AccountableHQSyncProvider, *httptest.Server) {
	t.Helper()

	mux := http.NewServeMux()

	// List policies
	mux.HandleFunc("/api/v1/policies", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			// POST for create
			if r.Method == "POST" {
				w.WriteHeader(http.StatusCreated)
				assert.NoError(t, json.NewEncoder(w).Encode(map[string]interface{}{
					"data": map[string]string{"id": "ahq-created"},
				}))
				return
			}
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		assert.NoError(t, json.NewEncoder(w).Encode(apiResponse{
			Data: json.RawMessage(`[
				{"id":"ahq-1","title":"Contract Policy","content":"# Contract","status":"active","version":1,"created_at":"2025-01-01T00:00:00Z","updated_at":"2026-03-01T00:00:00Z"},
				{"id":"ahq-2","title":"Second Policy","content":"# Second","status":"draft","version":2,"created_at":"2025-06-01T00:00:00Z","updated_at":"2026-02-01T00:00:00Z"}
			]`),
			Meta: &apiMeta{Page: 1, PerPage: 25, Total: 2},
		}))
	})

	// Get/Update/Delete single policy
	mux.HandleFunc("/api/v1/policies/ahq-1", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "GET":
			assert.NoError(t, json.NewEncoder(w).Encode(AHQPolicy{
				ID: "ahq-1", Title: "Contract Policy", Content: "# Contract", Status: "active", Version: 1,
				CreatedAt: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
				UpdatedAt: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC),
			}))
		case "PUT":
			w.WriteHeader(http.StatusOK)
		case "DELETE":
			w.WriteHeader(http.StatusNoContent)
		}
	})

	mux.HandleFunc("/api/v1/policies/nonexistent", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})

	// List/create controls
	mux.HandleFunc("/api/v1/controls", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			w.WriteHeader(http.StatusCreated)
			assert.NoError(t, json.NewEncoder(w).Encode(map[string]interface{}{
				"data": map[string]string{"id": "ahq-control-created"},
			}))
			return
		}
		assert.NoError(t, json.NewEncoder(w).Encode(apiResponse{
			Data: json.RawMessage(`[
				{"id":"ahq-ctrl-1","name":"Contract Control","description":"Restrict access","status":"implemented","framework":"SOC2","created_at":"2025-01-01T00:00:00Z","updated_at":"2026-03-01T00:00:00Z"},
				{"id":"ahq-ctrl-2","name":"Second Control","description":"Encrypt data","status":"implemented","framework":"SOC2","created_at":"2025-06-01T00:00:00Z","updated_at":"2026-02-01T00:00:00Z"}
			]`),
			Meta: &apiMeta{Page: 1, PerPage: 25, Total: 2},
		}))
	})

	// Get/Update/Delete single control
	mux.HandleFunc("/api/v1/controls/ahq-ctrl-1", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "GET":
			assert.NoError(t, json.NewEncoder(w).Encode(AHQControl{
				ID: "ahq-ctrl-1", Name: "Contract Control", Description: "Restrict access", Status: "implemented", Framework: "SOC2",
				CreatedAt: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
				UpdatedAt: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC),
			}))
		case "PUT":
			w.WriteHeader(http.StatusOK)
		case "DELETE":
			w.WriteHeader(http.StatusNoContent)
		}
	})

	mux.HandleFunc("/api/v1/controls/nonexistent", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})

	// List/create evidence tasks
	mux.HandleFunc("/api/v1/evidence_tasks", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			w.WriteHeader(http.StatusCreated)
			assert.NoError(t, json.NewEncoder(w).Encode(map[string]interface{}{
				"data": map[string]string{"id": "ahq-task-created"},
			}))
			return
		}
		assert.NoError(t, json.NewEncoder(w).Encode(apiResponse{
			Data: json.RawMessage(`[
				{"id":"ahq-task-1","title":"Contract Task","status":"active","created_at":"2025-01-01T00:00:00Z","updated_at":"2026-01-15T00:00:00Z"},
				{"id":"ahq-task-2","title":"Second Task","status":"draft","created_at":"2025-06-01T00:00:00Z","updated_at":"2025-12-01T00:00:00Z"}
			]`),
			Meta: &apiMeta{Page: 1, PerPage: 25, Total: 2},
		}))
	})

	// Get/Update/Delete single evidence task
	mux.HandleFunc("/api/v1/evidence_tasks/ahq-task-1", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "GET":
			assert.NoError(t, json.NewEncoder(w).Encode(AHQEvidenceTask{
				ID: "ahq-task-1", Title: "Contract Task", Status: "active",
				CreatedAt: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
				UpdatedAt: time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC),
			}))
		case "PUT":
			w.WriteHeader(http.StatusOK)
		case "DELETE":
			w.WriteHeader(http.StatusNoContent)
		}
	})

	mux.HandleFunc("/api/v1/evidence_tasks/nonexistent", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})

	server := httptest.NewServer(mux)

	client := NewHTTPClient(HTTPClientConfig{BaseURL: server.URL, APIKey: "contract-key"})
	provider := NewAccountableHQSyncProvider(client, testhelpers.NewStubLogger())

	return provider, server
}

// --- DataProvider contract ---

func TestContract_Name(t *testing.T) {
	t.Parallel()
	p, s := newContractSetup(t)
	defer s.Close()
	assert.NotEmpty(t, p.Name())
}

func TestContract_TestConnection(t *testing.T) {
	t.Parallel()
	p, s := newContractSetup(t)
	defer s.Close()
	assert.NoError(t, p.TestConnection(context.Background()))
}

func TestContract_ListPolicies_ReturnsResults(t *testing.T) {
	t.Parallel()
	p, s := newContractSetup(t)
	defer s.Close()

	policies, count, err := p.ListPolicies(context.Background(), interfaces.ListOptions{})
	require.NoError(t, err)
	assert.Greater(t, count, 0)
	assert.NotEmpty(t, policies)
	assert.NotEmpty(t, policies[0].ExternalIDs["accountablehq"])
}

func TestContract_ListPolicies_Pagination(t *testing.T) {
	t.Parallel()
	p, s := newContractSetup(t)
	defer s.Close()

	policies, _, err := p.ListPolicies(context.Background(), interfaces.ListOptions{PageSize: 1})
	require.NoError(t, err)
	// Server returns all (pagination is server-side), but provider requests per_page=1
	assert.NotEmpty(t, policies)
}

func TestContract_GetPolicy_Exists(t *testing.T) {
	t.Parallel()
	p, s := newContractSetup(t)
	defer s.Close()

	policy, err := p.GetPolicy(context.Background(), "ahq-1")
	require.NoError(t, err)
	assert.Equal(t, "ahq-1", policy.ID)
	assert.Equal(t, "Contract Policy", policy.Name)
	assert.NotEmpty(t, policy.Content)
	assert.Equal(t, "ahq-1", policy.ExternalIDs["accountablehq"])
}

func TestContract_GetPolicy_NotFound(t *testing.T) {
	t.Parallel()
	p, s := newContractSetup(t)
	defer s.Close()

	_, err := p.GetPolicy(context.Background(), "nonexistent")
	assert.Error(t, err)
}

func TestContract_ListControls_ReturnsResults(t *testing.T) {
	t.Parallel()
	p, s := newContractSetup(t)
	defer s.Close()

	controls, count, err := p.ListControls(context.Background(), interfaces.ListOptions{})
	require.NoError(t, err)
	assert.Greater(t, count, 0)
	assert.NotEmpty(t, controls)
	assert.Equal(t, "ahq-ctrl-1", controls[0].ExternalIDs["accountablehq"])
	assert.Empty(t, controls[0].ReferenceID)
	assert.NotEmpty(t, controls[0].SyncMetadata.ContentHash["accountablehq"])
}

func TestContract_GetControl_Exists(t *testing.T) {
	t.Parallel()
	p, s := newContractSetup(t)
	defer s.Close()

	ctrl, err := p.GetControl(context.Background(), "ahq-ctrl-1")
	require.NoError(t, err)
	assert.Equal(t, "ahq-ctrl-1", ctrl.ID)
	assert.Equal(t, "Contract Control", ctrl.Name)
	assert.Equal(t, "ahq-ctrl-1", ctrl.ExternalIDs["accountablehq"])
	assert.Empty(t, ctrl.ReferenceID)
	assert.NotEmpty(t, ctrl.SyncMetadata.ContentHash["accountablehq"])
}

func TestContract_GetControl_NotFound(t *testing.T) {
	t.Parallel()
	p, s := newContractSetup(t)
	defer s.Close()

	_, err := p.GetControl(context.Background(), "nonexistent")
	assert.Error(t, err)
}

func TestContract_PushControl_Create(t *testing.T) {
	t.Parallel()
	p, s := newContractSetup(t)
	defer s.Close()

	ctrl := makeDomainControl("New Control")
	err := p.PushControl(context.Background(), &ctrl)
	require.NoError(t, err)
	assert.Equal(t, "ahq-control-created", ctrl.ExternalIDs["accountablehq"])
}

func TestContract_PushControl_Update(t *testing.T) {
	t.Parallel()
	p, s := newContractSetup(t)
	defer s.Close()

	ctrl := makeDomainControlWithExt("Updated Control", "ahq-ctrl-1")
	err := p.PushControl(context.Background(), &ctrl)
	assert.NoError(t, err)
}

func TestContract_DeleteControl(t *testing.T) {
	t.Parallel()
	p, s := newContractSetup(t)
	defer s.Close()

	err := p.DeleteControl(context.Background(), "ahq-ctrl-1")
	assert.NoError(t, err)
}

func TestContract_DetectChanges_Controls(t *testing.T) {
	t.Parallel()
	p, s := newContractSetup(t)
	defer s.Close()

	since := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	changes, err := p.DetectChanges(context.Background(), since)
	require.NoError(t, err)

	var controlChanges []interfaces.ChangeEntry
	for _, c := range changes.Changes {
		if c.EntityType == "control" {
			controlChanges = append(controlChanges, c)
		}
	}
	// ahq-ctrl-1 updated 2026-03-01 (after since), ahq-ctrl-2 updated 2026-02-01 (after since)
	require.Len(t, controlChanges, 2)
}

func TestContract_ResolveConflict_Control(t *testing.T) {
	t.Parallel()
	p, s := newContractSetup(t)
	defer s.Close()

	conflict := interfaces.Conflict{
		EntityType: "control",
		EntityID:   "CC-01",
		Provider:   "accountablehq",
		LocalHash:  "abc",
		RemoteHash: "def",
		DetectedAt: time.Now(),
	}

	for _, strategy := range []interfaces.ConflictResolution{
		interfaces.ConflictResolutionLocalWins,
		interfaces.ConflictResolutionRemoteWins,
		interfaces.ConflictResolutionNewestWins,
		interfaces.ConflictResolutionManual,
	} {
		p.ClearAuditLog()
		err := p.ResolveConflict(context.Background(), conflict, strategy)
		assert.NoError(t, err, "ResolveConflict(%s) should succeed", strategy)
		assert.NotEmpty(t, p.AuditLog(), "ResolveConflict(%s) should record an audit entry", strategy)
	}
}

func TestContract_ListEvidenceTasks_ReturnsResults(t *testing.T) {
	t.Parallel()
	p, s := newContractSetup(t)
	defer s.Close()

	tasks, count, err := p.ListEvidenceTasks(context.Background(), interfaces.ListOptions{})
	require.NoError(t, err)
	assert.Greater(t, count, 0)
	assert.NotEmpty(t, tasks)
	assert.Equal(t, "ahq-task-1", tasks[0].ExternalIDs["accountablehq"])
	assert.Empty(t, tasks[0].ReferenceID)
	assert.NotEmpty(t, tasks[0].SyncMetadata.ContentHash["accountablehq"])
}

func TestContract_GetEvidenceTask_Exists(t *testing.T) {
	t.Parallel()
	p, s := newContractSetup(t)
	defer s.Close()

	task, err := p.GetEvidenceTask(context.Background(), "ahq-task-1")
	require.NoError(t, err)
	assert.Equal(t, "ahq-task-1", task.ID)
	assert.Equal(t, "Contract Task", task.Name)
	assert.Equal(t, "ahq-task-1", task.ExternalIDs["accountablehq"])
	assert.Empty(t, task.ReferenceID)
	assert.NotEmpty(t, task.SyncMetadata.ContentHash["accountablehq"])
}

func TestContract_GetEvidenceTask_NotFound(t *testing.T) {
	t.Parallel()
	p, s := newContractSetup(t)
	defer s.Close()

	_, err := p.GetEvidenceTask(context.Background(), "nonexistent")
	assert.Error(t, err)
}

func TestContract_PushEvidenceTask_Create(t *testing.T) {
	t.Parallel()
	p, s := newContractSetup(t)
	defer s.Close()

	task := makeDomainEvidenceTask("New Task")
	err := p.PushEvidenceTask(context.Background(), &task)
	require.NoError(t, err)
	assert.Equal(t, "ahq-task-created", task.ExternalIDs["accountablehq"])
}

func TestContract_PushEvidenceTask_Update(t *testing.T) {
	t.Parallel()
	p, s := newContractSetup(t)
	defer s.Close()

	task := makeDomainEvidenceTaskWithExt("Updated Task", "ahq-task-1")
	err := p.PushEvidenceTask(context.Background(), &task)
	assert.NoError(t, err)
}

func TestContract_DeleteEvidenceTask(t *testing.T) {
	t.Parallel()
	p, s := newContractSetup(t)
	defer s.Close()

	err := p.DeleteEvidenceTask(context.Background(), "ahq-task-1")
	assert.NoError(t, err)
}

func TestContract_DetectChanges_EvidenceTasks(t *testing.T) {
	t.Parallel()
	p, s := newContractSetup(t)
	defer s.Close()

	since := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	changes, err := p.DetectChanges(context.Background(), since)
	require.NoError(t, err)

	var taskChanges []interfaces.ChangeEntry
	for _, c := range changes.Changes {
		if c.EntityType == "evidence_task" {
			taskChanges = append(taskChanges, c)
		}
	}
	// ahq-task-1 updated 2026-01-15 (after since), ahq-task-2 updated 2025-12-01 (before since)
	require.Len(t, taskChanges, 1)
	assert.Equal(t, "ahq-task-1", taskChanges[0].EntityID)
}

func TestContract_ResolveConflict_EvidenceTask(t *testing.T) {
	t.Parallel()
	p, s := newContractSetup(t)
	defer s.Close()

	conflict := interfaces.Conflict{
		EntityType: "evidence_task",
		EntityID:   "ET-0001",
		Provider:   "accountablehq",
		LocalHash:  "abc",
		RemoteHash: "def",
		DetectedAt: time.Now(),
	}

	for _, strategy := range []interfaces.ConflictResolution{
		interfaces.ConflictResolutionLocalWins,
		interfaces.ConflictResolutionRemoteWins,
		interfaces.ConflictResolutionNewestWins,
		interfaces.ConflictResolutionManual,
	} {
		p.ClearAuditLog()
		err := p.ResolveConflict(context.Background(), conflict, strategy)
		assert.NoError(t, err, "ResolveConflict(%s) should succeed", strategy)
		assert.NotEmpty(t, p.AuditLog(), "ResolveConflict(%s) should record an audit entry", strategy)
	}
}

// --- SyncProvider contract ---

func TestContract_PushPolicy_Create(t *testing.T) {
	t.Parallel()
	p, s := newContractSetup(t)
	defer s.Close()

	p2 := makeDomainPolicy("New Policy", "# New Policy Content")
	pol := &p2
	err := p.PushPolicy(context.Background(), pol)
	require.NoError(t, err)
	assert.Equal(t, "ahq-created", pol.ExternalIDs["accountablehq"])
}

func TestContract_PushPolicy_Update(t *testing.T) {
	t.Parallel()
	p, s := newContractSetup(t)
	defer s.Close()

	p2 := makeDomainPolicyWithExt("Updated", "# Updated", "ahq-1")
	pol := &p2
	err := p.PushPolicy(context.Background(), pol)
	assert.NoError(t, err)
}

func TestContract_DeletePolicy(t *testing.T) {
	t.Parallel()
	p, s := newContractSetup(t)
	defer s.Close()

	err := p.DeletePolicy(context.Background(), "ahq-1")
	assert.NoError(t, err)
}

func TestContract_DetectChanges(t *testing.T) {
	t.Parallel()
	p, s := newContractSetup(t)
	defer s.Close()

	since := time.Date(2026, 2, 15, 0, 0, 0, 0, time.UTC)
	changes, err := p.DetectChanges(context.Background(), since)
	require.NoError(t, err)
	assert.Equal(t, "accountablehq", changes.Provider)

	var policyChanges []interfaces.ChangeEntry
	for _, c := range changes.Changes {
		if c.EntityType == "policy" {
			policyChanges = append(policyChanges, c)
		}
	}
	// ahq-1 updated 2026-03-01 (after since), ahq-2 updated 2026-02-01 (before since)
	require.Len(t, policyChanges, 1)
	assert.Equal(t, "ahq-1", policyChanges[0].EntityID)
}

func TestContract_ResolveConflict_AllStrategies(t *testing.T) {
	t.Parallel()
	p, s := newContractSetup(t)
	defer s.Close()

	conflict := interfaces.Conflict{
		EntityType: "policy",
		EntityID:   "POL-0001",
		Provider:   "accountablehq",
		LocalHash:  "abc",
		RemoteHash: "def",
		DetectedAt: time.Now(),
	}

	for _, strategy := range []interfaces.ConflictResolution{
		interfaces.ConflictResolutionLocalWins,
		interfaces.ConflictResolutionRemoteWins,
		interfaces.ConflictResolutionNewestWins,
		interfaces.ConflictResolutionManual,
	} {
		err := p.ResolveConflict(context.Background(), conflict, strategy)
		assert.NoError(t, err, "ResolveConflict(%s) should succeed", strategy)
	}
}

func TestContract_ResolveConflict_UnsupportedEntityType(t *testing.T) {
	t.Parallel()
	p, s := newContractSetup(t)
	defer s.Close()

	conflict := interfaces.Conflict{
		EntityType: "widget",
		EntityID:   "W-01",
		Provider:   "accountablehq",
	}
	err := p.ResolveConflict(context.Background(), conflict, interfaces.ConflictResolutionLocalWins)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "only policy, control, and evidence_task conflicts")
}

func TestContract_ResolveConflict_AuditTrail(t *testing.T) {
	t.Parallel()
	p, s := newContractSetup(t)
	defer s.Close()

	conflict := interfaces.Conflict{
		EntityType: "policy",
		EntityID:   "POL-0001",
		Provider:   "accountablehq",
		LocalHash:  "abc",
		RemoteHash: "def",
		DetectedAt: time.Now(),
	}

	p.ClearAuditLog()
	require.NoError(t, p.ResolveConflict(context.Background(), conflict, interfaces.ConflictResolutionLocalWins))

	entries := p.AuditLog()
	require.Len(t, entries, 1)
	assert.Equal(t, "conflict_resolved", entries[0].Action)
	assert.Equal(t, "local_wins", entries[0].Resolution)
	assert.Equal(t, "local", entries[0].Winner)
	assert.Equal(t, "POL-0001", entries[0].PolicyID)
}

// --- helpers ---

func makeDomainPolicy(name, content string) domain.Policy {
	return domain.Policy{Name: name, Content: content}
}

func makeDomainPolicyWithExt(name, content, ahqID string) domain.Policy {
	return domain.Policy{
		Name:        name,
		Content:     content,
		ExternalIDs: map[string]string{"accountablehq": ahqID},
	}
}

func makeDomainControl(name string) domain.Control {
	return domain.Control{Name: name}
}

func makeDomainControlWithExt(name, ahqID string) domain.Control {
	return domain.Control{
		Name:        name,
		ExternalIDs: map[string]string{"accountablehq": ahqID},
	}
}

func makeDomainEvidenceTask(name string) domain.EvidenceTask {
	return domain.EvidenceTask{Name: name}
}

func makeDomainEvidenceTaskWithExt(name, ahqID string) domain.EvidenceTask {
	return domain.EvidenceTask{
		Name:        name,
		ExternalIDs: map[string]string{"accountablehq": ahqID},
	}
}
