// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package registry_test

import (
	"strings"
	"sync"
	"testing"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeScanner map[registry.Kind][]registry.FileClaim

func (f fakeScanner) ScanFileClaims(k registry.Kind) ([]registry.FileClaim, error) { return f[k], nil }

func TestReferenceKey(t *testing.T) {
	same := [][]string{
		{"CC6.1", "CC-6.1", "CC-06.1", "cc6.1", "Cc-06.01"},
		{"POL-1", "pol-0001", "POL0001", "POL-0001"},
		{"P36", "p36", "P-36"},
		{"ET1", "ET-0001", "et-1"},
		{"A.5.1", "a5.1", "A-5-1"},
		{"AC-2(1)", "ac2(1)", "AC-02(01)"},
	}
	for _, group := range same {
		for _, other := range group[1:] {
			assert.Equal(t, registry.ReferenceKey(group[0]), registry.ReferenceKey(other), "%s vs %s", group[0], other)
			assert.True(t, domain.StructuralReferencesEquivalent(group[0], other), "%s vs %s", group[0], other)
		}
	}
	different := [][2]string{
		{"CC6.1", "CC6.10"}, {"CC6.1", "CC6"}, {"AC-2(1)", "AC-2(10)"}, {"AC-2(1)", "AC-2"},
		{"P36", "POL-36"}, {"A.5.1", "A.5.10"}, {"CC6.1", "AC6.1"}, {"C1", "CC1"},
	}
	for _, pair := range different {
		assert.NotEqual(t, registry.ReferenceKey(pair[0]), registry.ReferenceKey(pair[1]), "%s vs %s", pair[0], pair[1])
		assert.False(t, domain.StructuralReferencesEquivalent(pair[0], pair[1]), "%s vs %s", pair[0], pair[1])
	}
	assert.Equal(t, "OTHER", registry.ReferenceKey(" other "))
	assert.False(t, domain.StructuralReferencesEquivalent("Other", "Other"))
}

func TestCheckNativeControlReference(t *testing.T) {
	for _, ok := range []string{"CC6.1", "CC-06.1", "AC1", "SO-19", "A.5.1", "AC-2(1)", "cc6.1"} {
		assert.NoError(t, registry.CheckNativeControlReference(ok), ok)
	}
	for _, bad := range []string{"C1", "c12", "C-4"} {
		err := registry.CheckNativeControlReference(bad)
		require.Error(t, err, bad)
		assert.Contains(t, err.Error(), "C<n> series, which provider sync issues")
	}
	assert.Error(t, registry.CheckNativeControlReference("whatever 1"))
}

func openAlloc(t *testing.T, dir string, scan registry.Scanner) *registry.Allocator {
	t.Helper()
	a, err := registry.OpenAllocator(dir, scan, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = a.Close() })
	return a
}

// Findings 2, 4, 5: every way an entity file can hold a reference.
func TestAllocator_ReservesEveryReferenceAFileHolds(t *testing.T) {
	scan := fakeScanner{registry.KindPolicy: {
		{Path: "a.json", EntityID: "a", Reference: "POL-0001", NameReference: "POL-0001"},
		{Path: "b.json", Reference: "POL-0002", NameReference: "POL-0002"},                // no id
		{Path: "c.json", Unreadable: true, NameReference: "POL-0003"},                     // not JSON
		{Path: "d.json", EntityID: "d", Reference: "POL-0004", NameReference: "POL-0007"}, // name differs
		{Path: "e.json", EntityID: "e", Reference: "pol-5", NameReference: "pol-5"},       // spelling
	}}
	a := openAlloc(t, t.TempDir(), scan)
	got, err := a.Policies.RegisterPolicyChecked(&domain.Policy{ID: "new"})
	require.NoError(t, err)
	for _, held := range []string{"POL-0001", "POL-0002", "POL-0003", "POL-0004", "POL-0005", "POL-0007"} {
		assert.NotEqual(t, registry.ReferenceKey(held), registry.ReferenceKey(got), held)
	}
}

// A reservation made for a file with no id outlives the file.
func TestAllocator_ReservationIsPersisted(t *testing.T) {
	dir := t.TempDir()
	a := openAlloc(t, dir, fakeScanner{registry.KindPolicy: {{Path: "b.json", Reference: "POL-0001", NameReference: "POL-0001"}}})
	require.NoError(t, a.Save())
	require.NoError(t, a.Close())

	again := openAlloc(t, dir, fakeScanner{}) // the file is gone
	ref, err := again.Policies.RegisterPolicyChecked(&domain.Policy{ID: "new"})
	require.NoError(t, err)
	assert.Equal(t, "POL-0002", ref)
}

// A reserved reference is released to the file once the file gets an id.
func TestAllocator_FileGainingIDTakesItsReservation(t *testing.T) {
	dir := t.TempDir()
	a := openAlloc(t, dir, fakeScanner{registry.KindPolicy: {{Path: "b.json", Reference: "POL-0001", NameReference: "POL-0001"}}})
	require.NoError(t, a.Save())
	require.NoError(t, a.Close())

	again := openAlloc(t, dir, fakeScanner{registry.KindPolicy: {{Path: "b.json", EntityID: "b", Reference: "POL-0001", NameReference: "POL-0001"}}})
	ref, ok := again.Policies.GetReference("b")
	require.True(t, ok)
	assert.Equal(t, "POL-0001", ref)
	assert.Empty(t, again.Warnings)
}

func TestAllocator_RetiredAndLowerCaseLedgerRows(t *testing.T) {
	dir := t.TempDir()
	tasks := registry.NewEvidenceTaskRegistry(dir)
	tasks.RegisterTask(&domain.EvidenceTask{ID: "old"})
	require.True(t, tasks.RemoveTask("old"))
	require.NoError(t, tasks.SaveRegistry())

	a := openAlloc(t, dir, nil)
	assert.Equal(t, "ET-0002", a.Tasks.RegisterTask(&domain.EvidenceTask{ID: "new"}))
	assert.True(t, a.Tasks.IsReferenceAllocated("et-0001"))
}

// Finding 7: the warning says the claim was rejected, names the file, and the
// entity is not rebound.
func TestAllocator_ClashWarningNamesFile(t *testing.T) {
	scan := fakeScanner{registry.KindEvidenceTask: {
		{Path: "/d/ET-0001_a_A.json", EntityID: "a", Reference: "ET-0001", NameReference: "ET-0001"},
		{Path: "/d/ET-0001_b_B.json", EntityID: "b", Reference: "ET-0001", NameReference: "ET-0001"},
	}}
	a := openAlloc(t, t.TempDir(), scan)
	require.Len(t, a.Warnings, 1)
	w := a.Warnings[0]
	assert.Contains(t, w, "/d/ET-0001_b_B.json")
	assert.Contains(t, w, "claim was rejected")
	assert.Contains(t, w, "file was not changed")
	assert.NotContains(t, w, "bound to")
	_, bound := a.Tasks.GetReference("b")
	assert.False(t, bound)
}

// Finding 1: parallel allocators never issue the same reference and never lose
// a ledger row.
func TestAllocator_ParallelOpensIssueDistinctReferences(t *testing.T) {
	dir := t.TempDir()
	const n = 24
	refs := make([]string, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			a, err := registry.OpenAllocator(dir, nil, nil)
			if err != nil {
				t.Errorf("open: %v", err)
				return
			}
			defer a.Close()
			ref, _ := a.Policies.RegisterPolicyChecked(&domain.Policy{ID: "p" + strings.Repeat("x", i)})
			refs[i] = ref
			if err := a.Save(); err != nil {
				t.Errorf("save: %v", err)
			}
		}(i)
	}
	wg.Wait()
	seen := map[string]bool{}
	for _, r := range refs {
		assert.False(t, seen[r], "%s issued twice", r)
		seen[r] = true
	}
	final := registry.NewPolicyRegistry(dir)
	require.NoError(t, final.LoadRegistry())
	assert.Len(t, final.GetAllEntries(), n, "every allocation is in the ledger")
}
