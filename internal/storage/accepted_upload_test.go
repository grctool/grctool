// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestArchiveAcceptedUpload_RepairsInterruptedExclusiveCopy(t *testing.T) {
	dataDir := t.TempDir()
	store, err := NewStorage(config.StorageConfig{DataDir: dataDir})
	require.NoError(t, err)
	window := filepath.Join("evidence", "ET-0001", "2026-Q3")
	destDir := filepath.Join(dataDir, window, ".submitted")
	require.NoError(t, os.MkdirAll(destDir, 0700))
	working := filepath.Join(window, "a.csv")
	const complete = "accepted version"
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, working), []byte(complete), 0600))
	snapshot, err := store.SnapshotUpload("ET-0001", "2026-Q3", models.EvidenceFileRef{Filename: "a.csv", RelativePath: working})
	require.NoError(t, err)
	snapshot.ArchivePending = true

	dest := filepath.Join(destDir, "a.csv")
	receipt := uploadCopyReceipt(destDir, snapshot.Filename)
	require.NoError(t, os.WriteFile(receipt, []byte(snapshot.ChecksumSHA256), 0600))
	require.NoError(t, os.WriteFile(dest, []byte("accepted"), 0600))
	assert.True(t, IsIncompleteAcceptedUpload(destDir, "a.csv"))
	files, err := store.GetEvidenceFilesFromSubfolder("ET-0001", "2026-Q3", ".submitted")
	require.NoError(t, err)
	assert.Empty(t, files)
	archived, changed, err := store.ArchiveAcceptedUpload("ET-0001", "2026-Q3", snapshot)
	require.NoError(t, err)
	assert.False(t, changed)
	assert.False(t, archived.ArchivePending)
	assert.Equal(t, filepath.Join(window, ".submitted", "a.csv"), archived.RelativePath)
	assert.NoFileExists(t, filepath.Join(dataDir, working))
	assert.NoFileExists(t, receipt)
	actual, err := os.ReadFile(dest)
	require.NoError(t, err)
	assert.Equal(t, complete, string(actual))
	entries, err := os.ReadDir(destDir)
	require.NoError(t, err)
	require.Len(t, entries, 1)
}

func TestCleanUploadCache_PreservesOnlyCopyUntilArchiveDigestMatches(t *testing.T) {
	dataDir := t.TempDir()
	store, err := NewStorage(config.StorageConfig{DataDir: dataDir})
	require.NoError(t, err)
	const task, window = "ET-0001", "2026-Q3"
	windowPath := filepath.Join("evidence", task, window)
	submitted := filepath.Join(windowPath, ".submitted", "a.csv")
	working := filepath.Join(windowPath, "a.csv")
	require.NoError(t, os.MkdirAll(filepath.Join(dataDir, filepath.Dir(submitted)), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, working), []byte("original"), 0600))
	snapshot, err := store.SnapshotUpload(task, window, models.EvidenceFileRef{Filename: "a.csv", RelativePath: working})
	require.NoError(t, err)
	cached := filepath.Join(dataDir, snapshot.RelativePath)
	require.NoError(t, os.Remove(filepath.Join(dataDir, working)))
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, submitted), []byte("changed"), 0600))
	snapshot.RelativePath = submitted
	require.NoError(t, store.SaveSubmission(&models.EvidenceSubmission{
		TaskRef: task, Window: window, Status: "submitted", EvidenceFiles: []models.EvidenceFileRef{snapshot},
	}))
	lease, err := store.LockSubmissionRun(task, window)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, lease.Release()) })
	require.NoError(t, store.CleanUploadCache(task, window))
	assert.FileExists(t, cached, "the recorded archive contains different bytes")
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, submitted), []byte("original"), 0600))
	require.NoError(t, store.CleanUploadCache(task, window))
	assert.NoFileExists(t, cached)
}

func TestSnapshotUploadRejectsUnsafeSourceAndName(t *testing.T) {
	dataDir := t.TempDir()
	store, err := NewStorage(config.StorageConfig{DataDir: dataDir})
	require.NoError(t, err)
	window := filepath.Join("evidence", "ET-0001", "2026-Q1")
	require.NoError(t, os.MkdirAll(filepath.Join(dataDir, window), 0700))
	source := filepath.Join(window, "evidence.txt")
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, source), []byte("right evidence"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, "config.txt"), []byte("private"), 0600))
	_, err = store.SnapshotUpload("ET-0001", "2026-Q1", models.EvidenceFileRef{Filename: "evidence.txt", RelativePath: "config.txt"})
	require.ErrorContains(t, err, "outside its task window")
	_, err = store.SnapshotUpload("ET-0001", "2026-Q1", models.EvidenceFileRef{Filename: "../../escaped.txt", RelativePath: source})
	require.ErrorContains(t, err, "invalid evidence filename")
	outside := filepath.Join(t.TempDir(), "elsewhere.txt")
	require.NoError(t, os.WriteFile(outside, []byte("outside evidence"), 0600))
	if err := os.Symlink(outside, filepath.Join(dataDir, window, "link.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	_, err = store.SnapshotUpload("ET-0001", "2026-Q1", models.EvidenceFileRef{Filename: "link.txt", RelativePath: filepath.Join(window, "link.txt")})
	require.Error(t, err)
}

func TestArchiveAcceptedUploadRefusesExternalSubmittedDirectory(t *testing.T) {
	dir := t.TempDir()
	s, err := NewStorage(config.StorageConfig{DataDir: dir})
	require.NoError(t, err)
	window := filepath.Join("evidence", "ET-0001", "2026-Q1")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, window), 0700))
	file := models.EvidenceFileRef{Filename: "record.csv", RelativePath: filepath.Join(window, "record.csv")}
	require.NoError(t, os.WriteFile(filepath.Join(dir, file.RelativePath), []byte("record"), 0600))
	file, err = s.SnapshotUpload("ET-0001", "2026-Q1", file)
	require.NoError(t, err)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, window, ".submitted")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	_, _, err = s.ArchiveAcceptedUpload("ET-0001", "2026-Q1", file)
	require.Error(t, err)
	require.NoFileExists(t, filepath.Join(outside, file.Filename))
	file.ChecksumSHA256 = "../../outside"
	_, _, err = s.ArchiveAcceptedUpload("ET-0001", "2026-Q1", file)
	require.ErrorContains(t, err, "invalid accepted evidence checksum")
}
