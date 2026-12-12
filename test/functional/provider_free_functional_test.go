// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const storageOnlyConfig = `
storage:
  data_dir: "__DATA__"
lifecycle:
  audit_periods:
    - {name: 2026-Q4, framework: SOC2, start: "2026-10-01", end: "2026-12-31", state: planning}
`

func providerFreeWorkspace(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	require.NoError(t, os.MkdirAll(dataDir, 0o755))
	body := strings.ReplaceAll(storageOnlyConfig, "__DATA__", dataDir)
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".grctool.yaml"), []byte(body), 0o600))
	return dir
}

func TestProviderFree_LocalCommands(t *testing.T) {
	dir := providerFreeWorkspace(t)
	_, stderr, code := runGrctool(t, dir, "policy", "list")
	assert.Equal(t, 0, code, "policy list failed: %s", stderr)
	assert.NotContains(t, stderr, "tugboat.base_url is required")

	_, stderr, code = runGrctool(t, dir, "request", "add",
		"--period", "2026-Q4",
		"--statement", "Describe access controls",
	)
	assert.Equal(t, 0, code, "request add failed: %s", stderr)

	_, stderr, code = runGrctool(t, dir, "index", "list")
	assert.Equal(t, 0, code, "index list failed: %s", stderr)

	_, stderr, code = runGrctool(t, dir, "schedule", "status")
	assert.Equal(t, 0, code, "schedule status failed: %s", stderr)

	_, stderr, code = runGrctool(t, dir, "evidence", "package",
		"--period", "2026-Q4",
		"--dry-run",
	)
	assert.Equal(t, 0, code, "evidence package failed: %s", stderr)
}

func TestProviderFree_GatedCommands(t *testing.T) {
	dir := providerFreeWorkspace(t)

	stdout, stderr, code := runGrctool(t, dir, "sync", "--dry-run")
	assert.NotEqual(t, 0, code, "sync should fail without tugboat: %s %s", stdout, stderr)
	assert.Contains(t, stdout+stderr, "not configured")

	stdout, stderr, code = runGrctool(t, dir, "auth", "login")
	assert.NotEqual(t, 0, code, "auth login should fail without tugboat: %s %s", stdout, stderr)
	assert.Contains(t, stdout+stderr, "not configured")

	stdout, stderr, code = runGrctool(t, dir, "evidence", "download", "ET-0001", "--list-only")
	assert.NotEqual(t, 0, code, "evidence download should fail without a retrieval provider: %s %s", stdout, stderr)
	assert.Contains(t, stdout+stderr, "configure one")

	stdout, stderr, code = runGrctool(t, dir, "tool-management", "tugboat-sync")
	assert.NotEqual(t, 0, code, "tugboat-sync should fail without tugboat: %s %s", stdout, stderr)
	assert.Contains(t, stdout+stderr, "not configured")
	assert.NotContains(t, stdout+stderr, "bearer token is required")
}

func TestEvidenceDownload_InvalidWindowShowsAcceptedForms(t *testing.T) {
	dir := providerFreeWorkspace(t)
	stdout, stderr, code := runGrctool(t, dir, "evidence", "download", "ET-0001", "--window", "2025-typo")
	assert.NotEqual(t, 0, code)
	assert.Contains(t, stdout+stderr, "YYYY-Qn")
	assert.Contains(t, stdout+stderr, "YYYY-MM")
}

func TestEvidenceDownload_NativeTaskWithoutProviderIDIsNothingToDownload(t *testing.T) {
	dir := providerFreeWorkspace(t)
	taskDir := filepath.Join(dir, "data", "docs", "evidence_tasks", "json")
	require.NoError(t, os.MkdirAll(taskDir, 0o700))
	task := `{"id":"local-123","reference_id":"ET-0123","name":"Local task"}`
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "ET-0123_local-123_task.json"), []byte(task), 0o600))
	stdout, stderr, code := runGrctool(t, dir, "evidence", "download", "ET-0123")
	assert.Equal(t, 0, code, "%s %s", stdout, stderr)
	assert.Contains(t, stdout+stderr, "nothing to download")
}

func TestEvidenceVerifyDownloads_NamesMissingAndChangedFiles(t *testing.T) {
	dir := providerFreeWorkspace(t)
	dataDir := filepath.Join(dir, "data")
	archive := filepath.Join(dataDir, "evidence", "ET-0001", "2025-Q4", "archive")
	require.NoError(t, os.MkdirAll(filepath.Join(archive, ".submission"), 0o700))
	changedPath := filepath.Join(archive, "changed.txt")
	require.NoError(t, os.WriteFile(changedPath, []byte("original"), 0o600))
	changedHash := "0682c5f2076f099c34cfdd15a9e063849ed437a49677e6fcc5b4198c76575be5"
	metadata := fmt.Sprintf("task_ref: ET-0001\nwindow: 2025-Q4\nretrieved_artifacts:\n  - attachment_id: changed\n    filename: changed.txt\n    relative_path: evidence/ET-0001/2025-Q4/archive/changed.txt\n    sha256: %s\n", changedHash)
	require.NoError(t, os.WriteFile(filepath.Join(archive, ".submission", "submission.yaml"), []byte(metadata), 0o600))
	_, _, code := runGrctool(t, dir, "evidence", "verify-downloads")
	assert.Equal(t, 0, code, "unchanged checksums should pass")
	require.NoError(t, os.WriteFile(changedPath, []byte("changed"), 0o600))
	metadata = fmt.Sprintf("task_ref: ET-0001\nwindow: 2025-Q4\nretrieved_artifacts:\n  - attachment_id: changed\n    filename: changed.txt\n    relative_path: evidence/ET-0001/2025-Q4/archive/changed.txt\n    sha256: %s\n  - attachment_id: missing\n    filename: missing.txt\n    relative_path: evidence/ET-0001/2025-Q4/archive/missing.txt\n    sha256: %s\n", changedHash, changedHash)
	require.NoError(t, os.WriteFile(filepath.Join(archive, ".submission", "submission.yaml"), []byte(metadata), 0o600))
	stdout, stderr, code := runGrctool(t, dir, "evidence", "verify-downloads", "ET-0001")
	assert.NotEqual(t, 0, code)
	assert.Contains(t, stdout+stderr, "changed: changed.txt")
	assert.Contains(t, stdout+stderr, "missing: missing.txt")
}

// runGrctoolBare does not pass --config, so a missing file stays a search miss
// rather than an explicit path error. HOME is the workspace.
func runGrctoolBare(t *testing.T, dir string, args ...string) (string, string, int) {
	t.Helper()
	bin := ensureBinaryExists(t)
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = isolatedHome(dir)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		ee, ok := err.(*exec.ExitError)
		require.True(t, ok, "binary did not run: %v", err)
		code = ee.ExitCode()
	}
	return stdout.String(), stderr.String(), code
}

// isolatedHome copies the environment with HOME replaced. Appending a second
// HOME does not win: the process uses the first value.
func isolatedHome(dir string) []string {
	env := make([]string, 0, len(os.Environ())+1)
	for _, entry := range os.Environ() {
		if strings.HasPrefix(entry, "HOME=") {
			continue
		}
		env = append(env, entry)
	}
	return append(env, "HOME="+dir)
}

func TestProviderFree_InitOutput(t *testing.T) {
	dir := t.TempDir()
	stdout, stderr, code := runGrctoolBare(t, dir, "init", "--skip-claude-md", "-o", ".grctool.yaml")
	require.Equal(t, 0, code, "init failed: %s %s", stdout, stderr)
	assert.Contains(t, stdout+stderr, "uncomment the tugboat example")

	path := filepath.Join(dir, ".grctool.yaml")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	text := string(data)
	assert.Contains(t, text, "# tugboat:")
	assert.Contains(t, text, "base_url:")
	assert.NotContains(t, text, "YOUR_ORG_ID")
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

func TestProviderFree_ValidateMissingConfig(t *testing.T) {
	dir := t.TempDir()
	stdout, stderr, code := runGrctoolBare(t, dir, "config", "validate")
	assert.NotEqual(t, 0, code, "missing config should not pass: %s %s", stdout, stderr)
	assert.Contains(t, stdout+stderr, "grctool init")
	assert.NotContains(t, stdout, "PASS")
	_, err := os.Stat(filepath.Join(dir, "data"))
	assert.True(t, os.IsNotExist(err), "validate must not create storage for a missing config")
}

func TestProviderFree_MalformedConfig(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".grctool.yaml"), []byte("tugboat: [\n"), 0o600))
	stdout, stderr, code := runGrctool(t, dir, "policy", "list")
	assert.NotEqual(t, 0, code, "malformed config should fail the command: %s %s", stdout, stderr)
	assert.Contains(t, stdout+stderr, "failed to read configuration")
}

func TestProviderFree_LogoutExistingCredentials(t *testing.T) {
	dir := t.TempDir()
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
`)
	path := filepath.Join(dir, ".grctool.yaml")
	require.NoError(t, os.WriteFile(path, body, 0o644))

	stdout, stderr, code := runGrctool(t, dir, "auth", "logout")
	require.Equal(t, 0, code, "logout failed: %s %s", stdout, stderr)
	assert.Contains(t, stdout+stderr, "Credentials removed")

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	text := string(data)
	assert.NotContains(t, text, "top-secret-cookie")
	assert.NotContains(t, text, "provider-secret-cookie")
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}
