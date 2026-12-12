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
    - {name: details, cron: "0 0 1 1 *", enabled: true}
  task_mappings:
    - {task_ref: ET-1, tools: ["evidence-task-list"], schedule: healthy}
    - {task_ref: ET-2, tools: ["evidence-task-list"], schedule: mixed}
    - {task_ref: ET-3, tools: ["no-such-tool"], schedule: mixed}
    - {task_ref: ET-4, tools: ["evidence-task-list"], schedule: mixed}
    - {task_ref: ET-0001, tools: ["evidence-task-details"], schedule: details}
lifecycle:
  audit_periods:
    - {name: soc2-2026, framework: SOC2, start: "2020-01-01", end: "2099-12-31", state: evidence_collection, tasks: ["ET-1"]}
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

// feat003Seeded is a workspace with synced-shape data: POL-3 is retired and
// AC-01 deprecated; CC6.1 lists its task by numeric ID only, and ET-0001 lists
// its policy through related_policies.
//
// In scope for completion (7): POL-1 published, POL-2 draft, CC6.1 effective,
// CC7.2 tested, ET-0001 accepted, ET-0002 submitted, ET-0003 rejected.
func feat003Seeded(t *testing.T) string {
	t.Helper()
	dir := feat003Workspace(t)
	files := map[string]string{
		"policies/json/POL-1_p1.json":             `{"id":"p1","reference_id":"POL-1","name":"Access","framework":"SOC2","lifecycle_state":"published","controls":[{"id":"328100","reference_id":"CC6.1"}]}`,
		"policies/json/POL-2_p2.json":             `{"id":"p2","reference_id":"POL-2","name":"Retention","framework":"ISO27001","lifecycle_state":"draft"}`,
		"policies/json/POL-3_p3.json":             `{"id":"p3","reference_id":"POL-3","name":"Old","framework":"SOC2","lifecycle_state":"retired"}`,
		"controls/json/CC6.1_328100.json":         `{"id":"328100","reference_id":"CC6.1","name":"Logical access","framework":"SOC2","lifecycle_state":"effective","related_evidence_tasks":[{"id":"328001","name":"Access review"}]}`,
		"controls/json/CC7.2_328101.json":         `{"id":"328101","reference_id":"CC7.2","name":"Monitoring","framework":"SOC2","lifecycle_state":"tested"}`,
		"controls/json/AC-01_328102.json":         `{"id":"328102","reference_id":"AC-01","name":"Accounts","framework":"ISO27001","lifecycle_state":"deprecated"}`,
		"evidence_tasks/json/ET-0001_328001.json": `{"id":"328001","reference_id":"ET-0001","name":"Access review","framework":"SOC2","lifecycle_state":"accepted","related_policies":[{"id":"p1","reference_id":"POL-1"}]}`,
		"evidence_tasks/json/ET-0002_328002.json": `{"id":"328002","reference_id":"ET-0002","name":"Alerting","framework":"SOC2","lifecycle_state":"submitted","controls":["328101"]}`,
		"evidence_tasks/json/ET-0003_328003.json": `{"id":"328003","reference_id":"ET-0003","name":"Accounts list","framework":"ISO27001","lifecycle_state":"rejected"}`,
	}
	for rel, body := range files {
		path := filepath.Join(dir, "data", "docs", rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	}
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

// US-004: lifecycle status filters, JSON, and exit codes through the binary,
// on real entities.
func TestFEAT003_LifecycleStatusFilters(t *testing.T) {
	dir := feat003Seeded(t)

	type report struct {
		Entities []struct {
			Ref      string   `json:"ref"`
			State    string   `json:"state"`
			Families []string `json:"families"`
		} `json:"entities"`
		Summary struct {
			Overall struct {
				Complete, Total, Excluded int
				Percent                   float64
			} `json:"overall"`
			Families []struct {
				Family  string  `json:"family"`
				Total   int     `json:"total"`
				Percent float64 `json:"percent"`
			} `json:"families"`
		} `json:"summary"`
	}
	run := func(args ...string) report {
		t.Helper()
		stdout, stderr, code := runGrctool(t, dir, append([]string{"lifecycle", "status", "--output", "json"}, args...)...)
		require.Equal(t, 0, code, stderr)
		var r report
		require.NoError(t, json.Unmarshal([]byte(stdout), &r), stdout)
		return r
	}
	refs := func(r report) []string {
		out := []string{}
		for _, e := range r.Entities {
			out = append(out, e.Ref)
		}
		return out
	}

	all := run()
	assert.Len(t, all.Entities, 9)
	assert.Equal(t, 3, all.Summary.Overall.Complete)
	assert.Equal(t, 7, all.Summary.Overall.Total)
	assert.Equal(t, 2, all.Summary.Overall.Excluded, "retired policy and deprecated control")
	assert.InDelta(t, 42.9, all.Summary.Overall.Percent, 0.05)

	soc2 := run("--framework", "soc2")
	assert.ElementsMatch(t, []string{"POL-1", "POL-3", "CC6.1", "CC7.2", "ET-0001", "ET-0002"}, refs(soc2))
	assert.InDelta(t, 60.0, soc2.Summary.Overall.Percent, 0.05, "3 of 5; POL-3 is excluded")

	// The period lists "ET-1"; storage holds ET-0001. CC6.1 links to the task by
	// ID from the control side only, and POL-1 through related_policies.
	period := run("--period", "soc2-2026")
	assert.ElementsMatch(t, []string{"POL-1", "CC6.1", "ET-0001"}, refs(period))
	assert.InDelta(t, 100.0, period.Summary.Overall.Percent, 0.05)
	for _, e := range period.Entities {
		if e.Ref == "ET-0001" {
			assert.Equal(t, []string{"CC"}, e.Families)
		}
	}

	assert.Equal(t, []string{"CC7.2"}, refs(run("--state", "tested")))
	assert.Equal(t, []string{"ET-0001"}, refs(run("--period", "soc2-2026", "--state", "accepted")))

	byFamily := map[string]float64{}
	for _, f := range all.Summary.Families {
		byFamily[f.Family] = f.Percent
	}
	assert.InDelta(t, 50.0, byFamily["CC"], 0.05, "CC6.1 and ET-0001 complete; CC7.2 and ET-0002 not")

	stdout, _, code := runGrctool(t, dir, "lifecycle", "status", "--framework", "SOC2", "--state", "draft")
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

// Review finding 4: schedule run hands each tool its task reference.
func TestFEAT003_ScheduleRunPassesTaskRef(t *testing.T) {
	dir := feat003Seeded(t)
	stdout, stderr, code := runGrctool(t, dir, "schedule", "run", "details", "--force")
	assert.Equal(t, 0, code, "stdout: %s\nstderr: %s", stdout, stderr)
	assert.Contains(t, stdout, "Task status ET-0001: ok")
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

// FEAT-003 criterion 4 through the binary: a full cycle for a named audit period.
func TestFEAT003_ScheduleRunPeriodCycle(t *testing.T) {
	dir := feat003Seeded(t)

	stdout, stderr, code := runGrctool(t, dir, "schedule", "run", "--period", "nope")
	assert.Equal(t, 2, code, "unknown period is a config error; stdout: %s\nstderr: %s", stdout, stderr)

	stdout, stderr, code = runGrctool(t, dir, "schedule", "run", "--period", "soc2-2026", "--output", "json")
	assert.Equal(t, 0, code, "stdout: %s\nstderr: %s", stdout, stderr)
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
	assert.Equal(t, "period:soc2-2026", recs[0].Schedule)
	assert.Equal(t, "executed", recs[0].Result)
	require.Len(t, recs[0].Tasks, 1)
	assert.Regexp(t, "^ET-0*1$", recs[0].Tasks[0].TaskRef, "the period lists ET-1; the first mapping for it runs")
	assert.Equal(t, "ok", recs[0].Tasks[0].Status)

	_, _, code = runGrctool(t, dir, "schedule", "run", "--period", "soc2-2026", "healthy")
	assert.Equal(t, 2, code, "--period cannot be combined with a schedule name")
}
