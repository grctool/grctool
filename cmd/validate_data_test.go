// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"os"
	"path/filepath"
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
