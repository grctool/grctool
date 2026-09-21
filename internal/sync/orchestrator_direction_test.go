// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package sync

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/interfaces"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseSyncDirection(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		in   string
		want SyncDirection
	}{
		{"", SyncDirectionBidirectional},
		{"inbound", SyncDirectionInbound},
		{"  OUTBOUND ", SyncDirectionOutbound},
		{"bidirectional", SyncDirectionBidirectional},
	} {
		got, err := ParseSyncDirection(tc.in)
		require.NoError(t, err, "input %q", tc.in)
		assert.Equal(t, tc.want, got)
	}

	_, err := ParseSyncDirection("sideways")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid sync direction")
}

func TestSyncDirection_Permissions(t *testing.T) {
	t.Parallel()

	assert.True(t, SyncDirectionBidirectional.AllowsPull())
	assert.True(t, SyncDirectionBidirectional.AllowsPush())
	assert.True(t, SyncDirectionInbound.AllowsPull())
	assert.False(t, SyncDirectionInbound.AllowsPush())
	assert.False(t, SyncDirectionOutbound.AllowsPull())
	assert.True(t, SyncDirectionOutbound.AllowsPush())

	// The zero value is the default, so an orchestrator built before
	// directions existed keeps behaving bidirectionally.
	var unset SyncDirection
	assert.True(t, unset.AllowsPull())
	assert.True(t, unset.AllowsPush())
	assert.Equal(t, "bidirectional", unset.String())
}

// remoteChangeProvider returns a provider with one remote-only policy change.
func remoteChangeProvider(name string) *stubSyncProvider {
	sp := newStubSyncProvider(name)
	sp.changeSet = &interfaces.ChangeSet{
		Provider: name,
		Changes: []interfaces.ChangeEntry{
			{EntityType: "policy", EntityID: "pol-1", ChangeType: "created", Hash: "hash-a", ModifiedAt: time.Now()},
		},
	}
	sp.policies["pol-1"] = &domain.Policy{
		ID: "POL-0001", Name: "Policy A", ExternalIDs: map[string]string{name: "pol-1"},
	}
	return sp
}

func TestSyncProvider_InboundDoesNotWriteToTheProvider(t *testing.T) {
	t.Parallel()

	sp := remoteChangeProvider("test-provider")
	// A locally-edited entity: under local_wins this would be pushed.
	sp.changeSet.Changes = append(sp.changeSet.Changes, interfaces.ChangeEntry{
		EntityType: "policy", EntityID: "pol-2", ChangeType: "updated", Hash: "synced-hash", ModifiedAt: time.Now(),
	})

	store := newStubStorageService()
	local := &domain.Policy{
		ID:          "POL-0002",
		Name:        "Policy B",
		ExternalIDs: map[string]string{"test-provider": "pol-2"},
		SyncMetadata: &domain.SyncMetadata{
			LastSyncTime: map[string]time.Time{"test-provider": time.Now().Add(-time.Hour)},
			// "local" holds the current local hash; differing from the
			// per-provider hash is what marks the entity locally changed.
			ContentHash: map[string]string{"test-provider": "synced-hash", "local": "edited-hash"},
		},
	}
	require.NoError(t, store.SavePolicy(local))
	store.allPolicies = []domain.Policy{*local}

	orch := newTestOrchestrator(t, store, ConflictPolicyLocalWins, sp)
	orch.SetDirection(SyncDirectionInbound)
	require.Equal(t, SyncDirectionInbound, orch.Direction())

	result, err := orch.SyncProvider(context.Background(), "test-provider", time.Time{})
	require.NoError(t, err)

	assert.Equal(t, 1, result.PullCount, "the remote-only change is still imported")
	assert.Zero(t, result.PushCount, "an inbound run writes nothing back")
	assert.Empty(t, sp.pushed)
	assert.Equal(t, 1, result.SkippedCount, "the local winner is recorded as deferred")
}

func TestSyncProvider_OutboundDoesNotWriteLocalStorage(t *testing.T) {
	t.Parallel()

	sp := remoteChangeProvider("test-provider")
	store := newStubStorageService()

	orch := newTestOrchestrator(t, store, ConflictPolicyRemoteWins, sp)
	orch.SetDirection(SyncDirectionOutbound)

	result, err := orch.SyncProvider(context.Background(), "test-provider", time.Time{})
	require.NoError(t, err)

	assert.Zero(t, result.PullCount, "an outbound run applies nothing locally")
	assert.Equal(t, 1, result.SkippedCount)
	assert.Empty(t, store.saved, "the remote change never reached local storage")
}

func TestSyncProvider_OutboundPublishesLocalEntities(t *testing.T) {
	t.Parallel()

	sp := newStubSyncProvider("test-provider")
	sp.changeSet = &interfaces.ChangeSet{Provider: "test-provider"}

	store := newStubStorageService()
	// A policy that has never reached the provider: it produces no remote
	// change, so only the publish pass can export it.
	store.allPolicies = []domain.Policy{{ID: "POL-0001", Name: "Policy A"}}
	store.allControls = []domain.Control{{ID: "CTL-0001", Name: "Control A"}}
	store.allTasks = []domain.EvidenceTask{{ID: "ET-0001", Name: "Task A"}}

	orch := newTestOrchestrator(t, store, ConflictPolicyManual, sp)
	orch.SetDirection(SyncDirectionOutbound)

	result, err := orch.SyncProvider(context.Background(), "test-provider", time.Time{})
	require.NoError(t, err)

	assert.Equal(t, 3, result.PushCount, "every supported entity type is published")
	assert.Len(t, sp.pushed, 3)
	assert.Empty(t, result.Errors)
}

func TestSyncProvider_BidirectionalPublishesUnpublishedLocals(t *testing.T) {
	t.Parallel()

	sp := newStubSyncProvider("test-provider")
	sp.changeSet = &interfaces.ChangeSet{Provider: "test-provider"}

	store := newStubStorageService()
	store.allPolicies = []domain.Policy{
		{ID: "POL-0001", Name: "Never pushed"},
		{ID: "POL-0002", Name: "Already mapped", ExternalIDs: map[string]string{"test-provider": "remote-2"}},
	}

	orch := newTestOrchestrator(t, store, ConflictPolicyManual, sp)

	result, err := orch.SyncProvider(context.Background(), "test-provider", time.Time{})
	require.NoError(t, err)

	assert.Equal(t, 1, result.PushCount, "bidirectional must export locals the provider has never seen")
	require.Len(t, sp.pushed, 1)
	pushed, ok := sp.pushed[0].(*domain.Policy)
	require.True(t, ok)
	assert.Equal(t, "POL-0001", pushed.ID)
}

func TestSyncProvider_InboundStillDoesNotPublish(t *testing.T) {
	t.Parallel()

	sp := newStubSyncProvider("test-provider")
	sp.changeSet = &interfaces.ChangeSet{Provider: "test-provider"}
	store := newStubStorageService()
	store.allPolicies = []domain.Policy{{ID: "POL-0001", Name: "Never pushed"}}

	orch := newTestOrchestrator(t, store, ConflictPolicyManual, sp)
	orch.SetDirection(SyncDirectionInbound)

	result, err := orch.SyncProvider(context.Background(), "test-provider", time.Time{})
	require.NoError(t, err)
	assert.Zero(t, result.PushCount)
	assert.Empty(t, sp.pushed)
}

// externalIDAssigningProvider models a provider that mints a remote identifier
// the first time it sees an entity, the way Drive does when it creates a Doc.
type externalIDAssigningProvider struct {
	*stubSyncProvider
	next int
}

func (e *externalIDAssigningProvider) PushPolicy(ctx context.Context, policy *domain.Policy) error {
	if err := e.stubSyncProvider.PushPolicy(ctx, policy); err != nil {
		return err
	}
	if policy.ExternalIDs == nil {
		policy.ExternalIDs = map[string]string{}
	}
	if policy.ExternalIDs[e.name] == "" {
		e.next++
		policy.ExternalIDs[e.name] = fmt.Sprintf("remote-%d", e.next)
	}
	return nil
}

func TestSyncProvider_OutboundPersistsNewExternalIDs(t *testing.T) {
	t.Parallel()

	sp := &externalIDAssigningProvider{stubSyncProvider: newStubSyncProvider("test-provider")}
	sp.changeSet = &interfaces.ChangeSet{Provider: "test-provider"}

	store := newStubStorageService()
	store.allPolicies = []domain.Policy{{ID: "POL-0001", Name: "Policy A"}}

	orch := newTestOrchestrator(t, store, ConflictPolicyManual, sp)
	orch.SetDirection(SyncDirectionOutbound)

	result, err := orch.SyncProvider(context.Background(), "test-provider", time.Time{})
	require.NoError(t, err)
	assert.Equal(t, 1, result.PushCount)

	// The mapping was written back, or the next outbound run would create a
	// second remote copy instead of updating this one.
	require.Len(t, store.saved, 1)
	saved, ok := store.saved[0].(*domain.Policy)
	require.True(t, ok)
	assert.Equal(t, "remote-1", saved.ExternalIDs["test-provider"])
	require.NotNil(t, saved.SyncMetadata)
	assert.False(t, saved.SyncMetadata.LastSyncTime["test-provider"].IsZero())
}

func TestSyncProvider_OutboundCollectsPublishFailures(t *testing.T) {
	t.Parallel()

	sp := newStubSyncProvider("test-provider")
	sp.changeSet = &interfaces.ChangeSet{Provider: "test-provider"}
	sp.pushPolicyErr = fmt.Errorf("quota exceeded")

	store := newStubStorageService()
	store.allPolicies = []domain.Policy{{ID: "POL-0001", Name: "Policy A"}}
	store.allControlsErr = fmt.Errorf("controls unreadable")
	store.allTasks = []domain.EvidenceTask{{ID: "ET-0001", Name: "Task A"}}

	orch := newTestOrchestrator(t, store, ConflictPolicyManual, sp)
	orch.SetDirection(SyncDirectionOutbound)

	result, err := orch.SyncProvider(context.Background(), "test-provider", time.Time{})
	require.NoError(t, err, "one unpublishable entity must not abandon the run")

	assert.Equal(t, 1, result.PushCount, "the evidence task still published")
	require.Len(t, result.Errors, 2)
	assert.Contains(t, result.Errors[0], "publish policy POL-0001")
	assert.Contains(t, result.Errors[1], "controls unreadable")
}

// readOnlyProvider reports no write support, like a provider configured for
// import only.
type readOnlyProvider struct {
	*stubSyncProvider
}

func (r *readOnlyProvider) Capabilities() interfaces.ProviderCapabilities {
	return interfaces.ProviderCapabilities{SupportsPolicies: true, SupportsChangeDetect: true}
}

func TestSyncProvider_OutboundOnReadOnlyProvider(t *testing.T) {
	t.Parallel()

	sp := &readOnlyProvider{stubSyncProvider: newStubSyncProvider("test-provider")}
	sp.changeSet = &interfaces.ChangeSet{Provider: "test-provider"}

	store := newStubStorageService()
	store.allPolicies = []domain.Policy{{ID: "POL-0001", Name: "Policy A"}}

	orch := newTestOrchestrator(t, store, ConflictPolicyManual, sp)
	orch.SetDirection(SyncDirectionOutbound)

	result, err := orch.SyncProvider(context.Background(), "test-provider", time.Time{})
	require.NoError(t, err)
	assert.Zero(t, result.PushCount)
	require.Len(t, result.Errors, 1)
	assert.Contains(t, result.Errors[0], "does not support writes")
}

func TestSyncProvider_DirectionIsRecordedInTheAuditTrail(t *testing.T) {
	t.Parallel()

	sp := remoteChangeProvider("test-provider")
	store := newStubStorageService()

	orch := newTestOrchestrator(t, store, ConflictPolicyManual, sp)
	trail := NewAuditTrail(t.TempDir(), nil)
	orch.SetAuditTrail(trail)
	orch.SetDirection(SyncDirectionOutbound)

	_, err := orch.SyncProvider(context.Background(), "test-provider", time.Time{})
	require.NoError(t, err)

	files, err := trail.List()
	require.NoError(t, err)
	require.Len(t, files, 1)

	runID := strings.TrimSuffix(strings.TrimPrefix(files[0], "sync-"), ".yaml")
	log, err := trail.Load(runID)
	require.NoError(t, err)

	var skipped []AuditEntry
	for _, e := range log.Entries {
		if e.Operation == "skipped" {
			skipped = append(skipped, e)
		}
	}
	require.Len(t, skipped, 1, "the suppressed import is on the record, not a silent gap")
	assert.Equal(t, DirectionInbound, skipped[0].Direction)
	assert.Equal(t, "pol-1", skipped[0].EntityID)
	assert.Contains(t, skipped[0].Details, "direction=outbound")
}
