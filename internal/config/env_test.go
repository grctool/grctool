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

// FEAT-005 US-052: the GitHub tools' token, repository and rate limit all come
// from the configuration, the token through a placeholder.
func TestLoad_GitHubToolSettings(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	path := filepath.Join(t.TempDir(), ".grctool.yaml")
	body := "storage:\n  data_dir: " + filepath.Dir(path) + "\nevidence:\n  tools:\n    github:\n" +
		"      enabled: true\n      api_token: ${FIXTURE_GITHUB_TOKEN}\n      repository: example/repo\n      rate_limit: 7\n"
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	viper.SetConfigFile(path)
	require.NoError(t, viper.ReadInConfig())
	t.Setenv("FIXTURE_GITHUB_TOKEN", "fixture")

	cfg, err := Load()
	require.NoError(t, err)
	assert.Equal(t, GitHubToolConfig{Enabled: true, APIToken: "fixture", Repository: "example/repo", RateLimit: 7,
		IncludeWorkflows: cfg.Evidence.Tools.GitHub.IncludeWorkflows, IncludeIssues: cfg.Evidence.Tools.GitHub.IncludeIssues,
		MaxIssues: cfg.Evidence.Tools.GitHub.MaxIssues}, cfg.Evidence.Tools.GitHub)
}
