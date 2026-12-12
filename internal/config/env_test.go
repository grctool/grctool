// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoad_DocumentedEnvOverridesFile(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	dir := t.TempDir()
	body := "tugboat:\n  base_url: https://from-file.example\n  org_id: file-org\nstorage:\n  data_dir: " + dir + "\n"
	path := filepath.Join(dir, ".grctool.yaml")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	viper.SetConfigFile(path)
	require.NoError(t, viper.ReadInConfig())

	t.Setenv("TUGBOAT_BASE_URL", "https://from-env.example")
	t.Setenv("TUGBOAT_ORG_ID", "4242")
	t.Setenv("STORAGE_DATA_DIR", "/tmp/unrelated-must-not-apply")
	t.Setenv("GRCTOOL_DATA_DIR", "/tmp/grctool-data-dir-must-not-apply")

	cfg, err := Load()
	require.NoError(t, err)
	assert.Equal(t, "https://from-env.example", cfg.Tugboat.BaseURL)
	assert.Equal(t, "4242", cfg.Tugboat.OrgID)
	assert.Equal(t, dir, cfg.Storage.DataDir)
}

func TestLoad_DocumentedEnvWithoutFile(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	t.Setenv("TUGBOAT_BASE_URL", "https://env-only.example")
	t.Setenv("TUGBOAT_ORG_ID", "4242")

	cfg, err := Load()
	require.NoError(t, err)
	assert.Equal(t, "https://env-only.example", cfg.Tugboat.BaseURL)
	assert.Equal(t, "4242", cfg.Tugboat.OrgID)
	assert.True(t, cfg.TugboatConfigured())
}

func TestLoad_EmptyDocumentedEnvIsUnset(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	dir := t.TempDir()
	body := "tugboat:\n  base_url: https://from-file.example\n  org_id: file-org\nstorage:\n  data_dir: " + dir + "\n"
	path := filepath.Join(dir, ".grctool.yaml")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	viper.SetConfigFile(path)
	require.NoError(t, viper.ReadInConfig())

	t.Setenv("TUGBOAT_BASE_URL", "")
	t.Setenv("TUGBOAT_ORG_ID", "")
	t.Setenv("LOG_LEVEL", "")

	cfg, err := Load()
	require.NoError(t, err)
	assert.Equal(t, "https://from-file.example", cfg.Tugboat.BaseURL)
	assert.Equal(t, "file-org", cfg.Tugboat.OrgID)
}
