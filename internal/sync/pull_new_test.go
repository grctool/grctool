// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package sync

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/interfaces"
	"github.com/grctool/grctool/internal/providers"
	"github.com/grctool/grctool/internal/registry"
	"github.com/grctool/grctool/internal/storage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// orderedProvider lists its records by ID, and some that cannot be read.
type orderedProvider struct {
	*textProvider
	listed []string // in addition to the records
}

func (p *orderedProvider) DetectChanges(ctx context.Context, since time.Time) (*interfaces.ChangeSet, error) {
	changes, err := p.textProvider.DetectChanges(ctx, since)
	if err != nil {
		return nil, err
	}
	for _, id := range p.listed {
		changes.Changes = append(changes.Changes, interfaces.ChangeEntry{EntityType: "policy", EntityID: id, ChangeType: "created"})
	}
	slices.SortStableFunc(changes.Changes, func(a, b interfaces.ChangeEntry) int { return strings.Compare(a.EntityID, b.EntityID) })
	return changes, nil
}

// workStore counts the records and state files a run reads and writes.
type workStore struct {
	*storage.Storage
	statePath             string
	state                 os.FileInfo
	reads, saves, newOnes int
	stateWrites           int
	failID                string
}

func (s *workStore) watchState() {
	info, err := os.Stat(s.statePath)
	if err == nil && (s.state == nil || !os.SameFile(info, s.state)) {
		s.state = info
		s.stateWrites++
	}
}

func (s *workStore) RecordFiles(kind string) ([]any, []string, []string, error) {
	s.watchState()
	records, files, unreadable, err := s.Storage.RecordFiles(kind)
	s.reads += len(records)
	return records, files, unreadable, err
}

func (s *workStore) ScanFileClaims(kind registry.Kind) ([]registry.FileClaim, error) {
	s.watchState()
	claims, err := s.Storage.ScanFileClaims(kind)
	s.reads += len(claims)
	return claims, err
}

func (s *workStore) SavePolicy(p *domain.Policy) error {
	s.saves++
	if p.ID == s.failID {
		return errors.New("disk says no")
	}
	return s.Storage.SavePolicy(p)
}

func (s *workStore) SaveNew(entity any) error {
	s.watchState()
	s.newOnes++
	if partsOf(entity).id == s.failID {
		return errors.New("disk says no")
	}
	return s.Storage.SaveNew(entity)
}

// oneByOne hides what a batch needs, so every record is imported by itself.
type oneByOne struct {
	interfaces.StorageService
	store *workStore
}

func (s oneByOne) RecordFiles(kind string) ([]any, []string, []string, error) {
	return s.store.RecordFiles(kind)
}
func (s oneByOne) RecordFile(kind, file string) (any, error) { return s.store.RecordFile(kind, file) }

type newSync struct {
	*textSync
	store *workStore
	p     *orderedProvider
}

// newImportSync has one stored policy, POL-0001, that no provider knows.
func newImportSync(t *testing.T) *newSync {
	t.Helper()
	s := newTextSync(t, false)
	p := &orderedProvider{textProvider: s.p}
	require.NoError(t, s.o.registry.(interface {
		Register(interfaces.DataProvider) error
	}).Register(renamed{p}))
	store := &workStore{Storage: s.storage, statePath: s.o.state.path("ordered")}
	s.o.storage = store
	binder, err := registry.LoadLedgerBinderWithScanner(s.o.state.dataDir, nil, store)
	require.NoError(t, err)
	s.o.SetNativeIdentity(binder)
	s.o.SetDirection(SyncDirectionInbound)
	return &newSync{textSync: s, store: store, p: p}
}

type renamed struct{ *orderedProvider }

func (renamed) Name() string { return "ordered" }

func (s *newSync) remote(from, to int) {
	for i := from; i < to; i++ {
		s.p.records[fmt.Sprintf("r%05d", i)] = map[string]string{"title": fmt.Sprintf("Policy %d", i), "content": "text"}
	}
}

func (s *newSync) sync() *OrchestratorResult {
	s.t.Helper()
	result, err := s.o.SyncProvider(context.Background(), "ordered", time.Time{})
	require.NoError(s.t, err)
	return result
}

// imported returns the stored policies of the provider by remote ID.
func (s *newSync) imported() map[string]domain.Policy {
	s.t.Helper()
	all, err := s.storage.GetAllPolicies()
	require.NoError(s.t, err)
	out := map[string]domain.Policy{}
	for _, policy := range all {
		if id := policy.ExternalIDs["ordered"]; id != "" {
			require.NotContains(s.t, out, id, "imported twice")
			out[id] = policy
		}
	}
	return out
}

// What a new record costs does not depend on how many come with it or on how
// many are stored already.
func TestNewRecordsCostTheSameHoweverMany(t *testing.T) {
	for _, size := range []struct{ stored, created int }{{0, 100}, {0, 1000}, {1000, 1000}} {
		t.Run(fmt.Sprintf("%d beside %d", size.created, size.stored), func(t *testing.T) {
			s := newImportSync(t)
			s.remote(0, size.stored)
			require.Empty(t, s.sync().Errors)
			s.store.reads, s.store.saves, s.store.newOnes, s.store.stateWrites = 0, 0, 0, 0
			s.remote(size.stored, size.stored+size.created)

			result := s.sync()

			require.Empty(t, result.Errors)
			require.Equal(t, size.created, result.PullCount)
			require.Len(t, s.imported(), size.stored+size.created)
			assert.Equal(t, size.created, s.store.newOnes)
			assert.Zero(t, s.store.saves, "the ordinary save reads the whole collection")
			assert.LessOrEqual(t, s.store.reads, 15*size.created) // about 4,500 each for 1,000 beside 1,000 before batches
			assert.LessOrEqual(t, s.store.stateWrites, 2+2*size.created/newRecordBatch)
		})
	}
}

// A batch and single imports give the same files, state, report and audit
// entries, in the same order, with failures among them.
func TestABatchReportsAndStoresWhatSingleImportsDo(t *testing.T) {
	type outcome struct {
		result  OrchestratorResult
		audit   []string
		files   map[string]string
		entries map[string]string
	}
	run := func(single bool) outcome {
		s := newImportSync(t)
		s.remote(0, 3)
		require.Empty(t, s.sync().Errors)
		s.remote(3, 250)
		s.p.records["r00001"]["content"] = "changed remotely" // an ordinary pull among the new ones
		s.p.records["P1"] = map[string]string{"title": "Same ID", "content": "x"}
		s.p.listed = []string{"r00100x", "r00120"} // unreadable, and listed twice
		s.store.failID = "r00050"
		if single {
			s.o.storage = oneByOne{StorageService: s.store, store: s.store}
		}
		log := &AuditLog{}
		result, err := s.o.syncProvider(context.Background(), "ordered", time.Time{}, log)
		require.NoError(t, err)
		require.Equal(t, single, s.store.newOnes < 100)
		out := outcome{result: *result, files: map[string]string{}, entries: map[string]string{}}
		out.result.Duration, out.result.Failures = 0, nil
		for _, e := range log.Entries {
			out.audit = append(out.audit, fmt.Sprintf("%s %s %s %s %s %v", e.Operation, e.EntityID, e.BeforeHash, e.AfterHash, e.Details, e.Changes))
		}
		for id, p := range s.imported() {
			out.files[id] = p.ID + " " + p.ReferenceID + " " + p.Content + " " + p.SyncMetadata.ContentHash["ordered"]
		}
		states, err := s.o.state.Load("ordered")
		require.NoError(t, err)
		for key, state := range states {
			out.entries[key] = fmt.Sprint(state.Fields, state.Remote, state.Pending != nil, state.RemoteHash, state.Imported)
		}
		return out
	}

	single, batch := run(true), run(false)

	assert.Equal(t, single, batch)
	assert.Len(t, batch.result.Errors, 2)
	assert.Contains(t, batch.result.Errors[0], "disk says no")
	assert.Contains(t, batch.result.Errors[1], "r00100x")
	assert.Len(t, batch.files, 250)
	assert.NotContains(t, batch.files, "r00050")
	assert.Contains(t, batch.files["P1"], "ordered-P1 ")
}

// Another process stores records after this run has read the collection.
func TestRecordsStoredDuringTheRunAreNeitherReplacedNorDoubled(t *testing.T) {
	s := newImportSync(t)
	s.remote(0, 150)
	reads := 0
	s.p.onRead = func() {
		if reads++; reads != 160 { // the listing reads each record once
			return
		}
		require.NoError(t, s.storage.SavePolicy(&domain.Policy{ID: "r00020", ReferenceID: "POL-0900", Name: "Other", Content: "theirs"}))
		require.NoError(t, s.storage.SavePolicy(&domain.Policy{ID: "x", ReferenceID: "POL-0901", Name: "Linked", Content: "theirs",
			ExternalIDs: map[string]string{"ordered": "r00030"}}))
	}

	result := s.sync()

	require.Empty(t, result.Errors)
	assert.Equal(t, 149, result.PullCount)
	assert.Contains(t, fmt.Sprint(result.Notes), "r00030 was changed locally during the sync")
	imported := s.imported()
	require.Len(t, imported, 150)
	assert.Equal(t, "ordered-r00020", imported["r00020"].ID)
	assert.Equal(t, "theirs", imported["r00030"].Content)
	theirs, err := s.storage.GetPolicy("r00020")
	require.NoError(t, err)
	assert.Equal(t, "theirs", theirs.Content)
	refs := map[string]bool{}
	for _, p := range imported {
		require.False(t, refs[p.ReferenceID], p.ReferenceID)
		refs[p.ReferenceID] = true
	}
}

// A run ended between writing the records and their last synced copies.
func TestRecordsWithoutACopyAreTakenOverOrAskedAbout(t *testing.T) {
	s := newImportSync(t)
	s.remote(0, 4)
	require.Empty(t, s.sync().Errors)
	states, err := s.o.state.Load("ordered")
	require.NoError(t, err)
	for key := range states {
		require.NoError(t, s.o.state.Update("ordered", key, func(state *EntityState) {
			*state = EntityState{Imported: state.Imported, ImportedAt: state.ImportedAt}
		}))
	}
	edit := func(id string) {
		policy := s.imported()[id]
		policy.Content = "local edit"
		require.NoError(t, s.storage.SavePolicy(&policy))
	}
	edit("r00001")
	edit("r00002")
	s.p.records["r00002"]["content"] = "remote edit"

	result := s.sync()

	require.Empty(t, result.Errors)
	assert.Zero(t, result.PullCount)
	assert.Equal(t, 1, result.ManualCount)
	assert.Equal(t, "r00002", result.ManualConflicts[0].ExternalID)
	assert.Equal(t, "local edit", s.imported()["r00001"].Content)
	assert.Equal(t, "local edit", s.imported()["r00002"].Content)
	states, err = s.o.state.Load("ordered")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"title": "Policy 0", "content": "text"}, states["policy/r00000"].Fields)
	assert.Equal(t, "r00000", states["policy/r00000"].Imported, "who was imported from what is kept")
	assert.Equal(t, "text", states["policy/r00001"].Fields["content"])
}

// The references and who is imported are on disk before the first record is.
func TestReferencesAndOriginsAreSavedBeforeTheRecords(t *testing.T) {
	s := newImportSync(t)
	s.remote(0, 5)
	checked := &orderCheck{workStore: s.store, t: t, state: s.o.state}
	s.o.storage = checked
	require.Empty(t, s.sync().Errors)
	assert.True(t, checked.ran)
}

type orderCheck struct {
	*workStore
	t     *testing.T
	state *StateStore
	ran   bool
}

func (s *orderCheck) SaveNew(entity any) error {
	if !s.ran {
		s.ran = true
		ledger := registry.NewPolicyRegistry(s.state.dataDir)
		require.NoError(s.t, ledger.LoadRegistry())
		states, err := s.state.Load("ordered")
		require.NoError(s.t, err)
		for i := range 5 {
			id := fmt.Sprintf("r%05d", i)
			_, reserved := ledger.GetReference(id)
			assert.True(s.t, reserved)
			require.NotNil(s.t, states["policy/"+id])
			assert.Equal(s.t, id, states["policy/"+id].Imported)
			assert.Nil(s.t, states["policy/"+id].Fields, "a copy without a record would read as deleted here")
		}
	}
	return s.workStore.SaveNew(entity)
}

// confirming asks the operator before it changes existing text, and returns
// another text for each read, as a Doc export may.
type confirming struct {
	renamed
	reads int
}

func (p *confirming) ConfirmsPolicyText() bool { return true }

func (p *confirming) RemoteRecord(ctx context.Context, kind, id string) (*RemoteRecord, error) {
	record, err := p.renamed.RemoteRecord(ctx, kind, id)
	if err == nil && id != "r00003" {
		p.reads++
		record.Entity.(*domain.Policy).Content += fmt.Sprint(" read ", p.reads)
	}
	return record, err
}

// A batch imports new text without asking, and never changes text that is
// there, also when it appeared during the run.
func TestABatchObeysTheConfirmationOfExistingText(t *testing.T) {
	s := newImportSync(t)
	s.remote(0, 150)
	provider := &confirming{renamed: renamed{s.p}}
	registry := providers.NewProviderRegistry()
	require.NoError(t, registry.Register(provider))
	s.o.registry = registry
	hand := false
	s.p.onRead = func() {
		if provider.reads == 50 && !hand { // in the middle of the first batch
			hand = true
			for i, id := range []string{"r00003", "r00140"} {
				require.NoError(t, s.storage.SavePolicy(&domain.Policy{ID: "hand" + id, ReferenceID: fmt.Sprintf("POL-090%d", i),
					Name: "By hand", Content: "by hand", ExternalIDs: map[string]string{"ordered": id}}))
			}
		}
	}

	result := s.sync()

	require.True(t, hand)
	require.Empty(t, result.Errors)
	assert.Equal(t, 148, result.PullCount)
	imported := s.imported()
	require.Len(t, imported, 150)
	for _, id := range []string{"r00003", "r00140"} {
		assert.Equal(t, "by hand", imported[id].Content)
		assert.Equal(t, "By hand", imported[id].Name)
	}
	for _, waiting := range result.Waiting {
		assert.Contains(t, []string{"r00003", "r00140"}, waiting.ExternalID)
	}
	s.p.onRead = nil
	second := s.sync()
	assert.Equal(t, 2, len(second.Waiting)+second.ManualCount)
	for _, id := range []string{"r00003", "r00140"} {
		assert.Equal(t, "by hand", s.imported()[id].Content)
	}
}
