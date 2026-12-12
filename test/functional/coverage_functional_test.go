// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type coverageJSON struct {
	Uncovered []struct {
		ID string `json:"id"`
	}
	Covered []struct {
		Request struct {
			ID string `json:"id"`
		}
		TaskRefs []string
		Status   string
		Tasks    []struct {
			TaskRef, Window, Reason string
			HasEvidence             bool
		}
	}
	Unused []struct{ Reference string }
}

// A request is covered only when every task has evidence in the window that
// evidence update and evidence package use.
func TestCoverage_TellsMappedFromPartlyAndFullyCovered(t *testing.T) {
	dir, window := layoutWorkspace(t)
	year := time.Now().UTC().Format("2006")
	for name, interval := range map[string]string{"ET-0003": "year", "ET-0004": "weekly", "ET-0005": "quarter"} {
		writeWorkspaceFile(t, dir, "data/docs/evidence_tasks/json/"+name+"_9"+name[3:]+".json",
			`{"id":"9`+name[3:]+`","reference_id":"`+name+`","name":"`+name+`","collection_interval":"`+interval+`"}`)
	}
	mustRun(t, dir, "request", "add", "--period", "now", "--statement", "Nothing mapped")
	mustRun(t, dir, "request", "add", "--period", "now", "--statement", "Yearly")
	mustRun(t, dir, "request", "map", "AR-0003", "ET-0003")
	mustRun(t, dir, "request", "add", "--period", "now", "--statement", "Weekly")
	mustRun(t, dir, "request", "map", "AR-0004", "ET-0004")

	table := func(args ...string) string {
		return mustRun(t, dir, append([]string{"request", "coverage", "--period", "now"}, args...)...)
	}
	none := table()
	assert.Regexp(t, `(?m)^uncovered\s+AR-0002\s+Nothing mapped`, none)
	assert.Regexp(t, `(?m)^mapped, no evidence\s+AR-0001\s+\[ET-0001 ET-0002\]; ET-0001: no evidence in `+window+`; ET-0002: no evidence in `+window, none)
	assert.Regexp(t, `(?m)^mapped, no evidence\s+AR-0003\s+\[ET-0003\]; ET-0003: no evidence in `+year+`$`, none)
	assert.Regexp(t, `(?m)^mapped, no evidence\s+AR-0004\s+\[ET-0004\]; ET-0004: weekly collection has no window label`, none)
	assert.Regexp(t, `(?m)^unused\s+ET-0005`, none)
	assert.NotRegexp(t, `(?m)^(partly )?covered`, none)

	// A prompt is no evidence. A file in an older folder, or a submitted one, is.
	mustRun(t, dir, "evidence", "generate", "ET-0001", "--window", window)
	assert.Regexp(t, `(?m)^mapped, no evidence\s+AR-0001`, table())
	writeWorkspaceFile(t, dir, "data/evidence/Alerting_ET-0002_328002/"+window+"/.submitted/alerts.csv", "alert\ncpu\n")
	writeWorkspaceFile(t, dir, "data/evidence/ET-0003/"+year+"/review.csv", "a\nb\n")

	before := dataSnapshot(t, dir)
	partly := table()
	assert.Regexp(t, `(?m)^partly covered\s+AR-0001\s+\[ET-0001 ET-0002\]; ET-0001: no evidence in `+window+`$`, partly)
	assert.Regexp(t, `(?m)^covered\s+AR-0003\s+\[ET-0003\]$`, partly)
	assert.Equal(t, before, dataSnapshot(t, dir), "coverage writes nothing")

	var report coverageJSON
	require.NoError(t, json.Unmarshal([]byte(table("--output", "json")), &report))
	require.Len(t, report.Uncovered, 1)
	assert.Equal(t, "AR-0002", report.Uncovered[0].ID)
	require.Len(t, report.Covered, 3, "every request with a task, as before")
	first := report.Covered[0]
	assert.Equal(t, []string{"ET-0001", "ET-0002"}, first.TaskRefs)
	assert.Equal(t, "partly covered", first.Status)
	require.Len(t, first.Tasks, 2)
	assert.False(t, first.Tasks[0].HasEvidence)
	assert.Equal(t, "no evidence in "+window, first.Tasks[0].Reason)
	assert.True(t, first.Tasks[1].HasEvidence)
	assert.Equal(t, window, first.Tasks[1].Window)
	assert.Equal(t, "covered", report.Covered[1].Status)
	assert.Equal(t, "mapped, no evidence", report.Covered[2].Status)
	require.Len(t, report.Unused, 1)
	assert.Equal(t, "ET-0005", report.Unused[0].Reference)

	// What update collects is what coverage then finds.
	mustRun(t, dir, "evidence", "update", "--task", "ET-0001")
	assert.Regexp(t, `(?m)^covered\s+AR-0001\s+\[ET-0001 ET-0002\]$`, table())

	// Another window is asked for by name.
	assert.Regexp(t, `(?m)^mapped, no evidence\s+AR-0001.*no evidence in 2020-Q1`, table("--window", "2020-Q1"))
	_, stderr, code := runGrctool(t, dir, "request", "coverage", "--period", "now", "--window", "last")
	assert.Equal(t, 2, code)
	assert.Contains(t, stderr, `invalid window "last"`)
}

// FEAT-012: the report names the provider and its ID for each issue, and
// counts the records of each provider and those without one.
func TestValidateData_ReportsProviders(t *testing.T) {
	dir := providerFreeWorkspace(t)
	// A blank ID, as an edit by hand can leave, links nothing.
	writeWorkspaceFile(t, dir, "data/docs/policies/json/POL-0001_11.json", `{"id":"11","reference_id":"POL-0001","name":"Both","description":"text","external_ids":{"tugboat":"11","accountablehq":"a9"}}`)
	writeWorkspaceFile(t, dir, "data/docs/policies/json/POL-0002_local-2.json", `{"id":"local-2","reference_id":"POL-0002","name":"Written here","external_ids":{"tugboat":" "}}`)
	writeWorkspaceFile(t, dir, "data/docs/controls/json/CC6.1_21.json", `{"id":"21","reference_id":"CC6.1","name":"Access","description":"text","external_ids":{"tugboat":"21"}}`)
	writeWorkspaceFile(t, dir, "data/docs/evidence_tasks/json/ET-0001_31.json", `{"id":"31","reference_id":"ET-0001","name":"Review","description":"text","controls":["99"],"external_ids":{"accountablehq":"t-5"}}`)

	stdout, _, code := runGrctool(t, dir, "validate-data", "--json")
	assert.Equal(t, 1, code, "a broken link is critical")
	start := json.NewDecoder(strings.NewReader(stdout))
	var report map[string]any
	require.NoError(t, start.Decode(&report), stdout)
	for _, key := range []string{"summary", "policies", "controls", "evidence", "relationships", "issues"} {
		assert.Contains(t, report, key, "a field of v0.0.5")
	}
	totals := func(policies, controls, tasks, issues int) map[string]any {
		return map[string]any{"policies": float64(policies), "controls": float64(controls), "evidence_tasks": float64(tasks),
			"total": float64(policies + controls + tasks), "issues": float64(issues)}
	}
	assert.Equal(t, map[string]any{"tugboat": totals(1, 1, 0, 1), "accountablehq": totals(1, 0, 1, 1)}, report["providers"])
	assert.Equal(t, totals(1, 0, 0, 1), report["without_provider"])
	found := map[string]any{}
	for _, issue := range report["issues"].([]any) {
		issue := issue.(map[string]any)
		found[issue["description"].(string)] = []any{issue["id"], issue["record"], issue["providers"]}
	}
	assert.Equal(t, map[string]any{
		"Policy 'Written here' has no description":             []any{"local-2", "POL-0002", nil},
		"Control 'Access' has no policy links":                 []any{"21", "CC6.1", map[string]any{"tugboat": "21"}},
		"Evidence task 'Review' references missing control 99": []any{"31", "ET-0001", map[string]any{"accountablehq": "t-5"}},
	}, found)

	// The same in text, on the screen and in the file.
	detailed, _, _ := runGrctool(t, dir, "validate-data", "--detailed")
	_, _, _ = runGrctool(t, dir, "validate-data", "--output", filepath.Join(dir, "report.txt"))
	written := fileTree(t, dir)["report.txt"]
	for name, text := range map[string]string{"--detailed": detailed, "--output": written} {
		for _, want := range []string{
			"tugboat: 2 records (1 policies, 1 controls, 0 evidence tasks), 1 issues",
			"accountablehq: 2 records (1 policies, 0 controls, 1 evidence tasks), 1 issues",
			"without a provider: 1 records (1 policies, 0 controls, 0 evidence tasks), 1 issues",
			"Control 'Access' has no policy links (CC6.1, tugboat:21)",
			"Policy 'Written here' has no description (POL-0002, no provider)",
			"references missing control 99 (ET-0001, accountablehq:t-5)",
		} {
			assert.Contains(t, text, want, name)
		}
	}
	help := mustRun(t, dir, "validate-data", "--help")
	assert.Contains(t, help, "records in the local data folder")
	assert.NotContains(t, help, "inbound Tugboat")
}
