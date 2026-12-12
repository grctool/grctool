// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package services

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/providers"
	"github.com/grctool/grctool/internal/registry"
	"github.com/grctool/grctool/internal/storage"
	"github.com/grctool/grctool/internal/testhelpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Sync after native entities: the reviewer's cases for finding 8. Each starts
// from a data directory that already holds native entities or ledger rows and
// syncs one provider record.

func syncService(t *testing.T, dataDir string, stub *testhelpers.StubDataProvider) (*SyncService, *storage.Storage) {
	t.Helper()
	cfg := testConfig(dataDir)
	st, err := storage.NewStorage(cfg.Storage)
	require.NoError(t, err)
	log, err := logger.NewTestLogger()
	require.NoError(t, err)
	reg := providers.NewProviderRegistry()
	require.NoError(t, reg.Register(stub))
	return NewSyncServiceWithRegistry(reg, st, cfg, log), st
}

func placeFile(t *testing.T, dataDir, kind, name, body string) {
	t.Helper()
	dir := filepath.Join(dataDir, "docs", kind, "json")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644))
}

func providerPolicy(id, name string) *domain.Policy {
	p := testhelpers.SamplePolicy()
	p.ID, p.Name, p.ReferenceID = id, name, ""
	return p
}

func syncPolicies(t *testing.T, dataDir string, pols ...*domain.Policy) *storage.Storage {
	t.Helper()
	return syncPoliciesFrom(t, "prov", dataDir, pols...)
}

func syncPoliciesFrom(t *testing.T, provider, dataDir string, pols ...*domain.Policy) *storage.Storage {
	t.Helper()
	stub := testhelpers.NewStubDataProvider(provider)
	for _, p := range pols {
		stub.Policies[p.ID] = p
	}
	svc, st := syncService(t, dataDir, stub)
	_, err := svc.SyncAll(context.Background(), SyncOptions{Policies: true})
	require.NoError(t, err)
	return st
}

func policyRef(t *testing.T, st *storage.Storage, id string) string {
	t.Helper()
	p, err := st.GetPolicy(id)
	require.NoError(t, err)
	return p.ReferenceID
}

func TestSyncPolicies_SkipsHandPlacedReferences(t *testing.T) {
	cases := map[string]struct{ file, body, want string }{
		"same spelling": {"POL-0001_hand_Hand.json", `{"id":"hand","reference_id":"POL-0001","name":"Hand"}`, "POL-0002"},
		"unpadded":      {"POL-1_hand_Hand.json", `{"id":"hand","reference_id":"POL-1","name":"Hand"}`, "POL-0002"},
		"lower case":    {"pol-0001_hand_Hand.json", `{"id":"hand","reference_id":"pol-0001","name":"Hand"}`, "POL-0002"},
		"no id":         {"POL-0001_hand_Hand.json", `{"reference_id":"POL-0001","name":"Hand"}`, "POL-0002"},
		"unreadable":    {"POL-0001_hand_Hand.json", `{broken`, "POL-0002"},
		"name differs":  {"POL-0001_hand_Hand.json", `{"id":"hand","reference_id":"POL-0009","name":"Hand"}`, "POL-0010"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			dataDir := t.TempDir()
			placeFile(t, dataDir, "policies", tc.file, tc.body)
			st := syncPolicies(t, dataDir, providerPolicy("prov-1", "From provider"))
			assert.Equal(t, tc.want, policyRef(t, st, "prov-1"))
		})
	}
}

// A file that cannot be read and does not say whose it is may hold the record.
func TestSyncPolicies_UnreadableFileIsNotDoubled(t *testing.T) {
	dataDir := t.TempDir()
	placeFile(t, dataDir, "policies", "POL-0001.json", `{broken`)
	stub := testhelpers.NewStubDataProvider("prov")
	stub.Policies["prov-1"] = providerPolicy("prov-1", "From provider")
	svc, st := syncService(t, dataDir, stub)
	result, err := svc.SyncAll(context.Background(), SyncOptions{Policies: true})
	require.NoError(t, err)
	require.Len(t, result.Errors, 1)
	assert.Contains(t, result.Errors[0], "POL-0001.json")
	assert.Equal(t, 1, result.Policies.Errors)
	_, err = st.GetPolicy("prov-1")
	assert.Error(t, err)
}

func TestSyncPolicies_RetiredLedgerReferenceIsNotReissued(t *testing.T) {
	dataDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dataDir, "docs"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, "docs", "policy_registry.csv"),
		[]byte("policy_id,reference,name,framework,status,retired\ngone,POL-0001,Gone,,,true\n"), 0o644))
	st := syncPolicies(t, dataDir, providerPolicy("prov-1", "From provider"))
	assert.Equal(t, "POL-0002", policyRef(t, st, "prov-1"))
}

// Re-syncing one provider record keeps its reference and its single file.
func TestSyncPolicies_ResyncKeepsReferenceAndFile(t *testing.T) {
	dataDir := t.TempDir()
	st := syncPolicies(t, dataDir, providerPolicy("prov-1", "From provider"))
	first := policyRef(t, st, "prov-1")
	require.Equal(t, "POL-0001", first)

	st = syncPolicies(t, dataDir, providerPolicy("prov-1", "From provider"))
	assert.Equal(t, first, policyRef(t, st, "prov-1"))
	all, err := st.GetAllPolicies()
	require.NoError(t, err)
	assert.Len(t, all, 1)

	// A native policy added between syncs gets the next reference, not this one.
	placeFile(t, dataDir, "policies", "POL-0002_local-1_Native.json", `{"id":"local-1","reference_id":"POL-0002","name":"Native"}`)
	st = syncPolicies(t, dataDir, providerPolicy("prov-1", "From provider"), providerPolicy("prov-2", "Second"))
	assert.Equal(t, first, policyRef(t, st, "prov-1"))
	assert.Equal(t, "POL-0003", policyRef(t, st, "prov-2"))
}

func TestSyncPolicies_ProviderSuppliedMasterReferenceKept(t *testing.T) {
	dataDir := t.TempDir()
	p := providerPolicy("prov-1", "Master derived")
	p.MasterPolicyID = "36"
	st := syncPolicies(t, dataDir, p)
	assert.Equal(t, "P36", policyRef(t, st, "prov-1"))

	// A different provider record claiming the same P36 gets a fresh reference.
	q := providerPolicy("prov-2", "Also master 36")
	q.MasterPolicyID = "36"
	st = syncPolicies(t, dataDir, p, q)
	assert.Equal(t, "P36", policyRef(t, st, "prov-1"))
	assert.NotEqual(t, "P36", policyRef(t, st, "prov-2"))
}

func TestSyncControls_DoNotRepeatNativeReferences(t *testing.T) {
	dataDir := t.TempDir()
	placeFile(t, dataDir, "controls", "C1_n1_Native_C.json", `{"id":"n1","reference_id":"C1","name":"Native C"}`)
	placeFile(t, dataDir, "controls", "AC1_n2_Native_AC.json", `{"id":"n2","reference_id":"AC1","name":"Native AC"}`)

	stub := testhelpers.NewStubDataProvider("prov")
	for id, name := range map[string]string{"p1": "AC1 - From provider", "p2": "No prefix", "p3": "Another no prefix"} {
		c := testhelpers.SampleControl()
		c.ID, c.Name, c.ReferenceID = id, name, ""
		stub.Controls[id] = c
	}
	svc, st := syncService(t, dataDir, stub)
	_, err := svc.SyncAll(context.Background(), SyncOptions{Controls: true})
	require.NoError(t, err)

	all, err := st.GetAllControls()
	require.NoError(t, err)
	seen := map[string]string{}
	for _, c := range all {
		key := registry.ReferenceKey(c.ReferenceID)
		other, dup := seen[key]
		assert.False(t, dup, "%s is used by %s and %s", c.ReferenceID, other, c.ID)
		seen[key] = c.ID
	}
	assert.Len(t, all, 5)

	// Re-sync keeps every reference.
	before := map[string]string{}
	for _, c := range all {
		before[c.ID] = c.ReferenceID
	}
	_, err = svc.SyncAll(context.Background(), SyncOptions{Controls: true})
	require.NoError(t, err)
	again, err := st.GetAllControls()
	require.NoError(t, err)
	assert.Len(t, again, 5)
	for _, c := range again {
		assert.Equal(t, before[c.ID], c.ReferenceID, c.ID)
	}
}

func TestSyncEvidenceTasks_SkipHandPlacedReference(t *testing.T) {
	dataDir := t.TempDir()
	placeFile(t, dataDir, "evidence_tasks", "ET-0001_hand_Hand.json", `{"id":"hand","reference_id":"ET-0001","name":"Hand"}`)
	placeFile(t, dataDir, "evidence_tasks", "ET-0002_x_NoID.json", `{"reference_id":"et-0002","name":"No id"}`)

	stub := testhelpers.NewStubDataProvider("prov")
	task := testhelpers.SampleEvidenceTask()
	stub.Tasks[task.ID] = task
	svc, st := syncService(t, dataDir, stub)
	_, err := svc.SyncAll(context.Background(), SyncOptions{Evidence: true})
	require.NoError(t, err)

	got, err := st.GetEvidenceTask(task.ID)
	require.NoError(t, err)
	assert.Equal(t, "ET-0003", got.ReferenceID)

	_, err = svc.SyncAll(context.Background(), SyncOptions{Evidence: true})
	require.NoError(t, err)
	again, err := st.GetEvidenceTask(task.ID)
	require.NoError(t, err)
	assert.Equal(t, "ET-0003", again.ReferenceID)
	all, err := st.GetAllEvidenceTasks()
	require.NoError(t, err)
	assert.Len(t, all, 3)
}

// The orchestrator's binder shares the allocator: files on disk count.
func TestLedgerBinder_SeesEntityFiles(t *testing.T) {
	dataDir := t.TempDir()
	placeFile(t, dataDir, "policies", "POL-0001_hand_Hand.json", `{"id":"hand","reference_id":"POL-0001","name":"Hand"}`)
	placeFile(t, dataDir, "evidence_tasks", "ET-0001_hand_Hand.json", `{"id":"hand","reference_id":"ET-0001","name":"Hand"}`)
	st, err := storage.NewStorage(testConfig(dataDir).Storage)
	require.NoError(t, err)

	binder, err := registry.LoadLedgerBinderWithScanner(dataDir, nil, st)
	require.NoError(t, err)
	p := &domain.Policy{ID: "new", Name: "New"}
	require.NoError(t, binder.BindPolicy(p))
	assert.Equal(t, "POL-0002", p.ReferenceID)
	task := &domain.EvidenceTask{ID: "new", Name: "New"}
	require.NoError(t, binder.BindEvidenceTask(task))
	assert.Equal(t, "ET-0002", task.ReferenceID)

	// And the allocation was saved: a second binder cannot reissue it.
	again, err := registry.LoadLedgerBinderWithScanner(dataDir, nil, st)
	require.NoError(t, err)
	q := &domain.Policy{ID: "newer", Name: "Newer"}
	require.NoError(t, again.BindPolicy(q))
	assert.Equal(t, "POL-0003", q.ReferenceID)
}

// Review 2, item 3: v0.0.5 compared references as typed, so it could store AC-1
// and AC1 for two different provider controls. Both names are the same
// reference under the new comparison. The first sync with this version must
// keep both records exactly as they are: no drop, no merge, no renumbering. It
// warns (naming the file) and leaves the repair to the user.
func TestSyncControls_RecordsEqualUnderTheNewComparisonAreKeptAsIs(t *testing.T) {
	dataDir := t.TempDir()
	first := `{"id":"101","reference_id":"AC-1","name":"Access policy","description":"first"}`
	second := `{"id":"102","reference_id":"AC1","name":"Access review","description":"second"}`
	placeFile(t, dataDir, "controls", "AC-1_101_Access_policy.json", first)
	placeFile(t, dataDir, "controls", "AC1_102_Access_review.json", second)

	stub := testhelpers.NewStubDataProvider("tugboat")
	for id, name := range map[string]string{"101": "Access policy", "102": "Access review"} {
		c := testhelpers.SampleControl()
		c.ID, c.Name, c.ReferenceID = id, name, ""
		stub.Controls[id] = c
	}
	svc, st := syncService(t, dataDir, stub)

	for run := 1; run <= 2; run++ {
		_, err := svc.SyncAll(context.Background(), SyncOptions{Controls: true})
		require.NoError(t, err, "sync %d", run)
		all, err := st.GetAllControls()
		require.NoError(t, err)
		require.Len(t, all, 2, "sync %d dropped or merged a record", run)
		got := map[string]string{}
		for _, c := range all {
			got[c.ID] = c.ReferenceID
		}
		assert.Equal(t, map[string]string{"101": "AC-1", "102": "AC1"}, got, "sync %d renumbered a record", run)
		entries, err := os.ReadDir(filepath.Join(dataDir, "docs", "controls", "json"))
		require.NoError(t, err)
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		assert.ElementsMatch(t, []string{"AC-1_101_Access_policy.json", "AC1_102_Access_review.json"}, names, "sync %d changed the files", run)
	}
}

func TestSyncPolicies_RecordsEqualUnderTheNewComparisonAreKeptAsIs(t *testing.T) {
	dataDir := t.TempDir()
	placeFile(t, dataDir, "policies", "P36_111_Access.json", `{"id":"111","reference_id":"P36","name":"Access"}`)
	placeFile(t, dataDir, "policies", "p36_112_Review.json", `{"id":"112","reference_id":"p36","name":"Review"}`)
	for run := 1; run <= 2; run++ {
		st := syncPoliciesFrom(t, "tugboat", dataDir, providerPolicy("111", "Access"), providerPolicy("112", "Review"))
		assert.Equal(t, "P36", policyRef(t, st, "111"), "sync %d", run)
		assert.Equal(t, "p36", policyRef(t, st, "112"), "sync %d", run)
		all, err := st.GetAllPolicies()
		require.NoError(t, err)
		assert.Len(t, all, 2, "sync %d", run)
	}
}

func TestSyncEvidenceTasks_RecordsEqualUnderTheNewComparisonAreKeptAsIs(t *testing.T) {
	dataDir := t.TempDir()
	placeFile(t, dataDir, "evidence_tasks", "ET-0001_121_One.json", `{"id":"121","reference_id":"ET-0001","name":"One"}`)
	placeFile(t, dataDir, "evidence_tasks", "ET-1_122_Two.json", `{"id":"122","reference_id":"ET-1","name":"Two"}`)
	stub := testhelpers.NewStubDataProvider("tugboat")
	for id, name := range map[string]string{"121": "One", "122": "Two"} {
		task := testhelpers.SampleEvidenceTask()
		task.ID, task.Name, task.ReferenceID = id, name, ""
		stub.Tasks[id] = task
	}
	svc, st := syncService(t, dataDir, stub)
	for run := 1; run <= 2; run++ {
		_, err := svc.SyncAll(context.Background(), SyncOptions{Evidence: true})
		require.NoError(t, err)
		one, err := st.GetEvidenceTask("121")
		require.NoError(t, err)
		two, err := st.GetEvidenceTask("122")
		require.NoError(t, err)
		assert.Equal(t, "ET-0001", one.ReferenceID, "sync %d", run)
		assert.Equal(t, "ET-1", two.ReferenceID, "sync %d", run)
		all, err := st.GetAllEvidenceTasks()
		require.NoError(t, err)
		assert.Len(t, all, 2, "sync %d", run)
	}
}
