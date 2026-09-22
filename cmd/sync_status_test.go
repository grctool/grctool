// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/storage"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ---------------------------------------------------------------------------
// isStale
// ---------------------------------------------------------------------------

func TestIsStale_NeverSynced(t *testing.T) {
	now := time.Date(2026, 9, 21, 12, 0, 0, 0, time.UTC)

	assert.True(t, isStale(nil, now, 7*24*time.Hour))
	assert.True(t, isStale(&domain.SyncMetadata{}, now, 7*24*time.Hour))
	assert.True(t, isStale(&domain.SyncMetadata{LastSyncTime: map[string]time.Time{}}, now, 7*24*time.Hour))
}

func TestIsStale_OlderThanThreshold(t *testing.T) {
	now := time.Date(2026, 9, 21, 12, 0, 0, 0, time.UTC)
	threshold := 7 * 24 * time.Hour

	meta := &domain.SyncMetadata{LastSyncTime: map[string]time.Time{
		"tugboat": now.Add(-8 * 24 * time.Hour),
	}}
	assert.True(t, isStale(meta, now, threshold))

	// Newest across providers is still older than the threshold.
	meta = &domain.SyncMetadata{LastSyncTime: map[string]time.Time{
		"tugboat": now.Add(-30 * 24 * time.Hour),
		"gdrive":  now.Add(-10 * 24 * time.Hour),
	}}
	assert.True(t, isStale(meta, now, threshold))
}

func TestIsStale_WithinThreshold(t *testing.T) {
	now := time.Date(2026, 9, 21, 12, 0, 0, 0, time.UTC)
	threshold := 7 * 24 * time.Hour

	meta := &domain.SyncMetadata{LastSyncTime: map[string]time.Time{
		"tugboat": now.Add(-1 * time.Hour),
	}}
	assert.False(t, isStale(meta, now, threshold))

	// Newest across providers is within the threshold even though another
	// provider's timestamp is old.
	meta = &domain.SyncMetadata{LastSyncTime: map[string]time.Time{
		"tugboat": now.Add(-30 * 24 * time.Hour),
		"gdrive":  now.Add(-1 * time.Hour),
	}}
	assert.False(t, isStale(meta, now, threshold))
}

// ---------------------------------------------------------------------------
// parseStaleAfter
// ---------------------------------------------------------------------------

func TestParseStaleAfter(t *testing.T) {
	d, err := parseStaleAfter("")
	require.NoError(t, err)
	assert.Equal(t, defaultStaleAfter, d)

	d, err = parseStaleAfter("168h")
	require.NoError(t, err)
	assert.Equal(t, 168*time.Hour, d)

	d, err = parseStaleAfter("7d")
	require.NoError(t, err)
	assert.Equal(t, 7*24*time.Hour, d)

	d, err = parseStaleAfter("0.5d")
	require.NoError(t, err)
	assert.Equal(t, 12*time.Hour, d)

	_, err = parseStaleAfter("not-a-duration")
	require.Error(t, err)

	_, err = parseStaleAfter("-1h")
	require.Error(t, err)

	_, err = parseStaleAfter("-1d")
	require.Error(t, err)
}

// ---------------------------------------------------------------------------
// grctool sync status command
// ---------------------------------------------------------------------------

// newSyncStatusTestCmd builds a standalone cobra command wired to
// runSyncStatus with the same flags registered on syncStatusCmd, so tests
// don't depend on the global command tree.
func newSyncStatusTestCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:  "status",
		RunE: runSyncStatus,
	}
	cmd.Flags().Bool("conflicts", false, "")
	cmd.Flags().Bool("json", false, "")
	cmd.Flags().Bool("stale", false, "")
	cmd.Flags().String("stale-after", "7d", "")
	return cmd
}

// seedSyncStatusFixtures writes one fresh and one stale policy into the
// given data directory so command-level tests can exercise real storage.
func seedSyncStatusFixtures(t *testing.T, dataDir string) {
	t.Helper()

	store, err := storage.NewStorage(config.StorageConfig{DataDir: dataDir})
	require.NoError(t, err)

	now := time.Now()

	fresh := &domain.Policy{
		ID:   "1",
		Name: "Fresh Policy",
		SyncMetadata: &domain.SyncMetadata{
			LastSyncTime: map[string]time.Time{"tugboat": now.Add(-1 * time.Hour)},
		},
	}
	require.NoError(t, store.SavePolicy(fresh))

	stale := &domain.Policy{
		ID:   "2",
		Name: "Stale Policy",
		SyncMetadata: &domain.SyncMetadata{
			LastSyncTime: map[string]time.Time{"tugboat": now.Add(-30 * 24 * time.Hour)},
		},
	}
	require.NoError(t, store.SavePolicy(stale))

	neverSynced := &domain.Policy{
		ID:   "3",
		Name: "Never Synced Policy",
	}
	require.NoError(t, store.SavePolicy(neverSynced))
}

func runSyncStatusCmd(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := newSyncStatusTestCmd()
	out := &bytes.Buffer{}
	cmd.SetOut(out)
	cmd.SetErr(out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestSyncStatus_StaleFilter(t *testing.T) {
	dataDir := setupTestConfig(t)
	seedSyncStatusFixtures(t, dataDir)

	output, err := runSyncStatusCmd(t, "--stale")
	require.NoError(t, err)

	assert.Contains(t, output, "Stale Policy")
	assert.Contains(t, output, "Never Synced Policy")
	assert.NotContains(t, output, "Fresh Policy")
}

func TestSyncStatus_StaleAfterInvalid(t *testing.T) {
	dataDir := setupTestConfig(t)
	seedSyncStatusFixtures(t, dataDir)

	_, err := runSyncStatusCmd(t, "--stale-after", "not-a-duration")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "stale-after")
}

func TestSyncStatus_SummaryIncludesStaleCount(t *testing.T) {
	dataDir := setupTestConfig(t)
	seedSyncStatusFixtures(t, dataDir)

	output, err := runSyncStatusCmd(t)
	require.NoError(t, err)

	// Fresh Policy is fresh; Stale Policy and Never Synced Policy are stale.
	assert.Contains(t, output, "2 stale")
}

func TestSyncStatus_JSONIncludesStale(t *testing.T) {
	dataDir := setupTestConfig(t)
	seedSyncStatusFixtures(t, dataDir)

	output, err := runSyncStatusCmd(t, "--json")
	require.NoError(t, err)

	var entries []syncEntry
	require.NoError(t, json.Unmarshal([]byte(output), &entries))
	require.Len(t, entries, 3)

	byName := map[string]syncEntry{}
	for _, e := range entries {
		byName[e.Name] = e
	}

	assert.False(t, byName["Fresh Policy"].Stale)
	assert.True(t, byName["Stale Policy"].Stale)
	assert.True(t, byName["Never Synced Policy"].Stale)
}
