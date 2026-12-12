// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tugboat "github.com/grctool/grctool/internal/tugboat/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Second round of release findings. M1 to M7 and S1 to S3 are the numbers of
// the recheck.

const otherCollector = "/api/v0/evidence/collector/102/"

// recordingCollector answers each path with what answers holds for it and
// returns the uploads it got, as "path name date".
func recordingCollector(f *downloadFixture, answers map[string]string) *[]string {
	sent := &[]string{}
	f.mu.Lock()
	defer f.mu.Unlock()
	for path := range answers {
		f.paths[path] = func(w http.ResponseWriter, r *http.Request) {
			name := fixtureUploadName(w, r)
			f.mu.Lock()
			defer f.mu.Unlock()
			*sent = append(*sent, strings.Join([]string{strings.TrimPrefix(r.URL.Path, "/api/v0/evidence/collector/"), name, r.FormValue("collected")}, " "))
			var status int
			code, body, _ := strings.Cut(answers[path], " ")
			_, _ = fmt.Sscan(code, &status)
			w.WriteHeader(status)
			_, _ = fmt.Fprint(w, body)
		}
	}
	return sent
}

func setCollector(t *testing.T, dir, from, to string) {
	t.Helper()
	config := filepath.Join(dir, ".grctool.yaml")
	data, err := os.ReadFile(config)
	require.NoError(t, err)
	require.Contains(t, string(data), from)
	require.NoError(t, os.WriteFile(config, []byte(strings.Replace(string(data), from, to, 1)), 0o600))
}

// M1, M2: an answer is accepted, rejected or unknown, and only a clear refusal
// is sent again by an ordinary run.
func TestRecheckM1_AnswersAreReadByOneTable(t *testing.T) {
	for _, tc := range []struct{ answer, status string }{
		{`202 {"success":false,"status":"pending"}`, "unknown"},
		{`202 {"success":false}`, "unknown"},
		{`200 {"success":true,"errors":["bad row"]}`, "unknown"},
		{`200 {"status":"accepted","success":false}`, "unknown"},
		{`200 {"success":true,"status":"failed"}`, "unknown"},
		{`201 {"message":"rejected"}`, "unknown"},
		{`201 {"success":false}`, "unknown"},
		{`201 {"message":"queued for a person to check"}`, "unknown"},
		{`400 {"success":true}`, "unknown"},
		{`200 {"success":true,"errors":[ ]}`, "submitted"},
		{`200 {"success":true,"error":0}`, "submitted"},
		{`200 {"success":true,"error":" ","errors":{ }}`, "submitted"},
		{`201 {"id":7,"error":null}`, "submitted"},
		{`200 {"message":"rejected"}`, "unknown"},
		{`200 {"success":false,"errors":["bad row"]}`, "unknown"},
		{`200 {"success":false,"message":"File accepted but indexing failed"}`, "unknown"},
		{`200 {"success":`, "unknown"},
		{`200 {"success":true,"results":[{"message":"The file was rejected"}]}`, "unknown"},
		{`200 {"success":true,"message":"Upload pending review"}`, "unknown"},
		{`422 {"success":false}`, "submission_failed"},
	} {
		t.Run(tc.answer, func(t *testing.T) {
			f, dir, window := uploadFixture(t, map[string]string{"a.csv": "alice\n"})
			sent := recordingCollector(f, map[string]string{reviewCollector: tc.answer})
			for run := range 2 {
				out, err := submitWindow(t, dir, filepath.Base(window), "--skip-validation")
				assert.Equal(t, tc.status == "submitted", err == nil, out)
				assert.Contains(t, out, "Status: "+tc.status+"\n", "run %d", run)
			}
			want := 1
			if tc.status == "submission_failed" {
				want = 2
			}
			assert.Len(t, *sent, want)
		})
	}
}

// A version that was accepted again is the newest one, wherever the record
// lists it, so it is what another address gets.
func TestRecheckM3_RestoredVersionGoesToTheNewAddress(t *testing.T) {
	const ok = `200 {"success":true}`
	f, dir, window := uploadFixture(t, map[string]string{})
	quarter := filepath.Base(window)
	var contents []string
	for _, path := range []string{reviewCollector, otherCollector} {
		f.paths[path] = func(w http.ResponseWriter, r *http.Request) {
			file, _, err := r.FormFile("file")
			if !assert.NoError(t, err) {
				return
			}
			data, err := io.ReadAll(file)
			assert.NoError(t, err)
			f.mu.Lock()
			defer f.mu.Unlock()
			contents = append(contents, strings.TrimSpace(string(data)))
			_, _ = fmt.Fprint(w, strings.TrimPrefix(ok, "200 "))
		}
	}
	for _, content := range []string{"alice", "bob", "alice"} {
		require.NoError(t, os.WriteFile(filepath.Join(window, "a.csv"), []byte(content+"\n"), 0o600))
		out, err := submitWindow(t, dir, quarter, "--force")
		require.NoError(t, err, out)
	}
	setCollector(t, dir, reviewCollector, otherCollector)
	out, err := submitWindow(t, dir, quarter, "--force")
	require.NoError(t, err, out)
	assert.Equal(t, []string{"alice", "bob", "alice", "alice"}, contents)
}

// M3: the latest outcome at the configured address counts, and an acceptance
// elsewhere is never shown in its place.
func TestRecheckM3_LatestOutcomeHereCounts(t *testing.T) {
	const ok, bad = `200 {"success":true}`, "502 bad"
	t.Run("another address", func(t *testing.T) {
		f, dir, window := uploadFixture(t, map[string]string{"a.csv": "alice\n"})
		quarter := filepath.Base(window)
		answers := map[string]string{reviewCollector: ok, otherCollector: bad}
		sent := recordingCollector(f, answers)
		for range 2 {
			out, err := submitWindow(t, dir, quarter)
			require.NoError(t, err, out)
		}
		setCollector(t, dir, reviewCollector, otherCollector)
		out, err := submitWindow(t, dir, quarter, "--force")
		assert.Error(t, err, out)
		assert.Contains(t, out, "Status: unknown")
		require.Len(t, *sent, 2)

		f.mu.Lock()
		answers[otherCollector] = ok
		f.mu.Unlock()
		out, err = submitWindow(t, dir, quarter)
		assert.Error(t, err, out)
		assert.Contains(t, out, "Status: unknown")
		assert.Contains(t, out, "a.csv: unknown")
		assert.NotContains(t, out, "already accepted")
		assert.Len(t, *sent, 2)

		out, err = submitWindow(t, dir, quarter, "--force")
		require.NoError(t, err, out)
		assert.Contains(t, out, "a.csv: accepted")
		assert.Len(t, *sent, 3)

		// Back at the first address the first acceptance still counts.
		setCollector(t, dir, otherCollector, reviewCollector)
		out, err = submitWindow(t, dir, quarter)
		require.NoError(t, err, out)
		assert.Contains(t, out, "a.csv: skipped (already accepted")
		assert.Len(t, *sent, 3)
	})
	t.Run("the same address", func(t *testing.T) {
		f, dir, window := uploadFixture(t, map[string]string{"a.csv": "alice\n", "b.csv": "bob\n"})
		quarter := filepath.Base(window)
		answers := map[string]string{reviewCollector: ok}
		sent := recordingCollector(f, answers)
		out, err := submitWindow(t, dir, quarter)
		require.NoError(t, err, out)
		f.mu.Lock()
		answers[reviewCollector] = bad
		f.mu.Unlock()
		out, err = submitWindow(t, dir, quarter, "--force")
		assert.Error(t, err, out)
		f.mu.Lock()
		answers[reviewCollector] = ok
		f.mu.Unlock()
		out, err = submitWindow(t, dir, quarter)
		assert.Error(t, err, out)
		assert.Contains(t, out, "a.csv: unknown")
		assert.Contains(t, out, "b.csv: unknown")
		assert.Len(t, *sent, 4)
		out, err = submitWindow(t, dir, quarter, "--force")
		require.NoError(t, err, out)
		assert.Len(t, *sent, 6)
	})
	t.Run("refused at the new address", func(t *testing.T) {
		f, dir, window := uploadFixture(t, map[string]string{"a.csv": "alice\n"})
		quarter := filepath.Base(window)
		sent := recordingCollector(f, map[string]string{reviewCollector: ok, otherCollector: "400 no"})
		out, err := submitWindow(t, dir, quarter)
		require.NoError(t, err, out)
		setCollector(t, dir, reviewCollector, otherCollector)
		for _, flags := range [][]string{{"--force"}, nil} {
			out, err = submitWindow(t, dir, quarter, flags...)
			assert.Error(t, err, out)
			assert.NotContains(t, out, "already accepted")
			assert.NotContains(t, out, "Status: partial")
		}
		assert.Contains(t, out, "--force")
		assert.Len(t, *sent, 2)
	})
	t.Run("changed bytes have no receipt", func(t *testing.T) {
		f, dir, window := uploadFixture(t, map[string]string{"a.csv": "alice\n"})
		answers := map[string]string{reviewCollector: bad}
		sent := recordingCollector(f, answers)
		out, err := submitWindow(t, dir, filepath.Base(window))
		assert.Error(t, err, out)
		f.mu.Lock()
		answers[reviewCollector] = ok
		f.mu.Unlock()
		require.NoError(t, os.WriteFile(filepath.Join(window, "a.csv"), []byte("alice\nbob\n"), 0o600))
		out, err = submitWindow(t, dir, filepath.Base(window))
		require.NoError(t, err, out)
		assert.Len(t, *sent, 2)
	})
}

// M4: addresses that differ in path or query are different collectors.
func TestRecheckM4_EveryPathAndQueryIsItsOwnAddress(t *testing.T) {
	const ok = `200 {"success":true}`
	for name, to := range map[string]string{
		"no slash": "/api/v0/evidence/collector/101",
		"query":    "/api/v0/evidence/collector/101/?stage=2",
		"slashes":  "/api/v0/evidence/collector/101//",
	} {
		t.Run(name, func(t *testing.T) {
			f, dir, window := uploadFixture(t, map[string]string{"a.csv": "alice\n"})
			path, _, _ := strings.Cut(to, "?")
			sent := recordingCollector(f, map[string]string{reviewCollector: ok, path: ok})
			for range 2 {
				out, err := submitWindow(t, dir, filepath.Base(window))
				require.NoError(t, err, out)
			}
			setCollector(t, dir, reviewCollector, to)
			for _, add := range []bool{false, true} {
				if add {
					require.NoError(t, os.WriteFile(filepath.Join(window, "b.csv"), []byte("bob\n"), 0o600))
				}
				out, err := submitWindow(t, dir, filepath.Base(window))
				assert.Error(t, err, out)
				assert.Contains(t, out, "has changed")
			}
			assert.Len(t, *sent, 1)
		})
	}
	t.Run("the same address in other letters", func(t *testing.T) {
		f, dir, window := uploadFixture(t, map[string]string{"a.csv": "alice\n"})
		sent := recordingCollector(f, map[string]string{reviewCollector: ok})
		out, err := submitWindow(t, dir, filepath.Base(window))
		require.NoError(t, err, out)
		setCollector(t, dir, f.server.URL+reviewCollector, strings.Replace(f.server.URL, "http", "HTTP", 1)+reviewCollector)
		out, err = submitWindow(t, dir, filepath.Base(window))
		require.NoError(t, err, out)
		assert.Contains(t, out, "already accepted")
		assert.Len(t, *sent, 1)
	})
}

// M5: the same bytes keep the date they were sent with.
func TestRecheckM5_SameBytesKeepTheirDate(t *testing.T) {
	const ok = `200 {"success":true}`
	t.Run("current window", func(t *testing.T) {
		f, dir, window := uploadFixture(t, map[string]string{"a.csv": "alice\n"})
		quarter := filepath.Base(window)
		month := (int(time.Now().Month())-1)/3*3 + 1
		day := func(n int) string {
			return time.Date(time.Now().Year(), time.Month(month), n, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
		}
		if time.Now().Format(time.DateOnly) < day(3) {
			t.Skip("the quarter has just begun")
		}
		sent := recordingCollector(f, map[string]string{reviewCollector: ok})
		out, err := submitWindow(t, dir, quarter, "--collected-date", day(1))
		require.NoError(t, err, out)
		out, err = submitWindow(t, dir, quarter, "--force")
		require.NoError(t, err, out)
		assert.NotContains(t, out, "instead of")
		out, err = submitWindow(t, dir, quarter, "--force", "--collected-date", day(2), "--dry-run")
		require.NoError(t, err, out)
		assert.Contains(t, out, day(2)+" instead of "+day(1))
		out, err = submitWindow(t, dir, quarter, "--force", "--collected-date", day(2))
		require.NoError(t, err, out)
		assert.Contains(t, out, day(2)+" instead of "+day(1))
		out, err = submitWindow(t, dir, quarter, "--force")
		require.NoError(t, err, out)
		assert.Equal(t, []string{"101/ a.csv " + day(1), "101/ a.csv " + day(1), "101/ a.csv " + day(2), "101/ a.csv " + day(2)}, *sent)
	})
	t.Run("past window", func(t *testing.T) {
		f, dir, _ := submissionFixture(t, map[string]string{"a.csv": "alice\n"})
		answers := map[string]string{reviewCollector: "400 not yet", otherCollector: ok}
		sent := recordingCollector(f, answers)
		out, err := submitWindow(t, dir, "2026-Q3", "--collected-date", "2026-09-30")
		assert.Error(t, err, out)
		f.mu.Lock()
		answers[reviewCollector] = ok
		f.mu.Unlock()
		for _, flags := range [][]string{nil, nil, {"--force"}} {
			out, err = submitWindow(t, dir, "2026-Q3", flags...)
			require.NoError(t, err, out)
		}
		setCollector(t, dir, reviewCollector, otherCollector)
		out, err = submitWindow(t, dir, "2026-Q3", "--force")
		require.NoError(t, err, out)
		assert.Equal(t, []string{"101/ a.csv 2026-09-30", "101/ a.csv 2026-09-30", "101/ a.csv 2026-09-30", "102/ a.csv 2026-09-30"}, *sent)
	})
}

// M6: a record made for other bytes says nothing about a file.
func TestRecheckM6_DateOfReplacedBytesIsNotUsed(t *testing.T) {
	const digest = "sha256:6dae08cb1a86e3bab8a5b3abc6a5b4d4e1d9a0fe66cf6ac27a94ba47f2ea0cd2" // of other bytes
	f, dir, _ := submissionFixture(t, nil)
	sent := recordingCollector(f, map[string]string{reviewCollector: `200 {"success":true}`})
	folder := "data/evidence/ET-0001/2024-02/"
	writeWorkspaceFile(t, dir, folder+"a.csv", "bob\n")
	writeWorkspaceFile(t, dir, folder+"b.csv", "alice\n")
	writeWorkspaceFile(t, dir, folder+".generation/metadata.yaml", `task_ref: ET-0001
window: "2024-02"
files_generated:
  - path: a.csv
    generated_at: 2024-02-29T12:00:00Z
    checksum: `+digest+`
  - path: b.csv
    generated_at: 2024-02-01T12:00:00Z
`)
	// The plan the evidence writer saved in the same run has no checksum.
	writeWorkspaceFile(t, dir, folder+"collection_plan_metadata.yaml", `task_ref: ET-0001
window: "2024-02"
entries:
  - filename: a.csv
    collected_at: 2024-02-29T12:00:01Z
`)
	out, err := submitWindow(t, dir, "2024-02", "--dry-run")
	require.NoError(t, err, out)
	assert.NotContains(t, out, "collected 2024-02-29)")
	assert.Contains(t, out, "--collected-date")
	out, err = submitWindow(t, dir, "2024-02")
	assert.Error(t, err, out)
	assert.Contains(t, out, "recorded for a.csv.")
	assert.Empty(t, *sent)
	out, err = submitWindow(t, dir, "2024-02", "--collected-date", "2024-02-10")
	require.NoError(t, err, out)
	assert.Equal(t, []string{"101/ a.csv 2024-02-10", "101/ b.csv 2024-02-10"}, *sent)
	assert.Contains(t, out, "b.csv: sent with collected date 2024-02-10 instead of 2024-02-01")
}

// M6: what grctool writes is tied to its bytes, for every file of the window.
func TestRecheckM6_WriterRecordsTheBytesOfEveryFile(t *testing.T) {
	_, dir, window := uploadFixture(t, nil)
	quarter := filepath.Base(window)
	for _, name := range []string{"One", "Two"} {
		writeWorkspaceFile(t, dir, "input", name)
		mustRun(t, dir, "tool", "evidence-writer", "--task-ref", "ET-0001", "--title", name, "--file", "input", "--format", "csv", "--source-type", "manual")
	}
	first, err := filepath.Glob(filepath.Join(window, "*ne.csv"))
	require.NoError(t, err)
	require.Len(t, first, 1)
	require.NoError(t, os.WriteFile(first[0], []byte("replaced by hand"), 0o600))
	data, err := os.ReadFile(filepath.Join(window, "collection_plan_metadata.yaml"))
	require.NoError(t, err)
	assert.Equal(t, 2, strings.Count(string(data), "checksum: sha256:"), "%s", data)
	assert.NotEmpty(t, quarter)
}

type treeFile struct {
	mode fs.FileMode
	body string
	mod  time.Time
}

func contentsOf(t *testing.T, root string) map[string]treeFile {
	t.Helper()
	files := map[string]treeFile{}
	require.NoError(t, filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		file := treeFile{mode: info.Mode(), mod: info.ModTime()}
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			file.body = string(data)
		}
		files[path] = file
		return nil
	}))
	return files
}

// S1: the preview names exactly what the run then sends, and writes nothing.
func TestRecheckS1_PreviewIsTheRun(t *testing.T) {
	const ok, bad = `200 {"success":true}`, "502 bad"
	f, dir, window := uploadFixture(t, map[string]string{"a.csv": "alice\n", "note.md": "# Note\nSource: a.csv\n", "note.pdf": "pdf"})
	quarter := filepath.Base(window)
	answers := map[string]string{reviewCollector: ok, otherCollector: ok}
	sent := recordingCollector(f, answers)
	answer := func(value string) func() {
		return func() {
			f.mu.Lock()
			defer f.mu.Unlock()
			answers[reviewCollector], answers[otherCollector] = value, value
		}
	}
	step := func(name string, before func(), want int, flags ...string) {
		t.Helper()
		if before != nil {
			before()
		}
		tree := contentsOf(t, filepath.Join(dir, "data"))
		posts := len(*sent)
		preview, err := submitWindow(t, dir, quarter, append(flags, "--dry-run")...)
		require.NoError(t, err, "%s: %s", name, preview)
		assert.Equal(t, tree, contentsOf(t, filepath.Join(dir, "data")), "%s: the preview wrote", name)
		require.Len(t, *sent, posts, name)
		assert.Contains(t, preview, fmt.Sprintf("Files to submit: %d\n", want), "%s: %s", name, preview)
		out, _ := submitWindow(t, dir, quarter, flags...)
		require.Len(t, *sent, posts+want, "%s: %s", name, out)
		for _, upload := range (*sent)[posts:] {
			fields := strings.Fields(upload)
			assert.Regexp(t, `\d+\. `+fields[1]+` \(\d+ bytes, collected `+fields[2]+`\)`, preview, name)
		}
		// What the run says of the other files, the preview says too.
		for _, line := range strings.Split(out, "\n") {
			if strings.Contains(line, ": skipped (") || strings.Contains(line, ": not_sent (") {
				assert.Contains(t, preview, line, name)
			}
		}
		if strings.Contains(out, "has changed") {
			assert.Contains(t, preview, "has changed", name)
		}
	}
	// Any command makes the folders of a workspace.
	assertDownloadCommand(t, dir, "list")
	step("first", nil, 2)
	step("nothing new", nil, 0)
	step("resend all", nil, 2, "--force")
	step("a new file", func() { writeWorkspaceFile(t, window, "b.csv", "bob\n") }, 1, "--force")
	step("resend, unknown", answer(bad), 3, "--force")
	step("unknown waits", answer(ok), 0)
	step("unknown, forced", nil, 3, "--force")
	step("address changed", func() { setCollector(t, dir, reviewCollector, otherCollector) }, 0)
	step("address changed, forced", nil, 3, "--force")
	step("unsupported type", func() { writeWorkspaceFile(t, window, "iam.yaml", "x") }, 0)
}

// S2: the last day is asked for whole, also from a service that compares times.
func TestRecheckS2_LastDayDoesNotDependOnTheService(t *testing.T) {
	for _, anyPeriod := range []bool{false, true} {
		f, dir := newDownloadFixture(t)
		f.mu.Lock()
		f.anyPeriod = anyPeriod
		for id, day := range map[int]string{44: "2025-09-30T12:00:00Z", 45: "2025-10-01", 46: "2025-10-01T00:00:00Z", 47: "2025-08-31T23:59:59Z"} {
			f.items = append(f.items, tugboat.EvidenceAttachment{ID: id, Type: "file", Collected: day,
				Attachment: &tugboat.AttachmentFile{OriginalFilename: fmt.Sprint("users", id, ".csv")}})
		}
		f.mu.Unlock()
		for _, scope := range [][]string{{"--start-date", "2025-09-01", "--end-date", "2025-09-30"}, {"--window", "2025-09"}} {
			out := assertDownloadCommand(t, dir, append([]string{"download", "ET-0001", "--list-only", "--output", "json"}, scope...)...)
			assert.Contains(t, out, "users44.csv", "%v", scope)
			for _, id := range []int{45, 46, 47} {
				assert.NotContains(t, out, fmt.Sprint("users", id, ".csv"), "%v", scope)
			}
		}
	}
}

// S3: a named column that is there twice says nothing certain.
func TestRecheckS3_RepeatedMatchColumnIsRefused(t *testing.T) {
	dir, _, _ := usersWorkspace(t)
	writeWorkspaceFile(t, dir, "list.csv", "Request,Request\nShow users,OTHER\n")
	out, code := packageAudit(t, dir, "--from", "list.csv", "--match-column", "Request", "--output", "answer.zip", "--strict")
	assert.NotEqual(t, 0, code, out)
	assert.Contains(t, out, `"Request" is in the header 2 times`)
	assert.NoFileExists(t, filepath.Join(dir, "answer.zip"))
	// Spaces around a cell do not matter.
	writeWorkspaceFile(t, dir, "list.csv", "Request,Team\n\" Show users \",A\n")
	out, code = packageAudit(t, dir, "--from", "list.csv", "--match-column", "Request", "--output", "answer.zip", "--strict")
	assert.Equal(t, 0, code, out)
}

// S1: the preview finds the collector address however the task is named.
func TestRecheckS1_PreviewKnowsTheTaskByEveryName(t *testing.T) {
	_, dir, window := uploadFixture(t, map[string]string{"a.csv": "alice\n"})
	for _, name := range []string{"ET-0001", "et-0001", "328001"} {
		out, err := evidenceDownloadCommand(t, dir, "submit", name, "--window", filepath.Base(window), "--dry-run").CombinedOutput()
		require.NoError(t, err, string(out))
		assert.Contains(t, string(out), "Would submit to: ", name)
		assert.Contains(t, string(out), "Files to submit: 1\n", name)
	}
}
