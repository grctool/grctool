// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package registry_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A data directory written before POL-NNNN: P<n> rows, including retired ones.
const legacyPolicyLedger = "policy_id,reference,name,framework,status,retired\n" +
	"11,P36,Access Control,SOC2,active,false\n" +
	"12,P1000,Auto numbered,SOC2,active,false\n" +
	"13,P1001,Dropped,SOC2,active,true\n"

func writePolicyLedger(t *testing.T, dir, body string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "docs"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "docs", "policy_registry.csv"), []byte(body), 0o644))
}

// New policies get POL-NNNN from POL-0001; old P<n> rows stay valid and are
// never renumbered, across a reload and the next allocation.
func TestPolicyLedger_MixedLegacyAndPOLReferences(t *testing.T) {
	dir := t.TempDir()
	writePolicyLedger(t, dir, legacyPolicyLedger)

	r := registry.NewPolicyRegistry(dir)
	require.NoError(t, r.LoadRegistry())
	assert.Equal(t, "POL-0001", r.RegisterPolicy(&domain.Policy{ID: "local-1", Name: "New"}))
	// A hand-placed POL-0002 claim is well-formed and kept.
	assert.Empty(t, r.BindExisting([]domain.Policy{{ID: "hand", ReferenceID: "POL-0002", Name: "Hand"}}))
	assert.Equal(t, "POL-0003", r.RegisterPolicy(&domain.Policy{ID: "local-2", Name: "Newer"}))
	require.NoError(t, r.SaveRegistry())

	again := registry.NewPolicyRegistry(dir)
	require.NoError(t, again.LoadRegistry())
	for id, want := range map[string]string{"11": "P36", "12": "P1000", "local-1": "POL-0001", "hand": "POL-0002", "local-2": "POL-0003"} {
		got, ok := again.GetReference(id)
		require.True(t, ok, id)
		assert.Equal(t, want, got, id)
	}
	assert.True(t, again.IsReferenceAllocated("P1001"), "a retired P<n> stays taken")
	assert.Equal(t, "POL-0004", again.RegisterPolicy(&domain.Policy{ID: "local-3"}))
	// P<n> claims keep working for lookup and are not rebound.
	id, ok := again.GetPolicyID("P36")
	require.True(t, ok)
	assert.Equal(t, "11", id)
}

func TestPolicyLedger_SkipsPOLReferencesOnDisk(t *testing.T) {
	r := registry.NewPolicyRegistry(t.TempDir())
	r.BindExisting([]domain.Policy{{ID: "a", ReferenceID: "POL-0001"}})
	r.ReserveReferences([]string{"POL-0002"})
	assert.Equal(t, "POL-0003", r.RegisterPolicy(&domain.Policy{ID: "new"}))
}

func TestPolicyLedger_ClaimHeldByAnotherIsRejected(t *testing.T) {
	r := registry.NewPolicyRegistry(t.TempDir())
	r.BindExisting([]domain.Policy{{ID: "a", ReferenceID: "POL-0001"}})
	conflicts := r.BindExisting([]domain.Policy{{ID: "b", ReferenceID: "POL-1"}})
	require.Len(t, conflicts, 1, "POL-1 is POL-0001")
	assert.Equal(t, "a", conflicts[0].HolderTaskID)
}

func TestPolicyReferenceValidity(t *testing.T) {
	for _, ok := range []string{"POL-0001", "POL-12", "P36", "P1000", "pol-1", "p36"} {
		assert.True(t, registry.ValidPolicyReference(ok), ok)
	}
	for _, bad := range []string{"", "POL-", "POLICY-1", "ET-0001", "C1"} {
		assert.False(t, registry.ValidPolicyReference(bad), bad)
	}
}

func TestControlReferenceValidity(t *testing.T) {
	for _, ok := range []string{"CC6.1", "CC-06.1", "AC1", "SO-19", "A1.2", "A.5.1", "AC-2(1)", "cc6.1"} {
		assert.True(t, registry.ValidControlReference(ok), ok)
	}
	for _, bad := range []string{"", "6.1", "CC", "CC 6.1", "C-"} {
		assert.False(t, registry.ValidControlReference(bad), bad)
	}
}

func TestControlLedger_BindExistingAndConflict(t *testing.T) {
	r := registry.NewControlRegistry(t.TempDir())
	assert.Empty(t, r.BindExisting([]domain.Control{{ID: "1", ReferenceID: "CC6.1"}, {ID: "2", ReferenceID: "weird ref"}}))
	conflicts := r.BindExisting([]domain.Control{{ID: "3", ReferenceID: "CC6.1"}})
	require.Len(t, conflicts, 1)
	_, bound := r.GetReference("2")
	assert.False(t, bound, "a malformed claim does not consume a reference")
}
