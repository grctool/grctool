// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package sync

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/interfaces"
	"github.com/grctool/grctool/internal/providers"
	"github.com/grctool/grctool/internal/storage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// textProvider keeps policies, and like a document editor returns "- item" as
// "* item". It says so only when converts is set.
type textProvider struct {
	*stubSyncProvider
	converts  bool
	records   map[string]map[string]string
	writes    []string
	createErr error
	onRead    func() // runs before a record is read
}

func (p *textProvider) store(value string) string { return strings.ReplaceAll(value, "- ", "* ") }

func (p *textProvider) SyncFields(entity any) map[string]string {
	policy := entity.(*domain.Policy)
	return map[string]string{"title": policy.Name, "content": policy.Content}
}

func (p *textProvider) RemoteRecord(_ context.Context, _, id string) (*RemoteRecord, error) {
	if p.onRead != nil {
		p.onRead()
	}
	fields, ok := p.records[id]
	if !ok {
		return nil, fmt.Errorf("no record %s", id)
	}
	record := &RemoteRecord{
		Entity: &domain.Policy{ID: id, Name: fields["title"], Content: fields["content"]},
		Fields: maps.Clone(fields), Hash: fields["title"] + "\x00" + fields["content"],
	}
	if p.converts {
		record.Converted = []string{"content"}
	}
	return record, nil
}

func (p *textProvider) UpdateFields(_ context.Context, entity any, id string, names []string) (string, error) {
	for _, name := range names {
		p.records[id][name] = p.store(p.SyncFields(entity)[name])
		p.writes = append(p.writes, name)
	}
	return "", nil
}

func (p *textProvider) PushPolicy(_ context.Context, policy *domain.Policy) error {
	if p.createErr != nil && !errors.Is(p.createErr, ErrCreated) {
		return p.createErr
	}
	id := fmt.Sprintf("doc-%d", len(p.records)+1)
	p.records[id] = map[string]string{"title": policy.Name, "content": p.store(policy.Content)}
	p.writes = append(p.writes, "create")
	policy.ExternalIDs = map[string]string{p.name: id}
	return p.createErr
}

func (p *textProvider) PulledHash(any, string, time.Time) string { return "" }

func (p *textProvider) DetectChanges(ctx context.Context, _ time.Time) (*interfaces.ChangeSet, error) {
	changes := &interfaces.ChangeSet{Provider: p.name}
	for id := range p.records {
		record, err := p.RemoteRecord(ctx, "policy", id)
		if err != nil {
			return nil, err
		}
		changes.Changes = append(changes.Changes, interfaces.ChangeEntry{
			EntityType: "policy", EntityID: id, ChangeType: "updated", Hash: record.Hash})
	}
	return changes, nil
}

type textSync struct {
	t        *testing.T
	o        *SyncOrchestrator
	p        *textProvider
	storage  *storage.Storage
	policyID string
}

func newTextSync(t *testing.T, converts bool) *textSync {
	t.Helper()
	dir := t.TempDir()
	store, err := storage.NewStorage(config.StorageConfig{DataDir: dir})
	require.NoError(t, err)
	p := &textProvider{stubSyncProvider: newStubSyncProvider("fake"), converts: converts, records: map[string]map[string]string{}}
	registry := providers.NewProviderRegistry()
	require.NoError(t, registry.Register(p))
	o := NewSyncOrchestrator(registry, store, ConflictPolicyManual, nil)
	o.SetStateStore(NewStateStore(dir))
	require.NoError(t, store.SavePolicy(&domain.Policy{ID: "P1", ReferenceID: "POL-0001", Name: "Access", Content: "- one"}))
	return &textSync{t: t, o: o, p: p, storage: store, policyID: "P1"}
}

func (s *textSync) run() *OrchestratorResult {
	s.t.Helper()
	result, err := s.o.SyncProvider(context.Background(), "fake", time.Time{})
	require.NoError(s.t, err)
	return result
}

func (s *textSync) outbound() *OrchestratorResult {
	s.o.SetDirection(SyncDirectionOutbound)
	defer s.o.SetDirection(SyncDirectionBidirectional)
	return s.run()
}

func (s *textSync) local() *domain.Policy {
	s.t.Helper()
	policy, err := s.storage.GetPolicy(s.policyID)
	require.NoError(s.t, err)
	return policy
}

func (s *textSync) edit(content string) {
	policy := s.local()
	policy.Content = content
	require.NoError(s.t, s.storage.SavePolicy(policy))
}

// assertSettled runs a sync that must find nothing to do.
func (s *textSync) assertSettled(local string) {
	s.t.Helper()
	writes := len(s.p.writes)
	for _, result := range []*OrchestratorResult{s.run(), s.outbound()} {
		assert.Empty(s.t, result.Errors)
		assert.Zero(s.t, result.PullCount+result.PushCount+result.ConflictCount)
	}
	assert.Len(s.t, s.p.writes, writes)
	assert.Equal(s.t, local, s.local().Content)
}

func TestConvertingProvider_EachSideIsJudgedAgainstItsOwnCopy(t *testing.T) {
	s := newTextSync(t, true)
	result := s.run()
	require.Empty(t, result.Errors)
	require.Equal(t, 1, result.PushCount)
	s.assertSettled("- one")

	s.edit("- one\n- two")
	require.Equal(t, 1, s.outbound().PushCount)
	s.assertSettled("- one\n- two")
	assert.Equal(t, "* one\n* two", s.p.records["doc-1"]["content"])

	s.p.records["doc-1"]["content"] = "* theirs"
	require.Equal(t, 1, s.run().PullCount)
	s.assertSettled("* theirs")

	s.edit("- ours")
	s.p.records["doc-1"]["content"] = "* theirs again"
	assert.Equal(t, 1, s.run().ManualCount)
}

func TestConvertingProvider_WithoutACopyADifferenceIsAConflict(t *testing.T) {
	s := newTextSync(t, true)
	s.run()
	require.NoError(t, s.o.state.Update("fake", "policy/doc-1", func(e *EntityState) { *e = EntityState{} }))
	s.p.records["doc-1"]["content"] = "* theirs"

	assert.Equal(t, 1, s.run().ManualCount)
	assert.Equal(t, "- one", s.local().Content)
}

func TestConvertingProvider_LocalWinsSendsNoUnchangedField(t *testing.T) {
	s := newTextSync(t, true)
	s.run()
	s.p.records["doc-1"]["title"] = "Theirs"
	s.edit("- one")
	policy := s.local()
	policy.Name = "Ours"
	require.NoError(t, s.storage.SavePolicy(policy))
	s.p.writes = nil
	s.o.policy = ConflictPolicyLocalWins

	require.Empty(t, s.run().Errors)

	assert.Equal(t, []string{"title"}, s.p.writes)
}

func TestStrictProvider_AnotherFormIsNotStored(t *testing.T) {
	s := newTextSync(t, false)
	result := s.run()

	assert.Zero(t, result.PushCount)
	assert.Contains(t, strings.Join(result.Notes, "\n"), "something other than what was sent")
}

func TestCreate_NothingSentIsNotALostCreate(t *testing.T) {
	s := newTextSync(t, true)
	s.p.createErr = fmt.Errorf("%w: cannot render", ErrNothingSent)
	require.Len(t, s.run().Errors, 1)

	s.p.createErr = nil
	result := s.run()

	assert.Empty(t, result.Errors)
	assert.Equal(t, 1, result.PushCount)
}

func TestCreate_NothingSentKeepsAnEarlierLostCreate(t *testing.T) {
	s := newTextSync(t, true)
	s.p.createErr = errors.New("connection reset")
	require.Len(t, s.run().Errors, 1)

	s.p.createErr = fmt.Errorf("%w: quota", ErrNothingSent)
	s.o.SetRetryCreate([]string{"POL-0001"})
	require.Len(t, s.run().Errors, 1)

	s.p.createErr = nil
	s.o.SetRetryCreate(nil)
	result := s.run()

	assert.Contains(t, strings.Join(result.Errors, "\n"), "--retry-create POL-0001")
	assert.Empty(t, s.p.records)
}

func TestCreate_CreatedThenFailedIsLinked(t *testing.T) {
	s := newTextSync(t, true)
	s.p.createErr = fmt.Errorf("%w: formatting refused", ErrCreated)

	result := s.run()

	require.Len(t, result.Errors, 1)
	assert.Contains(t, result.Errors[0], "formatting refused")
	assert.Equal(t, "doc-1", s.local().ExternalIDs["fake"])
	s.p.createErr = nil
	s.assertSettled("- one")
	assert.Len(t, s.p.records, 1)
}

func TestMissingRecord_FailsTheRun(t *testing.T) {
	s := newTextSync(t, true)
	s.run()
	delete(s.p.records, "doc-1")

	result := s.run()

	require.Len(t, result.Errors, 1)
	assert.Contains(t, result.Errors[0], "entirely empty listing")
	_, failed := NewFailure("fake", result, nil)
	assert.True(t, failed)
}
