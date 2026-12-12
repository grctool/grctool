// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/grctool/grctool/internal/config"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConfigInit_AliasWritesTheSameDefault(t *testing.T) {
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, ".grctool.yaml")
	require.NoError(t, configInitCmd.Flags().Set("output", configPath))
	require.NoError(t, configInitCmd.Flags().Set("skip-claude-md", "true"))
	t.Cleanup(func() {
		_ = configInitCmd.Flags().Set("output", ".grctool.yaml")
		_ = configInitCmd.Flags().Set("skip-claude-md", "false")
	})

	require.NoError(t, configInitCmd.RunE(configInitCmd, nil))

	raw, err := os.ReadFile(configPath)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "data_dir: ./data")
}

func TestConfigInit_DefaultFileLoadsWithoutWarning(t *testing.T) {
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, ".grctool.yaml")

	cmd := &cobra.Command{Use: "init", RunE: runConfigInit}
	cmd.Flags().StringP("output", "o", ".grctool.yaml", "")
	cmd.Flags().Bool("force", false, "")
	cmd.Flags().Bool("skip-claude-md", false, "")
	cmd.Flags().String("claude-md-output", "CLAUDE.md", "")
	cmd.SetArgs([]string{"--output", configPath, "--skip-claude-md"})
	require.NoError(t, cmd.Execute())

	oldWd, err := os.Getwd()
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = os.Chdir(oldWd)
		viper.Reset()
	})
	require.NoError(t, os.Chdir(tempDir))
	viper.Reset()
	viper.SetConfigFile(configPath)
	require.NoError(t, viper.ReadInConfig())

	oldStderr := os.Stderr
	reader, writer, err := os.Pipe()
	require.NoError(t, err)
	os.Stderr = writer
	_, loadErr := config.Load()
	require.NoError(t, writer.Close())
	os.Stderr = oldStderr
	captured, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.NoError(t, loadErr)
	assert.NotContains(t, string(captured), "Warning")
}

func TestConfigShow_RedactsSecrets(t *testing.T) {
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, ".grctool.yaml")
	body := []byte(`storage:
  data_dir: ./data
tugboat:
  base_url: https://secretuser:PASS-IN-URL@app.example.test/app?token=QUERY-SECRET#frag
  org_id: org-123
  cookie_header: cookie-header-secret-value
  password: ""
  collector_urls:
    default: https://secretuser:PASS-IN-URL@c.example/collect?key=COLLECTOR-QUERY-SECRET#frag
evidence:
  tools:
    github:
      api_token: github-api-token-value
      apiToken: camel-case-token-value
    terraform:
      enabled: false
      scan_paths: []
providers:
  providers:
    - name: primary
      type: tugboat
      enabled: false
      settings:
        api_token: settings-secret-token-value
        org_id: org-visible
        dsn: postgres://secretuser:DSN-PASSWORD@db.example/app
        authorization: Bearer BEARER-TOKEN-SECRET
        service_account: SERVICE-ACCOUNT-SECRET
        base_url: https://secretuser:PASS-IN-URL@api.example/v1
        root_folder_id: folder-visible
        policies_include: "policies/*"
        auditor_folder: "true"
sync:
  alerts:
    webhook_url: https://secretuser:PASS-IN-URL@alerts.example/notify?token=WEBHOOK-QUERY-SECRET
interpolation:
  enabled: false
  variables:
    keyboard: not-a-secret
    echo: ENV-MATCH-SECRET-VALUE
    handoff: ${API_TOKEN}
    passPhrase: passphrase-secret-value
`)
	require.NoError(t, os.WriteFile(configPath, body, 0600))

	t.Setenv("TEST_API_TOKEN", "ENV-MATCH-SECRET-VALUE")
	t.Setenv("API_TOKEN", "expanded-api-token-value")

	prevCfg := cfgFile
	cfgFile = configPath
	t.Cleanup(func() {
		cfgFile = prevCfg
		viper.Reset()
	})
	viper.Reset()
	viper.SetConfigFile(configPath)
	require.NoError(t, viper.ReadInConfig())

	cmd := &cobra.Command{Use: "show", RunE: runConfigShow}
	out := new(bytes.Buffer)
	cmd.SetOut(out)
	require.NoError(t, cmd.Execute())
	text := out.String()

	assert.Contains(t, text, "https://app.example.test/app")
	assert.Contains(t, text, "https://c.example/collect")
	assert.Contains(t, text, "https://api.example/v1")
	assert.Contains(t, text, "./data")
	assert.Contains(t, text, "[REDACTED]")
	for _, secret := range []string{
		"cookie-header-secret-value",
		"github-api-token-value",
		"camel-case-token-value",
		"settings-secret-token-value",
		"ENV-MATCH-SECRET-VALUE",
		"expanded-api-token-value",
		"org-123",
		"org-visible",
		"folder-visible",
		"policies/*",
		"not-a-secret",
		"${API_TOKEN}",
		"DSN-PASSWORD",
		"BEARER-TOKEN-SECRET",
		"SERVICE-ACCOUNT-SECRET",
		"PASS-IN-URL",
		"secretuser",
		"COLLECTOR-QUERY-SECRET",
		"WEBHOOK-QUERY-SECRET",
		"QUERY-SECRET",
		"passphrase-secret-value",
		"alerts.example",
		"/notify",
	} {
		assert.NotContains(t, text, secret)
	}
}

func TestConfigShow_ShowsFreshLoggingLevelAndFormat(t *testing.T) {
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, ".grctool.yaml")
	body := []byte(`storage:
  data_dir: ./data
logging:
  level: info
  format: text
`)
	require.NoError(t, os.WriteFile(configPath, body, 0o600))
	prevCfg := cfgFile
	cfgFile = configPath
	t.Cleanup(func() {
		cfgFile = prevCfg
		viper.Reset()
	})
	viper.Reset()
	viper.SetConfigFile(configPath)
	require.NoError(t, viper.ReadInConfig())

	cmd := &cobra.Command{Use: "show", RunE: runConfigShow}
	out := new(bytes.Buffer)
	cmd.SetOut(out)
	require.NoError(t, cmd.Execute())
	text := out.String()
	assert.Contains(t, text, "level: info")
	assert.Contains(t, text, "format: text")
	assert.NotContains(t, text, "[REDACTED]")
}
