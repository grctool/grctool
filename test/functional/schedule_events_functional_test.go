// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const eventConfig = `
storage:
  data_dir: "__DATA__"
lifecycle:
  audit_periods:
    - {name: now, framework: SOC2, start: "2020-01-01", end: "2099-12-31", state: evidence_collection}
schedules:
  schedules:
    - {name: on-change, trigger: event, event: post_change, enabled: __CHANGE__}
    - {name: on-generate, trigger: event, event: POST_GENERATE, enabled: __GENERATE__}
    - {name: nightly, cron: "0 0 1 1 *", enabled: true}
  task_mappings:
    - {task_ref: ET-9001, tools: ["__TOOL__"], schedules: [on-change]}
    - {task_ref: ET-9002, tools: ["evidence-task-list"], schedules: [on-generate, nightly]}
`

func eventWorkspace(t *testing.T, onChange, onGenerate bool, tool string) string {
	t.Helper()
	dir := t.TempDir()
	on := map[bool]string{true: "true", false: "false"}
	body := strings.NewReplacer("__DATA__", filepath.Join(dir, "data"),
		"__CHANGE__", on[onChange], "__GENERATE__", on[onGenerate], "__TOOL__", tool).Replace(eventConfig)
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".grctool.yaml"), []byte(body), 0o600))
	writeWorkspaceFile(t, dir, "data/docs/evidence_tasks/json/ET-0001_328001.json",
		`{"id":"328001","reference_id":"ET-0001","name":"Access review","collection_interval":"quarter"}`)
	return dir
}

const (
	ranOnChange   = "Executing schedule: on-change"
	ranOnGenerate = "Executing schedule: on-generate"
)

// FEAT-003 criterion 3: a change to a request or task runs post_change once.
func TestFEAT003_PostChange(t *testing.T) {
	dir := eventWorkspace(t, true, false, "evidence-task-list")

	stdout, stderr, code := runGrctool(t, dir, "request", "add", "--period", "now", "--statement", "Show access")
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, 1, strings.Count(stderr, ranOnChange), stderr)
	var added map[string]any
	require.NoError(t, json.Unmarshal([]byte(stdout), &added), "stdout stays the command's JSON: %s", stdout)

	// task add changes a task and a request; the event is raised once.
	_, stderr, code = runGrctool(t, dir, "request", "task", "add", "--for", "AR-0001", "--name", "Backups")
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, 1, strings.Count(stderr, ranOnChange), stderr)

	_, stderr, code = runGrctool(t, dir, "lifecycle", "transition", "evidence_task", "ET-0001", "collecting")
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, 1, strings.Count(stderr, ranOnChange), stderr)

	// Reading, and writing what is already there, change nothing.
	for _, args := range [][]string{
		{"request", "list", "--period", "now"},
		{"request", "map", "AR-0001", "ET-0002"},
		{"evidence", "list"},
	} {
		stdout, stderr, code = runGrctool(t, dir, args...)
		require.Equal(t, 0, code, "%v: %s", args, stderr)
		assert.NotContains(t, stdout+stderr, ranOnChange, "%v", args)
	}
}

func TestFEAT003_PostGenerate(t *testing.T) {
	dir := eventWorkspace(t, false, true, "evidence-task-list")

	stdout, stderr, code := runGrctool(t, dir, "tool", "evidence-writer", "--task-ref", "ET-0001", "--title", "Notes", "--content", "# n")
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, 1, strings.Count(stderr, ranOnGenerate), "%s\n%s", stdout, stderr)
	assert.NotContains(t, stdout, ranOnGenerate)

	stdout, stderr, code = runGrctool(t, dir, "evidence", "generate", "ET-0001")
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, 1, strings.Count(stdout+stderr, ranOnGenerate), "%s\n%s", stdout, stderr)

	stdout, stderr, code = runGrctool(t, dir, "request", "add", "--period", "now", "--statement", "x")
	require.Equal(t, 0, code, stderr)
	assert.NotContains(t, stdout+stderr, "Executing schedule", "post_generate does not listen for changes")
}

// A schedule run raises no events, so it cannot start itself.
func TestFEAT003_ScheduleRunDoesNotTriggerItself(t *testing.T) {
	dir := eventWorkspace(t, true, true, "evidence-task-list")
	writeWorkspaceFile(t, dir, "data/docs/evidence_tasks/json/ET-9001_9001.json",
		`{"id":"9001","reference_id":"ET-9001","name":"Change collector"}`)
	for _, args := range [][]string{
		{"schedule", "run", "nightly", "--force"},
		{"schedule", "run", "--event", "post_change"},
	} {
		stdout, stderr, code := runGrctool(t, dir, args...)
		require.Equal(t, 0, code, "%v: %s", args, stderr)
		assert.Equal(t, 1, strings.Count(stdout+stderr, "Executing schedule:"), "%v\n%s\n%s", args, stdout, stderr)
	}
}

// A failing event schedule is reported and does not fail the command.
func TestFEAT003_FailingEventScheduleDoesNotFailCommand(t *testing.T) {
	dir := eventWorkspace(t, true, false, "no-such-tool")
	_, stderr, code := runGrctool(t, dir, "request", "add", "--period", "now", "--statement", "x")
	assert.Equal(t, 0, code, stderr)
	assert.Contains(t, stderr, "Warning: post_change schedule on-change failed")
}

func TestFEAT003_UnknownEventIsAConfigError(t *testing.T) {
	dir := eventWorkspace(t, true, false, "evidence-task-list")
	path := filepath.Join(dir, ".grctool.yaml")
	body, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(body), "event: post_change", "event: post_chnage", 1)), 0o600))
	stdout, stderr, code := runGrctool(t, dir, "schedule", "list")
	assert.Equal(t, 2, code, stdout+stderr)
	assert.Contains(t, stdout+stderr, `unknown event "post_chnage" (valid events: post_sync, post_generate, post_change)`)
}

// US-7.3: --dry-run lists the tasks and tools it would run, and runs nothing.
func TestFEAT003_DryRunListsTasksAndTools(t *testing.T) {
	dir := eventWorkspace(t, true, true, "evidence-task-list")
	stdout, stderr, code := runGrctool(t, dir, "schedule", "run", "nightly", "--dry-run", "--force")
	require.Equal(t, 0, code, stderr)
	assert.Contains(t, stdout, "[dry-run] Would execute schedule: nightly")
	assert.Contains(t, stdout, "[dry-run]   ET-9002: evidence-task-list")
	assert.NotContains(t, stdout, "Task status")

	stdout, stderr, code = runGrctool(t, dir, "schedule", "run", "--event", "post_change", "--dry-run", "--output", "json")
	require.Equal(t, 0, code, stderr)
	var records []struct {
		Plan []struct {
			TaskRef string `json:"task_ref"`
			Tools   []struct {
				Name string `json:"tool_name"`
			} `json:"tools"`
		} `json:"plan"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &records), stdout)
	require.Len(t, records, 1)
	require.Len(t, records[0].Plan, 1)
	assert.Equal(t, "ET-9001", records[0].Plan[0].TaskRef)
	assert.Equal(t, "evidence-task-list", records[0].Plan[0].Tools[0].Name)
}

// A sync raises post_change once however many records it brings, and a sync
// that changes nothing raises none.
func TestFEAT003_PostChangeOnSync(t *testing.T) {
	lists := map[string][]map[string]any{}
	for _, name := range []string{"policy", "org_control", "org_evidence"} {
		data, err := os.ReadFile(filepath.Join("..", "..", "cmd", "testdata", "v005", "api", name+".json"))
		require.NoError(t, err)
		var page struct {
			Results []map[string]any `json:"results"`
		}
		require.NoError(t, json.Unmarshal(data, &page))
		lists["/api/"+name+"/"] = page.Results
	}
	// A full sync asks for each task's submitted files; these tasks have none.
	lists["/api/org_evidence_attachment/"] = []map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if items, ok := lists[r.URL.Path]; ok {
			_ = json.NewEncoder(w).Encode(map[string]any{"count": len(items), "num_pages": 1, "page_number": 1, "results": items})
			return
		}
		for prefix, items := range lists {
			if rest, ok := strings.CutPrefix(r.URL.Path, prefix); ok {
				for _, item := range items {
					if strconv.Itoa(int(item["id"].(float64))) == strings.Trim(rest, "/") {
						_ = json.NewEncoder(w).Encode(item)
						return
					}
				}
			}
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	dir := eventWorkspace(t, true, false, "evidence-task-list")
	path := filepath.Join(dir, ".grctool.yaml")
	body, err := os.ReadFile(path)
	require.NoError(t, err)
	body = append(body, []byte("tugboat:\n  base_url: "+srv.URL+"\n  org_id: \"13888\"\n")...)
	require.NoError(t, os.WriteFile(path, body, 0o600))

	stdout, stderr, code := runGrctool(t, dir, "sync")
	require.Equal(t, 0, code, "%s\n%s", stdout, stderr)
	assert.Equal(t, 1, strings.Count(stderr, ranOnChange), stderr)

	stdout, stderr, code = runGrctool(t, dir, "sync")
	require.Equal(t, 0, code, "%s\n%s", stdout, stderr)
	assert.NotContains(t, stdout+stderr, ranOnChange)
}
