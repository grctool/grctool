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

// noCurrentPeriodWorkspace has a request in a period that does not cover today,
// and a task that is mapped to no request.
func noCurrentPeriodWorkspace(t *testing.T) string {
	t.Helper()
	dir := manualEvidenceWorkspace(t)
	mustRun(t, dir, "request", "add", "--period", "first-audit", "--statement", "Show the roles")
	mustRun(t, dir, "request", "task", "add", "--for", "AR-0002", "--name", "Role list")
	mustRun(t, dir, "request", "unmap", "AR-0002", "ET-0002")
	// The configured period must not cover the day the test runs.
	config := filepath.Join(dir, ".grctool.yaml")
	body, err := os.ReadFile(config)
	require.NoError(t, err)
	moved := strings.ReplaceAll(string(body), "2026-10-01", "2000-10-01")
	moved = strings.ReplaceAll(moved, "2026-12-31", "2000-12-31")
	require.NoError(t, os.WriteFile(config, []byte(moved), 0o600))
	return dir
}

func TestEvidenceUpdate_AsksForPeriodOnlyWhenItSelectsTasks(t *testing.T) {
	dir := noCurrentPeriodWorkspace(t)

	for _, args := range [][]string{
		{"--task", "ET-0001", "--window", "2026-Q4"},
		{"--task", "ET-0001"},
		{"--task", "ET-0002", "--dry-run"},
		{"--all-tasks", "--dry-run"},
	} {
		// A task with no tool mapping ends the run as blocked; it still ran.
		out, stderr, _ := runGrctool(t, dir, append([]string{"evidence", "update"}, args...)...)
		assert.NotContains(t, stderr, "period", "%v", args)
		assert.Contains(t, out, "ET-000", "%v", args)
	}

	// Without a task, the period is what says which tasks are in scope.
	_, stderr, code := runGrctool(t, dir, "evidence", "update")
	assert.NotEqual(t, 0, code)
	assert.Contains(t, stderr, "pass --period")

	// A period that is given is still applied to a named task.
	_, stderr, code = runGrctool(t, dir, "evidence", "update", "--task", "ET-0002", "--period", "first-audit", "--dry-run")
	assert.NotEqual(t, 0, code)
	assert.Contains(t, stderr, "not mapped to a request in first-audit")
}
