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

func TestStorageFollowup_LinkedTopLevelFolders(t *testing.T) {
	for _, name := range []string{"data", "data/evidence", "data/docs"} {
		t.Run(name, func(t *testing.T) {
			dir, window := layoutWorkspace(t)
			link := filepath.Join(dir, name)
			other := filepath.Join(t.TempDir(), "linked")
			require.NoError(t, os.MkdirAll(link, 0o700))
			require.NoError(t, os.Rename(link, other))
			require.NoError(t, os.Symlink(other, link))
			mustRun(t, dir, "tool", "evidence-writer", "--task-ref", "ET-0001", "--title", "Review notes", "--content", "# Reviewed")
			mustRun(t, dir, "evidence", "update", "--period", "now", "--task", "ET-0001")
			mustRun(t, dir, "evidence", "review", "ET-0001")
			mustRun(t, dir, "evidence", "package", "--period", "now", "--output", "evidence.zip")
			mustRun(t, dir, "sync", "validate")
			written, err := filepath.Glob(filepath.Join(dir, "data", "evidence", "ET-0001", window, "01_*.md"))
			require.NoError(t, err)
			require.Len(t, written, 1)
		})
	}
}

func TestStorageFollowup_EvidenceLinksHaveActionableErrors(t *testing.T) {
	for _, kind := range []string{"task", "window", "file"} {
		t.Run(kind, func(t *testing.T) {
			dir, window := layoutWorkspace(t)
			link := filepath.Join(dir, "data", "evidence", "ET-0001")
			target := t.TempDir()
			switch kind {
			case "window":
				link = filepath.Join(link, window)
			case "file":
				link = filepath.Join(link, window, "shared.csv")
				target = filepath.Join(target, "shared.csv")
				require.NoError(t, os.WriteFile(target, []byte("sample\n"), 0o600))
			}
			require.NoError(t, os.MkdirAll(filepath.Dir(link), 0o700))
			require.NoError(t, os.Symlink(target, link))
			stdout, stderr, _ := runGrctool(t, dir, "evidence", "review", "ET-0001")
			combined := stdout + stderr
			assert.Contains(t, combined, link)
			assert.Contains(t, combined, "grctool does not follow links inside the evidence folder")
			assert.Contains(t, combined, "move the files in or link the whole evidence folder")
		})
	}
}

func TestStorageFollowup_ReplacementKeepsPermissions(t *testing.T) {
	dir, _ := layoutWorkspace(t)
	mustRun(t, dir, "control", "add", "--ref", "CC6.2", "--name", "Existing control", "--framework", "SOC2")
	registry := filepath.Join(dir, "data", "docs", "control_registry.csv")
	require.NoError(t, os.Chmod(registry, 0o660))
	mustRun(t, dir, "control", "add", "--ref", "CC6.3", "--name", "New control", "--framework", "SOC2")
	info, err := os.Stat(registry)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o660), info.Mode().Perm())
}

func TestStorageFollowup_ExplicitReportUsesUmask(t *testing.T) {
	dir, _ := layoutWorkspace(t)
	mustRun(t, dir, "policy", "add", "--name", "Access policy")
	mustRun(t, dir, "policy", "view", "POL-0001", "--output", "policy.md")
	mustRun(t, dir, "validate-data", "--output", "report.txt")
	mustRun(t, dir, "evidence", "package", "--period", "now", "--output", "evidence.zip")
	report, err := os.Stat(filepath.Join(dir, "report.txt"))
	require.NoError(t, err)
	// The runner inherits the caller's umask. Create a probe under the same umask.
	probe := filepath.Join(dir, "mode-probe")
	require.NoError(t, os.WriteFile(probe, nil, 0o666)) // #nosec G306 -- Compare the report with the test process's effective umask.
	probeInfo, err := os.Stat(probe)
	require.NoError(t, err)
	assert.Equal(t, probeInfo.Mode().Perm(), report.Mode().Perm())
	export, err := os.Stat(filepath.Join(dir, "policy.md"))
	require.NoError(t, err)
	assert.Equal(t, probeInfo.Mode().Perm(), export.Mode().Perm())
	bundle, err := os.Stat(filepath.Join(dir, "evidence.zip"))
	require.NoError(t, err)
	assert.Zero(t, bundle.Mode().Perm()&0o077)
}

func TestStorageFollowup_PolicyDoesNotCreateSpuriousTrees(t *testing.T) {
	dir := t.TempDir()
	writeWorkspaceFile(t, dir, ".grctool.yaml", "storage:\n  data_dir: ./data\n")
	writeWorkspaceFile(t, dir, "policy.md", "# Policy\n")
	out, err := runBin(t, dir, "--config", ".grctool.yaml", "policy", "add", "--name", "Access policy", "--content-file", "policy.md")
	require.NoError(t, err, "%s", out)
	for _, extra := range []string{"data/data", "data/.cache/terraform/docs"} {
		assert.NoDirExists(t, filepath.Join(dir, extra))
		writeWorkspaceFile(t, dir, filepath.Join(extra, "keep"), "user file")
	}
	out, err = runBin(t, dir, "--config", ".grctool.yaml", "policy", "add", "--name", "Another policy", "--content-file", "policy.md")
	require.NoError(t, err, "%s", out)
	for _, extra := range []string{"data/data", "data/.cache/terraform/docs"} {
		data, err := os.ReadFile(filepath.Join(dir, extra, "keep"))
		require.NoError(t, err)
		assert.Equal(t, "user file", string(data))
	}
}
