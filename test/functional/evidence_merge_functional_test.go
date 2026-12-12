// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"archive/zip"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/requests"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The tests here follow one task across collection, evaluation, submission,
// migration and packaging, against a collector on 127.0.0.1.

const legacyFolder = "ET-0001_Access_review"

type collector struct {
	f    *downloadFixture
	dir  string
	sent []string
}

func newCollector(t *testing.T) *collector {
	t.Helper()
	f, dir := newDownloadFixture(t)
	config := fmt.Sprintf(`
tugboat: {base_url: %q, org_id: '42', cookie_header: 'stub=cookie', bearer_token: 'fixture-token', username: fixture-user, password: fixture-password, collector_urls: {ET-0001: %q}}
storage: {data_dir: %q}
`, f.server.URL, f.server.URL+reviewCollector, filepath.Join(dir, "data"))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".grctool.yaml"), []byte(config), 0o600))
	c := &collector{f: f, dir: dir}
	f.mu.Lock()
	f.paths[reviewCollector] = func(w http.ResponseWriter, r *http.Request) {
		file, header, err := r.FormFile("file")
		if err != nil {
			http.Error(w, "missing upload", http.StatusBadRequest)
			return
		}
		defer file.Close()
		data, _ := io.ReadAll(file)
		f.mu.Lock()
		c.sent = append(c.sent, header.Filename+"="+string(data))
		f.mu.Unlock()
		_, _ = fmt.Fprint(w, `{"success":true}`)
	}
	f.mu.Unlock()
	return c
}

func (c *collector) received() []string {
	c.f.mu.Lock()
	defer c.f.mu.Unlock()
	sent := append([]string(nil), c.sent...)
	sort.Strings(sent)
	return sent
}

func (c *collector) submit(t *testing.T, window string, flags ...string) (string, error) {
	t.Helper()
	cmd := evidenceDownloadCommand(t, c.dir, append([]string{"submit", "ET-0001", "--window", window}, flags...)...)
	cmd.Env = append(cmd.Env, "TUGBOAT_API_KEY=fixture-api-key")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (c *collector) mustSubmit(t *testing.T, window string, flags ...string) string {
	t.Helper()
	out, err := c.submit(t, window, flags...)
	require.NoError(t, err, "%s", out)
	return out
}

func (c *collector) write(t *testing.T, folder, window, name, body string) {
	t.Helper()
	writeWorkspaceFile(t, c.dir, "data/evidence/"+folder+"/"+window+"/"+name, body)
}

func (c *collector) path(parts ...string) string {
	return filepath.Join(append([]string{c.dir, "data", "evidence"}, parts...)...)
}

func (c *collector) notOutOfDate(t *testing.T, window string) {
	t.Helper()
	review := mustRun(t, c.dir, "evidence", "review", "ET-0001", "--window", window)
	assert.Contains(t, review, "Overall Score:")
	assert.NotContains(t, review, "OUT OF DATE")
	assert.Equal(t, "skipped", updateAction(t, c.dir, "ET-0001", window, 0)["Action"])
}

// rawEntries packages strictly and returns the raw files of the one request.
func (c *collector) rawEntries(t *testing.T, window string) map[string]string {
	t.Helper()
	zipPath := filepath.Join(c.dir, "pkg-"+window+".zip")
	mustRun(t, c.dir, "evidence", "package", "--period", "now", "--window", window, "--strict", "--output", zipPath)
	reader, err := zip.OpenReader(zipPath)
	require.NoError(t, err)
	defer reader.Close()
	raw := map[string]string{}
	for _, file := range reader.File {
		_, name, found := strings.Cut(file.Name, "/raw/ET-0001/"+window+"/")
		if !found {
			continue
		}
		body, err := file.Open()
		require.NoError(t, err)
		data, err := io.ReadAll(body)
		require.NoError(t, err)
		require.NoError(t, body.Close())
		raw[name] = string(data)
	}
	return raw
}

func (c *collector) request(t *testing.T) {
	t.Helper()
	mustRun(t, c.dir, "request", "add", "--period", "now", "--statement", "Show access reviews")
	mustRun(t, c.dir, "request", "map", "AR-0001", "ET-0001")
}

func quarter(at time.Time) string {
	return fmt.Sprintf("%d-Q%d", at.Year(), (int(at.Month())-1)/3+1)
}

func TestFEAT010_SubmitMigrateSubmitPackage(t *testing.T) {
	c := newCollector(t)
	now := time.Now().UTC()
	window, next := quarter(now), quarter(now.AddDate(0, -3, 0))
	c.request(t)
	c.write(t, legacyFolder, window, "access.csv", "member,ok\nalice,yes\n")
	c.write(t, legacyFolder, window, "detail/members.csv", "member\nalice\n")
	assert.Equal(t, "evaluated", updateAction(t, c.dir, "ET-0001", window, 0)["Action"])
	c.notOutOfDate(t, window)

	c.mustSubmit(t, window)
	want := []string{"access.csv=member,ok\nalice,yes\n", "members.csv=member\nalice\n"}
	assert.Equal(t, want, c.received())
	assert.NoFileExists(t, c.path(legacyFolder, window, "access.csv"))
	assert.FileExists(t, c.path(legacyFolder, window, ".submitted", "access.csv"))
	assert.FileExists(t, c.path(legacyFolder, window, ".submitted", "detail", "members.csv"))
	// The same bytes only moved, so the saved score still covers them.
	c.notOutOfDate(t, window)
	packaged := map[string]string{"access.csv": "member,ok\nalice,yes\n", "detail/members.csv": "member\nalice\n"}
	assert.Equal(t, packaged, c.rawEntries(t, window))

	mustRun(t, c.dir, "evidence", "migrate")
	assert.NoDirExists(t, c.path(legacyFolder))
	assert.Contains(t, c.mustSubmit(t, window), "No files sent")
	// Nor is a copy put back in the moved window sent again.
	c.write(t, "ET-0001", window, "access.csv", "member,ok\nalice,yes\n")
	assert.Contains(t, c.mustSubmit(t, window), "skipped (already accepted")
	assert.Equal(t, want, c.received())
	c.notOutOfDate(t, window)
	assert.Equal(t, packaged, c.rawEntries(t, window))

	c.write(t, "ET-0001", next, "access.csv", "member,ok\nbob,yes\n")
	assert.Equal(t, "evaluated", updateAction(t, c.dir, "ET-0001", next, 0)["Action"])
	start, _, ok := requests.WindowDates(next)
	require.True(t, ok)
	c.mustSubmit(t, next, "--collected-date", start.Format(time.DateOnly))
	assert.Len(t, c.received(), 3)
	c.notOutOfDate(t, next)
	assert.Equal(t, map[string]string{"access.csv": "member,ok\nbob,yes\n"}, c.rawEntries(t, next))
}

// A window in two folders is one window: submit sends every file of it, and
// what was accepted stays accepted wherever its record is.
func TestFEAT010_SubmitReadsEveryFolderOfTheTask(t *testing.T) {
	c := newCollector(t)
	window := quarter(time.Now().UTC())
	c.request(t)
	c.write(t, legacyFolder, window, "a.csv", "a")
	c.mustSubmit(t, window)

	c.write(t, "ET-0001", window, "b.csv", "b")
	c.write(t, "ET-0001", window, "a.csv", "a")
	c.write(t, legacyFolder, window, "c.csv", "c")
	preview, err := c.submit(t, window, "--dry-run")
	require.NoError(t, err, "%s", preview)
	assert.Contains(t, preview, "b.csv")
	assert.Contains(t, preview, "c.csv")
	c.mustSubmit(t, window)
	assert.Equal(t, []string{"a.csv=a", "b.csv=b", "c.csv=c"}, c.received())

	// migrate leaves a window that exists in both places; nothing is resent.
	out, code := combined(t, c.dir, "evidence", "migrate")
	require.NotEqual(t, 0, code, out)
	assert.Contains(t, out, "exists in both")
	assert.Contains(t, c.mustSubmit(t, window), "No files sent")
	assert.Len(t, c.received(), 3)
	assert.Equal(t, map[string]string{"a.csv": "a", "b.csv": "b", "c.csv": "c"}, c.rawEntries(t, window))
}

// A name already used in .submitted does not make the same bytes a new file.
func TestFEAT010_ScoreStaysCurrentWhenArchiveRenames(t *testing.T) {
	c := newCollector(t)
	window := quarter(time.Now().UTC())
	c.request(t)
	c.write(t, "ET-0001", window, ".submitted/access.csv", "from before")
	c.write(t, "ET-0001", window, "access.csv", "new")
	assert.Equal(t, "evaluated", updateAction(t, c.dir, "ET-0001", window, 0)["Action"])
	c.mustSubmit(t, window)
	renamed, err := filepath.Glob(c.path("ET-0001", window, ".submitted", "access_*.csv"))
	require.NoError(t, err)
	require.Len(t, renamed, 1)
	c.notOutOfDate(t, window)
	// Only what a record says was accepted is packaged from .submitted.
	assert.Equal(t, map[string]string{"access.csv": "new"}, c.rawEntries(t, window))
}

// Submission's own folders and files are never packaged or sent.
func TestFEAT013_PipelineFilesAreNotEvidence(t *testing.T) {
	c := newCollector(t)
	window := quarter(time.Now().UTC())
	c.request(t)
	for name, body := range map[string]string{
		"access.csv":                           "real",
		".submission/upload-cache/x/stale.csv": "cache",
		".retrieval-1-2/content":               "stage",
		"._access.csv":                         "finder",
		".DS_Store":                            "finder",
		"archive/.submission/submission.yaml":  "status: retrieved\n",
		"archive/a.pdf.provenance.json":        "{}",
		"archive/url_reference_9.txt":          "Document missing\nURL: x\n",
	} {
		c.write(t, "ET-0001", window, name, body)
	}
	assert.Equal(t, "evaluated", updateAction(t, c.dir, "ET-0001", window, 0)["Action"])
	record, err := os.ReadFile(filepath.Join(c.dir, "data", "docs", "evidence_collections.json"))
	require.NoError(t, err)
	for _, name := range []string{"stale.csv", "content", "_access", ".DS_Store", "provenance.json", "url_reference"} {
		assert.NotContains(t, string(record), `"name": "`+name)
		assert.NotContains(t, string(record), name+`"`)
	}
	c.mustSubmit(t, window)
	assert.Equal(t, []string{"access.csv=real"}, c.received())
	assert.Equal(t, map[string]string{"access.csv": "real"}, c.rawEntries(t, window))
}

// A folder that cannot be given a task stops submit and download for it, before
// anything is sent or written.
func TestFEAT009_UnclearFolderStopsSubmitAndDownload(t *testing.T) {
	c := newCollector(t)
	c.f.addFile(7, "report.csv", "report")
	c.write(t, legacyFolder, "2025-Q3", ".generation/metadata.yaml", "task_ref: ET-0002\n")
	c.write(t, "ET-0001", "2025-Q3", "a.csv", "a")
	before := treeOf(t, c.path())

	for _, flags := range [][]string{nil, {"--dry-run"}, {"--skip-validation"}} {
		out, err := c.submit(t, "2025-Q3", flags...)
		require.Error(t, err, "%s", out)
		assert.Contains(t, out, "cannot tell which task", "%v", flags)
	}
	out, err := evidenceDownloadCommand(t, c.dir, "download", "ET-0001").CombinedOutput()
	require.Error(t, err, "%s", out)
	assert.Contains(t, string(out), "cannot tell which task")
	out, err = evidenceDownloadCommand(t, c.dir, "verify-downloads", "ET-0001").CombinedOutput()
	require.Error(t, err, "%s", out)
	assert.Contains(t, string(out), "cannot tell which task")

	assert.Empty(t, c.received())
	assert.Zero(t, c.f.requests("/file/7"))
	assert.Equal(t, before, treeOf(t, c.path()))
}

func treeOf(t *testing.T, root string) []string {
	t.Helper()
	var paths []string
	require.NoError(t, filepath.WalkDir(root, func(path string, _ os.DirEntry, err error) error {
		paths = append(paths, path)
		return err
	}))
	return paths
}

// Retrieved files and their records are still found after migrate moves them.
func TestFEAT011_DownloadsAreFoundAfterMigrate(t *testing.T) {
	c := newCollector(t)
	c.f.addFile(7, "report.csv", "report")
	require.NoError(t, os.MkdirAll(c.path(legacyFolder, "2025-Q3"), 0o755))
	run := func(args ...string) string {
		out, err := evidenceDownloadCommand(t, c.dir, args...).CombinedOutput()
		require.NoError(t, err, "%s", out)
		return string(out)
	}
	run("download", "ET-0001")
	assert.FileExists(t, c.path(legacyFolder, "2025-Q3", "archive", "report.csv"))

	mustRun(t, c.dir, "evidence", "migrate")
	assert.NoDirExists(t, c.path(legacyFolder))
	assert.Contains(t, run("verify-downloads", "ET-0001"), "All retrieved evidence checksums verified")
	assert.Contains(t, run("download", "ET-0001"), "skipped")
	assert.Contains(t, run("verify-downloads"), "All retrieved evidence checksums verified")
	entries, err := filepath.Glob(c.path("ET-0001", "2025-Q3", "archive", "*.csv"))
	require.NoError(t, err)
	assert.Len(t, entries, 1)
	// The record now names the file where it is.
	run("download", "ET-0001", "--force")
	record, err := os.ReadFile(c.path("ET-0001", "2025-Q3", "archive", ".submission", "submission.yaml"))
	require.NoError(t, err)
	assert.NotContains(t, string(record), legacyFolder+"/")
}

// The loader that reports unreadable entity files reports a pipe as one, and
// does not wait on it. The folder lookup, which only reads task records to tell
// folders apart, passes over the same file.
func TestFEAT009_PipeInPlaceOfATaskRecordIsReportedNotRead(t *testing.T) {
	c := newCollector(t)
	window := quarter(time.Now().UTC())
	pipe := filepath.Join(c.dir, "data", "docs", "evidence_tasks", "json", "ET-0009_9_Pipe.json")
	require.NoError(t, syscall.Mkfifo(pipe, 0o600))
	c.write(t, "ET-0001", window, "a.csv", "a")

	for _, args := range [][]string{{"validate-data"}, {"sync", "validate"}} {
		done := make(chan string, 1)
		go func() {
			out, _ := combined(t, c.dir, args...)
			done <- out
		}()
		select {
		case out := <-done:
			assert.Contains(t, out, "ET-0009_9_Pipe.json", "%v", args)
		case <-time.After(30 * time.Second):
			t.Fatalf("%v did not finish", args)
		}
	}
	c.mustSubmit(t, window)
	assert.Equal(t, []string{"a.csv=a"}, c.received())
}
