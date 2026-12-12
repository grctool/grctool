// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"crypto/sha256"
	"fmt"
	"io"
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

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/models"
	"github.com/grctool/grctool/internal/storage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestEvidenceSetup_InteractiveURLAndOverwriteConfirmation(t *testing.T) {
	_, dir := newDownloadFixture(t)
	ledger := "task_id,reference,name,framework,status\n328001,ET-0001,Access review,SOC2,active\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "data", "docs", "evidence_task_registry.csv"), []byte(ledger), 0600))
	const prefix = "https://openapi.tugboatlogic.com/api/v0/evidence/collector/"
	for _, tt := range []struct {
		input, id, want string
	}{
		{prefix + "100/\n", "ET-0001", "100"},
		{prefix + "101/\nn\n", "328001", "100"},
		{prefix + "102/\ny\n", "ET-0001", "102"},
	} {
		cmd := evidenceDownloadCommand(t, dir, "setup", tt.id)
		cmd.Stdin = strings.NewReader(tt.input)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		assert.Contains(t, string(out), "Enter collector URL:")
		data, err := os.ReadFile(filepath.Join(dir, ".grctool.yaml"))
		require.NoError(t, err)
		var cfg struct {
			Tugboat struct {
				CollectorURLs map[string]string `yaml:"collector_urls"`
			}
		}
		require.NoError(t, yaml.Unmarshal(data, &cfg))
		assert.Equal(t, prefix+tt.want+"/", cfg.Tugboat.CollectorURLs["ET-0001"])
	}
}

func TestEvidenceSubmit_UsesConfiguredCollectorAndRecordsAuthenticatedUpload(t *testing.T) {
	f, dir := newDownloadFixture(t)
	cfg := filepath.Join(dir, ".grctool.yaml")
	const collector = "/api/v0/evidence/collector/100/"
	body := fmt.Sprintf(`
tugboat:
  base_url: %q
  org_id: "42"
  username: fixture-user
  password: fixture-password
  collector_urls:
    ET-0001: %q
storage:
  data_dir: %q
`, f.server.URL, f.server.URL+collector, filepath.Join(dir, "data"))
	require.NoError(t, os.WriteFile(cfg, []byte(body), 0600))
	window := filepath.Join(dir, "data", "evidence", "ET-0001", "2025-Q3")
	require.NoError(t, os.MkdirAll(window, 0700))
	const evidence = "member,reviewed\nalice,yes\n"
	require.NoError(t, os.WriteFile(filepath.Join(window, "access.csv"), []byte(evidence), 0600))
	f.mu.Lock()
	f.paths[collector] = func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if r.Method != http.MethodPost || !ok || user != "fixture-user" || pass != "fixture-password" || r.Header.Get("X-API-KEY") != "fixture-api-key" {
			http.Error(w, "invalid method or credentials", http.StatusUnauthorized)
			return
		}
		file, header, err := r.FormFile("file")
		if err != nil {
			http.Error(w, "missing multipart file", http.StatusBadRequest)
			return
		}
		defer file.Close()
		data, err := io.ReadAll(file)
		if err != nil || header.Filename != "access.csv" || string(data) != evidence || r.FormValue("collected") == "" {
			http.Error(w, "invalid upload payload", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"success":true,"message":"fixture accepted"}`)
	}
	f.mu.Unlock()

	args := []string{"submit", "ET-0001", "--window", "2025-Q3", "--collected-date", "2025-09-15"}
	withoutKey, err := evidenceDownloadCommand(t, dir, args...).CombinedOutput()
	require.Error(t, err)
	assert.Contains(t, string(withoutKey), "TUGBOAT_API_KEY")
	assert.Zero(t, f.requests(collector))

	cmd := evidenceDownloadCommand(t, dir, args...)
	cmd.Env = append(cmd.Env, "TUGBOAT_API_KEY=fixture-api-key")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	assert.Contains(t, string(out), "Status: submitted")
	assert.Equal(t, 1, f.requests(collector))
	assert.FileExists(t, filepath.Join(window, ".submitted", "access.csv"))
	historyBytes, err := os.ReadFile(filepath.Join(window, ".submission", "history.yaml"))
	require.NoError(t, err)
	var history models.SubmissionHistory
	require.NoError(t, yaml.Unmarshal(historyBytes, &history))
	require.Len(t, history.Entries, 2)
	assert.Equal(t, "submitted", history.Entries[0].Status)
	assert.Equal(t, "submission_failed", history.Entries[1].Status)
	for _, entry := range history.Entries {
		assert.False(t, entry.SubmittedAt.IsZero())
		require.NotNil(t, entry.Response)
	}
}

const reviewCollector = "/api/v0/evidence/collector/101/"

func submissionFixture(t *testing.T, files map[string]string) (*downloadFixture, string, string) {
	t.Helper()
	f, dir := newDownloadFixture(t)
	window := filepath.Join(dir, "data", "evidence", "ET-0001", "2026-Q3")
	require.NoError(t, os.MkdirAll(window, 0700))
	body := fmt.Sprintf(`
tugboat:
  base_url: %q
  org_id: "42"
  username: fixture-user
  password: fixture-password
  collector_urls:
    ET-0001: %q
storage:
  data_dir: %q
`, f.server.URL, f.server.URL+reviewCollector, filepath.Join(dir, "data"))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".grctool.yaml"), []byte(body), 0600))
	for name, content := range files {
		require.NoError(t, os.WriteFile(filepath.Join(window, name), []byte(content), 0600))
	}
	return f, dir, window
}

func submitFixtureCommand(t *testing.T, dir string, flags ...string) *exec.Cmd {
	t.Helper()
	cmd := evidenceDownloadCommand(t, dir, append([]string{"submit", "ET-0001", "--window", "2026-Q3", "--collected-date", "2026-09-15"}, flags...)...)
	cmd.Env = append(cmd.Env, "TUGBOAT_API_KEY=fixture-api-key")
	return cmd
}

func fixtureUploadName(w http.ResponseWriter, r *http.Request) string {
	file, header, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "missing upload", http.StatusBadRequest)
		return ""
	}
	defer file.Close()
	_, _ = io.Copy(io.Discard, file)
	return header.Filename
}

func TestEvidenceSubmit_PartialUploadRetriesOnlyUnacceptedFiles(t *testing.T) {
	f, dir, window := submissionFixture(t, map[string]string{"a.csv": "first", "b.csv": "second"})
	var uploaded []string
	var failing atomic.Bool
	failing.Store(true)
	f.mu.Lock()
	f.paths[reviewCollector] = func(w http.ResponseWriter, r *http.Request) {
		filename := fixtureUploadName(w, r)
		f.mu.Lock()
		uploaded = append(uploaded, filename)
		f.mu.Unlock()
		if filename == "b.csv" && failing.Load() {
			http.Error(w, "try again", http.StatusTooManyRequests)
			return
		}
		_, _ = fmt.Fprint(w, `{"success":true}`)
	}
	f.mu.Unlock()

	out, err := submitFixtureCommand(t, dir).CombinedOutput()
	require.Error(t, err, "%s", out)
	assert.Contains(t, string(out), "Status: partial")
	assert.Contains(t, string(out), "b.csv: failed")
	assert.Contains(t, string(out), "try again")
	assert.FileExists(t, filepath.Join(window, ".submitted", "a.csv"))
	assert.NoFileExists(t, filepath.Join(window, ".submitted", "b.csv"))
	assert.FileExists(t, filepath.Join(window, "b.csv"))
	metaBytes, err := os.ReadFile(filepath.Join(window, ".submission", "submission.yaml"))
	require.NoError(t, err)
	var meta struct {
		EvidenceFiles  []models.EvidenceFileRef  `yaml:"evidence_files"`
		TotalFileCount int                       `yaml:"total_file_count"`
		Uploads        []struct{ Status string } `yaml:"uploads"`
	}
	require.NoError(t, yaml.Unmarshal(metaBytes, &meta))
	require.Len(t, meta.EvidenceFiles, 1)
	assert.Equal(t, "a.csv", meta.EvidenceFiles[0].Filename)
	assert.Equal(t, 1, meta.TotalFileCount)
	require.Len(t, meta.Uploads, 2)
	assert.Equal(t, "accepted", meta.Uploads[0].Status)
	assert.Equal(t, "failed", meta.Uploads[1].Status)

	status := exec.Command(ensureBinaryExists(t), "--config", filepath.Join(dir, ".grctool.yaml"), "status", "task", "ET-0001")
	status.Dir, status.Env = dir, isolatedHome(dir)
	statusOutput, err := status.CombinedOutput()
	require.NoError(t, err, "%s", statusOutput)
	assert.Contains(t, string(statusOutput), "Submit remaining files: grctool evidence submit ET-0001 --window 2026-Q3")

	failing.Store(false)
	out, err = submitFixtureCommand(t, dir).CombinedOutput()
	require.NoError(t, err, "%s", out)
	assert.FileExists(t, filepath.Join(window, ".submitted", "b.csv"))
	f.mu.Lock()
	defer f.mu.Unlock()
	assert.Equal(t, []string{"a.csv", "b.csv", "b.csv"}, uploaded)
}

func TestEvidenceSubmit_UnsupportedFilesStopAllUploadsAndPDFCompanionsStay(t *testing.T) {
	t.Run("unsupported type", func(t *testing.T) {
		f, dir, window := submissionFixture(t, map[string]string{"a.csv": "valid", "iam.yaml": "unsupported"})
		f.setBody(reviewCollector, `{"success":true}`)
		out, err := submitFixtureCommand(t, dir).CombinedOutput()
		require.Error(t, err, "%s", out)
		assert.Contains(t, string(out), "iam.yaml: not_sent")
		assert.Contains(t, string(out), "a.csv: not_sent")
		assert.Zero(t, f.requests(reviewCollector))
		assert.FileExists(t, filepath.Join(window, "iam.yaml"))
		assert.FileExists(t, filepath.Join(window, "a.csv"))
	})
	t.Run("PDF preference", func(t *testing.T) {
		f, dir, window := submissionFixture(t, map[string]string{"report.pdf": "PDF", "report.md": "Markdown companion"})
		f.setBody(reviewCollector, `{"success":true}`)
		out, err := submitFixtureCommand(t, dir).CombinedOutput()
		require.NoError(t, err, "%s", out)
		assert.Contains(t, string(out), "report.md: not_sent (PDF version preferred)")
		assert.Equal(t, 1, f.requests(reviewCollector))
		assert.FileExists(t, filepath.Join(window, "report.md"))
		assert.NoFileExists(t, filepath.Join(window, ".submitted", "report.md"))
		out, err = submitFixtureCommand(t, dir).CombinedOutput()
		require.NoError(t, err, "%s", out)
		assert.Contains(t, string(out), "PDF version preferred")
		assert.Equal(t, 1, f.requests(reviewCollector))
	})
}

func TestEvidenceSubmit_RefusesRedirectsAndApplicationRejections(t *testing.T) {
	for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect, http.StatusOK} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			f, dir, window := submissionFixture(t, map[string]string{"report.csv": "original"})
			var redirected atomic.Int32
			destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				redirected.Add(1)
				_, _ = fmt.Fprint(w, "unexpected request")
			}))
			defer destination.Close()
			f.mu.Lock()
			f.paths[reviewCollector] = func(w http.ResponseWriter, r *http.Request) {
				if status == http.StatusOK {
					_, _ = fmt.Fprint(w, `{"success":false,"message":"application rejected"}`)
					return
				}
				http.Redirect(w, r, destination.URL+"/login", status)
			}
			f.mu.Unlock()
			out, err := submitFixtureCommand(t, dir).CombinedOutput()
			require.Error(t, err, "%s", out)
			if status == http.StatusOK {
				// A success code with a no in the body leaves open what was kept.
				assert.Contains(t, string(out), "report.csv: unknown")
				assert.Contains(t, string(out), "application rejected")
			} else {
				// The collector may have kept the file before redirecting.
				assert.Contains(t, string(out), "report.csv: unknown")
				assert.Contains(t, string(out), "collector redirect")
				out, err = submitFixtureCommand(t, dir).CombinedOutput()
				require.Error(t, err, "%s", out)
				assert.Contains(t, string(out), "--force")
				assert.Equal(t, 1, f.requests(reviewCollector), "sent again without --force")
				forced := submitFixtureCommand(t, dir)
				forced.Args = append(forced.Args, "--force")
				out, err = forced.CombinedOutput()
				require.Error(t, err, "%s", out)
				assert.Equal(t, 2, f.requests(reviewCollector))
			}
			assert.Zero(t, redirected.Load(), "redirect destination received a request")
			assert.FileExists(t, filepath.Join(window, "report.csv"))
			assert.NoFileExists(t, filepath.Join(window, ".submitted", "report.csv"))
		})
	}
}

func TestEvidenceSubmit_LostResponseRequiresForce(t *testing.T) {
	f, dir, window := submissionFixture(t, map[string]string{"report.csv": "original"})
	f.mu.Lock()
	f.paths[reviewCollector] = func(w http.ResponseWriter, r *http.Request) {
		fixtureUploadName(w, r)
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
	}
	f.mu.Unlock()
	for i := 0; i < 2; i++ {
		out, err := submitFixtureCommand(t, dir).CombinedOutput()
		require.Error(t, err, "%s", out)
		assert.Contains(t, string(out), "Status: unknown")
		assert.Contains(t, string(out), "the file may have arrived")
		assert.Contains(t, string(out), "--force")
		assert.FileExists(t, filepath.Join(window, "report.csv"))
	}
	assert.Equal(t, 1, f.requests(reviewCollector))

	f.setBody(reviewCollector, `{"success":true}`)
	out, err := submitFixtureCommand(t, dir, "--force").CombinedOutput()
	require.NoError(t, err, "%s", out)
	assert.Equal(t, 2, f.requests(reviewCollector))
	assert.FileExists(t, filepath.Join(window, ".submitted", "report.csv"))
}

func TestEvidenceSubmit_ConcurrentRunCannotUploadSameWindow(t *testing.T) {
	f, dir, _ := submissionFixture(t, map[string]string{"report.csv": "original"})
	entered, release := make(chan struct{}), make(chan struct{})
	var unlock sync.Once
	var arrivals atomic.Int32
	t.Cleanup(func() { unlock.Do(func() { close(release) }) })
	f.mu.Lock()
	f.paths[reviewCollector] = func(w http.ResponseWriter, r *http.Request) {
		if arrivals.Add(1) == 1 {
			close(entered)
			<-release
		}
		_, _ = fmt.Fprint(w, `{"success":true}`)
	}
	f.mu.Unlock()
	done := make(chan error, 1)
	cmd := submitFixtureCommand(t, dir)
	require.NoError(t, cmd.Start())
	go func() { done <- cmd.Wait() }()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("collector never received the first upload")
	}
	store, err := storage.NewStorage(config.StorageConfig{DataDir: filepath.Join(dir, "data")})
	require.NoError(t, err)
	journal, err := store.LoadSubmission("ET-0001", "2026-Q3")
	require.NoError(t, err, "submission metadata lock must be available during upload")
	assert.Equal(t, "submitting", journal.Status)
	out, err := submitFixtureCommand(t, dir).CombinedOutput()
	require.Error(t, err, "%s", out)
	assert.Contains(t, string(out), "already in progress")
	unlock.Do(func() { close(release) })
	require.NoError(t, <-done)
	assert.Equal(t, 1, f.requests(reviewCollector))
}

func TestEvidenceSubmit_PrintsNarrativeWarningsWithoutBlocking(t *testing.T) {
	f, dir, _ := submissionFixture(t, map[string]string{"report.md": "# Evidence\nTODO\nSource:\n"})
	f.setBody(reviewCollector, `{"success":true}`)
	out, err := submitFixtureCommand(t, dir).CombinedOutput()
	require.NoError(t, err, "%s", out)
	assert.Contains(t, string(out), "Warning: report.md Replace placeholder")
	assert.Contains(t, string(out), "Fill in the Source field")
	assert.Equal(t, 1, f.requests(reviewCollector))
}

func TestEvidenceSetup_PreservesConfigSymlink(t *testing.T) {
	_, dir := newDownloadFixture(t)
	ledger := "task_id,reference,name,framework,status\n328001,ET-0001,Access review,SOC2,active\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "data", "docs", "evidence_task_registry.csv"), []byte(ledger), 0600))
	link, target := filepath.Join(dir, ".grctool.yaml"), filepath.Join(dir, "actual.yaml")
	require.NoError(t, os.Rename(link, target))
	require.NoError(t, os.Symlink(target, link))
	const collector = "https://openapi.tugboatlogic.com/api/v0/evidence/collector/101/"
	assertDownloadCommand(t, dir, "setup", "ET-0001", "--collector-url", collector)
	actual, err := os.Readlink(link)
	require.NoError(t, err)
	assert.Equal(t, target, actual)
	body, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Contains(t, string(body), collector)
}

func captureUpload(t *testing.T, w http.ResponseWriter, r *http.Request) (string, string) {
	t.Helper()
	file, header, err := r.FormFile("file")
	if !assert.NoError(t, err) {
		http.Error(w, "invalid file", 400)
		return "", ""
	}
	defer file.Close()
	body, err := io.ReadAll(file)
	assert.NoError(t, err)
	return header.Filename, string(body)
}

func loadReviewSubmission(t *testing.T, window string) models.EvidenceSubmission {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(window, ".submission", "submission.yaml"))
	require.NoError(t, err)
	var record models.EvidenceSubmission
	require.NoError(t, yaml.Unmarshal(data, &record))
	return record
}

func TestEvidenceSubmit_ArchivesSentSnapshotAndKeepsLocalEdit(t *testing.T) {
	f, dir, window := submissionFixture(t, map[string]string{"a.csv": "a", "b.csv": "version one"})
	var sent []string
	f.mu.Lock()
	f.paths[reviewCollector] = func(w http.ResponseWriter, r *http.Request) {
		name, body := captureUpload(t, w, r)
		f.mu.Lock()
		sent = append(sent, name+"="+body)
		f.mu.Unlock()
		if name == "a.csv" {
			assert.NoError(t, os.WriteFile(filepath.Join(window, "b.csv"), []byte("version two"), 0600))
		}
		_, _ = fmt.Fprint(w, `{"success":true}`)
	}
	f.mu.Unlock()
	out, err := submitFixtureCommand(t, dir).CombinedOutput()
	require.NoError(t, err, "%s", out)
	assert.Contains(t, string(out), "b.csv changed locally")
	assertArchiveContent(t, window, "b.csv", "version two")
	assertArchiveContent(t, filepath.Join(window, ".submitted"), "b.csv", "version one")
	record := loadReviewSubmission(t, window)
	require.Len(t, record.EvidenceFiles, 2)
	assert.Equal(t, fmt.Sprintf("%x", sha256.Sum256([]byte("version one"))), record.EvidenceFiles[1].ChecksumSHA256)
	out, err = submitFixtureCommand(t, dir).CombinedOutput()
	require.NoError(t, err, "%s", out)
	assert.Equal(t, 3, loadReviewSubmission(t, window).TotalFileCount)
	f.mu.Lock()
	assert.Equal(t, []string{"a.csv=a", "b.csv=version one", "b.csv=version two"}, sent)
	f.mu.Unlock()
}

func TestEvidenceSubmit_ArchiveFailureKeepsAcceptanceAndRetryDoesNotPost(t *testing.T) {
	f, dir, window := submissionFixture(t, map[string]string{"a.csv": "accepted"})
	f.setBody(reviewCollector, `{"success":true}`)
	target := filepath.Join(window, ".submitted")
	require.NoError(t, os.WriteFile(target, []byte("obstruction"), 0600))
	out, err := submitFixtureCommand(t, dir).CombinedOutput()
	require.Error(t, err, "%s", out)
	assert.Contains(t, string(out), "archive pending")
	record := loadReviewSubmission(t, window)
	require.Len(t, record.EvidenceFiles, 1)
	assert.Equal(t, "submitted", record.Status)
	assert.FileExists(t, filepath.Join(window, "a.csv"))
	cache := filepath.Join(window, ".submission", "upload-cache")
	assert.FileExists(t, filepath.Join(cache, record.EvidenceFiles[0].ChecksumSHA256, "a.csv"))
	// Recovery must work even when the private snapshot is the only copy.
	require.NoError(t, os.Remove(filepath.Join(window, "a.csv")))
	require.NoError(t, os.Remove(target))
	if secondVolume := os.Getenv("GRCTOOL_TEST_SECOND_VOLUME"); secondVolume != "" {
		destination, err := os.MkdirTemp(secondVolume, "grctool-upload-destination-*")
		require.NoError(t, err)
		t.Cleanup(func() { _ = os.RemoveAll(destination) })
		require.NoError(t, os.Symlink(destination, target))
	}
	out, err = submitFixtureCommand(t, dir).CombinedOutput()
	require.NoError(t, err, "%s", out)
	assert.Contains(t, string(out), "No files sent")
	assert.Equal(t, 1, loadReviewSubmission(t, window).TotalFileCount)
	assert.Equal(t, 1, f.requests(reviewCollector))
	assertArchiveContent(t, target, "a.csv", "accepted")
	assert.NoFileExists(t, filepath.Join(window, "a.csv"))
	assert.NoDirExists(t, cache)
}

func TestEvidenceSubmit_AcceptedFileSkipsThenForceResends(t *testing.T) {
	f, dir, window := submissionFixture(t, map[string]string{"a.csv": "accepted"})
	f.setBody(reviewCollector, `{"success":true}`)
	first, err := submitFixtureCommand(t, dir).CombinedOutput()
	require.NoError(t, err, "%s", first)
	accepted := loadReviewSubmission(t, window).EvidenceFiles[0]
	date := loadReviewSubmission(t, window).SubmittedAt
	require.NotNil(t, date)
	require.NoError(t, os.Rename(filepath.Join(window, ".submitted", "a.csv"), filepath.Join(window, "a.csv")))
	out, err := submitFixtureCommand(t, dir).CombinedOutput()
	require.NoError(t, err, "%s", out)
	assert.Contains(t, string(out), "No files sent")
	assert.Contains(t, string(out), "a.csv: skipped (already accepted "+date.Format(time.RFC3339))
	assert.NotContains(t, string(out), "submitted successfully")
	assert.Equal(t, 1, f.requests(reviewCollector))
	afterSkip := loadReviewSubmission(t, window)
	require.Len(t, afterSkip.EvidenceFiles, 1)
	assert.Equal(t, accepted.ChecksumSHA256, afterSkip.EvidenceFiles[0].ChecksumSHA256)

	out, err = submitFixtureCommand(t, dir, "--force").CombinedOutput()
	require.NoError(t, err, "%s", out)
	assert.Equal(t, 2, f.requests(reviewCollector))
	bytes, err := os.ReadFile(filepath.Join(window, ".submission", "history.yaml"))
	require.NoError(t, err)
	var history models.SubmissionHistory
	require.NoError(t, yaml.Unmarshal(bytes, &history))
	acceptedRuns := 0
	for _, entry := range history.Entries {
		if entry.FileCount == 1 {
			acceptedRuns++
		}
	}
	assert.Equal(t, 2, acceptedRuns)
}

func TestEvidenceSubmit_KilledUploadKeepsJournalAndAcceptedFile(t *testing.T) {
	f, dir, window := submissionFixture(t, map[string]string{"a.csv": "accepted", "b.csv": "possibly accepted"})
	entered := make(chan struct{})
	f.mu.Lock()
	f.paths[reviewCollector] = func(w http.ResponseWriter, r *http.Request) {
		if fixtureUploadName(w, r) == "b.csv" {
			close(entered)
			<-r.Context().Done()
			return
		}
		_, _ = fmt.Fprint(w, `{"success":true}`)
	}
	f.mu.Unlock()
	command := submitFixtureCommand(t, dir)
	require.NoError(t, command.Start())
	t.Cleanup(func() { _ = command.Process.Kill(); _ = command.Wait() })
	select {
	case <-entered:
	case <-time.After(8 * time.Second):
		t.Fatal("collector never received the second upload")
	}
	require.NoError(t, command.Process.Kill())
	require.Error(t, command.Wait())
	f.setBody(reviewCollector, `{"success":true}`)
	out, err := submitFixtureCommand(t, dir).CombinedOutput()
	require.Error(t, err, "%s", out)
	assert.Contains(t, string(out), "the file may have arrived")
	assert.Contains(t, string(out), "another run, possibly on another computer")
	assert.Equal(t, 2, f.requests(reviewCollector))
	current := loadReviewSubmission(t, window)
	require.Len(t, current.EvidenceFiles, 1)
	assert.Equal(t, "a.csv", current.EvidenceFiles[0].Filename)
	assertArchiveContent(t, filepath.Join(window, ".submitted"), "a.csv", "accepted")
	assertArchiveContent(t, window, "b.csv", "possibly accepted")
	cache := filepath.Join(window, ".submission", "upload-cache")
	assert.NoFileExists(t, filepath.Join(cache, current.EvidenceFiles[0].ChecksumSHA256, "a.csv"))
	bDigest := fmt.Sprintf("%x", sha256.Sum256([]byte("possibly accepted")))
	assert.FileExists(t, filepath.Join(cache, bDigest, "b.csv"))

	var retried []string
	f.mu.Lock()
	f.paths[reviewCollector] = func(w http.ResponseWriter, r *http.Request) {
		name := fixtureUploadName(w, r)
		f.mu.Lock()
		retried = append(retried, name)
		f.mu.Unlock()
		_, _ = fmt.Fprint(w, `{"success":true}`)
	}
	f.mu.Unlock()
	out, err = submitFixtureCommand(t, dir, "--force").CombinedOutput()
	require.NoError(t, err, "%s", out)
	assert.Contains(t, string(out), "a.csv: skipped (already accepted")
	f.mu.Lock()
	assert.Equal(t, []string{"b.csv"}, retried)
	f.mu.Unlock()
	assert.Equal(t, 3, f.requests(reviewCollector))
	assert.NoDirExists(t, cache)

}

func TestEvidenceSubmit_PrefersUnchangedPDFOverEditedSource(t *testing.T) {
	f, dir, window := submissionFixture(t, map[string]string{"r.md": "source", "r.pdf": "rendered"})
	f.setBody(reviewCollector, `{"success":true}`)
	out, err := submitFixtureCommand(t, dir).CombinedOutput()
	require.NoError(t, err, "%s", out)
	require.NoError(t, os.WriteFile(filepath.Join(window, "r.md"), []byte("changed source"), 0600))
	out, err = submitFixtureCommand(t, dir).CombinedOutput()
	require.NoError(t, err, "%s", out)
	assert.Contains(t, string(out), "the source changed and the accepted PDF did not")
	assert.Contains(t, string(out), "No files sent")
	assert.Equal(t, 1, f.requests(reviewCollector))
	assert.Equal(t, 1, loadReviewSubmission(t, window).TotalFileCount)
}

func TestEvidenceSubmit_AcceptsUppercaseExtensionAndExplainsUnsupportedFiles(t *testing.T) {
	f, dir, window := submissionFixture(t, map[string]string{"report.PDF": "PDF", "iam.yaml": "unsupported"})
	f.setBody(reviewCollector, `{"success":true}`)
	out, err := submitFixtureCommand(t, dir).CombinedOutput()
	require.Error(t, err, "%s", out)
	assert.Contains(t, string(out), "move it out of the window or convert it")
	assert.NotContains(t, string(out), "report.PDF: file extension")
	require.NoError(t, os.Remove(filepath.Join(window, "iam.yaml")))
	out, err = submitFixtureCommand(t, dir).CombinedOutput()
	require.NoError(t, err, "%s", out)
	assertArchiveContent(t, filepath.Join(window, ".submitted"), "report.PDF", "PDF")
}

func TestEvidenceSubmit_FinderFilesAreIgnoredBySubmitAndStatus(t *testing.T) {
	f, dir, _ := submissionFixture(t, map[string]string{"a.csv": "ready", ".DS_Store": "finder", "._a.csv": "appledouble"})
	f.setBody(reviewCollector, `{"success":true}`)
	status := exec.Command(ensureBinaryExists(t), "--config", filepath.Join(dir, ".grctool.yaml"), "status", "task", "ET-0001")
	status.Dir, status.Env = dir, isolatedHome(dir)
	out, err := status.CombinedOutput()
	require.NoError(t, err, "%s", out)
	assert.NotContains(t, string(out), ".DS_Store")
	assert.NotContains(t, string(out), "._a.csv")
	out, err = submitFixtureCommand(t, dir).CombinedOutput()
	require.NoError(t, err, "%s", out)
	assert.Equal(t, 1, f.requests(reviewCollector))
}

func TestEvidenceSubmit_ArchivesWithoutHardLinks(t *testing.T) {
	f, dir, window := submissionFixture(t, map[string]string{"a.csv": "accepted"})
	f.setBody(reviewCollector, `{"success":true}`)
	source, err := os.Open(filepath.Join(window, "a.csv"))
	require.NoError(t, err)
	defer source.Close()
	before, err := source.Stat()
	require.NoError(t, err)

	target := filepath.Join(window, ".submitted")
	if secondVolume := os.Getenv("GRCTOOL_TEST_SECOND_VOLUME"); secondVolume != "" {
		destination, err := os.MkdirTemp(secondVolume, "grctool-upload-destination-*")
		require.NoError(t, err)
		t.Cleanup(func() { _ = os.RemoveAll(destination) })
		require.NoError(t, os.Symlink(destination, target))
	}
	out, err := submitFixtureCommand(t, dir).CombinedOutput()
	require.NoError(t, err, "%s", out)
	after, err := os.Stat(filepath.Join(target, "a.csv"))
	require.NoError(t, err)
	assert.False(t, os.SameFile(before, after), "the archived file must be an independent copy")
	assertArchiveContent(t, target, "a.csv", "accepted")
	assert.NoFileExists(t, filepath.Join(window, "a.csv"))
}

func TestEvidenceSubmit_ForceSendsOnlyNewFilesInMixedWindow(t *testing.T) {
	f, dir, window := submissionFixture(t, map[string]string{"a.csv": "accepted"})
	f.setBody(reviewCollector, `{"success":true}`)
	out, err := submitFixtureCommand(t, dir).CombinedOutput()
	require.NoError(t, err, "%s", out)

	require.NoError(t, os.WriteFile(filepath.Join(window, "b.csv"), []byte("new"), 0600))
	out, err = submitFixtureCommand(t, dir, "--force").CombinedOutput()
	require.NoError(t, err, "%s", out)
	assert.Contains(t, string(out), "a.csv: skipped (already accepted")
	assert.Contains(t, string(out), "b.csv: accepted")
	assert.Equal(t, 2, f.requests(reviewCollector))
}

// Every setting that submit asks for is named in its help, and leaving any one
// out sends nothing.
func TestEvidenceSubmit_HelpNamesEverySettingAnUploadNeeds(t *testing.T) {
	f, dir := newDownloadFixture(t)
	const collector = "/api/v0/evidence/collector/100/"
	settings := []struct{ name, line string }{
		{"base_url", fmt.Sprintf("base_url: %q", f.server.URL)},
		{"org_id", `org_id: "42"`},
		{"username", "username: fixture-user"},
		{"password", "password: fixture-password"},
		{"collector_urls", fmt.Sprintf("collector_urls: {ET-0001: %q}", f.server.URL+collector)},
		{"TUGBOAT_API_KEY", ""},
	}
	help, err := evidenceDownloadCommand(t, dir, "submit", "--help").CombinedOutput()
	require.NoError(t, err)
	assert.Contains(t, string(help), "only been tested against fake servers")
	window := filepath.Join(dir, "data", "evidence", "ET-0001", "2025-Q3")
	require.NoError(t, os.MkdirAll(window, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(window, "access.csv"), []byte("a,b\n1,2\n"), 0o600))
	f.mu.Lock()
	f.paths[collector] = func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"success":true}`)
	}
	f.mu.Unlock()
	run := func(without string) (string, error) {
		config := "tugboat:\n"
		for _, setting := range settings {
			if setting.name != without && setting.line != "" {
				config += "  " + setting.line + "\n"
			}
		}
		config += fmt.Sprintf("storage:\n  data_dir: %q\n", filepath.Join(dir, "data"))
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".grctool.yaml"), []byte(config), 0o600))
		cmd := evidenceDownloadCommand(t, dir, "submit", "ET-0001", "--window", "2025-Q3", "--collected-date", "2025-09-15")
		if without != "TUGBOAT_API_KEY" {
			cmd.Env = append(cmd.Env, "TUGBOAT_API_KEY=fixture-api-key")
		}
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	names := map[string]string{"collector_urls": "collector URL"}
	for _, setting := range settings {
		assert.Contains(t, string(help), setting.name)
		out, err := run(setting.name)
		require.Error(t, err, "without %s: %s", setting.name, out)
		want := setting.name
		if names[want] != "" {
			want = names[want]
		}
		assert.Contains(t, out, want, "without %s", setting.name)
		assert.Zero(t, f.requests(collector), "without %s nothing is sent", setting.name)
	}
	out, err := run("")
	require.NoError(t, err, out)
	assert.Equal(t, 1, f.requests(collector))
}
