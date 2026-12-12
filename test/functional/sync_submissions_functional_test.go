// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tugboat "github.com/grctool/grctool/internal/tugboat/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every file the fixture task has, wherever it was put.
func evidenceFiles(t *testing.T, dir string) []string {
	t.Helper()
	var files []string
	root := filepath.Join(dir, "data", "evidence")
	if _, err := os.Stat(root); os.IsNotExist(err) {
		return nil
	}
	require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !strings.Contains(path, ".submission") && !strings.HasSuffix(path, ".lock") {
			rel, _ := filepath.Rel(root, path)
			files = append(files, filepath.ToSlash(rel))
		}
		return err
	}))
	return files
}

func (f *downloadFixture) setAttachments(items ...tugboat.EvidenceAttachment) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.items = items
}

func TestSync_SavesSubmittedFilesLikeDownload(t *testing.T) {
	f, dir := syncedWorkspace(t)
	f.addFile(1, "report.csv", "one")
	f.addFile(2, "../../escape.txt", "two")
	f.addFile(3, ".grctool.yaml", "three")
	f.addFile(4, "Report.CSV", "four")
	f.addFile(5, "report.csv", "five")
	f.setBody("/doc", "the linked document")
	f.addURL(6, "/doc")

	out, err := fullSync(t, dir)
	require.NoError(t, err, "%s", out)
	assert.Contains(t, out, "6 saved")
	archive := evidenceArchive(t, dir)
	for name, want := range map[string]string{
		"report.csv": "one", "escape.txt": "two", "attachment_3": "three",
		"Report_4.CSV": "four", "report_5.csv": "five",
	} {
		assertArchiveContent(t, archive, name, want)
	}
	for _, file := range evidenceFiles(t, dir) {
		assert.Contains(t, file, "/2025-Q3/archive/", "nothing outside the window's archive")
	}
	assert.NoFileExists(t, filepath.Join(dir, "data", "evidence", "escape.txt"))
	assertDownloadCommand(t, dir, "verify-downloads", "ET-0001")

	before := evidenceFiles(t, dir)
	downloads := f.requests("/file/1")
	out, err = fullSync(t, dir)
	require.NoError(t, err, "%s", out)
	assert.Contains(t, out, "0 saved, 6 unchanged, 0 not saved")
	assert.Equal(t, downloads, f.requests("/file/1"), "an unchanged file is not downloaded again")
	assert.Equal(t, before, evidenceFiles(t, dir))

	// Withdrawn at the provider: marked, then gone. Nothing is deleted.
	f.mu.Lock()
	f.items[0].Deleted = true
	f.mu.Unlock()
	out, err = fullSync(t, dir)
	require.NoError(t, err, "%s", out)
	assert.Contains(t, out, "withdrawn")
	f.setAttachments()
	out, err = fullSync(t, dir)
	require.NoError(t, err, "%s", out)
	assert.Equal(t, before, evidenceFiles(t, dir))
}

func TestSync_NamesAndCountsWhatItDidNotSave(t *testing.T) {
	f, dir := syncedWorkspace(t)
	f.addFile(1, "good.csv", "good")
	f.addFile(2, "lost.csv", "lost")
	f.addFile(3, "undated.csv", "undated")
	f.addFile(4, "owned.csv", "theirs")
	f.addFile(5, "withdrawn.csv", "no")
	f.mu.Lock()
	delete(f.paths, "/file/2")
	f.items[2].Collected = "2025-13-45"
	f.items[4].Deleted = true
	f.mu.Unlock()
	owned := filepath.Join(dir, "data", "evidence", "ET-0001", "2025-Q3", "archive")
	require.NoError(t, os.MkdirAll(owned, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(owned, "owned.csv"), []byte("mine"), 0o600))

	out, err := fullSync(t, dir)
	require.Error(t, err, "%s", out)
	assert.Contains(t, out, "1 saved, 0 unchanged, 3 not saved")
	for _, name := range []string{"lost.csv", "undated.csv", "owned.csv"} {
		assert.Contains(t, out, name)
	}
	assert.Contains(t, out, "2025-13-45")
	assertArchiveContent(t, owned, "owned.csv", "mine")
	now := time.Now()
	for _, file := range evidenceFiles(t, dir) {
		assert.NotContains(t, file, "undated.csv")
		assert.NotContains(t, file, "withdrawn.csv")
		assert.NotContains(t, file, now.Format("2006")+"-Q", "nothing is filed under the current quarter")
	}

	download, err := evidenceDownloadCommand(t, dir, "download", "ET-0001").CombinedOutput()
	require.Error(t, err, "%s", download)
	assert.Contains(t, string(download), "2025-13-45")
}

func TestSync_AnUndatedSubmissionCanBePlacedByWindow(t *testing.T) {
	f, dir := syncedWorkspace(t)
	f.addFile(1, "good.csv", "good")
	f.addFile(3, "undated.csv", "undated")
	f.mu.Lock()
	f.items[1].Collected = "2025-13-45"
	f.mu.Unlock()

	out, err := fullSync(t, dir)
	require.Error(t, err, "%s", out)
	const hint = "grctool evidence download ET-0001 --window <period, such as 2025-Q3>"
	assert.Contains(t, out, hint)

	download := func(args ...string) string {
		t.Helper()
		out, err := evidenceDownloadCommand(t, dir, append([]string{"download", "ET-0001"}, args...)...).CombinedOutput()
		require.NoError(t, err, "%s", out)
		return string(out)
	}
	download("--window", "2025-Q2")
	placed := filepath.Join(dir, "data", "evidence", "ET-0001", "2025-Q2", "archive")
	assertArchiveContent(t, placed, "undated.csv", "undated")
	assert.NoFileExists(t, filepath.Join(placed, "good.csv"), "a dated file keeps its own period")

	before := evidenceFiles(t, dir)
	out, err = fullSync(t, dir)
	require.NoError(t, err, "%s", out)
	assert.Contains(t, out, "0 not saved")
	download()
	download("--window", "2025-Q1") // it stays where it was put
	assert.Equal(t, before, evidenceFiles(t, dir))
}
