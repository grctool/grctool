// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSyncValidate_NotesOnlyTasksWithNoFrameworkAnywhere(t *testing.T) {
	dir := linkWorkspace(t)

	out := mustRun(t, dir, "sync", "validate")
	assert.Contains(t, out, "Task ET-0001 has no framework")
	assert.Contains(t, out, "grctool request task edit ET-0001 --framework")
	assert.Contains(t, out, "grctool control link")

	// A linked control with a framework is enough.
	mustRun(t, dir, "control", "link", "CC6.1", "--task", "ET-0001")
	out = mustRun(t, dir, "sync", "validate")
	assert.Contains(t, out, "Overall Status: valid")
	assert.NotContains(t, out, "no framework")

	// So is the task's own.
	mustRun(t, dir, "control", "unlink", "CC6.1", "--task", "ET-0001")
	mustRun(t, dir, "request", "task", "edit", "ET-0001", "--framework", "SOC2")
	assert.Contains(t, mustRun(t, dir, "sync", "validate"), "Overall Status: valid")

	// Every finding is named, broken links included.
	record := filepath.Join(dir, "data", "docs", "controls", "json")
	matches, err := filepath.Glob(filepath.Join(record, "AC-1_*.json"))
	require.NoError(t, err)
	require.Len(t, matches, 1)
	mustRun(t, dir, "control", "link", "AC-1", "--task", "ET-0001")
	require.NoError(t, os.Remove(matches[0]))
	out = mustFail(t, dir, "sync", "validate") // the file is also missing
	assert.Regexp(t, `Task ET-0001 references missing control local-\d+`, out)
}

// The README quick start, line by line, leaves nothing for sync validate to say.
func TestReadmeQuickStart_ValidatesClean(t *testing.T) {
	readme, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	require.NoError(t, err)
	_, section, found := strings.Cut(string(readme), "## Quick start without a provider")
	require.True(t, found)
	_, block, found := strings.Cut(section, "```bash\n")
	require.True(t, found)
	block, _, found = strings.Cut(block, "```")
	require.True(t, found)

	dir := t.TempDir()
	bin := ensureBinaryExists(t)
	require.NoError(t, os.Symlink(bin, filepath.Join(dir, "grctool")))
	script := "set -e\n" + block + "grctool sync validate\n"
	cmd := exec.Command("sh", "-c", script)
	cmd.Dir = dir
	cmd.Env = append(isolatedHome(dir), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	assert.Contains(t, string(out), "Overall Status: valid")
	assert.Contains(t, block, "--control", "the quick start links its task")
}
