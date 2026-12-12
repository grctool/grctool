// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func currentQuarter() string {
	now := time.Now()
	return fmt.Sprintf("%d-Q%d", now.Year(), (int(now.Month())-1)/3+1)
}

// uploadFixture is submissionFixture with the files in the current window.
func uploadFixture(t *testing.T, files map[string]string) (*downloadFixture, string, string) {
	t.Helper()
	f, dir, old := submissionFixture(t, files)
	window := filepath.Join(filepath.Dir(old), currentQuarter())
	require.NoError(t, os.Rename(old, window))
	return f, dir, window
}

func submitWindow(t *testing.T, dir, window string, flags ...string) (string, error) {
	t.Helper()
	cmd := evidenceDownloadCommand(t, dir, append([]string{"submit", "ET-0001", "--window", window}, flags...)...)
	cmd.Env = append(cmd.Env, "TUGBOAT_API_KEY=fixture-api-key")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (f *downloadFixture) respond(path string, status int, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.paths[path] = func(w http.ResponseWriter, r *http.Request) {
		if fixtureUploadName(w, r) == "" {
			return
		}
		if strings.HasPrefix(body, "{") {
			w.Header().Set("Content-Type", "application/json")
		}
		w.WriteHeader(status)
		_, _ = fmt.Fprint(w, body)
	}
}

// requestFor adds a request for period "now" mapped to each task.
func requestFor(t *testing.T, dir, statement string, refs ...string) {
	t.Helper()
	out := mustRun(t, dir, "request", "add", "--period", "now", "--statement", statement)
	id := out[strings.Index(out, "AR-"):][:7]
	for _, ref := range refs {
		mustRun(t, dir, "request", "map", id, ref)
	}
}

func packageNow(t *testing.T, dir string, args ...string) (string, int) {
	t.Helper()
	return combined(t, dir, append([]string{"evidence", "package", "--period", "now"}, args...)...)
}

// B1: the submission and history records of a folder say whose it is.
func TestReviewB1_SubmittedFilesOfAnotherTaskAreNotPackaged(t *testing.T) {
	for _, keep := range []string{"submission.yaml", "history.yaml"} {
		t.Run(keep, func(t *testing.T) {
			f, dir, window := uploadFixture(t, map[string]string{"a.csv": "alice,admin\n"})
			f.respond(reviewCollector, 200, `{"success":true}`)
			quarter := filepath.Base(window)
			out, err := submitWindow(t, dir, quarter)
			require.NoError(t, err, out)
			for _, record := range []string{"submission.yaml", "history.yaml"} {
				if record != keep {
					require.NoError(t, os.Remove(filepath.Join(window, ".submission", record)))
				}
			}
			evidence := filepath.Join(dir, "data", "evidence")
			require.NoError(t, os.Rename(filepath.Join(evidence, "ET-0001"), filepath.Join(evidence, "ET-0002")))
			writeTaskRecord(t, dir, "ET-0002", "328002", "B")
			requestFor(t, dir, "B", "ET-0002")

			out, code := packageNow(t, dir, "--window", quarter, "--output", "audit.zip", "--strict")
			assert.NotEqual(t, 0, code, out)
			assert.NoFileExists(t, filepath.Join(dir, "audit.zip"))
			assert.Contains(t, out, keep)
			assert.Contains(t, out, "evidence/ET-0001/")
			for _, args := range [][]string{
				{"evidence", "evaluate", "ET-0002", "--window", quarter},
				{"evidence", "review", "ET-0002", "--window", quarter},
			} {
				out, code := combined(t, dir, args...)
				assert.NotEqual(t, 0, code, "%v: %s", args, out)
				assert.Contains(t, out, keep)
			}

			// Moving it back, as told, settles it.
			require.NoError(t, os.Rename(filepath.Join(evidence, "ET-0002"), filepath.Join(evidence, "ET-0001")))
			mustRun(t, dir, "evidence", "evaluate", "ET-0001", "--window", quarter)
		})
	}
}

// B1: v0.0.5 recorded a submission under whatever the user typed.
func TestReviewB1_SubmissionRecordedUnderTheTaskIDStillCounts(t *testing.T) {
	for _, typed := range []string{"328001", "et-0001", "ET-0001"} {
		dir, window := layoutWorkspace(t)
		writeWorkspaceFile(t, dir, "data/evidence/ET-0001/"+window+"/a.csv", "alice,admin\n")
		writeWorkspaceFile(t, dir, "data/evidence/ET-0001/"+window+"/.submission/submission.yaml",
			"task_id: \"328001\"\ntask_ref: \""+typed+"\"\nwindow: "+window+"\nstatus: submitted\n")
		mustRun(t, dir, "evidence", "evaluate", "ET-0001", "--window", window)
	}
}

// B2: a window copied to another quarter is not that quarter's evidence.
func TestReviewB2_WindowOfAnotherQuarterIsNotUsed(t *testing.T) {
	records := map[string]string{
		"collection_plan_metadata.yaml": "task_ref: ET-0001\nwindow: 2025-Q4\nentries: []\n",
		".generation/metadata.yaml":     "task_ref: ET-0001\nwindow: 2025-Q4\nstatus: generated\n",
		".submission/submission.yaml":   "task_ref: ET-0001\nwindow: 2025-Q4\nstatus: submitted\n",
		".submission/history.yaml":      "task_ref: ET-0001\nwindow: 2025-Q4\nentries: []\n",
	}
	for file, body := range records {
		t.Run(file, func(t *testing.T) {
			f, dir, _ := uploadFixture(t, nil)
			f.respond(reviewCollector, 200, `{"success":true}`)
			requestFor(t, dir, "Show users", "ET-0001")
			for _, window := range []string{"2025-Q3", "2025-Q4"} {
				writeWorkspaceFile(t, dir, "data/evidence/ET-0001/"+window+"/01_users.csv", "alice,admin\n")
				writeWorkspaceFile(t, dir, "data/evidence/ET-0001/"+window+"/"+file, body)
			}
			// The quarter it names keeps working.
			mustRun(t, dir, "evidence", "evaluate", "ET-0001", "--window", "2025-Q4")
			out, code := packageNow(t, dir, "--window", "2025-Q4", "--output", "right.zip", "--strict")
			require.Equal(t, 0, code, out)

			told := func(out string) {
				t.Helper()
				assert.Contains(t, out, file)
				assert.Contains(t, out, "2025-Q4")
				assert.Contains(t, out, "move the folder to")
			}
			out, code = packageNow(t, dir, "--window", "2025-Q3", "--output", "wrong.zip", "--strict")
			assert.NotEqual(t, 0, code, out)
			told(out)
			out, code = packageNow(t, dir, "--window", "2025-Q3", "--output", "loose.zip")
			assert.Equal(t, 0, code, out)
			assert.NotContains(t, strings.Join(zipNames(t, filepath.Join(dir, "loose.zip")), "\n"), "01_users.csv")
			for _, args := range [][]string{
				{"evidence", "evaluate", "ET-0001", "--window", "2025-Q3"},
				{"evidence", "review", "ET-0001", "--window", "2025-Q3"},
				{"evidence", "update", "--task", "ET-0001", "--window", "2025-Q3"},
			} {
				out, code := combined(t, dir, args...)
				assert.NotEqual(t, 0, code, "%v: %s", args, out)
				told(out)
			}
			out, err := submitWindow(t, dir, "2025-Q3")
			assert.Error(t, err)
			told(out)
			assert.Zero(t, f.requests(reviewCollector))
		})
	}
}
