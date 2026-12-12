// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func fileMode(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	require.NoError(t, err)
	return info.Mode().Perm()
}

// link_edits.json follows the rules of every other data file.
func TestJoin_LinkEditsFollowsTheStorageRules(t *testing.T) {
	_, dir := syncedWorkspace(t)
	requireSync(t, dir)
	edits := filepath.Join(dir, "data", "docs", "link_edits.json")
	mustRun(t, dir, "control", "link", "AC7", "--task", "ET-0001")
	assert.Equal(t, os.FileMode(0o600), fileMode(t, edits), "a new file is owner-only")
	require.NoError(t, os.Chmod(edits, 0o640))
	mustRun(t, dir, "control", "unlink", "AC7", "--task", "ET-0001")
	assert.Equal(t, os.FileMode(0o640), fileMode(t, edits), "a replaced file keeps its permissions")

	// The folder that holds it may be a link.
	docs := filepath.Join(dir, "data", "docs")
	elsewhere := filepath.Join(t.TempDir(), "docs")
	require.NoError(t, os.Rename(docs, elsewhere))
	require.NoError(t, os.Symlink(elsewhere, docs))
	mustRun(t, dir, "control", "link", "AC7", "--task", "ET-0001")
	requireSync(t, dir)
	mustRun(t, dir, "sync", "validate")

	// The file itself may not.
	outside := filepath.Join(t.TempDir(), "edits.json")
	require.NoError(t, os.Rename(edits, outside))
	require.NoError(t, os.Symlink(outside, edits))
	before, err := os.ReadFile(outside)
	require.NoError(t, err)
	// Errors name the full path, whichever way the folder above is spelled.
	const refusal = "data/docs/link_edits.json: grctool does not follow links inside storage folders"
	assert.Contains(t, mustFail(t, dir, "control", "unlink", "AC7", "--task", "ET-0001"), refusal)
	assert.Contains(t, mustFail(t, dir, "sync", "validate"), refusal)
	out, err := fullSync(t, dir)
	require.Error(t, err, "%s", out)
	assert.Contains(t, out, refusal)
	after, err := os.ReadFile(outside)
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after), "nothing is written through the link")
}

// Files sync and --window save follow the evidence folder rules.
func TestJoin_SubmittedFilesFollowTheEvidenceRules(t *testing.T) {
	f, dir := syncedWorkspace(t)
	f.addFile(1, "good.csv", "good")
	f.addFile(3, "undated.csv", "undated")
	f.mu.Lock()
	f.items[1].Collected = "2025-13-45"
	f.mu.Unlock()

	// The whole evidence folder may be a link.
	evidence := filepath.Join(dir, "data", "evidence")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "data"), 0o700))
	whole := t.TempDir()
	require.NoError(t, os.Symlink(whole, evidence))
	download := func(args ...string) (string, error) {
		out, err := evidenceDownloadCommand(t, dir, append([]string{"download", "ET-0001"}, args...)...).CombinedOutput()
		return string(out), err
	}

	// A linked folder inside it may not, and nothing lands behind the link.
	outside := t.TempDir()
	const refusal = "grctool does not follow links inside the evidence folder"
	require.NoError(t, os.MkdirAll(filepath.Join(whole, "ET-0001"), 0o700))
	for _, window := range []string{"2025-Q2", "2025-Q3"} {
		require.NoError(t, os.Symlink(outside, filepath.Join(whole, "ET-0001", window)))
	}
	out, err := fullSync(t, dir)
	require.Error(t, err, "%s", out)
	assert.Contains(t, out, refusal)
	assert.Contains(t, out, filepath.Join("evidence", "ET-0001", "2025-Q3"))
	out, err = download("--window", "2025-Q2")
	require.Error(t, err, "%s", out)
	assert.Contains(t, out, refusal)
	entries, err := os.ReadDir(outside)
	require.NoError(t, err)
	assert.Empty(t, entries)
	for _, window := range []string{"2025-Q2", "2025-Q3"} {
		require.NoError(t, os.Remove(filepath.Join(whole, "ET-0001", window)))
	}

	out, err = download("--window", "../../out")
	require.Error(t, err, "%s", out)
	assert.NoDirExists(t, filepath.Join(filepath.Dir(whole), "out"))

	out, err = download("--window", "2025-Q2")
	require.NoError(t, err, "%s", out)
	requireSync(t, dir)
	placed := filepath.Join(whole, "ET-0001", "2025-Q2", "archive", "undated.csv")
	dated := filepath.Join(whole, "ET-0001", "2025-Q3", "archive", "good.csv")
	for _, path := range []string{placed, dated} {
		assert.Equal(t, os.FileMode(0o600), fileMode(t, path), path)
		require.NoError(t, os.Chmod(path, 0o640))
	}
	out, err = download("--window", "2025-Q2", "--force")
	require.NoError(t, err, "%s", out)
	for _, path := range []string{placed, dated} {
		assert.Equal(t, os.FileMode(0o640), fileMode(t, path), "a replaced file keeps its permissions: %s", path)
	}
}
