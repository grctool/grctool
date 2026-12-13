// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func filesUnder(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	require.NoError(t, filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		data, _ := os.ReadFile(path)
		files[filepath.ToSlash(rel)] = string(data)
		return nil
	}))
	return files
}

const accessReview = "# Access review records\n\nEvery account was reviewed and the access list confirmed.\n"

// A score must not stay attached to files the evaluation never saw, in any of
// the task's folders.
func TestFEAT009_EveryFolderOfAWindowIsChecked(t *testing.T) {
	dir, window := layoutWorkspace(t)
	old := "data/evidence/Access_review_ET-0001_328001/" + window + "/"
	writeWorkspaceFile(t, dir, old+"access_review.md", accessReview)
	mustRun(t, dir, "evidence", "evaluate", "ET-0001", "--window", window)

	require.NoError(t, os.MkdirAll(filepath.Join(dir, old, ".submitted"), 0o755))
	require.NoError(t, os.Rename(filepath.Join(dir, old, "access_review.md"), filepath.Join(dir, old, ".submitted", "access_review.md")))
	writeWorkspaceFile(t, dir, "data/evidence/ET-0001/"+window+"/access_review.md", "# Different replacement, never evaluated\n")

	section := taskSection(first(packageDescription(t, dir, window)), "ET-0001")
	assert.Contains(t, section, "Evaluation: out of date")
	assert.NotContains(t, section, "pass=")
	assert.Contains(t, mustRun(t, dir, "evidence", "review", "ET-0001", "--window", window), "OUT OF DATE")
	assert.Equal(t, "evaluated", updateAction(t, dir, "ET-0001", window, 0)["Action"])
}

// A reference inside another task's name does not make a folder that task's.
func TestFEAT009_EmbeddedReferenceDoesNotClaimAFolder(t *testing.T) {
	dir, window := layoutWorkspace(t)
	writeWorkspaceFile(t, dir, "data/docs/evidence_tasks/json/ET-0002_328002.json",
		`{"id":"328002","reference_id":"ET-0002","name":"Before ET-0001 Access","collection_interval":"quarter"}`)
	other := "Before_ET-0001_Access_ET-0002_328002"
	writeWorkspaceFile(t, dir, "data/evidence/"+other+"/"+window+"/only_task_two.md", "# Task two\n")

	mustRun(t, dir, "tool", "evidence-writer", "--task-ref", "ET-0001", "--title", "New audit notes", "--content", "# Only task one evidence")
	written, err := filepath.Glob(filepath.Join(dir, "data", "evidence", "ET-0001", window, "*new_audit_notes.md"))
	require.NoError(t, err)
	assert.Len(t, written, 1, "%v", filesUnder(t, filepath.Join(dir, "data", "evidence")))

	zipPath := filepath.Join(dir, "out.zip")
	mustRun(t, dir, "evidence", "package", "--period", "now", "--window", window, "--output", zipPath)
	for _, name := range zipNames(t, zipPath) {
		if strings.Contains(name, "only_task_two") {
			assert.Contains(t, name, "raw/ET-0002/", "task two's evidence is packaged only as task two's")
		}
	}
}

// Migration reads a folder name as every other command does, and reports the
// ones it cannot decide.
func TestFEAT009_MigrateLeavesOtherTasksFolders(t *testing.T) {
	dir, window := layoutWorkspace(t)
	evidence := filepath.Join(dir, "data", "evidence")
	writeWorkspaceFile(t, dir, "data/evidence/ET-0001_Access_ET-0002_328002/"+window+"/only_task_two.md", "two\n")
	writeWorkspaceFile(t, dir, "data/evidence/ET-0001_Access/2024-Q1/one.md", "one\n")

	mustRun(t, dir, "evidence", "migrate")
	assert.FileExists(t, filepath.Join(evidence, "ET-0001_Access_ET-0002_328002", window, "only_task_two.md"))
	assert.FileExists(t, filepath.Join(evidence, "ET-0001", "2024-Q1", "one.md"))
	assert.NoFileExists(t, filepath.Join(evidence, "ET-0001", window, "only_task_two.md"))

	// ET-0002 exists with another ID, so this ending is not confirmed.
	unclear := "ET-0001_Follow_up_ET-0002_2025"
	writeWorkspaceFile(t, dir, "data/evidence/"+unclear+"/2024-Q1/x.md", "x\n")
	stdout, stderr, code := runGrctool(t, dir, "evidence", "migrate")
	assert.NotEqual(t, 0, code)
	assert.Contains(t, stdout+stderr, "Cannot tell which task "+unclear)
	assert.FileExists(t, filepath.Join(evidence, unclear, "2024-Q1", "x.md"))
	out := mustRun(t, dir, "status", "scan")
	assert.Contains(t, out, "cannot tell which task")
}

// Migration never moves through a symbolic link.
func TestFEAT009_MigrateRefusesSymlinks(t *testing.T) {
	for name, link := range map[string]string{
		"target task folder": "ET-0001",
		"source task folder": "ET-0001_Access",
		"source window":      "ET-0001_Access/2024-Q1",
		"target window":      "ET-0001/2024-Q2",
	} {
		t.Run(name, func(t *testing.T) {
			dir, _ := layoutWorkspace(t)
			evidence := filepath.Join(dir, "data", "evidence")
			outside := filepath.Join(dir, "outside-evidence")
			require.NoError(t, os.MkdirAll(outside, 0o755))
			require.NoError(t, os.MkdirAll(evidence, 0o755))
			if link == "ET-0001_Access" {
				writeWorkspaceFile(t, dir, "outside-evidence/2024-Q1/original.md", "original\n")
			} else {
				if link != "ET-0001_Access/2024-Q1" {
					writeWorkspaceFile(t, dir, "data/evidence/ET-0001_Access/2024-Q1/original.md", "original\n")
				}
				if link == "target window" || link == "ET-0001/2024-Q2" {
					writeWorkspaceFile(t, dir, "data/evidence/ET-0001_Access/2024-Q2/second.md", "second\n")
				}
			}
			path := filepath.Join(evidence, filepath.FromSlash(link))
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
			require.NoError(t, os.Symlink(outside, path))
			before := filesUnder(t, outside)

			stdout, stderr, code := runGrctool(t, dir, "evidence", "migrate")
			assert.NotEqual(t, 0, code, "%s%s", stdout, stderr)
			assert.Contains(t, stdout+stderr, "symbolic link")
			assert.Equal(t, before, filesUnder(t, outside), "nothing moves out of the evidence tree")
			if link == "ET-0001" || link == "ET-0001_Access/2024-Q1" {
				_, err := os.Lstat(filepath.Join(evidence, "ET-0001_Access", "2024-Q1"))
				assert.NoError(t, err)
			}
		})
	}
}

// A broken link or unreadable file is an error, never evidence.
func TestFEAT010_UnreadableEvidenceIsAnError(t *testing.T) {
	for _, kind := range []string{"broken link", "no permission"} {
		t.Run(kind, func(t *testing.T) {
			if kind == "no permission" && os.Geteuid() == 0 {
				t.Skip("root reads everything")
			}
			dir, window := layoutWorkspace(t)
			path := filepath.Join(dir, "data", "evidence", "ET-0001", window, "access_review.md")
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
			if kind == "broken link" {
				require.NoError(t, os.Symlink(filepath.Join(dir, "missing.md"), path))
			} else {
				require.NoError(t, os.WriteFile(path, []byte(accessReview), 0o000))
			}
			for _, args := range [][]string{
				{"evidence", "evaluate", "ET-0001", "--window", window},
				{"evidence", "review", "ET-0001", "--window", window},
				{"evidence", "package", "--period", "now", "--window", window, "--output", filepath.Join(dir, "p.zip")},
				{"evidence", "update", "--period", "now", "--task", "ET-0001", "--window", window},
			} {
				stdout, stderr, code := runGrctool(t, dir, args...)
				assert.NotEqual(t, 0, code, "%v: %s%s", args, stdout, stderr)
				assert.Contains(t, stdout+stderr, "access_review.md", "%v names the file", args)
				assert.NotContains(t, stdout, "PASS", "%v", args)
			}
			// No score is saved.
			data, err := os.ReadFile(filepath.Join(dir, "data", "docs", "evidence_collections.json"))
			if err == nil {
				assert.NotContains(t, string(data), "task_ref")
			}
		})
	}
}

// Parallel writers each keep their record.
func TestFEAT009_ParallelEvidenceWritersKeepEveryRecord(t *testing.T) {
	dir, window := layoutWorkspace(t)
	bin := ensureBinaryExists(t)
	const writers = 12
	for batch := range 3 {
		var wg sync.WaitGroup
		for i := range writers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				cmd := exec.Command(bin, "--config", filepath.Join(dir, ".grctool.yaml"), "tool", "evidence-writer",
					"--task-ref", "ET-0001", "--title", "Same audit title", "--content", fmt.Sprintf("# record %d-%d", batch, i))
				cmd.Dir, cmd.Env = dir, isolatedHome(dir)
				out, err := cmd.CombinedOutput()
				assert.NoError(t, err, "%s", out)
			}()
		}
		wg.Wait()
	}
	windowDir := filepath.Join(dir, "data", "evidence", "ET-0001", window)
	records := map[string]bool{}
	for name, body := range filesUnder(t, windowDir) {
		if strings.HasSuffix(name, "same_audit_title.md") {
			records[body] = true
		}
	}
	assert.Len(t, records, 3*writers)
	plan, err := os.ReadFile(filepath.Join(windowDir, "collection_plan.md"))
	require.NoError(t, err)
	listed := map[string]bool{}
	for _, field := range strings.Fields(string(plan)) {
		if i := strings.Index(field, "_same_audit_title.md"); i > 0 {
			listed[strings.Trim(field[:i], "`*[]()|")] = true
		}
	}
	assert.Len(t, listed, 3*writers, "the collection plan lists every record")
}

// v005Server serves the recorded v0.0.5 API responses on loopback.
func v005Server(t *testing.T) string {
	t.Helper()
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
	t.Cleanup(srv.Close)
	return srv.URL
}

// A sync started by a schedule run does not run post_sync schedules again.
func TestFEAT003_SyncInsideAScheduleRunDoesNotRaisePostSync(t *testing.T) {
	url := v005Server(t)
	workspace := func() string {
		dir := eventWorkspace(t, false, false, "evidence-task-list")
		path := filepath.Join(dir, ".grctool.yaml")
		body, err := os.ReadFile(path)
		require.NoError(t, err)
		config := strings.Replace(string(body), "event: post_change", "event: post_sync", 1)
		config = strings.Replace(config, "enabled: false", "enabled: true", 1)
		config += "tugboat:\n  base_url: " + url + "\n  org_id: \"12345\"\n"
		require.NoError(t, os.WriteFile(path, []byte(config), 0o600))
		return dir
	}

	out := mustRun(t, workspace(), "sync")
	assert.Equal(t, 1, strings.Count(out, ranOnChange), out)

	t.Setenv("GRCTOOL_IN_SCHEDULE_RUN", "1")
	out = mustRun(t, workspace(), "sync")
	assert.NotContains(t, out, "Executing schedule")
}

// A summary stored by an earlier version is shown as stored, whatever the files
// say now.
func TestFEAT013_StoredSummaryIsNotRewritten(t *testing.T) {
	dir, window := layoutWorkspace(t)
	rel := "data/evidence/ET-0001/" + window + "/evidence-task-details.txt"
	stored := `Human decision: {"note":"kept"} evidence-task-details: {"note":"kept","result":"den`
	record, err := json.Marshal(map[string]any{"records": []map[string]any{{
		"task_ref": "ET-0001", "window": window, "collected_at": "2025-12-01T00:00:00Z",
		"tools": []string{"evidence-task-details"}, "summary": stored, "evaluated": false,
	}}})
	require.NoError(t, err)
	writeWorkspaceFile(t, dir, "data/docs/evidence_collections.json", string(record))

	for _, result := range []string{"denied", "approved"} {
		writeWorkspaceFile(t, dir, rel, `{"note":"kept","result":"`+result+`"}`)
		description, csv := packageDescription(t, dir, window)
		for _, text := range []string{taskSection(description, "ET-0001"), csv} {
			assert.Contains(t, strings.ReplaceAll(text, `""`, `"`), stored)
			assert.Contains(t, text, "An earlier version of GRCTool shortened this summary. The full output is in the raw files.")
			assert.NotContains(t, text, "result: ")
		}
	}

	// A new collection stores its digest and needs no such line.
	require.NoError(t, os.Remove(filepath.Join(dir, filepath.FromSlash(rel))))
	updateAction(t, dir, "ET-0001", window, 0)
	description, _ := packageDescription(t, dir, window)
	assert.NotContains(t, taskSection(description, "ET-0001"), "shortened")
}

// Review shows archived evidence with its date and format. The record carries the
// format, and no collection time: the file was scored, not collected.
func TestFEAT010_ArchivedEvidenceIsShown(t *testing.T) {
	dir, window := layoutWorkspace(t)
	writeWorkspaceFile(t, dir, "data/evidence/ET-0001/"+window+"/archive/access_review.csv", "user,role\nana,admin\n")
	mustRun(t, dir, "evidence", "evaluate", "ET-0001", "--window", window)

	review := mustRun(t, dir, "evidence", "review", "ET-0001", "--window", window)
	assert.Contains(t, review, "--- archive/access_review.csv [archive, 20")
	assert.Contains(t, review, ", csv]")
	assert.Contains(t, review, "ana,admin")

	var rows []map[string]string
	out := mustRun(t, dir, "evidence", "collections", "--task", "ET-0001", "--output", "json")
	require.NoError(t, json.Unmarshal([]byte(out), &rows), out)
	require.Len(t, rows, 1)
	assert.Equal(t, "csv", rows[0]["format"])
	assert.Empty(t, rows[0]["collected_at"])
}

// Nested files count for update, evaluate and package alike.
func TestFEAT009_NestedFilesAreEvidence(t *testing.T) {
	dir, window := layoutWorkspace(t)
	writeWorkspaceFile(t, dir, "data/evidence/ET-0001/"+window+"/attachments/access_review.md", accessReview)
	assert.Equal(t, "evaluated", updateAction(t, dir, "ET-0001", window, 0)["Action"])
	mustRun(t, dir, "evidence", "evaluate", "ET-0001", "--window", window)
	zipPath := filepath.Join(dir, "out.zip")
	mustRun(t, dir, "evidence", "package", "--period", "now", "--window", window, "--output", zipPath)
	assert.Contains(t, zipNames(t, zipPath), "AR-0001_Show_access_reviews/raw/ET-0001/"+window+"/attachments/access_review.md")
}
