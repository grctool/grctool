// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInit_RefusesDamagedClaudeMarkers(t *testing.T) {
	dir := t.TempDir()
	claude := filepath.Join(dir, "CLAUDE.md")
	original := "notes stay\n<!-- grctool-claude-md-start -->\nno end marker\n"
	require.NoError(t, os.WriteFile(claude, []byte(original), 0o644))
	configPath := filepath.Join(dir, ".grctool.yaml")

	out, err := runBin(t, dir, "init", "--output", configPath, "--no-log-file")
	require.Error(t, err, out)
	assert.Contains(t, out, "left unchanged")
	body, err := os.ReadFile(claude)
	require.NoError(t, err)
	assert.Equal(t, original, string(body))
	_, err = os.Stat(configPath)
	assert.True(t, os.IsNotExist(err))
}

func TestLocalWorkspaceWithoutProvidersIsValid(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	cfgPath := filepath.Join(dir, ".grctool.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte("storage:\n  data_dir: "+dataDir+"\n"), 0o600))

	out, err := runBin(t, dir, "--config", cfgPath, "policy", "add", "--name", "Local policy", "--description", "Named people keep access.", "--framework", "SOC2")
	require.NoError(t, err, out)

	out, err = runBin(t, dir, "--config", cfgPath, "sync", "validate")
	require.NoError(t, err, out)
	assert.Contains(t, out, "Overall Status: valid")
	assert.NotContains(t, out, "Overall Status: warning")
	assert.NotContains(t, out, "markdown not verified")

	out, err = runBin(t, dir, "--config", cfgPath, "validate-data")
	require.NoError(t, err, out)
	assert.Contains(t, out, "Overall Status: pass")
	assert.NotContains(t, out, "Overall Status: warning")
	assert.NotContains(t, out, "markdown not verified")
}

func TestSyncValidate_WarnsWhenSyncedSiblingHasMarkdown(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	jsonDir := filepath.Join(dataDir, "docs", "policies", "json")
	mdDir := filepath.Join(dataDir, "docs", "policies", "markdown")
	require.NoError(t, os.MkdirAll(jsonDir, 0o755))
	require.NoError(t, os.MkdirAll(mdDir, 0o755))
	cfgPath := filepath.Join(dir, ".grctool.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte("storage:\n  data_dir: "+dataDir+"\n"), 0o600))

	require.NoError(t, os.WriteFile(filepath.Join(jsonDir, "POL-1_p1_Has.json"), []byte(`{"id":"p1","reference_id":"POL-1","name":"Has","description":"d","external_ids":{"tugboat":"1"}}`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(jsonDir, "POL-2_p2_Needs.json"), []byte(`{"id":"p2","reference_id":"POL-2","name":"Needs","description":"d","external_ids":{"tugboat":"2"}}`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(jsonDir, "POL-3_p3_Local.json"), []byte(`{"id":"p3","reference_id":"POL-3","name":"Local","description":"d"}`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(mdDir, "POL-1_p1_Has.md"), []byte("# has\n"), 0o644))

	out, err := runBin(t, dir, "--config", cfgPath, "sync", "validate")
	require.NoError(t, err, out)
	assert.Contains(t, out, "Overall Status: warning")
	assert.Contains(t, out, "markdown not verified")
	assert.Contains(t, out, "POL-2_p2_Needs.md")
	assert.NotContains(t, out, "POL-1_p1_Has.md")
	assert.NotContains(t, out, "POL-3_p3_Local.md")
	assert.NotContains(t, out, "Overall Status: error")
}

func TestSyncValidate_IgnoresFinderMetadata(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	cfgPath := filepath.Join(dir, ".grctool.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte("storage:\n  data_dir: "+dataDir+"\n"), 0o600))
	out, err := runBin(t, dir, "--config", cfgPath, "policy", "add", "--name", "Local policy", "--description", "Named people keep access.", "--framework", "SOC2")
	require.NoError(t, err, out)

	jsonDir := filepath.Join(dataDir, "docs", "policies", "json")
	entries, err := os.ReadDir(jsonDir)
	require.NoError(t, err)
	var entityName string
	for _, ent := range entries {
		if strings.HasSuffix(ent.Name(), ".json") && !strings.HasPrefix(ent.Name(), "._") {
			entityName = ent.Name()
		}
	}
	require.NotEmpty(t, entityName)
	require.NoError(t, os.WriteFile(filepath.Join(jsonDir, ".DS_Store"), []byte("finder"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(jsonDir, "._"+entityName), []byte("not json"), 0o644))
	mdDir := filepath.Join(dataDir, "docs", "policies", "markdown")
	require.NoError(t, os.MkdirAll(mdDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(mdDir, ".DS_Store"), []byte("finder"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(mdDir, "._notes.md"), []byte("twin"), 0o644))

	out, err = runBin(t, dir, "--config", cfgPath, "sync", "validate")
	require.NoError(t, err, out)
	assert.Contains(t, out, "Overall Status: valid")
	assert.NotContains(t, out, "cannot read entity file")
	assert.NotContains(t, out, "corrupt:")
	assert.NotContains(t, out, "markdown not verified")
}

func TestConfigShow_ShowsFreshLoggingSettings(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, ".grctool.yaml")
	out, err := runBin(t, dir, "init", "--output", configPath, "--skip-claude-md", "--no-log-file")
	require.NoError(t, err, out)

	out, err = runBin(t, dir, "--config", configPath, "config", "show")
	require.NoError(t, err, out)
	assert.Contains(t, out, "level: info")
	assert.Contains(t, out, "format: text")
	assert.NotContains(t, out, "[REDACTED]")
}
