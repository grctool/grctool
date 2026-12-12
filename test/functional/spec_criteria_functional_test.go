// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/grctool/grctool/internal/models"
)

// FEAT-012: the four record commands write nothing, need no provider that
// answers, and filter together.
func TestRecordCommands_ReadOnlyAndFiltered(t *testing.T) {
	dir := providerFreeWorkspace(t)
	assert.Contains(t, mustRun(t, dir, "index", "list"), "No entities found in the master index")
	assert.Contains(t, mustRun(t, dir, "provider", "status"), "No providers registered.")

	// A provider nobody answers for.
	appendConfig(t, dir, "\ntugboat: {base_url: 'http://127.0.0.1:1', org_id: '42', cookie_header: 'stub=cookie'}\n")
	seen := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	writeWorkspaceFile(t, dir, "data/docs/policies/json/POL-0001_11.json", `{"id":"11","reference_id":"POL-0001","name":"Both","description":"text","external_ids":{"tugboat":"11","accountablehq":"a9"},`+
		`"sync_metadata":{"last_sync_time":{"tugboat":"`+seen+`"},"content_hash":{"tugboat":"abc"},"conflict_states":{"accountablehq":"both_modified"}}}`)
	writeWorkspaceFile(t, dir, "data/docs/policies/json/POL-0002_12.json", `{"id":"12","reference_id":"POL-0002","name":"Local","description":"text"}`)
	writeWorkspaceFile(t, dir, "data/docs/controls/json/CC6.1_21.json", `{"id":"21","reference_id":"CC6.1","name":"Access","description":"text","external_ids":{"accountablehq":"c7"}}`)
	docs := filepath.Join(dir, "data", "docs")
	before := filesUnder(t, docs)

	list := mustRun(t, dir, "index", "list")
	assert.Regexp(t, `(?m)^policy\s+11\s+POL-0001\s+Both\s.*accountablehq:a9, ?tugboat:11$`, list, "sorted by provider")
	assert.Regexp(t, `(?m)^policy\s+12\s+POL-0002\s+Local\s.*\s-$`, list)
	assert.Contains(t, list, "3 entities total (2 policies, 1 controls)")
	both := mustRun(t, dir, "index", "list", "--type", "policies", "--provider", "accountablehq")
	assert.Contains(t, both, "POL-0001")
	assert.NotContains(t, both, "POL-0002", "not linked to the provider")
	assert.NotContains(t, both, "CC6.1", "another type")

	status := mustRun(t, dir, "sync", "status")
	assert.Contains(t, status, "3 entities, 1 synced, 1 hashed, 1 with conflicts, 2 stale")
	assert.Regexp(t, `(?s)Conflicts.*accountablehq: both_modified.*Policies: 2.*Controls: 1`, status)
	assert.Contains(t, status, seen, "RFC 3339")
	conflicts := mustRun(t, dir, "sync", "status", "--conflicts")
	assert.Contains(t, conflicts, "Both")
	assert.NotContains(t, conflicts, "Access")
	assert.Contains(t, mustRun(t, dir, "sync", "status", "--conflicts", "--type", "control"), "No entities with conflicts found.")
	var records json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(mustRun(t, dir, "sync", "status", "--json")), &records))

	assert.Regexp(t, `(?m)^tugboat\s.*unhealthy`, mustRun(t, dir, "provider", "status"))
	mustRun(t, dir, "validate-data", "--detailed")
	mustRun(t, dir, "validate-data", "--json")
	assert.Equal(t, before, filesUnder(t, docs), "none of them writes a record")
}

// FEAT-007: selected types together, a sync that reads everything again, and
// the columns of the control list.
func TestSync_SelectedTypesAndIncremental(t *testing.T) {
	f, dir := syncedWorkspace(t)
	f.setBody("/api/org_control/", `{"results":[{"id":21,"name":"AC7 - Logical access","category":"Access","framework":"SOC2"}],"num_pages":1}`)
	sync := func(flags ...string) string {
		cmd := evidenceDownloadCommand(t, dir)
		cmd.Args = append(append(cmd.Args[:len(cmd.Args)-1], "sync"), flags...)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		return string(out)
	}
	out := sync("--policies", "--controls")
	assert.Contains(t, out, "Sync completed in ")
	assert.Contains(t, out, "Policies: 1 total, 1 synced")
	assert.Contains(t, out, "Controls: 1 total, 1 synced")
	assert.NotContains(t, out, "Evidence Tasks:")
	policies := f.requests("/api/policy/")

	out = sync("--policies", "--incremental")
	assert.Contains(t, out, "Policies: 1 total, 1 synced")
	assert.Greater(t, f.requests("/api/policy/"), policies, "every record is read again")
	assert.Regexp(t, `\| Logical access \| Access \| SOC2 \|`, mustRun(t, dir, "control", "list"))
}

// FEAT-010: a low score says what to do, and the review repeats the reasons.
func TestEvaluate_LowScoreSaysWhatToImprove(t *testing.T) {
	dir, window := layoutWorkspace(t)
	writeWorkspaceFile(t, dir, "data/evidence/ET-0001/"+window+"/a.txt", "x")
	out := mustRun(t, dir, "evidence", "evaluate", "ET-0001", "--window", window)
	assert.Contains(t, out, "Recommendations:")
	assert.Contains(t, out, "ensure evidence addresses all requirements")
	review := mustRun(t, dir, "evidence", "review", "ET-0001", "--window", window)
	for _, want := range []string{"Requirements Match", "(weight 30%)  fail", "No structured data formats", "CC6.1", "NOT READY", "below the pass mark"} {
		assert.Contains(t, review, want)
	}
}

// FEAT-010: a task can be named by its Tugboat number, and a preview does not
// touch the configuration.
func TestEvidenceSetup_NumericTaskDryRun(t *testing.T) {
	_, dir := syncedWorkspace(t)
	synced, err := fullSync(t, dir)
	require.NoError(t, err, synced)
	config := filepath.Join(dir, ".grctool.yaml")
	before, err := os.ReadFile(config)
	require.NoError(t, err)
	// Only saved, never called.
	const url = "https://openapi.tugboatlogic.com/api/v0/evidence/collector/7/"
	out, err := evidenceDownloadCommand(t, dir, "setup", "328001", "--collector-url", url, "--dry-run").CombinedOutput()
	require.NoError(t, err, "%s", out)
	assert.Contains(t, string(out), "ET-0001")
	after, err := os.ReadFile(config)
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after))

	out, err = evidenceDownloadCommand(t, dir, "setup", "328001", "--collector-url", url).CombinedOutput()
	require.NoError(t, err, "%s", out)
	var saved struct {
		Tugboat struct {
			CollectorURLs map[string]string `yaml:"collector_urls"`
		}
	}
	after, err = os.ReadFile(config)
	require.NoError(t, err)
	require.NoError(t, yaml.Unmarshal(after, &saved))
	assert.Equal(t, map[string]string{"ET-0001": url}, saved.Tugboat.CollectorURLs)
}

// FEAT-010: checks stop a submission, --skip-validation does not ask them, and
// a later attempt leaves the entries of earlier ones as they were.
func TestEvidenceSubmit_SkipValidationAndHistory(t *testing.T) {
	f, dir, window := submissionFixture(t, map[string]string{"a.csv": ""})
	var refuse atomic.Bool
	refuse.Store(true)
	f.mu.Lock()
	f.paths[reviewCollector] = func(w http.ResponseWriter, r *http.Request) {
		if refuse.Load() {
			http.Error(w, `{"success":false,"message":"not now"}`, http.StatusBadRequest)
			return
		}
		_, _ = fmt.Fprint(w, `{"success":true}`)
	}
	f.mu.Unlock()
	out, err := submitFixtureCommand(t, dir).CombinedOutput()
	require.Error(t, err, "%s", out)
	assert.Contains(t, string(out), "a.csv")
	assert.Zero(t, f.requests(reviewCollector), "an empty file is not sent")

	history := func() []models.SubmissionHistoryEntry {
		data, err := os.ReadFile(filepath.Join(window, ".submission", "history.yaml"))
		require.NoError(t, err)
		var out models.SubmissionHistory
		require.NoError(t, yaml.Unmarshal(data, &out))
		return out.Entries
	}
	out, err = submitFixtureCommand(t, dir, "--skip-validation").CombinedOutput()
	require.Error(t, err, "%s", out)
	assert.Equal(t, 1, f.requests(reviewCollector), "sent without the checks: %s", out)
	earlier := history()
	require.NotEmpty(t, earlier)

	refuse.Store(false)
	out, err = submitFixtureCommand(t, dir, "--skip-validation").CombinedOutput()
	require.NoError(t, err, "%s", out)
	later := history()
	require.Len(t, later, len(earlier)+1)
	assert.Equal(t, "submitted", later[0].Status)
	assert.Equal(t, earlier, later[1:], "newest first, the rest unchanged")
}

// FEAT-010, FEAT-013: evidence update records a checksum for each tool's file,
// and submits and registers nothing.
func TestEvidenceUpdate_RecordsEveryToolFile(t *testing.T) {
	dir, window := layoutWorkspace(t)
	path := filepath.Join(dir, ".grctool.yaml")
	config, err := os.ReadFile(path)
	require.NoError(t, err)
	const one = `{task_ref: ET-0001, tools: ["evidence-task-details"]}`
	require.Contains(t, string(config), one)
	two := []byte(strings.Replace(string(config), one, `{task_ref: ET-0001, tools: ["evidence-task-details", "evidence-relationships"]}`, 1))
	require.NoError(t, os.WriteFile(path, two, 0o600))
	mustRun(t, dir, "evidence", "update", "--task", "ET-0001")

	var stored struct {
		Records []struct {
			TaskRef string `json:"task_ref"`
			Runs    []struct {
				Name   string            `json:"name"`
				Params map[string]string `json:"params"`
				SHA256 string            `json:"sha256"`
			} `json:"tool_runs"`
		} `json:"records"`
	}
	data, err := os.ReadFile(filepath.Join(dir, "data", "docs", "evidence_collections.json"))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, &stored))
	require.Len(t, stored.Records, 1, "%s", data)
	require.Len(t, stored.Records[0].Runs, 2, "%s", data)
	files := filesUnder(t, filepath.Join(dir, "data", "evidence", "ET-0001", window))
	digests := map[string]bool{}
	for _, body := range files {
		digests[digest([]byte(body))] = true
	}
	for _, tool := range stored.Records[0].Runs {
		assert.Equal(t, map[string]string{"task_ref": "ET-0001"}, tool.Params)
		assert.True(t, digests[tool.SHA256], "%s: the checksum is that of a stored file", tool.Name)
	}
	assert.NoDirExists(t, filepath.Join(dir, "data", "evidence", "ET-0001", window, ".submitted"))
	assert.NotContains(t, mustRun(t, dir, "evidence", "map"), "Show access reviews", "the map holds no auditor request")
	assert.NotRegexp(t, `(?m)^\s*request\s`, mustRun(t, dir, "tool", "list"))
}
