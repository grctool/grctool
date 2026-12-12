// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/grctool/grctool/internal/models"
	"github.com/grctool/grctool/internal/naming"
	"gopkg.in/yaml.v3"
)

// Which folders hold a task's window is decided by internal/naming. Submission
// reads all of them and writes to the one new evidence goes to.

func (us *Storage) evidenceRoot() string {
	return filepath.Join(us.localDataStore.GetBaseDir(), "evidence")
}

// CheckTaskFolders fails when a folder might be the task's but cannot be told,
// or when the folder new records would go to cannot be used. Nothing is sent or
// written for a task that fails it.
func (us *Storage) CheckTaskFolders(taskRef, window string) error {
	folders, err := naming.ReadFolders(us.evidenceRoot())
	if err != nil {
		return err
	}
	var unclear []error
	for _, folder := range folders.Unclear(taskRef) {
		unclear = append(unclear, errors.New(folder.String()))
	}
	if len(unclear) > 0 {
		return errors.Join(unclear...)
	}
	if window == "" {
		return nil
	}
	_, err = naming.EvidenceWindowDir(us.evidenceRoot(), taskRef, window)
	return err
}

// windowDirs returns the directories of a task's window: the one new files and
// records go to, then every other one that exists.
func (us *Storage) windowDirs(taskRef, window string) []string {
	primary := us.getEvidenceWindowDir(taskRef, window)
	dirs := []string{primary}
	// A root that cannot be read leaves the primary, whose reading then fails.
	folders, _ := naming.ReadFolders(us.evidenceRoot())
	for _, dir := range folders.WindowDirs(taskRef, window) {
		if info, err := os.Stat(dir); err == nil && info.IsDir() && dir != primary {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

// archiveWindowDir returns the window directory retrieval records are kept in:
// one that already has them, so that they are not split, else the primary.
func (us *Storage) archiveWindowDir(taskRef, window string) string {
	dirs := us.windowDirs(taskRef, window)
	for _, record := range []string{
		filepath.Join(naming.SubfolderArchive, submissionMetadataDir, submissionFilename),
		naming.SubfolderArchive,
	} {
		// Older folders come after the primary; they win, as they did before.
		for i := len(dirs) - 1; i >= 0; i-- {
			if _, err := os.Lstat(filepath.Join(dirs[i], record)); err == nil {
				return dirs[i]
			}
		}
	}
	return dirs[0]
}

// loadMergedSubmission reads the submission records of every folder of a window.
// The newest is the current one; what the others record as accepted or uncertain
// still counts, so nothing is sent again because its record stayed behind.
func (us *Storage) loadMergedSubmission(taskRef, window string) (*models.EvidenceSubmission, error) {
	var found []*models.EvidenceSubmission
	var missing error
	for _, dir := range us.windowDirs(taskRef, window) {
		submission, err := loadSubmissionSnapshot(dir)
		if errors.Is(err, os.ErrNotExist) {
			if missing == nil {
				missing = err
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		found = append(found, submission)
	}
	if len(found) == 0 {
		return nil, missing
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].CreatedAt.After(found[j].CreatedAt) })
	current := found[0]
	type key struct{ name, sum string }
	files := map[key]bool{}
	for _, file := range current.EvidenceFiles {
		files[key{file.Filename, file.ChecksumSHA256}] = true
	}
	// An outcome belongs to the bytes and the address, not to the name alone.
	type outcome struct{ name, sum, destination, status string }
	outcomeOf := func(upload models.EvidenceUpload) outcome {
		return outcome{upload.Filename, upload.SHA256, upload.Destination, upload.Status}
	}
	uploads := map[outcome]bool{}
	for _, upload := range current.Uploads {
		uploads[outcomeOf(upload)] = true
	}
	for _, older := range found[1:] {
		for _, file := range older.EvidenceFiles {
			if file.AcceptedAt == nil {
				if older.Status == "draft" || older.Status == "submission_failed" || older.Status == "retrieved" {
					continue
				}
				file.AcceptedAt = older.SubmittedAt
			}
			if k := (key{file.Filename, file.ChecksumSHA256}); !files[k] {
				files[k] = true
				current.EvidenceFiles = append(current.EvidenceFiles, file)
			}
		}
		for _, upload := range older.Uploads {
			if (upload.Status == "unknown" || upload.Status == "accepted") && !uploads[outcomeOf(upload)] {
				current.Uploads = append(current.Uploads, upload)
			}
		}
	}
	return current, nil
}

// AcceptedCopy finds where the accepted bytes recorded for a file are now. A
// recorded path goes stale when its folder is moved.
func (us *Storage) AcceptedCopy(taskRef, window string, record models.EvidenceFileRef) (string, bool) {
	matches := func(path string) bool {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return false
		}
		sum, err := us.CalculateFileChecksum(path)
		return err == nil && sum == record.ChecksumSHA256
	}
	if path := filepath.Join(us.dataDir, record.RelativePath); matches(path) {
		return path, true
	}
	archived, err := us.GetEvidenceFilesFromSubfolder(taskRef, window, naming.SubfolderSubmitted)
	if err != nil {
		return "", false
	}
	for _, file := range archived {
		if file.Filename == record.Filename && file.ChecksumSHA256 == record.ChecksumSHA256 {
			return filepath.Join(us.dataDir, file.RelativePath), true
		}
	}
	return "", false
}

// evidenceFiles lists the evidence of one state from every folder of a window.
// The name of an archived upload is the one it was sent under.
func (us *Storage) evidenceFiles(taskRef, window, state string, hash bool) ([]models.EvidenceFileRef, error) {
	found, err := naming.TaskWindowFiles(us.evidenceRoot(), taskRef, window)
	if err != nil {
		return nil, err
	}
	files := []models.EvidenceFileRef{}
	for _, file := range found {
		if file.State != state {
			continue
		}
		if file.Err != nil {
			// What would be sent must be readable; a record of the past need not be.
			if state == naming.StateCurrent {
				return nil, file.Err
			}
			continue
		}
		var checksum string
		if hash || state != naming.StateCurrent {
			checksum, _ = us.CalculateFileChecksum(file.Path)
		}
		relative, err := filepath.Rel(us.localDataStore.GetBaseDir(), file.Path)
		if err != nil {
			relative = file.Path
		}
		name := naming.OriginalName(file, checksum)
		if state == naming.StateArchive {
			name = strings.TrimPrefix(name, naming.SubfolderArchive+"/")
		}
		files = append(files, models.EvidenceFileRef{
			Filename: name, RelativePath: relative, Title: name,
			SizeBytes: file.Size, ChecksumSHA256: checksum,
		})
	}
	return files, nil
}

// loadHistory reads one history file, nil when there is none.
func loadHistory(path string) (*models.SubmissionHistory, error) {
	data, err := naming.ReadRegularFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var history models.SubmissionHistory
	if err := yaml.Unmarshal(data, &history); err != nil {
		return nil, err
	}
	return &history, nil
}

// RetrievedWindow returns the window a provider's submission was retrieved
// into, from the retrieval records of the task.
func (us *Storage) RetrievedWindow(taskRef, provider, attachmentID string) (string, bool) {
	folders, err := naming.ReadFolders(us.evidenceRoot())
	if err != nil {
		return "", false
	}
	for _, dir := range folders.TaskDirs(taskRef) {
		windows, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, window := range windows {
			record, err := us.LoadSubmissionFromSubfolder(taskRef, window.Name(), naming.SubfolderArchive)
			if err != nil {
				continue
			}
			for _, artifact := range record.RetrievedArtifacts {
				if artifact.AttachmentID == attachmentID && artifact.Provider == provider {
					return window.Name(), true
				}
			}
		}
	}
	return "", false
}
