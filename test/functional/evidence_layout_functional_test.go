// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"archive/zip"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const layoutConfig = `
storage:
  data_dir: "__DATA__"
lifecycle:
  audit_periods:
    - {name: now, framework: SOC2, start: "2020-01-01", end: "2099-12-31", state: evidence_collection}
schedules:
  task_mappings:
    - {task_ref: ET-0001, tools: ["evidence-task-details"]}
    - {task_ref: ET-0002, tools: ["evidence-task-details"]}
`

// layoutWorkspace has two synced-shape tasks mapped to one request. ET-0002
// already has the current window in an older {name}_{ref}_{id} directory.
func layoutWorkspace(t *testing.T) (dir, window string) {
	t.Helper()
	dir = t.TempDir()
	body := strings.ReplaceAll(layoutConfig, "__DATA__", filepath.Join(dir, "data"))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".grctool.yaml"), []byte(body), 0o600))
	now := time.Now().UTC()
	window = now.Format("2006") + "-Q" + string(rune('1'+(int(now.Month())-1)/3))
	writeWorkspaceFile(t, dir, "data/docs/controls/json/CC6.1_900.json",
		`{"id":"900","reference_id":"CC6.1","name":"Logical access","framework":"SOC2"}`)
	writeWorkspaceFile(t, dir, "data/docs/evidence_tasks/json/ET-0001_328001.json",
		`{"id":"328001","reference_id":"ET-0001","name":"Access review","description":"Show access review records","framework":"SOC2","collection_interval":"quarter","controls":["900"]}`)
	writeWorkspaceFile(t, dir, "data/docs/evidence_tasks/json/ET-0002_328002.json",
		`{"id":"328002","reference_id":"ET-0002","name":"Alerting","description":"Show alerting records","framework":"SOC2","collection_interval":"quarter"}`)
	for _, step := range [][]string{
		{"request", "add", "--period", "now", "--statement", "Show access reviews"},
		{"request", "map", "AR-0001", "ET-0001"},
		{"request", "map", "AR-0001", "ET-0002"},
	} {
		_, stderr, code := runGrctool(t, dir, step...)
		require.Equal(t, 0, code, "%v: %s", step, stderr)
	}
	return dir, window
}

func writeWorkspaceFile(t *testing.T, dir, rel, body string) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
}

func evidenceDirs(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dir, "data", "evidence"))
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func mustRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	stdout, stderr, code := runGrctool(t, dir, args...)
	require.Equal(t, 0, code, "%v\nstdout: %s\nstderr: %s", args, stdout, stderr)
	// Several commands report on stderr through cobra's Println.
	return stdout + stderr
}

// FEAT-009 US-91.5 and US-94.1: every command writes evidence/<ref>/<window>/.
func TestFEAT009_GenerateAndUpdateShareOneLayout(t *testing.T) {
	dir, window := layoutWorkspace(t)

	mustRun(t, dir, "evidence", "generate", "ET-0001", "--window", window)
	assert.FileExists(t, filepath.Join(dir, "data", "evidence", "ET-0001", window, ".context", "assembly-prompt.md"))
	mustRun(t, dir, "evidence", "update", "--period", "now", "--task", "ET-0001")
	assert.FileExists(t, filepath.Join(dir, "data", "evidence", "ET-0001", window, "evidence-task-details.txt"))
	mustRun(t, dir, "tool", "evidence-writer", "--task-ref", "ET-0001", "--title", "Review notes", "--content", "# Reviewed")
	written, err := filepath.Glob(filepath.Join(dir, "data", "evidence", "ET-0001", window, "01_*.md"))
	require.NoError(t, err)
	assert.Len(t, written, 1, "evidence-writer writes into the same window")
	assert.Equal(t, []string{"ET-0001"}, evidenceDirs(t, dir))
}

// An existing old-style window keeps its evidence, and every reader sees it.
func TestFEAT009_OldStyleWindowStaysInUse(t *testing.T) {
	dir, window := layoutWorkspace(t)
	old := "Alerting_ET-0002_328002"
	writeWorkspaceFile(t, dir, "data/evidence/"+old+"/"+window+"/alerts_export.csv", "alert,owner\ncpu,ops\n")

	mustRun(t, dir, "evidence", "generate", "ET-0002", "--window", window)
	mustRun(t, dir, "tool", "evidence-writer", "--task-ref", "ET-0002", "--title", "Alert notes", "--content", "# Alerts")
	assert.Equal(t, []string{old}, evidenceDirs(t, dir), "nothing is split into evidence/ET-0002")

	mustRun(t, dir, "evidence", "evaluate", "ET-0002", "--window", window)
	review := mustRun(t, dir, "evidence", "review", "ET-0002", "--window", window)
	assert.Contains(t, review, "cpu,ops")
	assert.Contains(t, mustRun(t, dir, "evidence", "submit", "ET-0002", "--window", window, "--dry-run"), "alerts_export.csv")
	assert.Contains(t, mustRun(t, dir, "status", "task", "ET-0002"), window)

	zipPath := filepath.Join(dir, "out.zip")
	mustRun(t, dir, "evidence", "package", "--period", "now", "--window", window, "--output", zipPath)
	assert.Contains(t, strings.Join(zipNames(t, zipPath), "\n"), "raw/ET-0002/"+window+"/alerts_export.csv")

	// A new window of the same task uses the current layout.
	mustRun(t, dir, "evidence", "generate", "ET-0002", "--window", "2019-Q1")
	assert.ElementsMatch(t, []string{old, "ET-0002"}, evidenceDirs(t, dir))
	assert.Contains(t, mustRun(t, dir, "status", "task", "ET-0002"), "2019-Q1")
}

// Status must see native tasks in either layout.
func TestFEAT009_StatusSeesReferenceDirectories(t *testing.T) {
	dir, window := layoutWorkspace(t)
	writeWorkspaceFile(t, dir, "data/evidence/Vendor_ET-0009_local-17/"+window+"/notes_file.md", "# n\n")
	out := mustRun(t, dir, "status", "scan")
	assert.Contains(t, out, "found 1 tasks")
}

// FEAT-009 US-94.3: a window records its format with its date and validation.
func TestFEAT009_WindowRecordsFormat(t *testing.T) {
	dir, window := layoutWorkspace(t)
	mustRun(t, dir, "evidence", "update", "--period", "now", "--task", "ET-0001")

	out := mustRun(t, dir, "evidence", "collections", "--task", "ET-0001", "--output", "json")
	var rows []map[string]string
	require.NoError(t, json.Unmarshal([]byte(out), &rows), out)
	require.Len(t, rows, 1)
	assert.Equal(t, "txt", rows[0]["format"])
	assert.Equal(t, window, rows[0]["period"])
	assert.NotEmpty(t, rows[0]["collected_at"])

	data, err := os.ReadFile(filepath.Join(dir, "data", "docs", "evidence_collections.json"))
	require.NoError(t, err)
	assert.Contains(t, string(data), `"formats"`)
	assert.Contains(t, string(data), `"overall_status"`, "validation status is stored with the window")
}

// FEAT-010 US-102.2: review shows content, scores, controls and sources.
func TestFEAT010_ReviewShowsStoredEvaluation(t *testing.T) {
	for _, evaluator := range []string{"update", "evaluate"} {
		t.Run(evaluator, func(t *testing.T) {
			dir, window := layoutWorkspace(t)
			if evaluator == "update" {
				mustRun(t, dir, "evidence", "update", "--period", "now", "--task", "ET-0001")
			} else {
				writeWorkspaceFile(t, dir, "data/evidence/ET-0001/"+window+"/access_review.md", "# Access review records\n")
				mustRun(t, dir, "evidence", "evaluate", "ET-0001", "--window", window)
			}
			out := mustRun(t, dir, "evidence", "review", "ET-0001")
			assert.NotContains(t, out, "No evaluation results found")
			assert.Contains(t, out, "Overall Score:")
			assert.Contains(t, out, "Requirements Match")
			assert.Contains(t, out, "CC6.1 - Logical access")
			if evaluator == "update" {
				assert.Contains(t, out, "--- evidence-task-details.txt")
				assert.Contains(t, out, "• evidence-task-details")
				assert.Contains(t, out, "task_ref=ET-0001")
			} else {
				assert.Contains(t, out, "# Access review records")
			}
		})
	}
}

// The package summary names the tool, source and date and gives a readable
// digest. The raw output is in the zip.
func TestFEAT013_PackageSummaryIsReadable(t *testing.T) {
	dir, window := layoutWorkspace(t)
	mustRun(t, dir, "evidence", "update", "--period", "now")
	zipPath := filepath.Join(dir, "out.zip")
	mustRun(t, dir, "evidence", "package", "--period", "now", "--output", zipPath)

	raw, err := os.ReadFile(filepath.Join(dir, "data", "evidence", "ET-0001", window, "evidence-task-details.txt"))
	require.NoError(t, err)
	require.Greater(t, len(raw), 240)
	csv, err := os.ReadFile(filepath.Join(dir, "out.csv"))
	require.NoError(t, err)
	text := string(csv)
	assert.Contains(t, text, "ET-0001: collected "+time.Now().UTC().Format("2006-01-02")+"; tool: evidence-task-details; source: ")
	assert.NotContains(t, text, `{""`, "no raw JSON in the summary")
	assert.Equal(t, string(raw), zipEntry(t, zipPath, "AR-0001_Show_access_reviews/raw/ET-0001/"+window+"/evidence-task-details.txt"))

	// A summary stored by an earlier version quoted 240 bytes of raw output.
	path := filepath.Join(dir, "data", "docs", "evidence_collections.json")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var cols map[string][]map[string]any
	require.NoError(t, json.Unmarshal(data, &cols))
	cols["records"][0]["summary"] = "evidence-task-details: " + strings.TrimSpace(string(raw))[:240]
	data, err = json.Marshal(cols)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0o644))
	mustRun(t, dir, "evidence", "package", "--period", "now", "--output", zipPath)
	csv, err = os.ReadFile(filepath.Join(dir, "out.csv"))
	require.NoError(t, err)
	assert.NotContains(t, string(csv), `{""`)
}

func zipNames(t *testing.T, path string) []string {
	t.Helper()
	zr, err := zip.OpenReader(path)
	require.NoError(t, err)
	defer zr.Close()
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	return names
}

func zipEntry(t *testing.T, path, name string) string {
	t.Helper()
	zr, err := zip.OpenReader(path)
	require.NoError(t, err)
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name == name {
			r, err := f.Open()
			require.NoError(t, err)
			defer r.Close()
			data, err := io.ReadAll(r)
			require.NoError(t, err)
			return string(data)
		}
	}
	t.Fatalf("zip has no %s: %v", name, zipNames(t, path))
	return ""
}
