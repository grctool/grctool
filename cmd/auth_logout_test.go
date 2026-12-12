// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLogout_RemovesInlineProviderCredentialsAndTightensMode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cfg.yaml")
	body := []byte(`
tugboat:
  base_url: https://example.invalid
  cookie_header: top-secret-cookie
providers:
  providers:
    - name: east
      type: tugboat
      enabled: true
      settings:
        cookie_header: provider-secret-cookie
        base_url: https://example.invalid
`)
	require.NoError(t, os.WriteFile(path, body, 0o644))
	old := cfgFile
	cfgFile = path
	t.Cleanup(func() { cfgFile = old })

	cmd := &cobra.Command{}
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	require.NoError(t, runLogout(cmd, nil))
	assert.Contains(t, buf.String(), "Credentials removed")

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	text := string(data)
	assert.NotContains(t, text, "top-secret-cookie")
	assert.NotContains(t, text, "provider-secret-cookie")
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

func TestWriteSecureConfigReplacesPermissionsThroughExistingSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.yaml")
	path := filepath.Join(dir, ".grctool.yaml")
	require.NoError(t, os.WriteFile(target, []byte("old"), 0644))
	if err := os.Symlink(target, path); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	require.NoError(t, writeSecureConfig(path, []byte("new")))
	link, err := os.Readlink(path)
	require.NoError(t, err)
	require.Equal(t, target, link)
	info, err := os.Stat(target)
	require.NoError(t, err)
	require.Zero(t, info.Mode().Perm()&0077)
	body, err := os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, "new", string(body))
}

func TestLogout_DoesNotClaimRemovalWhenCredentialsRemain(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cfg.yaml")
	body := []byte("providers:\n  providers:\n    - settings: \"cookie_header: left-behind\"\n")
	require.NoError(t, os.WriteFile(path, body, 0o644))
	old := cfgFile
	cfgFile = path
	t.Cleanup(func() { cfgFile = old })

	cmd := &cobra.Command{}
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	err := runLogout(cmd, nil)
	require.Error(t, err)
	assert.NotContains(t, buf.String(), "Credentials removed")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(data), "left-behind")
}

func TestWriteSecureConfig_TightensExistingMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.yaml")
	require.NoError(t, os.WriteFile(path, []byte("old: true\n"), 0o644))
	require.NoError(t, writeSecureConfig(path, []byte("cookie_header: secret\n")))
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}
