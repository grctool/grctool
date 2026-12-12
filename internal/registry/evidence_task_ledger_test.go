// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package registry_test

import (
	"testing"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// G-B2a: a hand-placed task that already holds ET-0001 must keep it; the next
// allocation returns ET-0002.
func TestEvidenceTaskLedger_AllocationSkipsReferencesOnDisk(t *testing.T) {
	r := registry.NewEvidenceTaskRegistry(t.TempDir())
	onDisk := []domain.EvidenceTask{
		{ID: "999", ReferenceID: "ET-0001", Name: "Hand placed"},
		{ID: "1000", ReferenceID: "ET-0003", Name: "Also hand placed"},
	}
	assert.Empty(t, r.BindExisting(onDisk))

	assert.Equal(t, "ET-0004", r.RegisterTask(&domain.EvidenceTask{ID: "local-1"}))
	ref, ok := r.GetReference("999")
	require.True(t, ok)
	assert.Equal(t, "ET-0001", ref)
}

// G-B2a: ET1, ET-1 and ET-0001 are one reference.
func TestEvidenceTaskLedger_SpellingsOfOneReferenceCollide(t *testing.T) {
	r := registry.NewEvidenceTaskRegistry(t.TempDir())
	r.BindExisting([]domain.EvidenceTask{{ID: "5", ReferenceID: "ET1"}})

	conflicts := r.BindExisting([]domain.EvidenceTask{{ID: "6", ReferenceID: "ET-0001"}})
	require.Len(t, conflicts, 1)
	assert.Equal(t, "5", conflicts[0].HolderTaskID)
	assert.Equal(t, "ET1", mustRef(t, r, "5"), "the spelling the file used is kept")
	_, bound := r.GetReference("6")
	assert.False(t, bound, "the second claimant must not be given the reference or a new one")
}

// G-B2a: the ledger rejects reassignment of a reference or of an entity.
func TestEvidenceTaskLedger_ReassignmentRejected(t *testing.T) {
	r := registry.NewEvidenceTaskRegistry(t.TempDir())
	r.BindExisting([]domain.EvidenceTask{{ID: "10", ReferenceID: "ET-0002"}})

	// A different task cannot take ET-0002.
	conflicts := r.BindExisting([]domain.EvidenceTask{{ID: "11", ReferenceID: "ET-0002"}})
	require.Len(t, conflicts, 1)

	// The same task cannot move to another reference.
	conflicts = r.BindExisting([]domain.EvidenceTask{{ID: "10", ReferenceID: "ET-0009"}})
	require.Len(t, conflicts, 1)
	assert.Equal(t, "ET-0002", mustRef(t, r, "10"))
}

// G-B2a: references of files that cannot be parsed are still taken.
func TestEvidenceTaskLedger_ReservedReferencesAreNotAllocated(t *testing.T) {
	r := registry.NewEvidenceTaskRegistry(t.TempDir())
	r.ReserveReferences([]string{"ET-0001", "ET-0002", "not-a-reference"})
	assert.Equal(t, "ET-0003", r.RegisterTask(&domain.EvidenceTask{ID: "local-1"}))
	assert.True(t, r.IsReferenceAllocated("ET-0001"))
}

// G-B2a: bound hand-placed references survive a save and reload, so a later
// run cannot reissue them even if the file is gone.
func TestEvidenceTaskLedger_BindingsPersist(t *testing.T) {
	dir := t.TempDir()
	r := registry.NewEvidenceTaskRegistry(dir)
	r.BindExisting([]domain.EvidenceTask{{ID: "999", ReferenceID: "ET-0001"}})
	require.NoError(t, r.SaveRegistry())

	again := registry.NewEvidenceTaskRegistry(dir)
	require.NoError(t, again.LoadRegistry())
	assert.Equal(t, "ET-0002", again.RegisterTask(&domain.EvidenceTask{ID: "local-1"}))
}

// A removed task retires its reference; it is not handed out again.
func TestEvidenceTaskLedger_RemovedReferenceIsRetired(t *testing.T) {
	dir := t.TempDir()
	r := registry.NewEvidenceTaskRegistry(dir)
	r.RegisterTask(&domain.EvidenceTask{ID: "a"})
	require.True(t, r.RemoveTask("a"))
	require.NoError(t, r.SaveRegistry())

	again := registry.NewEvidenceTaskRegistry(dir)
	require.NoError(t, again.LoadRegistry())
	assert.True(t, again.IsReferenceAllocated("ET-0001"))
	assert.Equal(t, "ET-0002", again.RegisterTask(&domain.EvidenceTask{ID: "b"}))
}

func mustRef(t *testing.T, r *registry.EvidenceTaskRegistry, id string) string {
	t.Helper()
	ref, ok := r.GetReference(id)
	require.True(t, ok, "no reference for %s", id)
	return ref
}
