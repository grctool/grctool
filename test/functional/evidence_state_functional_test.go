// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// packageDescription builds the package and returns the request's description
// and the annotated CSV.
func packageDescription(t *testing.T, dir, window string) (string, string) {
	t.Helper()
	zipPath := filepath.Join(dir, "pkg.zip")
	mustRun(t, dir, "evidence", "package", "--period", "now", "--window", window, "--output", zipPath)
	csv, err := os.ReadFile(filepath.Join(dir, "pkg.csv"))
	require.NoError(t, err)
	return zipEntry(t, zipPath, "AR-0001_Show_access_reviews/description.md"), string(csv)
}

// taskSection is one task's part of a package description.
func taskSection(description, ref string) string {
	_, after, _ := strings.Cut(description, "## "+ref)
	section, _, _ := strings.Cut(after, "\n## ")
	return section
}

func updateAction(t *testing.T, dir, task, window string, wantCode int) map[string]any {
	t.Helper()
	stdout, stderr, code := runGrctool(t, dir, "evidence", "update", "--period", "now", "--task", task, "--window", window, "--output", "json")
	require.Equal(t, wantCode, code, "stdout: %s\nstderr: %s", stdout, stderr)
	var rows []map[string]any
	require.NoError(t, json.NewDecoder(strings.NewReader(stdout)).Decode(&rows), stdout)
	require.Len(t, rows, 1)
	return rows[0]
}

// FEAT-013: a window whose evidence was deleted is a gap again.
func TestFEAT013_DeletedEvidenceIsAGap(t *testing.T) {
	dir, window := layoutWorkspace(t)
	windowDir := filepath.Join(dir, "data", "evidence", "ET-0001", window)
	assert.Equal(t, "captured", updateAction(t, dir, "ET-0001", window, 0)["Action"])
	require.NoError(t, os.RemoveAll(windowDir))

	description, csv := packageDescription(t, dir, window)
	section := taskSection(description, "ET-0001")
	assert.NotContains(t, section, "pass=")
	assert.Contains(t, section, "No evidence files remain")
	assert.Contains(t, section, "Raw data is missing")
	assert.Contains(t, csv, "No evidence files remain.")
	review := mustRun(t, dir, "evidence", "review", "ET-0001", "--window", window)
	assert.Contains(t, review, "stored evaluation no longer applies")
	assert.NotContains(t, review, "Overall Score:")

	assert.Equal(t, "captured", updateAction(t, dir, "ET-0001", window, 0)["Action"])
	assert.FileExists(t, filepath.Join(windowDir, "evidence-task-details.txt"))
}

func TestFEAT013_DeletedEvidenceWithoutAToolIsBlocked(t *testing.T) {
	dir, window := layoutWorkspace(t)
	writeWorkspaceFile(t, dir, "data/docs/evidence_tasks/json/ET-0003_328003.json",
		`{"id":"328003","reference_id":"ET-0003","name":"Vendor review","framework":"SOC2","collection_interval":"quarter"}`)
	mustRun(t, dir, "request", "map", "AR-0001", "ET-0003")
	rel := "data/evidence/ET-0003/" + window + "/vendor_review.md"
	writeWorkspaceFile(t, dir, rel, "# Vendor review\n")
	assert.Equal(t, "evaluated", updateAction(t, dir, "ET-0003", window, 0)["Action"])
	require.NoError(t, os.Remove(filepath.Join(dir, filepath.FromSlash(rel))))

	row := updateAction(t, dir, "ET-0003", window, 1)
	assert.Equal(t, "blocked", row["Action"])
	assert.Equal(t, float64(0), row["Score"])
}

// Submitted and archived files are evidence; they are never collected again.
func TestFEAT013_SubmittedEvidenceIsNotCollectedAgain(t *testing.T) {
	for _, sub := range []string{".submitted", "archive"} {
		t.Run(sub, func(t *testing.T) {
			dir, window := layoutWorkspace(t)
			writeWorkspaceFile(t, dir, "data/evidence/ET-0001/"+window+"/"+sub+"/access_review.md", "# Access review\n")
			assert.Equal(t, "evaluated", updateAction(t, dir, "ET-0001", window, 0)["Action"])
			assert.Equal(t, "skipped", updateAction(t, dir, "ET-0001", window, 0)["Action"])
			assert.NoFileExists(t, filepath.Join(dir, "data", "evidence", "ET-0001", window, "evidence-task-details.txt"))
			section := taskSection(first(packageDescription(t, dir, window)), "ET-0001")
			assert.Contains(t, section, "Raw data is not copied")
			assert.Contains(t, section, "pass=")
		})
	}
}

func first(a, _ string) string { return a }

// A stored score is out of date once the files it covered change.
func TestFEAT010_ChangedEvidenceIsEvaluatedAgain(t *testing.T) {
	dir, window := layoutWorkspace(t)
	windowDir := filepath.Join(dir, "data", "evidence", "ET-0001", window)
	collected := filepath.Join(windowDir, "evidence-task-details.txt")
	updateAction(t, dir, "ET-0001", window, 0)

	// Moving the same files to .submitted is not a change.
	require.NoError(t, os.MkdirAll(filepath.Join(windowDir, ".submitted"), 0o755))
	require.NoError(t, os.Rename(collected, filepath.Join(windowDir, ".submitted", "evidence-task-details.txt")))
	assert.Equal(t, "skipped", updateAction(t, dir, "ET-0001", window, 0)["Action"])
	assert.NotContains(t, mustRun(t, dir, "evidence", "review", "ET-0001", "--window", window), "OUT OF DATE")
	require.NoError(t, os.Rename(filepath.Join(windowDir, ".submitted", "evidence-task-details.txt"), collected))

	for _, change := range []struct{ name, file, body string }{
		{"added", "access_review.md", "# Access review\n"},
		{"changed", "evidence-task-details.txt", "edited by hand\n"},
	} {
		t.Run(change.name, func(t *testing.T) {
			require.NoError(t, os.WriteFile(filepath.Join(windowDir, change.file), []byte(change.body), 0o600))

			review := mustRun(t, dir, "evidence", "review", "ET-0001", "--window", window)
			assert.Contains(t, review, "OUT OF DATE")
			assert.Contains(t, review, "NOT READY")
			description, csv := packageDescription(t, dir, window)
			assert.Contains(t, taskSection(description, "ET-0001"), "Evaluation: out of date")
			assert.NotContains(t, taskSection(description, "ET-0001"), "pass=")
			assert.Contains(t, csv, "The evaluation is out of date.")

			assert.Equal(t, "evaluated", updateAction(t, dir, "ET-0001", window, 0)["Action"])
			kept, err := os.ReadFile(filepath.Join(windowDir, change.file))
			require.NoError(t, err)
			assert.Equal(t, change.body, string(kept), "evaluating again does not collect again")
			assert.NotContains(t, mustRun(t, dir, "evidence", "review", "ET-0001", "--window", window), "OUT OF DATE")
		})
	}

	// A record stored without checksums is shown as before and left alone.
	path := filepath.Join(dir, "data", "docs", "evidence_collections.json")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var cols map[string][]map[string]any
	require.NoError(t, json.Unmarshal(data, &cols))
	evaluation := cols["records"][0]["evaluation"].(map[string]any)
	require.NotEmpty(t, evaluation["files"], "checksums are stored with the evaluation")
	delete(evaluation, "files")
	data, err = json.Marshal(cols)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(windowDir, "later.md"), []byte("# later\n"), 0o600))
	assert.Equal(t, "skipped", updateAction(t, dir, "ET-0001", window, 0)["Action"])
	assert.NotContains(t, mustRun(t, dir, "evidence", "review", "ET-0001", "--window", window), "OUT OF DATE")
}

// FEAT-010: a window without evidence files is not scored.
func TestFEAT010_EvaluateEmptyWindow(t *testing.T) {
	dir, window := layoutWorkspace(t)
	// generate leaves only hidden assembly context in the window.
	mustRun(t, dir, "evidence", "generate", "ET-0001", "--window", window)
	for _, args := range [][]string{
		{"evidence", "evaluate", "ET-0001", "--window", window},
		{"evidence", "evaluate", "ET-0001", "--window", window, "--subfolder", ".submitted"},
		{"evidence", "evaluate", "ET-0001", "--window", "2019-Q1"},
	} {
		stdout, stderr, code := runGrctool(t, dir, args...)
		out := stdout + stderr
		assert.NotEqual(t, 0, code, "%v: %s", args, out)
		assert.Contains(t, out, "there is no evidence in window")
		assert.NotContains(t, out, "NaN")
	}
	assert.NoFileExists(t, filepath.Join(dir, "data", "docs", "evidence_collections.json"))
	assert.NoFileExists(t, filepath.Join(dir, "data", "evidence", "ET-0001", window, ".submitted", ".validation", "validation.yaml"))

	out := mustRun(t, dir, "evidence", "evaluate", "--all")
	assert.Contains(t, out, "No evidence in the window")
	assert.NotContains(t, out, "NaN")
	assert.NoFileExists(t, filepath.Join(dir, "data", "docs", "evidence_collections.json"))
}
