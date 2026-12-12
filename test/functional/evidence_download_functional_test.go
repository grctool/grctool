// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/models"
	tugboat "github.com/grctool/grctool/internal/tugboat/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

type downloadFixture struct {
	server  *httptest.Server
	mu      sync.Mutex
	items   []tugboat.EvidenceAttachment
	paths   map[string]http.HandlerFunc
	hits    map[string]int
	periods []string
	// anyPeriod answers every period query with everything.
	anyPeriod bool
}

func newDownloadFixture(t *testing.T) (*downloadFixture, string) {
	t.Helper()
	f := &downloadFixture{paths: make(map[string]http.HandlerFunc), hits: make(map[string]int)}
	server := httptest.NewUnstartedServer(http.HandlerFunc(f.serve))
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	server.Listener = listener
	server.Start()
	f.server = server
	t.Cleanup(server.Close)

	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	body := fmt.Sprintf("tugboat: {base_url: %q, org_id: '42', cookie_header: 'stub=cookie', bearer_token: 'fixture-token'}\nstorage: {data_dir: %q}\nevidence:\n  download_categories:\n    quarterly: ['access review']\n", server.URL, dataDir)
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".grctool.yaml"), []byte(body), 0600))
	taskDir := filepath.Join(dataDir, "docs", "evidence_tasks", "json")
	require.NoError(t, os.MkdirAll(taskDir, 0700))
	task := `{"id":"328001","reference_id":"ET-0001","name":"Access review","collection_interval":"quarter","external_ids":{"tugboat":"328001"}}`
	require.NoError(t, os.WriteFile(filepath.Join(taskDir, "ET-0001_328001_Access.json"), []byte(task), 0600))
	return f, dir
}

func (f *downloadFixture) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.hits[r.URL.Path]++
	switch {
	case r.URL.Path == "/api/org_evidence_attachment/":
		period := r.URL.Query().Get("observation_period")
		f.periods = append(f.periods, period)
		from, through, _ := strings.Cut(period, ",")
		items := make([]tugboat.EvidenceAttachment, 0, len(f.items))
		for _, item := range f.items {
			if f.anyPeriod || (from == "" || item.Collected >= from) && (through == "" || item.Collected <= through) {
				items = append(items, item)
			}
		}
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"results": items, "count": len(items), "num_pages": 1})
	case strings.HasPrefix(r.URL.Path, "/api/org_evidence_attachment/") && strings.HasSuffix(r.URL.Path, "/download/"):
		id := strings.Split(r.URL.Path, "/")[3]
		for _, att := range f.items {
			if fmt.Sprint(att.ID) == id && att.Attachment != nil {
				f.mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(tugboat.AttachmentDownloadResponse{URL: f.server.URL + "/file/" + id, OriginalFilename: att.Attachment.OriginalFilename})
				return
			}
		}
		f.mu.Unlock()
		http.NotFound(w, r)
	default:
		handler := f.paths[r.URL.Path]
		f.mu.Unlock()
		if handler == nil {
			http.NotFound(w, r)
		} else {
			handler(w, r)
		}
	}
}

func (f *downloadFixture) addFile(id int, name, content string) {
	f.mu.Lock()
	f.items = append(f.items, tugboat.EvidenceAttachment{ID: id, Type: "file", Collected: "2025-08-01", Attachment: &tugboat.AttachmentFile{OriginalFilename: name}})
	f.mu.Unlock()
	f.setBody(fmt.Sprintf("/file/%d", id), content)
}

func (f *downloadFixture) addURL(id int, path string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.items = append(f.items, tugboat.EvidenceAttachment{ID: id, Type: "url", Collected: "2025-08-01", URL: f.server.URL + path})
}

func (f *downloadFixture) setBody(path, content string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.paths[path] = func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, content)
	}
}

func (f *downloadFixture) requests(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hits[path]
}

func evidenceDownloadCommand(t *testing.T, dir string, args ...string) *exec.Cmd {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	args = append([]string{"--config", filepath.Join(dir, ".grctool.yaml"), "--log-level", "error", "evidence"}, args...)
	cmd := exec.CommandContext(ctx, ensureBinaryExists(t), args...)
	cmd.Dir = dir
	for _, entry := range isolatedHome(dir) {
		if !strings.HasPrefix(entry, "TUGBOAT_") && !strings.HasPrefix(entry, "GRCTOOL_") && !strings.HasPrefix(entry, "VCR_MODE=") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env, "VCR_MODE=off")
	return cmd
}

func assertDownloadCommand(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := evidenceDownloadCommand(t, dir, args...).CombinedOutput()
	require.NoError(t, err, "%s", out)
	return string(out)
}

func evidenceArchive(t *testing.T, dir string) string {
	t.Helper()
	dirs, err := filepath.Glob(filepath.Join(dir, "data", "evidence", "*", "2025-Q3", "archive"))
	require.NoError(t, err)
	require.Len(t, dirs, 1)
	return dirs[0]
}

func assertArchiveContent(t *testing.T, archive, name, want string) {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(archive, name))
	require.NoError(t, err)
	assert.Equal(t, want, string(body))
}

func TestEvidenceDownload_ArchivesCollidingFilesAndURLsAndSkipsVerified(t *testing.T) {
	f, dir := newDownloadFixture(t)
	f.addFile(1, "report.pdf", "first report")
	f.addFile(2, "report.pdf", "second report")
	f.addFile(3, "doc.html", "file at the document basename")
	f.addURL(4, "/a/doc.html")
	f.addURL(5, "/b/doc.html")
	f.addURL(6, "/a/summary.html")
	f.addURL(7, "/b/summary.html")
	for path, body := range map[string]string{"/a/doc.html": "doc A", "/b/doc.html": "doc B", "/a/summary.html": "summary A", "/b/summary.html": "summary B"} {
		f.setBody(path, body)
	}
	f.mu.Lock()
	f.items = append(f.items, tugboat.EvidenceAttachment{ID: 8, Type: "file", Collected: "2025-08-01", Notes: "text evidence"})
	f.mu.Unlock()

	assertDownloadCommand(t, dir, "download", "ET-0001", "--type", "file")
	assert.Zero(t, f.requests("/a/doc.html"))
	assertDownloadCommand(t, dir, "download", "328001", "--type", "url", "--provider", "tugboat")
	assert.Equal(t, 1, f.requests("/file/1"))
	assertDownloadCommand(t, dir, "download", "ET-0001", "--type", "text")
	archive := evidenceArchive(t, dir)
	for name, body := range map[string]string{
		"report.pdf": "first report", "report_2.pdf": "second report",
		"doc.html": "file at the document basename", "doc_4.html": "doc A", "doc_5.html": "doc B",
		"summary.html": "summary A", "summary_7.html": "summary B",
	} {
		assertArchiveContent(t, archive, name, body)
	}
	notes, err := os.ReadFile(filepath.Join(archive, "submission_8.md"))
	require.NoError(t, err)
	assert.Contains(t, string(notes), "text evidence")
	assert.Contains(t, assertDownloadCommand(t, dir, "verify-downloads", "ET-0001"), "checksums verified")
	out := assertDownloadCommand(t, dir, "download", "ET-0001")
	assert.Contains(t, out, "Files skipped (existing): 8")
	for _, path := range []string{"/file/1", "/file/2", "/file/3", "/a/doc.html", "/b/doc.html", "/a/summary.html", "/b/summary.html"} {
		assert.Equal(t, 1, f.requests(path), "%s fetched again", path)
	}
	assert.Equal(t, 1, f.requests("/api/org_evidence_attachment/1/download/"))
	raw, err := os.ReadFile(filepath.Join(archive, ".submission", "submission.yaml"))
	require.NoError(t, err)
	var record models.EvidenceSubmission
	require.NoError(t, yaml.Unmarshal(raw, &record))
	assert.Len(t, record.RetrievedArtifacts, 8)
	assert.Equal(t, 8, record.TotalFileCount)
}

func TestEvidenceDownload_InterruptedDownloadLeavesNoFinalFile(t *testing.T) {
	f, dir := newDownloadFixture(t)
	f.addFile(1, "report.pdf", "complete report")
	f.mu.Lock()
	f.paths["/file/1"] = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000")
		_, _ = fmt.Fprint(w, "partial file")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}
	f.mu.Unlock()

	cmd := evidenceDownloadCommand(t, dir, "download", "ET-0001")
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	require.Eventually(t, func() bool {
		matches, _ := filepath.Glob(filepath.Join(dir, "data", "evidence", "*", "2025-Q3", "archive", ".retrieval-*", "content"))
		for _, file := range matches {
			if info, err := os.Stat(file); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
				return true
			}
		}
		return false
	}, 10*time.Second, 20*time.Millisecond)
	require.NoError(t, cmd.Process.Kill())
	require.Error(t, cmd.Wait())
	archive := evidenceArchive(t, dir)
	assert.NoFileExists(t, filepath.Join(archive, "report.pdf"))
	assert.NoFileExists(t, filepath.Join(archive, ".submission", "submission.yaml"))
	status := exec.Command(ensureBinaryExists(t), "--config", filepath.Join(dir, ".grctool.yaml"), "status", "task", "ET-0001")
	status.Dir, status.Env = dir, isolatedHome(dir)
	out, err := status.CombinedOutput()
	require.NoError(t, err, "%s", out)
	assert.NotContains(t, string(out), ".retrieval-")

	f.setBody("/file/1", "complete report")
	assertDownloadCommand(t, dir, "download", "ET-0001")
	assertArchiveContent(t, archive, "report.pdf", "complete report")
	leftovers, err := filepath.Glob(filepath.Join(archive, ".retrieval-*"))
	require.NoError(t, err)
	assert.Empty(t, leftovers)
	assert.Contains(t, assertDownloadCommand(t, dir, "verify-downloads"), "checksums verified")
}

func TestEvidenceDownload_UnrecordedAndChangedLocalFilesNeedForce(t *testing.T) {
	f, dir := newDownloadFixture(t)
	f.addFile(1, "report.pdf", "provider report")
	archive := filepath.Join(dir, "data", "evidence", "ET-0001", "2025-Q3", "archive")
	require.NoError(t, os.MkdirAll(archive, 0700))
	dest := filepath.Join(archive, "report.pdf")
	require.NoError(t, os.WriteFile(dest, []byte("partial file"), 0600))

	assertConflict := func() {
		t.Helper()
		out, err := evidenceDownloadCommand(t, dir, "download", "ET-0001", "--output", "quiet").CombinedOutput()
		require.Error(t, err, "%s", out)
		assert.Contains(t, string(out), "report.pdf differs from what was retrieved")
		assert.Contains(t, string(out), "--force to replace it")
	}
	assertConflict()
	assert.Equal(t, 1, f.requests("/file/1"))
	assertArchiveContent(t, archive, "report.pdf", "partial file")
	assert.NoFileExists(t, filepath.Join(archive, ".submission", "submission.yaml"))

	require.NoError(t, os.WriteFile(dest, []byte("provider report"), 0600))
	assert.Contains(t, assertDownloadCommand(t, dir, "download", "ET-0001"), "skipped - verified")
	assert.Equal(t, 2, f.requests("/file/1"))
	assert.Contains(t, assertDownloadCommand(t, dir, "verify-downloads"), "checksums verified")

	require.NoError(t, os.WriteFile(dest, []byte("local edit"), 0600))
	assertConflict()
	assert.Equal(t, 2, f.requests("/file/1"))
	assertArchiveContent(t, archive, "report.pdf", "local edit")
	out, err := evidenceDownloadCommand(t, dir, "verify-downloads").CombinedOutput()
	require.Error(t, err)
	assert.Contains(t, string(out), "changed: report.pdf")
	assertDownloadCommand(t, dir, "download", "ET-0001", "--force")
	assertArchiveContent(t, archive, "report.pdf", "provider report")
	assert.Equal(t, 3, f.requests("/file/1"))
}

func TestEvidenceDownload_ContainsProviderFilenamesAndReservesMetadata(t *testing.T) {
	f, dir := newDownloadFixture(t)
	f.addFile(1, "../../../../../outside.txt", "traversal basename")
	f.addFile(2, ".submission", "dotfile")
	f.addFile(3, "submission.yaml", "metadata basename")
	f.addFile(4, "report.pdf.provenance.json", "provenance basename")
	f.addFile(5, "report.pdf", "genuine report")
	f.addFile(6, "history.yaml", "history basename")
	f.addFile(7, "validation.yaml", "validation basename")
	f.addFile(8, "submissions", "batch directory basename")
	f.addFile(9, "provenance.yaml", "collection provenance basename")
	assertDownloadCommand(t, dir, "download", "ET-0001")
	archive := evidenceArchive(t, dir)
	assertArchiveContent(t, archive, "outside.txt", "traversal basename")
	assert.NoFileExists(t, filepath.Join(dir, "outside.txt"))
	assert.DirExists(t, filepath.Join(archive, ".submission"))
	assert.FileExists(t, filepath.Join(archive, ".submission", "submission.yaml"))
	for id, content := range map[int]string{2: "dotfile", 3: "metadata basename", 4: "provenance basename", 6: "history basename", 7: "validation basename", 8: "batch directory basename", 9: "collection provenance basename"} {
		assertArchiveContent(t, archive, fmt.Sprintf("attachment_%d", id), content)
	}
	sidecar, err := os.ReadFile(filepath.Join(archive, "report.pdf.provenance.json"))
	require.NoError(t, err)
	assert.Contains(t, string(sidecar), `"submission_id": 5`)
	assertDownloadCommand(t, dir, "verify-downloads")
}

func TestEvidenceDownload_RetriesFailedURLAndRejectsShortContent(t *testing.T) {
	f, dir := newDownloadFixture(t)
	f.addURL(1, "/a/doc.html")
	f.addFile(2, "short.pdf", "")
	f.mu.Lock()
	f.paths["/file/2"] = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "30")
		_, _ = fmt.Fprint(w, "short body")
	}
	f.mu.Unlock()
	out, err := evidenceDownloadCommand(t, dir, "download", "ET-0001").CombinedOutput()
	require.Error(t, err)
	assert.Contains(t, string(out), "unexpected EOF")
	archive := evidenceArchive(t, dir)
	assert.NoFileExists(t, filepath.Join(archive, "short.pdf"))
	assert.NoFileExists(t, filepath.Join(archive, "doc.html"))
	note, err := os.ReadFile(filepath.Join(archive, "url_reference_1.txt"))
	require.NoError(t, err)
	assert.Contains(t, string(note), "404")

	f.setBody("/a/doc.html", "fetched document")
	f.setBody("/file/2", "complete body")
	assertDownloadCommand(t, dir, "download", "ET-0001")
	assertArchiveContent(t, archive, "doc.html", "fetched document")
	assertArchiveContent(t, archive, "short.pdf", "complete body")
	assert.Equal(t, 2, f.requests("/a/doc.html"))
	assertDownloadCommand(t, dir, "verify-downloads")
}

func TestEvidenceDownload_ListSelectorsUseProviderAndLeaveArchiveUntouched(t *testing.T) {
	f, dir := newDownloadFixture(t)
	f.addFile(1, "report.pdf", "report")
	f.addURL(2, "/a/doc.html")
	f.mu.Lock()
	f.items[1].Collected = "2025-10-01"
	f.mu.Unlock()
	out := assertDownloadCommand(t, dir, "download", "--list-only", "--category", "quarterly", "--window", "2025-Q3")
	assert.Contains(t, out, "1 files, 0 URLs, 0 text")
	out = assertDownloadCommand(t, dir, "download", "--list-only", "--search", "review", "--start-date", "2025-10-01")
	assert.Contains(t, out, "0 files, 1 URLs, 0 text")
	out = assertDownloadCommand(t, dir, "download", "--list-only", "--all", "--start-date", "2025-08-01", "--end-date", "2025-08-01")
	assert.Contains(t, out, "1 files, 0 URLs, 0 text")
	assert.Empty(t, assertDownloadCommand(t, dir, "download", "ET-0001", "--list-only", "--output", "quiet"))
	assert.NoDirExists(t, filepath.Join(dir, "data", "evidence"))
	assert.Zero(t, f.requests("/file/1"))
	hits := f.requests("/api/org_evidence_attachment/")
	for _, args := range [][]string{{"--category", "unknown"}, {"--search", "absent"}, {}, {"ET-9999"}} {
		out, err := evidenceDownloadCommand(t, dir, append([]string{"download"}, args...)...).CombinedOutput()
		require.Error(t, err, "%v: %s", args, out)
	}
	assert.Equal(t, hits, f.requests("/api/org_evidence_attachment/"))
}

func TestEvidenceDownload_RepairsLegacyDuplicateRecordsWithStableNames(t *testing.T) {
	f, dir := newDownloadFixture(t)
	f.addFile(1, "report.pdf", "first report")
	f.addFile(2, "report.pdf", "second report")
	relative := filepath.Join("evidence", "ET-0001", "2025-Q3", "archive")
	archive := filepath.Join(dir, "data", relative)
	require.NoError(t, os.MkdirAll(filepath.Join(archive, ".submission"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(archive, "report.pdf"), []byte("first report"), 0600))
	legacy := models.EvidenceSubmission{TaskRef: "ET-0001", Window: "2025-Q3", Status: "retrieved", SubmittedBy: "tugboat"}
	for _, id := range []string{"1", "2"} {
		legacy.RetrievedArtifacts = append(legacy.RetrievedArtifacts, models.RetrievedArtifact{
			AttachmentID: id, Filename: "report.pdf", RelativePath: filepath.Join(relative, "report.pdf"),
			SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("first report"))),
		})
	}
	data, err := yaml.Marshal(legacy)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(archive, ".submission", "submission.yaml"), data, 0600))
	out, err := evidenceDownloadCommand(t, dir, "verify-downloads").CombinedOutput()
	require.Error(t, err)
	assert.Contains(t, string(out), "duplicate recorded path: report.pdf")

	assertDownloadCommand(t, dir, "download", "ET-0001")
	assertArchiveContent(t, archive, "report.pdf", "first report")
	assertArchiveContent(t, archive, "report_2.pdf", "second report")
	assert.Zero(t, f.requests("/file/1"))
	assert.Equal(t, 1, f.requests("/file/2"))
	assertDownloadCommand(t, dir, "verify-downloads")
}

func TestEvidenceDownload_ProviderReceivesCurrentObservationPeriod(t *testing.T) {
	f, dir := newDownloadFixture(t)
	f.addFile(1, "current.pdf", "current")
	f.mu.Lock()
	f.items[0].Collected = "2026-08-01"
	f.mu.Unlock()
	// One day more than the range: the service compares times, so the last day
	// asked for would be cut short.
	tomorrow := time.Now().UTC().AddDate(0, 0, 1).Format(time.DateOnly)
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"--window", "2026-Q3"}, "2026-07-01,2026-10-01"},
		{[]string{"--start-date", "2026-01-01", "--end-date", "2026-12-31"}, "2026-01-01,2027-01-01"},
		{[]string{"--end-date", "2026-09-30"}, "2013-01-01,2026-10-01"},
		{[]string{"--start-date", "2026-01-01"}, "2026-01-01," + tomorrow},
		{nil, "2013-01-01," + tomorrow},
	}
	for _, tt := range tests {
		out := assertDownloadCommand(t, dir, append([]string{"download", "ET-0001", "--list-only"}, tt.args...)...)
		assert.Contains(t, out, "current.pdf")
		f.mu.Lock()
		got := f.periods[len(f.periods)-1]
		f.mu.Unlock()
		assert.Equal(t, tt.want, got)
	}
}

func TestEvidenceVerifyDownloads_ChecksEveryArchiveAndReportsUnverifiedFiles(t *testing.T) {
	f, dir := newDownloadFixture(t)
	f.addFile(1, "first.pdf", "first")
	assertDownloadCommand(t, dir, "download", "ET-0001")
	base := filepath.Join(dir, "data", "evidence")
	other := filepath.Join(base, "ZZZ_ET-0001_328001", "2025-Q3", "archive")
	require.NoError(t, os.MkdirAll(filepath.Join(other, ".submission"), 0700))
	for _, item := range []struct{ name, body string }{
		{"changed.pdf", "edited"}, {"orphan.pdf", "unrecorded"},
	} {
		require.NoError(t, os.WriteFile(filepath.Join(other, item.name), []byte(item.body), 0600))
	}
	makeRecord := func(name string) models.RetrievedArtifact {
		path, err := filepath.Rel(filepath.Join(dir, "data"), filepath.Join(other, name))
		require.NoError(t, err)
		return models.RetrievedArtifact{Filename: name, RelativePath: path, SHA256: "original"}
	}
	meta := models.EvidenceSubmission{TaskRef: "ET-0001", Window: "2025-Q3", RetrievedArtifacts: []models.RetrievedArtifact{makeRecord("changed.pdf"), makeRecord("missing.pdf")}}
	body, err := yaml.Marshal(meta)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(other, ".submission", "submission.yaml"), body, 0600))
	unindexed := filepath.Join(filepath.Dir(filepath.Dir(other)), "2025-Q4", "archive")
	require.NoError(t, os.MkdirAll(unindexed, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(unindexed, "no-metadata.pdf"), []byte("orphan"), 0600))
	link := filepath.Join(filepath.Dir(filepath.Dir(other)), "2025-Q2")
	require.NoError(t, os.Symlink(t.TempDir(), link))
	out, err := evidenceDownloadCommand(t, dir, "verify-downloads", "328001").CombinedOutput()
	require.Error(t, err, "%s", out)
	for _, want := range []string{"changed: changed.pdf", "missing: missing.pdf", "orphan.pdf", "no-metadata.pdf", "grctool does not follow links inside the evidence folder", "2025-Q2"} {
		assert.Contains(t, string(out), want)
	}
	assert.NotContains(t, string(out), "checksums verified")
}

func TestEvidenceVerifyDownloads_NoFilesChecked(t *testing.T) {
	_, dir := newDownloadFixture(t)
	out := assertDownloadCommand(t, dir, "verify-downloads")
	assert.Contains(t, out, "No retrieved evidence files checked")
	assert.NotContains(t, out, "verified")
}

func TestEvidenceDownload_URLFailureReferenceIsReplacedThenRemoved(t *testing.T) {
	f, dir := newDownloadFixture(t)
	f.addURL(1, "/a/doc.html")
	assertFailure := func(want string) string {
		t.Helper()
		out, err := evidenceDownloadCommand(t, dir, "download", "ET-0001").CombinedOutput()
		assert.Error(t, err, "%s", out)
		assert.Contains(t, string(out), "URL document is missing")
		assert.Contains(t, string(out), want)
		assert.NotContains(t, string(out), "URL content downloaded:")
		archive := evidenceArchive(t, dir)
		data, err := os.ReadFile(filepath.Join(archive, "url_reference_1.txt"))
		require.NoError(t, err)
		assert.Contains(t, string(data), "Document missing")
		assert.Contains(t, string(data), want)
		return string(out) + string(data)
	}
	assertFailure("404")
	f.mu.Lock()
	f.paths["/a/doc.html"] = func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "retry later", http.StatusServiceUnavailable)
	}
	f.mu.Unlock()
	assertFailure("503")
	f.mu.Lock()
	f.paths["/a/doc.html"] = func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:1/file?X-Amz-Signature=fixture-secret", http.StatusFound)
	}
	f.mu.Unlock()
	assert.NotContains(t, assertFailure("connection refused"), "fixture-secret")
	f.mu.Lock()
	f.paths["/a/doc.html"] = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "http://%zz/private?X-Amz-Signature=fixture-secret")
		w.WriteHeader(http.StatusFound)
	}
	f.mu.Unlock()
	assert.NotContains(t, assertFailure("redirect failed"), "fixture-secret")
	f.setBody("/a/doc.html", "recovered")
	assertDownloadCommand(t, dir, "download", "ET-0001")
	archive := evidenceArchive(t, dir)
	assert.NoFileExists(t, filepath.Join(archive, "url_reference_1.txt"))
	assertArchiveContent(t, archive, "doc.html", "recovered")
	assertDownloadCommand(t, dir, "verify-downloads")
}

func TestEvidenceDownload_AcceptsEvidenceRootLinkAndRefusesExternalWindow(t *testing.T) {
	f, dir := newDownloadFixture(t)
	f.addFile(1, "report.pdf", "report")
	shared := t.TempDir()
	root := filepath.Join(dir, "data", "evidence")
	require.NoError(t, os.Symlink(shared, root))
	assertDownloadCommand(t, dir, "download", "ET-0001")
	archive := evidenceArchive(t, dir)
	resolved, err := filepath.EvalSymlinks(archive)
	require.NoError(t, err)
	actualShared, err := filepath.EvalSymlinks(shared)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(resolved, actualShared+string(filepath.Separator)))
	assertDownloadCommand(t, dir, "verify-downloads", "328001")
	external := t.TempDir()
	f.mu.Lock()
	f.items[0].Collected = "2025-05-01"
	f.mu.Unlock()
	taskDir := filepath.Dir(filepath.Dir(archive))
	link := filepath.Join(taskDir, "2025-Q2")
	require.NoError(t, os.Symlink(external, link))
	out, err := evidenceDownloadCommand(t, dir, "download", "ET-0001", "--window", "2025-Q2").CombinedOutput()
	require.Error(t, err, "%s", out)
	assert.Contains(t, string(out), "grctool does not follow links inside the evidence folder")
	assert.Contains(t, string(out), link)
	assert.NoDirExists(t, filepath.Join(external, "archive"))

	require.NoError(t, os.Remove(link))
	internal := filepath.Join(shared, "inside")
	require.NoError(t, os.Mkdir(internal, 0700))
	require.NoError(t, os.Symlink(internal, link))
	out, err = evidenceDownloadCommand(t, dir, "download", "ET-0001", "--window", "2025-Q2").CombinedOutput()
	require.Error(t, err, "%s", out)
	assert.Contains(t, string(out), "grctool does not follow links inside the evidence folder")
	assert.Contains(t, string(out), link)
	assert.NoDirExists(t, filepath.Join(internal, "archive"))
}

func TestEvidenceDownload_AdoptsLegacyTextAndKeepsUploadTimestampEmpty(t *testing.T) {
	f, dir := newDownloadFixture(t)
	f.mu.Lock()
	f.items = append(f.items,
		tugboat.EvidenceAttachment{ID: 8, Type: "file", Collected: "2025-08-01", Notes: "a note"},
		tugboat.EvidenceAttachment{ID: 9, Type: "file", Collected: "2025-08-01", Notes: "other note", IntegrationType: "hubspot", IntegrationSubtype: "training", Owner: &tugboat.OrganizationMember{DisplayName: "Pat"}},
	)
	f.mu.Unlock()
	archive := filepath.Join(dir, "data", "evidence", "ET-0001", "2025-Q3", "archive")
	require.NoError(t, os.MkdirAll(archive, 0700))
	legacy := map[string]string{
		"submission_8.md": "# Evidence Submission\n\n**Collected:** 2025-08-01\n\n---\n\n## Notes\n\na note\n\n---\n\n*Submission ID: 8*\n",
		"submission_9.md": "# Evidence Submission\n\n**Submitted by:** Pat\n**Collected:** 2025-08-01\n**Source:** hubspot (training)\n\n---\n\n## Notes\n\nother note\n\n---\n\n*Submission ID: 9*\n",
	}
	for name, body := range legacy {
		require.NoError(t, os.WriteFile(filepath.Join(archive, name), []byte(body), 0600))
	}
	out := assertDownloadCommand(t, dir, "download", "ET-0001")
	assert.Contains(t, out, "Files skipped (existing): 2")
	for name, body := range legacy {
		assertArchiveContent(t, archive, name, body)
	}
	body, err := os.ReadFile(filepath.Join(archive, ".submission", "submission.yaml"))
	require.NoError(t, err)
	var submission models.EvidenceSubmission
	require.NoError(t, yaml.Unmarshal(body, &submission))
	assert.Nil(t, submission.SubmittedAt)
	assertDownloadCommand(t, dir, "verify-downloads")
}

func TestEvidenceDownload_LongFilenameAllowsProvenance(t *testing.T) {
	f, dir := newDownloadFixture(t)
	name := strings.Repeat("a", 244) + ".pdf"
	f.addFile(1, name, "one")
	f.addFile(2, name, "two")
	assertDownloadCommand(t, dir, "download", "ET-0001")
	archive := evidenceArchive(t, dir)
	assertArchiveContent(t, archive, name, "one")
	sidecars, err := filepath.Glob(filepath.Join(archive, "*.provenance.json"))
	require.NoError(t, err)
	require.Len(t, sidecars, 2)
	assertDownloadCommand(t, dir, "verify-downloads")
}

func TestEvidenceDownload_ChangedURLPreservesPreviouslyRetrievedVersion(t *testing.T) {
	f, dir := newDownloadFixture(t)
	f.addURL(1, "/a/doc.html")
	f.setBody("/a/doc.html", "original")
	assertDownloadCommand(t, dir, "download", "ET-0001")
	f.mu.Lock()
	f.items[0].URL = f.server.URL + "/b/doc.html"
	f.mu.Unlock()
	f.setBody("/b/doc.html", "updated")
	assertDownloadCommand(t, dir, "download", "ET-0001")
	archive := evidenceArchive(t, dir)
	assertArchiveContent(t, archive, "doc.html", "original")
	assertArchiveContent(t, archive, "doc_1.html", "updated")
	assertDownloadCommand(t, dir, "verify-downloads")
}

func TestEvidenceDownload_RetrievalDoesNotClaimSubmission(t *testing.T) {
	f, dir := newDownloadFixture(t)
	f.addFile(1, "report.pdf", "report")
	assertDownloadCommand(t, dir, "download", "ET-0001")
	archive := evidenceArchive(t, dir)
	metaPath := filepath.Join(archive, ".submission", "submission.yaml")
	body, err := os.ReadFile(metaPath)
	require.NoError(t, err)
	var meta models.EvidenceSubmission
	require.NoError(t, yaml.Unmarshal(body, &meta))
	assert.Nil(t, meta.SubmittedAt)
	// Earlier releases wrote a retrieval time into the upload timestamp.
	stale := time.Now().UTC()
	meta.SubmittedAt = &stale
	body, err = yaml.Marshal(meta)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(metaPath, body, 0600))

	status := exec.Command(ensureBinaryExists(t), "--config", filepath.Join(dir, ".grctool.yaml"), "status", "task", "ET-0001")
	status.Dir, status.Env = dir, isolatedHome(dir)
	out, err := status.CombinedOutput()
	require.NoError(t, err, "%s", out)
	assert.Contains(t, string(out), "Submitted: N/A")
}

func TestEvidenceVerifyDownloads_IgnoresFinderFilesAndWorkingLinks(t *testing.T) {
	f, dir := newDownloadFixture(t)
	f.addFile(1, "report.pdf", "report")
	assertDownloadCommand(t, dir, "download", "ET-0001")
	archive := evidenceArchive(t, dir)
	for _, name := range []string{".DS_Store", "._report.pdf", "._.submission"} {
		require.NoError(t, os.WriteFile(filepath.Join(archive, name), []byte("Finder metadata"), 0600))
	}
	require.NoError(t, os.Symlink(t.TempDir(), filepath.Join(filepath.Dir(archive), "working-link")))
	out := assertDownloadCommand(t, dir, "verify-downloads", "ET-0001")
	assert.Contains(t, out, "checksums verified")
}

func TestEvidenceVerifyDownloads_RejectsUnknownTask(t *testing.T) {
	_, dir := newDownloadFixture(t)
	out, err := evidenceDownloadCommand(t, dir, "verify-downloads", "ET-9999").CombinedOutput()
	require.Error(t, err, "%s", out)
	assert.Contains(t, string(out), "unknown evidence task")
}

func TestEvidenceDownload_LeavesForeignAndLiveStages(t *testing.T) {
	f, dir := newDownloadFixture(t)
	f.addFile(1, "report.pdf", "partialfinished")
	archive := filepath.Join(dir, "data", "evidence", "ET-0001", "2025-Q3", "archive")
	require.NoError(t, os.MkdirAll(filepath.Join(archive, ".retrieval-notes"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(archive, ".retrieval-notes", "notes.txt"), []byte("keep"), 0600))
	release := make(chan struct{})
	var unlock sync.Once
	t.Cleanup(func() { unlock.Do(func() { close(release) }) })
	var arrivals atomic.Int32
	f.mu.Lock()
	f.paths["/file/1"] = func(w http.ResponseWriter, r *http.Request) {
		if arrivals.Add(1) == 1 {
			w.Header().Set("Content-Length", "15")
			_, _ = fmt.Fprint(w, "partial")
			w.(http.Flusher).Flush()
			select {
			case <-release:
			case <-r.Context().Done():
			}
			_, _ = fmt.Fprint(w, "finished")
			return
		}
		_, _ = fmt.Fprint(w, "partialfinished")
	}
	f.mu.Unlock()
	command := evidenceDownloadCommand(t, dir, "download", "ET-0001")
	require.NoError(t, command.Start())
	t.Cleanup(func() { _ = command.Process.Kill(); _ = command.Wait() })
	var live string
	require.Eventually(t, func() bool {
		stages, _ := filepath.Glob(filepath.Join(archive, fmt.Sprintf(".retrieval-%d-*", command.Process.Pid), "content"))
		if len(stages) == 1 {
			live = stages[0]
			return true
		}
		legacy, _ := filepath.Glob(filepath.Join(archive, fmt.Sprintf(".retrieval-%d-file-*", command.Process.Pid)))
		if len(legacy) == 1 {
			live = legacy[0]
			return true
		}
		return false
	}, 6*time.Second, 20*time.Millisecond)
	assertDownloadCommand(t, dir, "download", "ET-0001")
	assert.FileExists(t, live, "another retrieval must leave a live stage in place")
	assertArchiveContent(t, filepath.Join(archive, ".retrieval-notes"), "notes.txt", "keep")
	unlock.Do(func() { close(release) })
	require.NoError(t, command.Wait())
}
