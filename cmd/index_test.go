// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/storage"
	"github.com/grctool/grctool/internal/testhelpers"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupIndexTestConfig writes a minimal .grctool.yaml pointing storage at
// tempDir, switches the working directory there, and points viper at it so
// config.Load() (called by runIndexList/runIndexLookup) resolves it. Mirrors
// the pattern used by TestPolicyViewCommand in policy_test.go.
func setupIndexTestConfig(t *testing.T, tempDir string) {
	t.Helper()

	configContent := fmt.Sprintf(`storage:
  data_dir: %s
tugboat:
  base_url: "https://app.tugboatlogic.com"
  org_id: "test-org"
  auth_mode: "browser"
  timeout: 30s
  rate_limit: 10
vcr:
  enabled: false
  mode: "off"
logging:
  level: "warn"
interpolation:
  enabled: true
  variables:
    organization:
      name: "Test Organization"
`, tempDir)
	configPath := filepath.Join(tempDir, ".grctool.yaml")
	require.NoError(t, os.WriteFile(configPath, []byte(configContent), 0644))

	oldWd, err := os.Getwd()
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.Chdir(oldWd) })
	require.NoError(t, os.Chdir(tempDir))

	viper.Reset()
	viper.AddConfigPath(".")
	viper.SetConfigType("yaml")
	viper.SetConfigName(".grctool")
	require.NoError(t, viper.ReadInConfig())
}

// newTestIndexListCmd builds a fresh `index list` command wired to the real
// runIndexList handler, independent of the global indexListCmd singleton.
func newTestIndexListCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "list", RunE: runIndexList}
	cmd.Flags().String("type", "", "")
	cmd.Flags().String("provider", "", "")
	cmd.Flags().Bool("native", false, "")
	cmd.Flags().Bool("json", false, "")
	return cmd
}

// newTestIndexLookupCmd builds a fresh `index lookup` command wired to the
// real runIndexLookup handler, independent of the global indexLookupCmd
// singleton.
func newTestIndexLookupCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "lookup", SilenceUsage: true, RunE: runIndexLookup}
	cmd.Flags().String("provider", "", "")
	cmd.Flags().String("external-id", "", "")
	cmd.Flags().String("type", "", "")
	cmd.Flags().Bool("json", false, "")
	return cmd
}

func seedIndexFixtures(t *testing.T, tempDir string) {
	t.Helper()

	store, err := storage.NewStorage(config.StorageConfig{DataDir: tempDir})
	require.NoError(t, err)

	policy := testhelpers.SamplePolicy()
	policy.ExternalIDs = map[string]string{"tugboat": "500001"}
	require.NoError(t, store.SavePolicy(policy))

	control := testhelpers.SampleControl()
	control.ExternalIDs = map[string]string{"tugboat": "500002"}
	require.NoError(t, store.SaveControl(control))

	task := testhelpers.SampleEvidenceTask()
	task.ExternalIDs = map[string]string{"tugboat": "327992"}
	require.NoError(t, store.SaveEvidenceTask(task))
}

func runLookupCmd(t *testing.T, tempDir string, args []string) (string, error) {
	t.Helper()
	setupIndexTestConfig(t, tempDir)

	cmd := newTestIndexLookupCmd()
	out := new(bytes.Buffer)
	errOut := new(bytes.Buffer)
	cmd.SetOut(out)
	cmd.SetErr(errOut)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func TestIndexLookup_ResolvesPolicy(t *testing.T) {
	tempDir := t.TempDir()
	seedIndexFixtures(t, tempDir)

	output, err := runLookupCmd(t, tempDir, []string{"--provider", "tugboat", "--external-id", "500001"})
	require.NoError(t, err)
	assert.Contains(t, output, "policy")
	assert.Contains(t, output, "POL-0001")
	assert.Contains(t, output, "Access Control Policy")
}

func TestIndexLookup_ResolvesControl(t *testing.T) {
	tempDir := t.TempDir()
	seedIndexFixtures(t, tempDir)

	output, err := runLookupCmd(t, tempDir, []string{"--provider", "tugboat", "--external-id", "500002"})
	require.NoError(t, err)
	assert.Contains(t, output, "control")
	assert.Contains(t, output, "CC-06.1")
	assert.Contains(t, output, "Logical Access Security")
}

func TestIndexLookup_ResolvesEvidenceTask(t *testing.T) {
	tempDir := t.TempDir()
	seedIndexFixtures(t, tempDir)

	output, err := runLookupCmd(t, tempDir, []string{"--provider", "tugboat", "--external-id", "327992"})
	require.NoError(t, err)
	assert.Contains(t, output, "evidence_task")
	assert.Contains(t, output, "ET-0047")
	assert.Contains(t, output, "GitHub Repository Access Controls")

	// Restricting --type to the matching kind should still resolve.
	output, err = runLookupCmd(t, tempDir, []string{"--provider", "tugboat", "--external-id", "327992", "--type", "evidence_task"})
	require.NoError(t, err)
	assert.Contains(t, output, "ET-0047")

	// Restricting --type to a non-matching kind should not resolve.
	_, err = runLookupCmd(t, tempDir, []string{"--provider", "tugboat", "--external-id", "327992", "--type", "policy"})
	assert.Error(t, err)
}

func TestIndexLookup_NotFound(t *testing.T) {
	tempDir := t.TempDir()
	seedIndexFixtures(t, tempDir)

	output, err := runLookupCmd(t, tempDir, []string{"--provider", "tugboat", "--external-id", "does-not-exist"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no entity found")
	assert.Contains(t, err.Error(), "does-not-exist")
	_ = output
}

func TestIndexLookup_JSON(t *testing.T) {
	tempDir := t.TempDir()
	seedIndexFixtures(t, tempDir)

	t.Run("found", func(t *testing.T) {
		output, err := runLookupCmd(t, tempDir, []string{"--provider", "tugboat", "--external-id", "327992", "--json"})
		require.NoError(t, err)

		var result lookupResult
		require.NoError(t, json.Unmarshal([]byte(output), &result))
		assert.True(t, result.Found)
		assert.Equal(t, "evidence_task", result.Type)
		assert.Equal(t, "ET-0047", result.ReferenceID)
		assert.Equal(t, "tugboat", result.Provider)
		assert.Equal(t, "327992", result.ExternalID)
		assert.Equal(t, "327992", result.ExternalIDs["tugboat"])
	})

	t.Run("not found emits machine-readable result and still exits non-zero", func(t *testing.T) {
		output, err := runLookupCmd(t, tempDir, []string{"--provider", "tugboat", "--external-id", "nope", "--json"})
		require.Error(t, err)

		var result lookupResult
		require.NoError(t, json.Unmarshal([]byte(output), &result))
		assert.False(t, result.Found)
		assert.Equal(t, "tugboat", result.Provider)
		assert.Equal(t, "nope", result.ExternalID)
	})
}

func TestIndexLookup_RequiresFlags(t *testing.T) {
	tempDir := t.TempDir()
	seedIndexFixtures(t, tempDir)

	_, err := runLookupCmd(t, tempDir, []string{"--external-id", "327992"})
	assert.Error(t, err)

	_, err = runLookupCmd(t, tempDir, []string{"--provider", "tugboat"})
	assert.Error(t, err)
}

// TestIndexList_HelpMatchesRenderedFields asserts that the `index` and
// `index list` Long help text only promises fields the command actually
// renders (FEAT-012 G1). It cross-checks the help prose against the real
// JSON field tags of indexEntry and the table header runIndexList prints.
func TestIndexList_HelpMatchesRenderedFields(t *testing.T) {
	tempDir := t.TempDir()
	seedIndexFixtures(t, tempDir)
	setupIndexTestConfig(t, tempDir)

	// Give the seeded policy sync metadata so last_synced actually renders
	// somewhere in the listing (it's omitempty when an entity has none).
	store, err := storage.NewStorage(config.StorageConfig{DataDir: tempDir})
	require.NoError(t, err)
	policy, err := store.GetPolicy("12345")
	require.NoError(t, err)
	policy.SyncMetadata = &domain.SyncMetadata{
		LastSyncTime: map[string]time.Time{"tugboat": time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)},
	}
	require.NoError(t, store.SavePolicy(policy))

	// Rendered JSON fields.
	jsonCmd := newTestIndexListCmd()
	jsonBuf := new(bytes.Buffer)
	jsonCmd.SetOut(jsonBuf)
	jsonCmd.SetArgs([]string{"--json"})
	require.NoError(t, jsonCmd.Execute())

	var entries []map[string]interface{}
	require.NoError(t, json.Unmarshal(jsonBuf.Bytes(), &entries))
	require.NotEmpty(t, entries)

	// "conflict" has no omitempty, so every entry carries it; "last_synced"
	// is omitempty, so check the entry we just gave sync metadata to.
	for _, e := range entries {
		assert.Contains(t, e, "conflict")
	}
	var sawLastSynced bool
	for _, e := range entries {
		if e["id"] == "12345" {
			assert.Contains(t, e, "last_synced")
			sawLastSynced = true
		}
	}
	assert.True(t, sawLastSynced, "expected the synced policy entry to be present")
	for _, want := range []string{"type", "id", "reference_id", "name", "external_ids"} {
		assert.Containsf(t, entries[0], want, "rendered JSON entry should carry field %q", want)
	}

	// Rendered table header.
	tableCmd := newTestIndexListCmd()
	tableBuf := new(bytes.Buffer)
	tableCmd.SetOut(tableBuf)
	tableCmd.SetArgs([]string{})
	require.NoError(t, tableCmd.Execute())
	header := strings.Split(tableBuf.String(), "\n")[0]

	for _, want := range []string{"TYPE", "ID", "REFERENCE", "NAME", "LAST SYNCED", "CONFLICT", "EXTERNAL IDS"} {
		assert.Containsf(t, header, want, "table header should include column %q", want)
	}

	// The help text should describe exactly what's rendered: reference IDs,
	// external provider IDs, and sync state (last synced + conflict) — and
	// should no longer promise generic "sync metadata" that isn't rendered.
	for _, help := range []string{indexCmd.Long, indexListCmd.Long} {
		assert.NotContains(t, help, "sync metadata",
			"help should not promise unrendered 'sync metadata'")
	}
	assert.Contains(t, indexListCmd.Long, "external provider IDs")
	assert.Contains(t, indexListCmd.Long, "sync state")
}

func TestIndexList_RendersSyncStateColumns(t *testing.T) {
	tempDir := t.TempDir()
	setupIndexTestConfig(t, tempDir)

	store, err := storage.NewStorage(config.StorageConfig{DataDir: tempDir})
	require.NoError(t, err)

	synced := testhelpers.SamplePolicy()
	synced.ID = "sync-1"
	synced.ReferenceID = "POL-SYNC"
	synced.ExternalIDs = map[string]string{"tugboat": "1"}
	syncTime := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	synced.SyncMetadata = &domain.SyncMetadata{
		LastSyncTime: map[string]time.Time{"tugboat": syncTime},
	}
	require.NoError(t, store.SavePolicy(synced))

	conflicted := testhelpers.SamplePolicy()
	conflicted.ID = "conflict-1"
	conflicted.ReferenceID = "POL-CONFLICT"
	conflicted.ExternalIDs = map[string]string{"tugboat": "2"}
	conflicted.SyncMetadata = &domain.SyncMetadata{
		ConflictState: "local_modified",
	}
	require.NoError(t, store.SavePolicy(conflicted))

	cmd := newTestIndexListCmd()
	buf := new(bytes.Buffer)
	cmd.SetOut(buf)
	cmd.SetArgs([]string{"--json"})
	require.NoError(t, cmd.Execute())

	var entries []indexEntry
	require.NoError(t, json.Unmarshal(buf.Bytes(), &entries))

	var syncedEntry, conflictedEntry *indexEntry
	for i := range entries {
		switch entries[i].ID {
		case "sync-1":
			syncedEntry = &entries[i]
		case "conflict-1":
			conflictedEntry = &entries[i]
		}
	}
	require.NotNil(t, syncedEntry)
	require.NotNil(t, conflictedEntry)

	assert.Equal(t, syncTime.Format(time.RFC3339), syncedEntry.LastSynced)
	assert.False(t, syncedEntry.Conflict)

	assert.True(t, conflictedEntry.Conflict)
	assert.Empty(t, conflictedEntry.LastSynced)
}

func TestIndexList_NativeSelectsEntitiesWithNoExternalIDs(t *testing.T) {
	tempDir := t.TempDir()
	seedIndexFixtures(t, tempDir)

	store, err := storage.NewStorage(config.StorageConfig{DataDir: tempDir})
	require.NoError(t, err)

	native := testhelpers.SamplePolicy()
	native.ID = "native-1"
	native.ReferenceID = "POL-NATIVE"
	native.Name = "Native Only Policy"
	native.ExternalIDs = nil
	require.NoError(t, store.SavePolicy(native))

	blank := testhelpers.SamplePolicy()
	blank.ID = "blank-ext"
	blank.ReferenceID = "POL-BLANK"
	blank.Name = "Blank External ID"
	blank.ExternalIDs = map[string]string{"tugboat": "  "}
	require.NoError(t, store.SavePolicy(blank))

	setupIndexTestConfig(t, tempDir)
	cmd := newTestIndexListCmd()
	out := new(bytes.Buffer)
	cmd.SetOut(out)
	cmd.SetArgs([]string{"--native", "--json"})
	require.NoError(t, cmd.Execute())

	text := out.String()
	assert.Contains(t, text, "native-1")
	assert.Contains(t, text, "blank-ext")
	assert.NotContains(t, text, `"id": "12345"`)

	cmd = newTestIndexListCmd()
	cmd.SetErr(new(bytes.Buffer))
	cmd.SetArgs([]string{"--native", "--provider", "tugboat"})
	err = cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot be combined with --provider")
}
