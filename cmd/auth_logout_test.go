// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/grctool/grctool/internal/auth"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/tools"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pinSharedAuthProviders forces the shared-provider lookup used by logout so
// each test exercises one deterministic path regardless of global registry
// state left behind by other tests in the package.
func pinSharedAuthProviders(t *testing.T, shared *tools.SharedAuthProviders) {
	t.Helper()
	old := getSharedAuthProviders
	getSharedAuthProviders = func() *tools.SharedAuthProviders { return shared }
	t.Cleanup(func() { getSharedAuthProviders = old })
}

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

// seedAuthCache writes the two provider token cache files logout must clear.
func seedAuthCache(t *testing.T, cacheDir string) (tugboatPath, githubPath string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(cacheDir, 0o700))
	tugboatPath = filepath.Join(cacheDir, "tugboat_auth.json")
	githubPath = filepath.Join(cacheDir, "github_auth.json")
	require.NoError(t, os.WriteFile(tugboatPath, []byte(`{"bearer_token":"cached-bearer-token","valid":true}`), 0o600))
	require.NoError(t, os.WriteFile(githubPath, []byte(`{"token":"cached-github-pat"}`), 0o600))
	return tugboatPath, githubPath
}

func assertAuthCacheCleared(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		_, err := os.Stat(path)
		assert.True(t, os.IsNotExist(err), "logout must remove cached auth file %s", path)
	}
}

func TestLogout_RemovesCachedProviderTokensFromConfiguredCacheDir(t *testing.T) {
	dir := t.TempDir()
	cacheDir := filepath.Join(dir, "cache", "auth")
	tugboatCache, githubCache := seedAuthCache(t, cacheDir)

	path := filepath.Join(dir, "cfg.yaml")
	body := []byte(fmt.Sprintf(
		"auth:\n  cache_dir: %s\ntugboat:\n  base_url: https://example.invalid\n  cookie_header: top-secret-cookie\n",
		cacheDir,
	))
	require.NoError(t, os.WriteFile(path, body, 0o600))
	old := cfgFile
	cfgFile = path
	t.Cleanup(func() { cfgFile = old })
	pinSharedAuthProviders(t, nil)

	cmd := &cobra.Command{}
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	require.NoError(t, runLogout(cmd, nil))

	assertAuthCacheCleared(t, tugboatCache, githubCache)

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "top-secret-cookie")
	assert.Contains(t, buf.String(), "Credentials removed")
}

func TestLogout_RemovesCachedProviderTokensFromDefaultCacheDir(t *testing.T) {
	dir := t.TempDir()
	cacheDir := filepath.Join(dir, ".cache", "auth")
	tugboatCache, githubCache := seedAuthCache(t, cacheDir)

	// No auth section: logout must apply the documented default
	// <storage.cache_dir>/auth with storage.cache_dir defaulting to ./.cache,
	// resolved relative to the config file location.
	path := filepath.Join(dir, "cfg.yaml")
	body := []byte("tugboat:\n  base_url: https://example.invalid\n  bearer_token: inline-bearer-token\n")
	require.NoError(t, os.WriteFile(path, body, 0o600))
	old := cfgFile
	cfgFile = path
	t.Cleanup(func() { cfgFile = old })
	pinSharedAuthProviders(t, nil)

	cmd := &cobra.Command{}
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	require.NoError(t, runLogout(cmd, nil))

	assertAuthCacheCleared(t, tugboatCache, githubCache)

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "inline-bearer-token")
	assert.Contains(t, buf.String(), "Credentials removed")
}

func TestLogout_ClearsCachesThroughSharedProviders(t *testing.T) {
	dir := t.TempDir()
	cacheDir := filepath.Join(dir, "shared-cache", "auth")
	tugboatCache, githubCache := seedAuthCache(t, cacheDir)

	path := filepath.Join(dir, "cfg.yaml")
	body := []byte("tugboat:\n  base_url: https://example.invalid\n  cookie_header: top-secret-cookie\n")
	require.NoError(t, os.WriteFile(path, body, 0o600))
	old := cfgFile
	cfgFile = path
	t.Cleanup(func() { cfgFile = old })

	log := logger.NewNoop()
	shared := &tools.SharedAuthProviders{
		Tugboat: auth.NewTugboatAuthProvider("bearer-token", "https://example.invalid", cacheDir, log),
		GitHub:  auth.NewGitHubAuthProvider("gh-token", cacheDir, log),
	}
	pinSharedAuthProviders(t, shared)

	cmd := &cobra.Command{}
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	require.NoError(t, runLogout(cmd, nil))

	assertAuthCacheCleared(t, tugboatCache, githubCache)
	assert.Contains(t, buf.String(), "auth caches cleared")

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "top-secret-cookie")
}
