// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package sync

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestStateUsesLinkedTopFolderAndPreservesMode(t *testing.T) {
	dataDir, linked := t.TempDir(), t.TempDir()
	require.NoError(t, os.Symlink(linked, filepath.Join(dataDir, ".sync")))
	store := NewStateStore(dataDir)
	change := func(state *EntityState) { state.RemoteHash = "recorded" }
	require.NoError(t, store.Update("provider", "policy/one", change))
	path := filepath.Join(linked, "state", "provider.json")
	require.NoError(t, os.Chmod(path, 0o660))
	require.NoError(t, store.Update("provider", "policy/two", change))
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o660), info.Mode().Perm())
	states, err := store.Load("provider")
	require.NoError(t, err)
	require.Len(t, states, 2)

	outside := t.TempDir()
	require.NoError(t, os.Rename(filepath.Join(linked, "state"), filepath.Join(linked, "old-state")))
	require.NoError(t, os.Symlink(outside, filepath.Join(linked, "state")))
	err = store.Update("provider", "policy/three", change)
	require.ErrorContains(t, err, filepath.Join(dataDir, ".sync", "state"))
	require.NoFileExists(t, filepath.Join(outside, "provider.json"))
}

func TestAuditTrailRespectsSelectedFolderAndPrivateDefaults(t *testing.T) {
	dataDir, linked := t.TempDir(), t.TempDir()
	require.NoError(t, os.Symlink(linked, filepath.Join(dataDir, ".audit")))
	trail := NewDataAuditTrail(dataDir, filepath.Join(dataDir, ".audit", "sync"), nil)
	log := trail.NewAuditLog("fixture", []string{"provider"})
	require.NoError(t, trail.Save(log))
	file := filepath.Join(linked, "sync", logFilename(log.RunID))
	info, err := os.Stat(file)
	require.NoError(t, err)
	require.Zero(t, info.Mode().Perm()&0o077)
	require.NoError(t, os.Chmod(file, 0o660))
	require.NoError(t, trail.Save(log))
	info, err = os.Stat(file)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o660), info.Mode().Perm())
	_, err = trail.Load("../foreign")
	require.ErrorContains(t, err, "invalid audit run ID")
	require.NoError(t, os.Symlink(file, filepath.Join(linked, "sync", logFilename("linked"))))
	_, err = trail.Load("linked")
	require.ErrorContains(t, err, "grctool does not follow links inside storage folders")
}
