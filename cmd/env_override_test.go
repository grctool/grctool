// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/auth"
	"github.com/grctool/grctool/internal/config"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSync_EnvOnlyBaseURL(t *testing.T) {
	requests := 0
	var query string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if query == "" {
			query = r.URL.RawQuery
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()

	t.Run("dry-run without org", func(t *testing.T) {
		requests = 0
		buf := runSyncWithEnv(t, server.URL, "", "--dry-run")
		assert.Contains(t, buf, "would sync")
		assert.Equal(t, 0, requests)
	})

	t.Run("real sync uses env org", func(t *testing.T) {
		requests = 0
		query = ""
		_ = runSyncWithEnv(t, server.URL, "4242")
		require.GreaterOrEqual(t, requests, 1)
		assert.Contains(t, query, "org=4242")
		assert.NotContains(t, query, "org=13888")
	})
}

func TestEvidenceSubmit_EnvConfigPassesGate(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	t.Setenv("TUGBOAT_BASE_URL", "https://env.example")
	t.Setenv("TUGBOAT_ORG_ID", "4242")
	viper.Set("storage.data_dir", t.TempDir())

	cmd := &cobra.Command{Use: "submit", RunE: runEvidenceSubmit}
	cmd.Flags().String("window", "", "")
	cmd.Flags().String("notes", "", "")
	cmd.Flags().Bool("skip-validation", false, "")
	cmd.Flags().Bool("dry-run", false, "")
	cmd.SetArgs([]string{"ET-0001"})
	buf := &bytes.Buffer{}
	cmd.SetOut(buf)
	cmd.SetErr(buf)

	err := cmd.Execute()
	require.Error(t, err, buf.String())
	assert.NotContains(t, err.Error(), "not configured")
	assert.NotContains(t, err.Error(), "org_id is required")
}

func TestAuthLogin_EnvBaseURLIsConfigured(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	t.Setenv("TUGBOAT_BASE_URL", "https://env.example")
	t.Setenv("TUGBOAT_ORG_ID", "")

	cfg, err := loadConfigForAuth()
	require.NoError(t, err)
	require.NoError(t, cfg.AllowAuthLogin(authBaseURLConfigured()))
	assert.Equal(t, "https://env.example", cfg.Tugboat.BaseURL)
}

func TestAuthLogin_EmptyEnvBaseURLIsUnset(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	t.Setenv("TUGBOAT_BASE_URL", "")
	t.Setenv("TUGBOAT_ORG_ID", "")

	cfg, err := loadConfigForAuth()
	require.NoError(t, err)
	err = cfg.AllowAuthLogin(authBaseURLConfigured())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not configured")
}

func TestSaveCredentials_DoesNotWriteEnvValues(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".grctool.yaml")
	require.NoError(t, os.WriteFile(path, []byte("tugboat:\n  cookie_header: old-cookie\n"), 0o644))
	t.Setenv("TUGBOAT_BASE_URL", "https://env.example")
	t.Setenv("TUGBOAT_ORG_ID", "4242")
	t.Setenv("LOG_LEVEL", "debug")

	oldSave := saveToFile
	saveToFile = path
	t.Cleanup(func() { saveToFile = oldSave })

	cfg := &config.Config{Tugboat: config.TugboatConfig{BaseURL: "https://env.example", OrgID: "4242"}}
	err := saveCredentials(cfg, &auth.AuthCredentials{
		CookieHeader: "new-cookie",
		ExpiresAt:    time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	})
	require.NoError(t, err)

	text := string(mustRead(t, path))
	assert.Contains(t, text, "new-cookie")
	assert.NotContains(t, text, "https://env.example")
	assert.NotContains(t, text, "4242")
	assert.NotContains(t, text, "debug")
}

func TestSaveCredentials_KeepsFileBaseURL(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".grctool.yaml")
	body := "tugboat:\n  base_url: https://file.example\n  org_id: file-org\n  cookie_header: old-cookie\n"
	require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
	t.Setenv("TUGBOAT_BASE_URL", "https://env.example")
	t.Setenv("TUGBOAT_ORG_ID", "4242")

	oldSave := saveToFile
	saveToFile = path
	t.Cleanup(func() { saveToFile = oldSave })

	cfg := &config.Config{Tugboat: config.TugboatConfig{BaseURL: "https://env.example", OrgID: "4242"}}
	err := saveCredentials(cfg, &auth.AuthCredentials{
		CookieHeader: "new-cookie",
		ExpiresAt:    time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	})
	require.NoError(t, err)

	text := string(mustRead(t, path))
	assert.Contains(t, text, "https://file.example")
	assert.Contains(t, text, "file-org")
	assert.NotContains(t, text, "https://env.example")
	assert.NotContains(t, text, "4242")
}

func TestLogout_DoesNotWriteEnvValues(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".grctool.yaml")
	body := "storage:\n  data_dir: " + dir + "\ntugboat:\n  cookie_header: secret-cookie\n"
	require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
	t.Setenv("TUGBOAT_BASE_URL", "https://env.example")
	t.Setenv("TUGBOAT_ORG_ID", "4242")
	t.Setenv("LOG_LEVEL", "debug")

	old := cfgFile
	cfgFile = path
	t.Cleanup(func() { cfgFile = old })

	cmd := &cobra.Command{Use: "logout", RunE: runLogout}
	buf := &bytes.Buffer{}
	cmd.SetOut(buf)
	cmd.SetErr(buf)
	require.NoError(t, cmd.Execute(), buf.String())

	text := string(mustRead(t, path))
	assert.NotContains(t, text, "secret-cookie")
	assert.NotContains(t, text, "https://env.example")
	assert.NotContains(t, text, "4242")
	assert.NotContains(t, text, "debug")
	assert.Contains(t, text, dir)
}

func TestConfigValidate_ReportsEnvSource(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	dir := t.TempDir()
	body := "tugboat:\n  base_url: https://file.example\n  org_id: file-org\nstorage:\n  data_dir: " + dir + "\n"
	path := filepath.Join(dir, ".grctool.yaml")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	viper.SetConfigFile(path)
	require.NoError(t, viper.ReadInConfig())
	t.Setenv("TUGBOAT_BASE_URL", "https://env.example")
	t.Setenv("TUGBOAT_ORG_ID", "4242")
	t.Setenv("LOG_LEVEL", "debug")

	cmd := &cobra.Command{Use: "validate", RunE: runConfigValidate}
	buf := &bytes.Buffer{}
	cmd.SetOut(buf)
	cmd.SetErr(buf)
	_ = cmd.Execute()
	out := buf.String()
	assert.Contains(t, out, "tugboat.base_url from TUGBOAT_BASE_URL")
	assert.Contains(t, out, "tugboat.org_id from TUGBOAT_ORG_ID")
	assert.Contains(t, out, "logging.level from LOG_LEVEL")
}

func TestConfigValidate_MissingFileMentionsEnv(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	t.Setenv("TUGBOAT_BASE_URL", "https://env.example")

	cmd := &cobra.Command{Use: "validate", RunE: runConfigValidate}
	buf := &bytes.Buffer{}
	cmd.SetOut(buf)
	cmd.SetErr(buf)
	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "grctool init")
	assert.Contains(t, err.Error(), "TUGBOAT_BASE_URL")
}

func TestConsoleLogLevel_FlagWinsOverEnv(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	t.Setenv("LOG_LEVEL", "debug")
	assert.Equal(t, "debug", consoleLogLevel("warn"))

	viper.Set("log-level", "error")
	assert.Equal(t, "error", consoleLogLevel("warn"))

	viper.Reset()
	t.Setenv("LOG_LEVEL", "")
	assert.Equal(t, "warn", consoleLogLevel("warn"))
}

func runSyncWithEnv(t *testing.T, baseURL, orgID string, args ...string) string {
	t.Helper()
	viper.Reset()
	t.Cleanup(viper.Reset)
	t.Setenv("TUGBOAT_BASE_URL", baseURL)
	t.Setenv("TUGBOAT_ORG_ID", orgID)
	viper.Set("storage.data_dir", t.TempDir())

	cmd := &cobra.Command{Use: "sync", RunE: runSync}
	cmd.Flags().Bool("incremental", false, "")
	cmd.Flags().Bool("policies", false, "")
	cmd.Flags().Bool("procedures", false, "")
	cmd.Flags().Bool("evidence", false, "")
	cmd.Flags().Bool("controls", false, "")
	cmd.Flags().Bool("dry-run", false, "")
	cmd.Flags().Bool("force", false, "")
	cmd.SetArgs(args)
	buf := &bytes.Buffer{}
	cmd.SetOut(buf)
	cmd.SetErr(buf)
	err := cmd.Execute()
	if len(args) > 0 && args[0] == "--dry-run" {
		require.NoError(t, err, buf.String())
	}
	if err != nil {
		buf.WriteString(err.Error())
	}
	return buf.String()
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return data
}
