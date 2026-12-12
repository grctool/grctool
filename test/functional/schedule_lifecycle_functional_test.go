// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

//go:build functional

package functional

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const feat003Config = `
tugboat:
  base_url: "https://api-test.example.com"
  org_id: "test"
  timeout: "30s"
  rate_limit: 10
storage:
  data_dir: "__DATA__"
schedules:
  schedules:
    - {name: healthy, cron: "0 0 1 1 *", enabled: true}
    - {name: mixed, cron: "0 0 1 1 *", enabled: true}
  task_mappings:
    - {task_ref: ET-1, tools: ["evidence-task-list"], schedule: healthy}
    - {task_ref: ET-2, tools: ["evidence-task-list"], schedule: mixed}
    - {task_ref: ET-3, tools: ["no-such-tool"], schedule: mixed}
    - {task_ref: ET-4, tools: ["evidence-task-list"], schedule: mixed}
lifecycle:
  audit_periods:
    - {name: soc2-2026, framework: SOC2, start: "2026-01-01", end: "2026-12-31", state: planning}
`

// runGrctool runs the built binary in dir with a config file and returns
// stdout, stderr, and the process exit code.
func runGrctool(t *testing.T, dir string, args ...string) (string, string, int) {
	t.Helper()
	bin := ensureBinaryExists(t)
	cfg := filepath.Join(dir, ".grctool.yaml")
	cmd := exec.Command(bin, append([]string{"--config", cfg}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "HOME="+dir)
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

func feat003Workspace(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	body := strings.ReplaceAll(feat003Config, "__DATA__", filepath.Join(dir, "data"))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".grctool.yaml"), []byte(body), 0o600))
	return dir
}

// US-007: the process exit code is 0 on success, 1 on partial failure, 2 on config error.
func TestFEAT003_ScheduleRunExitCodes(t *testing.T) {
	dir := feat003Workspace(t)

	tests := map[string]struct {
		args     []string
		wantCode int
		wantOut  []string
	}{
		"success": {[]string{"schedule", "run", "healthy", "--force"}, 0, []string{"Task status ET-1: ok"}},
		"success with overrides": {
			[]string{"schedule", "run", "--schedule", "healthy", "--parallel", "2", "--force"}, 0, []string{"Task status ET-1: ok"}},
		"dry run": {[]string{"schedule", "run", "mixed", "--dry-run", "--force"}, 0, []string{"[dry-run] Would execute schedule: mixed"}},
		"partial failure": {
			[]string{"schedule", "run", "mixed", "--force"}, 1,
			[]string{"Task status ET-2: ok", "Task status ET-3: failed", "Task status ET-4: ok"}},
		"partial failure in parallel": {
			[]string{"schedule", "run", "mixed", "--force", "--parallel", "3"}, 1,
			[]string{"Task status ET-2: ok", "Task status ET-3: failed", "Task status ET-4: ok"}},
		"unknown schedule":   {[]string{"schedule", "run", "nope"}, 2, nil},
		"unknown --schedule": {[]string{"schedule", "run", "--schedule", "healthy", "--schedule", "nope"}, 2, nil},
		"bad --parallel":     {[]string{"schedule", "run", "healthy", "--parallel", "-4"}, 2, nil},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			stdout, stderr, code := runGrctool(t, dir, tt.args...)
			assert.Equal(t, tt.wantCode, code, "stdout: %s\nstderr: %s", stdout, stderr)
			for _, want := range tt.wantOut {
				assert.Contains(t, stdout, want)
			}
		})
	}

	t.Run("JSON output survives a partial failure", func(t *testing.T) {
		stdout, _, code := runGrctool(t, dir, "schedule", "run", "mixed", "--force", "--output", "json")
		assert.Equal(t, 1, code)
		var recs []struct {
			Schedule string `json:"schedule"`
			Result   string `json:"result"`
			Tasks    []struct {
				TaskRef string `json:"task_ref"`
				Status  string `json:"status"`
			} `json:"tasks"`
		}
		require.NoError(t, json.Unmarshal([]byte(stdout), &recs), stdout)
		require.Len(t, recs, 1)
		assert.Equal(t, "failed", recs[0].Result)
		var statuses []string
		for _, tk := range recs[0].Tasks {
			statuses = append(statuses, tk.TaskRef+"="+tk.Status)
		}
		assert.Equal(t, []string{"ET-2=ok", "ET-3=failed", "ET-4=ok"}, statuses)
	})
}

// US-004: lifecycle status filters, JSON, and exit codes through the binary.
func TestFEAT003_LifecycleStatusFilters(t *testing.T) {
	dir := feat003Workspace(t)

	stdout, stderr, code := runGrctool(t, dir, "lifecycle", "status", "--output", "json", "--period", "soc2-2026")
	require.Equal(t, 0, code, stderr)
	var report struct {
		Entities     []any `json:"entities"`
		AuditPeriods []struct {
			Name string `json:"name"`
		} `json:"audit_periods"`
		Summary struct {
			Overall struct {
				Total   int     `json:"total"`
				Percent float64 `json:"percent"`
			} `json:"overall"`
		} `json:"summary"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &report), stdout)
	assert.Empty(t, report.Entities)
	assert.Len(t, report.AuditPeriods, 1)
	assert.Zero(t, report.Summary.Overall.Total)

	stdout, _, code = runGrctool(t, dir, "lifecycle", "status", "--framework", "SOC2", "--state", "effective")
	assert.Equal(t, 0, code, "a valid filter with no matches is not an error")
	assert.Contains(t, stdout, "No entities match the filters.")

	for name, args := range map[string][]string{
		"unknown period":    {"lifecycle", "status", "--period", "nope"},
		"unknown framework": {"lifecycle", "status", "--framework", "HIPAA"},
		"unknown state":     {"lifecycle", "status", "--state", "bogus"},
		"unknown format":    {"lifecycle", "status", "--output", "xml"},
	} {
		t.Run(name, func(t *testing.T) {
			stdout, stderr, code := runGrctool(t, dir, args...)
			assert.Equal(t, 2, code, "stdout: %s\nstderr: %s", stdout, stderr)
			assert.Regexp(t, "unknown|unsupported", stderr)
		})
	}
}

// Review finding 2: every invocation error in these commands is a config error (2).
func TestFEAT003_InvocationErrorsExitTwo(t *testing.T) {
	dir := feat003Workspace(t)
	for name, args := range map[string][]string{
		"bad flag value":         {"schedule", "run", "healthy", "--parallel", "abc"},
		"unknown flag":           {"schedule", "run", "healthy", "--no-such-flag"},
		"too many args":          {"schedule", "run", "a", "b"},
		"parallel zero":          {"schedule", "run", "healthy", "--force", "--parallel", "0"},
		"lifecycle too many":     {"lifecycle", "status", "policy", "control"},
		"lifecycle unknown flag": {"lifecycle", "status", "--bogus"},
		"transition arg count":   {"lifecycle", "transition", "policy"},
	} {
		t.Run(name, func(t *testing.T) {
			stdout, stderr, code := runGrctool(t, dir, args...)
			assert.Equal(t, 2, code, "stdout: %s\nstderr: %s", stdout, stderr)
		})
	}

	// No schedules are configured, so only startup validation can catch this.
	empty := t.TempDir()
	body := strings.ReplaceAll(feat003Config, "__DATA__", filepath.Join(empty, "data"))
	body = strings.Replace(body, "schedules:\n  schedules:", "schedules:\n  parallel: -5\n  schedules: []\n  xschedules:", 1)
	require.NoError(t, os.WriteFile(filepath.Join(empty, ".grctool.yaml"), []byte(body), 0o600))
	t.Run("invalid schedules section with no schedules", func(t *testing.T) {
		stdout, stderr, code := runGrctool(t, empty, "schedule", "list")
		assert.Equal(t, 2, code, "stdout: %s\nstderr: %s", stdout, stderr)
	})

	broken := t.TempDir()
	bad := strings.ReplaceAll(feat003Config, "__DATA__", filepath.Join(broken, "data")) + `
    - {name: bad, start: "not-a-date", end: "2026-12-31"}
`
	require.NoError(t, os.WriteFile(filepath.Join(broken, ".grctool.yaml"), []byte(bad), 0o600))
	for name, args := range map[string][]string{
		"schedule status bad period":  {"schedule", "status"},
		"schedule list bad period":    {"schedule", "list"},
		"lifecycle status bad period": {"lifecycle", "status"},
		"lifecycle typed bad period":  {"lifecycle", "status", "audit_period"},
	} {
		t.Run(name, func(t *testing.T) {
			stdout, stderr, code := runGrctool(t, broken, args...)
			assert.Equal(t, 2, code, "stdout: %s\nstderr: %s", stdout, stderr)
		})
	}
}
