// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/storage"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIndexList_RejectsUnknownTypeAndProvider(t *testing.T) {
	tempDir := t.TempDir()
	setupIndexTestConfig(t, tempDir)
	seedIndexFixtures(t, tempDir)

	cmd := newTestIndexListCmd()
	out := new(bytes.Buffer)
	cmd.SetOut(out)
	cmd.SetArgs([]string{"--type", "bogus"})
	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid --type")
	assert.Contains(t, err.Error(), "policies")

	cmd = newTestIndexListCmd()
	cmd.SetOut(out)
	cmd.SetArgs([]string{"--provider", "not-a-provider"})
	err = cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid --provider")
}

func TestControlView_WritesMarkdownToStdout(t *testing.T) {
	tempDir := t.TempDir()
	t.Setenv("HOME", tempDir)
	oldCfgFile := cfgFile
	t.Cleanup(func() { cfgFile = oldCfgFile })
	cfgFile = ""
	configContent := fmt.Sprintf(`storage:
  data_dir: %s
tugboat:
  base_url: "https://app.tugboatlogic.com"
  org_id: "test-org"
logging:
  level: "warn"
interpolation:
  enabled: false
`, tempDir)
	require.NoError(t, os.WriteFile(filepath.Join(tempDir, ".grctool.yaml"), []byte(configContent), 0644))

	oldWd, err := os.Getwd()
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.Chdir(oldWd) })
	require.NoError(t, os.Chdir(tempDir))

	viper.Reset()
	viper.AddConfigPath(".")
	viper.SetConfigType("yaml")
	viper.SetConfigName(".grctool")
	require.NoError(t, viper.ReadInConfig())

	store, err := storage.NewStorage(config.StorageConfig{DataDir: tempDir})
	require.NoError(t, err)
	control := &domain.Control{
		ID:          "ctrl-1",
		ReferenceID: "CC-1.1",
		Name:        "Test Control",
		Description: "Control body",
		Framework:   "SOC2",
		Status:      "implemented",
	}
	require.NoError(t, store.SaveControl(control))
	require.NoError(t, store.SaveEvidenceTask(&domain.EvidenceTask{
		ID:       "et-1",
		Name:     "Quarterly access review",
		Controls: []string{"ctrl-1"},
	}))

	stdout := new(bytes.Buffer)
	stderr := new(bytes.Buffer)
	runCmd := &cobra.Command{}
	runCmd.SetOut(stdout)
	runCmd.SetErr(stderr)
	require.NoError(t, controlViewCmd.RunE(runCmd, []string{"ctrl-1"}))

	assert.NotEmpty(t, stdout.String())
	assert.Contains(t, stdout.String(), "Test Control")
	assert.Contains(t, stdout.String(), "## Related evidence tasks")
	assert.Contains(t, stdout.String(), "Quarterly access review")
	assert.Empty(t, stderr.String())
}

func TestSyncStatus_RejectsUnknownType(t *testing.T) {
	tempDir := t.TempDir()
	setupIndexTestConfig(t, tempDir)

	cmd := &cobra.Command{Use: "status", RunE: runSyncStatus}
	cmd.Flags().String("type", "", "")
	cmd.Flags().Bool("conflicts", false, "")
	cmd.Flags().Bool("stale", false, "")
	cmd.Flags().Bool("json", false, "")
	cmd.Flags().String("stale-after", "7d", "")
	cmd.SetArgs([]string{"--type", "bogus"})
	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid --type")
	assert.Contains(t, err.Error(), "policy")
}

func TestSyncStatus_FiltersByProvider(t *testing.T) {
	tempDir := t.TempDir()
	setupIndexTestConfig(t, tempDir)

	store, err := storage.NewStorage(config.StorageConfig{DataDir: tempDir})
	require.NoError(t, err)
	require.NoError(t, store.SavePolicy(&domain.Policy{
		ID:          "pol-tb",
		Name:        "Tugboat policy",
		ExternalIDs: map[string]string{"tugboat": "500001"},
	}))
	require.NoError(t, store.SaveControl(&domain.Control{
		ID:   "ctrl-gd",
		Name: "Drive control",
		SyncMetadata: &domain.SyncMetadata{
			LastSyncTime: map[string]time.Time{"gdrive": time.Now().UTC()},
		},
	}))

	run := func(args ...string) (string, error) {
		cmd := &cobra.Command{Use: "status", RunE: runSyncStatus}
		cmd.Flags().String("type", "", "")
		cmd.Flags().String("provider", "", "")
		cmd.Flags().Bool("conflicts", false, "")
		cmd.Flags().Bool("stale", false, "")
		cmd.Flags().Bool("json", false, "")
		cmd.Flags().String("stale-after", "7d", "")
		out := new(bytes.Buffer)
		cmd.SetOut(out)
		cmd.SetArgs(args)
		err := cmd.Execute()
		return out.String(), err
	}

	out, err := run("--provider", "gdrive")
	require.NoError(t, err)
	assert.Contains(t, out, "ctrl-gd")
	assert.NotContains(t, out, "pol-tb")

	out, err = run("--provider", "tugboat")
	require.NoError(t, err)
	assert.Contains(t, out, "pol-tb")
	assert.NotContains(t, out, "ctrl-gd")

	_, err = run("--provider", "not-a-provider")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid --provider")
}
