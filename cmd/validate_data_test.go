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

func setupValidateDataTestConfig(t *testing.T, tempDir string) {
	t.Helper()
	configContent := `storage:
  data_dir: ` + tempDir + `
tugboat:
  base_url: "https://app.tugboatlogic.com"
  org_id: "test-org"
logging:
  level: "warn"
`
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

func writeEvidenceTaskFixture(t *testing.T, tempDir string) {
	t.Helper()
	store, err := storage.NewStorage(config.StorageConfig{DataDir: tempDir})
	require.NoError(t, err)
	require.NoError(t, store.SaveEvidenceTask(&domain.EvidenceTask{
		ID:          "et-1",
		Name:        "Broken",
		Description: "desc",
		Controls:    []string{"missing-control"},
	}))
}

func TestValidateData_WarningWhenReferencedEntityTypeNotSynced(t *testing.T) {
	tempDir := t.TempDir()
	setupValidateDataTestConfig(t, tempDir)
	writeEvidenceTaskFixture(t, tempDir)

	cmd := &cobra.Command{Use: "validate-data", RunE: runValidateData}
	cmd.Flags().Bool("detailed", false, "")
	cmd.Flags().Bool("json", true, "")
	cmd.Flags().String("output", "", "")

	out := new(bytes.Buffer)
	cmd.SetOut(out)
	err := cmd.Execute()
	require.NoError(t, err)
	assert.NotContains(t, out.String(), `"status": "fail"`)
}

func TestValidateData_ExitsNonZeroOnBrokenRelationship(t *testing.T) {
	tempDir := t.TempDir()
	setupValidateDataTestConfig(t, tempDir)
	store, err := storage.NewStorage(config.StorageConfig{DataDir: tempDir})
	require.NoError(t, err)
	require.NoError(t, store.SaveControl(&domain.Control{
		ID:          "ctrl-1",
		ReferenceID: "CC-01",
		Name:        "Existing",
		Description: "desc",
	}))
	require.NoError(t, store.SaveEvidenceTask(&domain.EvidenceTask{
		ID:          "et-1",
		Name:        "Broken",
		Description: "desc",
		Controls:    []string{"missing-control"},
	}))

	cmd := &cobra.Command{Use: "validate-data", RunE: runValidateData}
	cmd.Flags().Bool("detailed", false, "")
	cmd.Flags().Bool("json", true, "")
	cmd.Flags().String("output", "", "")

	out := new(bytes.Buffer)
	cmd.SetOut(out)
	err = cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "critical issues")

	assert.Contains(t, out.String(), `"status": "fail"`)
}

func newValidateDataCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "validate-data", RunE: runValidateData}
	cmd.Flags().Bool("detailed", false, "")
	cmd.Flags().Bool("json", false, "")
	cmd.Flags().String("output", "", "")
	cmd.Flags().Float64("fail-below", 0, "")
	return cmd
}

func TestValidateData_PrintsContentVolume(t *testing.T) {
	tempDir := t.TempDir()
	setupValidateDataTestConfig(t, tempDir)
	store, err := storage.NewStorage(config.StorageConfig{DataDir: tempDir})
	require.NoError(t, err)
	require.NoError(t, store.SavePolicy(&domain.Policy{
		ID:          "p-vol",
		Name:        "Volume",
		Description: strings.Repeat("line\n", 100),
	}))

	cmd := newValidateDataCmd()
	out := new(bytes.Buffer)
	cmd.SetOut(out)
	require.NoError(t, cmd.Execute())
	assert.Contains(t, out.String(), "Content volume: 1 substantial (10+ lines), 1 extensive (100+ lines)")
}

func TestValidateData_IdentityChecks(t *testing.T) {
	tempDir := t.TempDir()
	setupValidateDataTestConfig(t, tempDir)
	dir := filepath.Join(tempDir, "docs", "policies", "json")
	require.NoError(t, os.MkdirAll(dir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "blank-id.json"), []byte(`{"id":"","name":"","description":"x"}`), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "blank-name.json"), []byte(`{"id":"p-1","name":"","description":"named body"}`), 0644))

	cmd := newValidateDataCmd()
	cmd.SetArgs([]string{"--json"})
	out := new(bytes.Buffer)
	cmd.SetOut(out)
	err := cmd.Execute()
	require.Error(t, err)
	text := out.String()
	assert.Contains(t, text, "missing an ID")
	assert.Contains(t, text, "has no name")
	assert.Contains(t, text, `"type": "critical"`)
	assert.Contains(t, text, `"type": "warning"`)
}

func TestValidateData_FailBelowThreshold(t *testing.T) {
	tempDir := t.TempDir()
	setupValidateDataTestConfig(t, tempDir)
	store, err := storage.NewStorage(config.StorageConfig{DataDir: tempDir})
	require.NoError(t, err)
	require.NoError(t, store.SavePolicy(&domain.Policy{ID: "p-empty", Name: "Empty", Description: ""}))

	cmd := newValidateDataCmd()
	out := new(bytes.Buffer)
	cmd.SetOut(out)
	cmd.SetArgs([]string{"--fail-below", "50"})
	err = cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, out.String(), "Overall Status: fail")

	cmd = newValidateDataCmd()
	out = new(bytes.Buffer)
	cmd.SetOut(out)
	cmd.SetArgs([]string{"--fail-below", "0"})
	require.NoError(t, cmd.Execute())
	assert.Contains(t, out.String(), "Overall Status: warning")
}

func TestValidateData_FailBelowFromConfig(t *testing.T) {
	tempDir := t.TempDir()
	configContent := `storage:
  data_dir: ` + tempDir + `
validation:
  fail_below: 50
logging:
  level: "warn"
`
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
	require.NoError(t, store.SavePolicy(&domain.Policy{ID: "p-empty", Name: "Empty", Description: ""}))

	cmd := newValidateDataCmd()
	out := new(bytes.Buffer)
	cmd.SetOut(out)
	err = cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, out.String(), "Overall Status: fail")

	cmd = newValidateDataCmd()
	out = new(bytes.Buffer)
	cmd.SetOut(out)
	cmd.SetArgs([]string{"--fail-below", "0"})
	require.NoError(t, cmd.Execute())
	assert.Contains(t, out.String(), "Overall Status: warning")
}

func TestValidateData_UnreadableFileDoesNotPass(t *testing.T) {
	tempDir := t.TempDir()
	setupValidateDataTestConfig(t, tempDir)
	jsonDir := filepath.Join(tempDir, "docs", "policies", "json")
	require.NoError(t, os.MkdirAll(jsonDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(jsonDir, "P1_one_Test.json"), []byte(`{"id":"one","name":[]}`), 0o644))

	cmd := newValidateDataCmd()
	out := new(bytes.Buffer)
	cmd.SetOut(out)
	err := cmd.Execute()
	require.Error(t, err)
	text := out.String()
	assert.Contains(t, text, "Overall Status: fail")
	assert.NotContains(t, text, "Overall Status: pass")
	assert.Contains(t, text, "corrupt: ")
	assert.Contains(t, text, "P1_one_Test.json")
}

func TestValidateData_FailBelowRejectsNonFiniteAndNamesThreshold(t *testing.T) {
	usage := validateDataCmd.Flags().Lookup("fail-below").Usage
	assert.NotContains(t, usage, "0 uses")
	assert.Contains(t, usage, "0 does not fail on score")

	tempDir := t.TempDir()
	configContent := `storage:
  data_dir: ` + tempDir + `
validation:
  fail_below: 100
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

	cmd := newValidateDataCmd()
	out := new(bytes.Buffer)
	cmd.SetOut(out)
	err = cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "score 0.0% is below the threshold 100.0%")
	assert.Contains(t, out.String(), "Overall Status: fail")
	assert.NotContains(t, err.Error(), "critical issues found")

	for _, bad := range []string{"NaN", "+Inf", "-Inf"} {
		cmd = newValidateDataCmd()
		out = new(bytes.Buffer)
		cmd.SetOut(out)
		cmd.SetArgs([]string{"--fail-below", bad})
		err = cmd.Execute()
		require.Error(t, err, bad)
		assert.Contains(t, err.Error(), "fail-below must be between 0 and 100")
		assert.NotContains(t, out.String(), "Overall Status: pass")
	}
}
