// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/storage"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSyncValidate_RunsLocalChecksWithoutTugboat(t *testing.T) {
	tempDir := t.TempDir()
	dataDir := filepath.Join(tempDir, "data")
	configContent := `storage:
  data_dir: ` + dataDir + `
logging:
  level: "warn"
`
	require.NoError(t, os.WriteFile(filepath.Join(tempDir, ".grctool.yaml"), []byte(configContent), 0644))
	oldWd, err := os.Getwd()
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = os.Chdir(oldWd)
		viper.Reset()
	})
	require.NoError(t, os.Chdir(tempDir))
	viper.Reset()
	viper.AddConfigPath(".")
	viper.SetConfigType("yaml")
	viper.SetConfigName(".grctool")
	require.NoError(t, viper.ReadInConfig())

	cmd := &cobra.Command{Use: "validate", RunE: runSyncValidate}
	cmd.Flags().Bool("policies", false, "")
	cmd.Flags().Bool("controls", false, "")
	cmd.Flags().Bool("evidence", false, "")
	cmd.Flags().String("framework", "", "")
	cmd.Flags().Bool("json", false, "")
	out := new(bytes.Buffer)
	cmd.SetOut(out)
	require.NoError(t, cmd.Execute())

	text := out.String()
	assert.Contains(t, text, "Local checks:")
	assert.Contains(t, text, "Remote checks not run:")
	assert.Contains(t, text, "remote provider not configured")
	assert.NotContains(t, text, "Tugboat is not configured")
	assert.Contains(t, text, "Overall Status: valid")
	assert.NotContains(t, text, "markdown not verified")
}

func TestSyncValidate_NamesMissingExtraAndCorruptFiles(t *testing.T) {
	tempDir := t.TempDir()
	dataDir := filepath.Join(tempDir, "data")
	configContent := `storage:
  data_dir: ` + dataDir + `
tugboat:
  base_url: "http://127.0.0.1:1"
  org_id: "test-org"
logging:
  level: "warn"
`
	require.NoError(t, os.WriteFile(filepath.Join(tempDir, ".grctool.yaml"), []byte(configContent), 0644))
	oldWd, err := os.Getwd()
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = os.Chdir(oldWd)
		viper.Reset()
	})
	require.NoError(t, os.Chdir(tempDir))
	viper.Reset()
	viper.AddConfigPath(".")
	viper.SetConfigType("yaml")
	viper.SetConfigName(".grctool")
	require.NoError(t, viper.ReadInConfig())

	store, err := storage.NewStorage(config.StorageConfig{DataDir: dataDir})
	require.NoError(t, err)
	require.NoError(t, store.SavePolicy(&domain.Policy{
		ID: "1", ReferenceID: "POL-1", Name: "P", Description: "d",
		ExternalIDs: map[string]string{"tugboat": "99"},
	}))

	jsonDir := filepath.Join(dataDir, "docs", "policies", "json")
	entries, err := os.ReadDir(jsonDir)
	require.NoError(t, err)
	var stem string
	for _, ent := range entries {
		if strings.HasSuffix(ent.Name(), ".json") {
			stem = strings.TrimSuffix(ent.Name(), ".json")
		}
	}
	require.NotEmpty(t, stem)
	require.NoError(t, os.WriteFile(filepath.Join(jsonDir, "bad.json"), []byte("{"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(jsonDir, "notes.txt"), []byte("x"), 0644))
	mdDir := filepath.Join(dataDir, "docs", "policies", "markdown")
	require.NoError(t, os.MkdirAll(mdDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(mdDir, "orphan.md"), []byte("# orphan"), 0644))
	badMD := filepath.Join(mdDir, "bad.md")
	require.NoError(t, os.WriteFile(badMD, []byte("# corrupt twin"), 0644))

	cmd := &cobra.Command{Use: "validate", RunE: runSyncValidate}
	cmd.Flags().Bool("policies", false, "")
	cmd.Flags().Bool("controls", false, "")
	cmd.Flags().Bool("evidence", false, "")
	cmd.Flags().String("framework", "", "")
	cmd.Flags().Bool("json", false, "")
	out := new(bytes.Buffer)
	cmd.SetOut(out)
	require.Error(t, cmd.Execute())

	text := out.String()
	assert.NotContains(t, text, "markdown not verified")
	assert.NotContains(t, text, stem+".md")
	assert.NotContains(t, text, "missing: ")
	assert.Contains(t, text, "extra: ")
	assert.Contains(t, text, "notes.txt")
	assert.Contains(t, text, "orphan.md")
	assert.Contains(t, text, "corrupt: ")
	assert.Contains(t, text, "bad.json")
	assert.NotContains(t, text, badMD)
}

func TestSyncValidate_PartialTugboatStillNamesCorruptFiles(t *testing.T) {
	tempDir := t.TempDir()
	dataDir := filepath.Join(tempDir, "data")
	configContent := `storage:
  data_dir: ` + dataDir + `
tugboat:
  base_url: "http://127.0.0.1:1"
logging:
  level: "warn"
`
	require.NoError(t, os.WriteFile(filepath.Join(tempDir, ".grctool.yaml"), []byte(configContent), 0644))
	oldWd, err := os.Getwd()
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = os.Chdir(oldWd)
		viper.Reset()
	})
	require.NoError(t, os.Chdir(tempDir))
	viper.Reset()
	viper.AddConfigPath(".")
	viper.SetConfigType("yaml")
	viper.SetConfigName(".grctool")
	require.NoError(t, viper.ReadInConfig())

	jsonDir := filepath.Join(dataDir, "docs", "policies", "json")
	require.NoError(t, os.MkdirAll(jsonDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(jsonDir, "bad.json"), []byte("{"), 0o644))

	cmd := &cobra.Command{Use: "validate", RunE: runSyncValidate}
	cmd.Flags().Bool("policies", false, "")
	cmd.Flags().Bool("controls", false, "")
	cmd.Flags().Bool("evidence", false, "")
	cmd.Flags().String("framework", "", "")
	cmd.Flags().Bool("json", false, "")
	out := new(bytes.Buffer)
	cmd.SetOut(out)
	err = cmd.Execute()
	require.Error(t, err)
	text := out.String()
	assert.NotContains(t, text, "org_id is required")
	assert.Contains(t, text, "corrupt: ")
	assert.Contains(t, text, "bad.json")
	assert.Contains(t, text, "Local checks:")
}

func TestSyncValidate_RegistryRowAndDanglingLinkAreErrors(t *testing.T) {
	tempDir := t.TempDir()
	dataDir := filepath.Join(tempDir, "data")
	configContent := `storage:
  data_dir: ` + dataDir + `
logging:
  level: "warn"
`
	require.NoError(t, os.WriteFile(filepath.Join(tempDir, ".grctool.yaml"), []byte(configContent), 0644))
	oldWd, err := os.Getwd()
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = os.Chdir(oldWd)
		viper.Reset()
	})
	require.NoError(t, os.Chdir(tempDir))
	viper.Reset()
	viper.AddConfigPath(".")
	viper.SetConfigType("yaml")
	viper.SetConfigName(".grctool")
	require.NoError(t, viper.ReadInConfig())

	jsonDir := filepath.Join(dataDir, "docs", "policies", "json")
	mdDir := filepath.Join(dataDir, "docs", "policies", "markdown")
	require.NoError(t, os.MkdirAll(jsonDir, 0o755))
	require.NoError(t, os.MkdirAll(mdDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(jsonDir, "P1_one_Test.json"), []byte(`{"id":"one","name":[]}`), 0o644))
	require.NoError(t, os.Symlink("missing.md", filepath.Join(mdDir, "x.md")))
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, "docs", "policy_registry.csv"), []byte("policy_id,reference,name,framework,status,retired\ngone,POL-0001,Deleted policy,SOC2,active,false\n"), 0o644))

	cmd := &cobra.Command{Use: "validate", RunE: runSyncValidate}
	cmd.Flags().Bool("policies", false, "")
	cmd.Flags().Bool("controls", false, "")
	cmd.Flags().Bool("evidence", false, "")
	cmd.Flags().String("framework", "", "")
	cmd.Flags().Bool("json", false, "")
	out := new(bytes.Buffer)
	cmd.SetOut(out)
	require.Error(t, cmd.Execute())
	text := out.String()
	assert.Contains(t, text, "corrupt: ")
	assert.Contains(t, text, "P1_one_Test.json")
	assert.Contains(t, text, "missing: ")
	assert.Contains(t, text, "x.md")
	assert.Contains(t, text, "registry entry POL-0001 has no file")
}
