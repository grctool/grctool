// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package registry_test

import (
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
	require.Equal(t, "P1000", policy.ReferenceID)

	reloaded, err := registry.LoadLedgerBinder(dir, nil)
	require.NoError(t, err)
	ref, ok := reloaded.Policies.GetReference("drive-abc")
	require.True(t, ok)
	require.Equal(t, "P1000", ref)
	require.True(t, reloaded.Policies.IsReferenceAllocated("P1000"))
}
