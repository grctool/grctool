// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package registry_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/registry"
	"github.com/stretchr/testify/require"
)

func TestLedgerBinder_AllocatesAndPersistsPolicyReference(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	binder, err := registry.LoadLedgerBinder(dir, nil)
	require.NoError(t, err)

	policy := &domain.Policy{ID: "drive-abc", Name: "Access"}
	require.NoError(t, binder.BindPolicy(policy))
	require.Equal(t, "POL-0001", policy.ReferenceID)

	reloaded, err := registry.LoadLedgerBinder(dir, nil)
	require.NoError(t, err)
	ref, ok := reloaded.Policies.GetReference("drive-abc")
	require.True(t, ok)
	require.Equal(t, "POL-0001", ref)
	require.True(t, reloaded.Policies.IsReferenceAllocated("POL-0001"))
}

func TestPolicyRegistry_SaveDoesNotTruncateLiveFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	r := registry.NewPolicyRegistry(dir)
	require.Equal(t, "POL-0001", r.RegisterPolicy(&domain.Policy{ID: "1", Name: "First"}))
	require.NoError(t, r.SaveRegistry())

	require.Equal(t, "POL-0002", r.RegisterPolicy(&domain.Policy{ID: "2", Name: "Second"}))
	require.NoError(t, r.SaveRegistry())

	tmp := filepath.Join(dir, "docs", "policy_registry.csv.tmp")
	_, err := os.Stat(tmp)
	require.True(t, os.IsNotExist(err), "atomic save must not leave a temp file behind")
	for _, path := range []string{filepath.Dir(tmp), filepath.Join(dir, "docs", "policy_registry.csv")} {
		info, err := os.Stat(path)
		require.NoError(t, err)
		require.Zero(t, info.Mode().Perm()&0077)
	}

	reloaded := registry.NewPolicyRegistry(dir)
	require.NoError(t, reloaded.LoadRegistry())
	require.True(t, reloaded.IsReferenceAllocated("POL-0001"))
	require.True(t, reloaded.IsReferenceAllocated("POL-0002"))
	require.Equal(t, "POL-0003", reloaded.RegisterPolicy(&domain.Policy{ID: "3"}))
}

func TestAllocatorRestoreRejectsAnUnrelatedPath(t *testing.T) {
	dir := t.TempDir()
	allocator, err := registry.OpenAllocator(dir, nil, nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, allocator.Close()) })
	unrelated := filepath.Join(dir, "unrelated.txt")
	require.NoError(t, os.WriteFile(unrelated, []byte("unchanged"), 0600))
	require.ErrorContains(t, allocator.Restore(registry.LedgerSnapshot{unrelated: nil}), "unexpected ledger path")
	data, err := os.ReadFile(unrelated)
	require.NoError(t, err)
	require.Equal(t, "unchanged", string(data))
}

func TestPolicyRegistry_EmptyLiveFileDoesNotReissueAfterSuccessfulSave(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	r := registry.NewPolicyRegistry(dir)
	require.Equal(t, "POL-0001", r.RegisterPolicy(&domain.Policy{ID: "1"}))
	require.NoError(t, r.SaveRegistry())

	// Simulate the old os.Create crash window: the live file is emptied after
	// a successful save. A subsequent save of the in-memory ledger must restore
	// the allocation rather than starting over at firstRefNum.
	live := filepath.Join(dir, "docs", "policy_registry.csv")
	require.NoError(t, os.WriteFile(live, nil, 0644))
	require.NoError(t, r.SaveRegistry())

	reloaded := registry.NewPolicyRegistry(dir)
	require.NoError(t, reloaded.LoadRegistry())
	require.True(t, reloaded.IsReferenceAllocated("POL-0001"), "crash-window empty file must not reissue POL-0001 after a later atomic save")
}
