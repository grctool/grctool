// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package storage

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/filelock"
	"github.com/grctool/grctool/internal/models"
	"github.com/grctool/grctool/internal/naming"
	"gopkg.in/yaml.v3"
)

const (
	submissionMetadataDir = ".submission"
	submissionFilename    = "submission.yaml"
	validationFilename    = "validation.yaml"
	historyFilename       = "history.yaml"
	batchStorageDir       = "submissions"
)

// SaveSubmission saves submission metadata for a task window
// For backward compatibility, saves at window level (use SaveSubmissionToSubfolder for new structure)
func (us *Storage) SaveSubmission(submission *models.EvidenceSubmission) error {
	if submission == nil {
		return fmt.Errorf("submission cannot be nil")
	}

	return us.SaveSubmissionToSubfolder(submission, "")
}

// SaveSubmissionToSubfolder saves the current submission snapshot.
func (us *Storage) SaveSubmissionToSubfolder(submission *models.EvidenceSubmission, subfolder string) (resultErr error) {
	if submission == nil {
		return fmt.Errorf("submission cannot be nil")
	}
	lock, err := us.lockSubmissionMetadata(submission.TaskRef, submission.Window, subfolder)
	if err != nil {
		return err
	}
	defer lock.ReleaseInto(&resultErr)
	return saveSubmissionSnapshot(us.getEvidenceSubfolderDir(submission.TaskRef, submission.Window, subfolder), submission)
}

// UpdateArchivedSubmission coordinates changes to archive files and their metadata.
// The callback runs under the metadata lock and must only perform local work.
func (us *Storage) UpdateArchivedSubmission(taskRef, window string, update func(*models.EvidenceSubmission) error) (resultErr error) {
	lock, err := us.lockSubmissionMetadata(taskRef, window, naming.SubfolderArchive)
	if err != nil {
		return err
	}
	defer lock.ReleaseInto(&resultErr)

	dir := us.getEvidenceSubfolderDir(taskRef, window, naming.SubfolderArchive)
	submission, err := loadSubmissionSnapshot(dir)
	if errors.Is(err, os.ErrNotExist) {
		submission = &models.EvidenceSubmission{TaskRef: taskRef, Window: window}
	} else if err != nil {
		return err
	}
	if err := update(submission); err != nil {
		return err
	}
	return saveSubmissionSnapshot(dir, submission)
}

func saveSubmissionSnapshot(dir string, submission *models.EvidenceSubmission) error {
	metadataDir := filepath.Join(dir, submissionMetadataDir)
	if err := os.MkdirAll(metadataDir, 0700); err != nil {
		return fmt.Errorf("create submission directory: %w", err)
	}
	data, err := yaml.Marshal(submission)
	if err != nil {
		return fmt.Errorf("marshal submission: %w", err)
	}
	return publishSubmissionMetadata(filepath.Join(metadataDir, submissionFilename), data)
}

func publishSubmissionMetadata(path string, data []byte) (err error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return fmt.Errorf("stage submission metadata: %w", err)
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	return publishSubmissionMetadataAt(root, filepath.Base(path), data)
}

func publishSubmissionMetadataAt(root *os.Root, path string, data []byte) (err error) {
	mode := os.FileMode(0o600)
	if info, statErr := root.Lstat(path); statErr == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file", filepath.Join(root.Name(), path))
		}
		mode = info.Mode().Perm()
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return fmt.Errorf("inspect %s: %w", filepath.Join(root.Name(), path), statErr)
	}

	name := filepath.Join(filepath.Dir(path), ".submission-"+rand.Text())
	tmp, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("stage submission metadata: %w", err)
	}
	defer func() {
		if removeErr := root.Remove(name); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			err = errors.Join(err, fmt.Errorf("remove staged submission metadata: %w", removeErr))
		}
	}()
	_, writeErr := tmp.Write(data)
	if err := errors.Join(writeErr, tmp.Chmod(mode), tmp.Sync(), tmp.Close()); err != nil {
		return fmt.Errorf("write submission metadata: %w", err)
	}
	if err := root.Rename(name, path); err != nil {
		return fmt.Errorf("publish submission metadata: %w", err)
	}
	return nil
}

// LoadSubmission loads submission metadata for a task window
func (us *Storage) LoadSubmission(taskRef, window string) (*models.EvidenceSubmission, error) {
	return us.LoadSubmissionFromSubfolder(taskRef, window, "")
}

// PeekSubmission is LoadSubmission for a caller that must not write anything, not
// even a lock file. Records are replaced whole, so what it reads is complete.
func (us *Storage) PeekSubmission(taskRef, window string) (*models.EvidenceSubmission, error) {
	return us.loadMergedSubmission(taskRef, window)
}

// LoadSubmissionFromSubfolder loads submission metadata from a window subfolder.
func (us *Storage) LoadSubmissionFromSubfolder(taskRef, window, subfolder string) (_ *models.EvidenceSubmission, resultErr error) {
	lock, err := us.lockSubmissionMetadata(taskRef, window, subfolder)
	if err != nil {
		return nil, err
	}
	defer lock.ReleaseInto(&resultErr)
	if subfolder == "" {
		return us.loadMergedSubmission(taskRef, window)
	}
	return loadSubmissionSnapshot(us.getEvidenceSubfolderDir(taskRef, window, subfolder))
}

func loadSubmissionSnapshot(dir string) (*models.EvidenceSubmission, error) {
	return LoadSubmissionMetadataFile(filepath.Join(dir, submissionMetadataDir, submissionFilename))
}

// LoadSubmissionMetadataFile reads the exact metadata file selected by an archive walk.
func LoadSubmissionMetadataFile(path string) (*models.EvidenceSubmission, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("inspect submission metadata %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("refused non-regular submission metadata %s", path)
	}
	data, err := os.ReadFile(path) // #nosec G304 -- The archive walk selects this exact metadata file, and Lstat verifies it is a regular file.
	if err != nil {
		return nil, fmt.Errorf("read submission metadata %s: %w", path, err)
	}
	var submission models.EvidenceSubmission
	if err := yaml.Unmarshal(data, &submission); err != nil {
		return nil, fmt.Errorf("decode submission metadata %s: %w", path, err)
	}
	return &submission, nil
}

func (us *Storage) lockSubmissionMetadata(taskRef, window, subfolder string) (*filelock.Lock, error) {
	key := sha256.Sum256([]byte(taskRef + "\x00" + window + "\x00" + subfolder))
	lock, err := filelock.Acquire(filepath.Join(us.dataDir, ".locks", "submission-metadata-"+hex.EncodeToString(key[:])+".lock"), filelock.DefaultTimeout)
	if err != nil {
		return nil, fmt.Errorf("lock submission metadata: %w", err)
	}
	return lock, nil
}

// SaveValidationResult saves validation results for a task window
// For backward compatibility, saves at window level (use SaveValidationResultToSubfolder for new structure)
func (us *Storage) SaveValidationResult(taskRef, window string, result *models.ValidationResult) error {
	if result == nil {
		return fmt.Errorf("validation result cannot be nil")
	}

	evidenceDir := us.getEvidenceWindowDir(taskRef, window)
	submissionDir := filepath.Join(evidenceDir, submissionMetadataDir)

	// Create .submission directory if it doesn't exist
	if err := os.MkdirAll(submissionDir, 0700); err != nil {
		return fmt.Errorf("failed to create submission directory: %w", err)
	}

	validationPath := filepath.Join(submissionDir, validationFilename)
	data, err := yaml.Marshal(result)
	if err != nil {
		return fmt.Errorf("failed to marshal validation result: %w", err)
	}

	if err := os.WriteFile(validationPath, data, 0600); err != nil {
		return fmt.Errorf("failed to write validation file: %w", err)
	}

	return nil
}

// SaveValidationResultToSubfolder saves validation results to a specific subfolder (.submitted/archive)
func (us *Storage) SaveValidationResultToSubfolder(taskRef, window string, result *models.ValidationResult, subfolder string) error {
	if result == nil {
		return fmt.Errorf("validation result cannot be nil")
	}

	evidenceDir := us.getEvidenceSubfolderDir(taskRef, window, subfolder)
	validationDir := filepath.Join(evidenceDir, ".validation")

	// Create .validation directory if it doesn't exist
	if err := os.MkdirAll(validationDir, 0700); err != nil {
		return fmt.Errorf("failed to create validation directory: %w", err)
	}

	validationPath := filepath.Join(validationDir, validationFilename)
	data, err := yaml.Marshal(result)
	if err != nil {
		return fmt.Errorf("failed to marshal validation result: %w", err)
	}

	if err := os.WriteFile(validationPath, data, 0600); err != nil {
		return fmt.Errorf("failed to write validation file: %w", err)
	}

	return nil
}

// LoadValidationResult loads validation results for a task window
func (us *Storage) LoadValidationResult(taskRef, window string) (*models.ValidationResult, error) {
	for _, dir := range us.windowDirs(taskRef, window) {
		data, err := naming.ReadRegularFile(filepath.Join(dir, submissionMetadataDir, validationFilename))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("failed to read validation file: %w", err)
		}
		var result models.ValidationResult
		if err := yaml.Unmarshal(data, &result); err != nil {
			return nil, fmt.Errorf("failed to unmarshal validation result: %w", err)
		}
		return &result, nil
	}
	return nil, fmt.Errorf("validation result not found for %s in window %s", taskRef, window)
}

// AddSubmissionHistory adds an entry to the submission history
func (us *Storage) AddSubmissionHistory(taskRef, window string, entry models.SubmissionHistoryEntry) (resultErr error) {
	lockKey := sha256.Sum256([]byte(taskRef + "\x00" + window))
	lock, err := filelock.Acquire(filepath.Join(us.dataDir, ".locks", "submission-history-"+hex.EncodeToString(lockKey[:])+".lock"), filelock.DefaultTimeout)
	if err != nil {
		return fmt.Errorf("lock submission history: %w", err)
	}
	defer lock.ReleaseInto(&resultErr)

	// Load existing history or create new
	history, err := us.LoadSubmissionHistory(taskRef, window)
	if errors.Is(err, os.ErrNotExist) {
		history = &models.SubmissionHistory{TaskRef: taskRef, Window: window}
	} else if err != nil {
		return err
	}

	// A snapshot recovered after interruption may already have an entry.
	if entry.SubmissionID != "" {
		for _, previous := range history.Entries {
			if previous.SubmissionID == entry.SubmissionID {
				return nil
			}
		}
	}
	history.Entries = append(history.Entries, entry)

	// Sort by submitted time (most recent first)
	sort.Slice(history.Entries, func(i, j int) bool {
		return history.Entries[i].SubmittedAt.After(history.Entries[j].SubmittedAt)
	})

	// Save history
	return us.SaveSubmissionHistory(history)
}

// AddSubmissionHistoryToSubfolder adds an entry to the submission history in a specific subfolder
func (us *Storage) AddSubmissionHistoryToSubfolder(taskRef, window string, entry models.SubmissionHistoryEntry, subfolder string) (resultErr error) {
	key := sha256.Sum256([]byte(taskRef + "\x00" + window + "\x00" + subfolder))
	lock, err := filelock.Acquire(filepath.Join(us.dataDir, ".locks", "submission-history-subfolder-"+hex.EncodeToString(key[:])+".lock"), filelock.DefaultTimeout)
	if err != nil {
		return fmt.Errorf("lock submission history: %w", err)
	}
	defer lock.ReleaseInto(&resultErr)
	metadataDir := filepath.Join(us.getEvidenceSubfolderDir(taskRef, window, subfolder), submissionMetadataDir)
	if mkdirErr := os.MkdirAll(metadataDir, 0700); mkdirErr != nil {
		return fmt.Errorf("create submission metadata directory: %w", mkdirErr)
	}
	path := filepath.Join(metadataDir, historyFilename)
	history := &models.SubmissionHistory{TaskRef: taskRef, Window: window}
	if data, readErr := naming.ReadRegularFile(path); readErr == nil {
		if unmarshalErr := yaml.Unmarshal(data, history); unmarshalErr != nil {
			return fmt.Errorf("decode submission history: %w", unmarshalErr)
		}
	} else if !os.IsNotExist(readErr) {
		return fmt.Errorf("read submission history: %w", readErr)
	}
	for _, previous := range history.Entries {
		if previous.SubmissionID == entry.SubmissionID && previous.SubmittedBy == entry.SubmittedBy {
			return nil
		}
	}
	history.Entries = append(history.Entries, entry)
	sort.Slice(history.Entries, func(i, j int) bool { return history.Entries[i].SubmittedAt.After(history.Entries[j].SubmittedAt) })
	data, err := yaml.Marshal(history)
	if err != nil {
		return fmt.Errorf("marshal submission history: %w", err)
	}
	return publishSubmissionMetadata(path, data)
}

// SaveSubmissionHistory saves the complete submission history
// For backward compatibility, saves at window level (use SaveSubmissionHistoryToSubfolder for new structure)
func (us *Storage) SaveSubmissionHistory(history *models.SubmissionHistory) error {
	if history == nil {
		return fmt.Errorf("history cannot be nil")
	}

	evidenceDir := us.getEvidenceWindowDir(history.TaskRef, history.Window)
	submissionDir := filepath.Join(evidenceDir, submissionMetadataDir)

	// Create .submission directory if it doesn't exist
	if err := os.MkdirAll(submissionDir, 0700); err != nil {
		return fmt.Errorf("failed to create submission directory: %w", err)
	}

	historyPath := filepath.Join(submissionDir, historyFilename)
	data, err := yaml.Marshal(history)
	if err != nil {
		return fmt.Errorf("failed to marshal history: %w", err)
	}

	return publishSubmissionMetadata(historyPath, data)
}

// SaveSubmissionHistoryToSubfolder saves submission history to a specific subfolder (ready/submitted)
func (us *Storage) SaveSubmissionHistoryToSubfolder(history *models.SubmissionHistory, subfolder string) error {
	if history == nil {
		return fmt.Errorf("history cannot be nil")
	}

	evidenceDir := us.getEvidenceSubfolderDir(history.TaskRef, history.Window, subfolder)
	submissionDir := filepath.Join(evidenceDir, submissionMetadataDir)

	// Create .submission directory if it doesn't exist
	if err := os.MkdirAll(submissionDir, 0700); err != nil {
		return fmt.Errorf("failed to create submission directory: %w", err)
	}

	historyPath := filepath.Join(submissionDir, historyFilename)
	data, err := yaml.Marshal(history)
	if err != nil {
		return fmt.Errorf("failed to marshal history: %w", err)
	}

	return publishSubmissionMetadata(historyPath, data)
}

// LoadSubmissionHistory loads submission history for a task window, from every
// folder of it.
func (us *Storage) LoadSubmissionHistory(taskRef, window string) (*models.SubmissionHistory, error) {
	var merged *models.SubmissionHistory
	seen := map[[2]string]bool{}
	for _, dir := range us.windowDirs(taskRef, window) {
		history, err := loadHistory(filepath.Join(dir, submissionMetadataDir, historyFilename))
		if err != nil {
			return nil, fmt.Errorf("failed to read history file: %w", err)
		}
		if history == nil {
			continue
		}
		if merged == nil {
			merged = &models.SubmissionHistory{TaskRef: history.TaskRef, Window: history.Window}
		}
		for _, entry := range history.Entries {
			if key := [2]string{entry.SubmissionID, entry.SubmittedBy}; !seen[key] {
				seen[key] = true
				merged.Entries = append(merged.Entries, entry)
			}
		}
	}
	if merged == nil {
		return nil, fmt.Errorf("history not found for %s in window %s: %w", taskRef, window, os.ErrNotExist)
	}
	sort.SliceStable(merged.Entries, func(i, j int) bool {
		return merged.Entries[i].SubmittedAt.After(merged.Entries[j].SubmittedAt)
	})
	return merged, nil
}

// SaveBatch saves a submission batch
func (us *Storage) SaveBatch(batch *models.SubmissionBatch) (err error) {
	if batch == nil {
		return fmt.Errorf("batch cannot be nil")
	}

	manifestPath, err := batchManifestPath(batch.BatchID)
	if err != nil {
		return err
	}
	root, manifestPath, _, err := naming.OpenDataPath(us.dataDir, manifestPath)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, root.Close()) }()

	// Create batch directory if it doesn't exist
	if mkdirErr := root.MkdirAll(filepath.Dir(manifestPath), 0700); mkdirErr != nil {
		return fmt.Errorf("failed to create batch directory: %w", mkdirErr)
	}

	// Save batch manifest
	data, err := yaml.Marshal(batch)
	if err != nil {
		return fmt.Errorf("failed to marshal batch: %w", err)
	}

	if err := publishSubmissionMetadataAt(root, manifestPath, data); err != nil {
		return fmt.Errorf("failed to write batch manifest: %w", err)
	}

	return nil
}

// LoadBatch loads a submission batch by ID
func (us *Storage) LoadBatch(batchID string) (_ *models.SubmissionBatch, err error) {
	manifestPath, err := batchManifestPath(batchID)
	if err != nil {
		return nil, err
	}
	root, manifestPath, _, err := naming.OpenDataPath(us.dataDir, manifestPath)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, root.Close()) }()

	data, err := root.ReadFile(manifestPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("batch not found: %s", batchID)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read batch manifest: %w", err)
	}

	var batch models.SubmissionBatch
	if err := yaml.Unmarshal(data, &batch); err != nil {
		return nil, fmt.Errorf("failed to unmarshal batch: %w", err)
	}

	return &batch, nil
}

func batchManifestPath(batchID string) (string, error) {
	if !filepath.IsLocal(batchID) || filepath.Base(batchID) != batchID || batchID == "." || strings.ContainsRune(batchID, '\\') {
		return "", fmt.Errorf("invalid batch ID %q", batchID)
	}
	return filepath.Join(batchStorageDir, batchID, "manifest.yaml"), nil
}

// ListBatches lists all submission batches
func (us *Storage) ListBatches() ([]models.SubmissionBatch, error) {
	batchesDir := filepath.Join(us.localDataStore.GetBaseDir(), batchStorageDir)

	// Check if batches directory exists
	if _, err := os.Stat(batchesDir); os.IsNotExist(err) {
		return []models.SubmissionBatch{}, nil
	}

	entries, err := os.ReadDir(batchesDir)
	if err != nil {
		return nil, fmt.Errorf("failed to read batches directory: %w", err)
	}

	var batches []models.SubmissionBatch
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		batch, err := us.LoadBatch(entry.Name())
		if err != nil {
			// Skip batches that can't be loaded
			continue
		}

		batches = append(batches, *batch)
	}

	// Sort by created time (most recent first)
	sort.Slice(batches, func(i, j int) bool {
		return batches[i].CreatedAt.After(batches[j].CreatedAt)
	})

	return batches, nil
}

// CalculateFileChecksum calculates SHA256 checksum for a file
func (us *Storage) CalculateFileChecksum(filePath string) (string, error) {
	file, err := naming.OpenRegularFile(filePath)
	if err != nil {
		return "", fmt.Errorf("failed to open file: %w", err)
	}
	defer file.Close()

	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", fmt.Errorf("failed to hash file: %w", err)
	}

	return hex.EncodeToString(hash.Sum(nil)), nil
}

// GetEvidenceFiles gets the evidence waiting to be submitted for a task window,
// with metadata: every current file of every folder of the window.
func (us *Storage) GetEvidenceFiles(taskRef, window string) ([]models.EvidenceFileRef, error) {
	return us.workingEvidenceFiles(taskRef, window, true)
}

// ListWorkingEvidenceFiles lists working files without reading their contents.
func (us *Storage) ListWorkingEvidenceFiles(taskRef, window string) ([]models.EvidenceFileRef, error) {
	return us.workingEvidenceFiles(taskRef, window, false)
}

func (us *Storage) workingEvidenceFiles(taskRef, window string, hash bool) ([]models.EvidenceFileRef, error) {
	if err := us.CheckTaskFolders(taskRef, window); err != nil {
		return nil, err
	}
	if _, err := os.Stat(us.getEvidenceWindowDir(taskRef, window)); os.IsNotExist(err) {
		return nil, fmt.Errorf("evidence directory not found for %s in window %s", taskRef, window)
	}
	return us.evidenceFiles(taskRef, window, naming.StateCurrent, hash)
}

// GetEvidenceFilesFromSubfolder gets the files of a task window's .submitted or
// archive folders.
func (us *Storage) GetEvidenceFilesFromSubfolder(taskRef, window, subfolder string) ([]models.EvidenceFileRef, error) {
	state := naming.StateSubmitted
	switch subfolder {
	case naming.SubfolderSubmitted:
	case naming.SubfolderArchive:
		state = naming.StateArchive
	default:
		return nil, fmt.Errorf("no evidence is kept in subfolder %q", subfolder)
	}
	return us.evidenceFiles(taskRef, window, state, true)
}

// LockSubmissionRun serializes submitters without locking submission data during a request.
func (us *Storage) LockSubmissionRun(taskRef, window string) (*filelock.Lock, error) {
	key := sha256.Sum256([]byte(strings.ToUpper(taskRef) + "\x00" + window))
	return filelock.Acquire(filepath.Join(us.dataDir, ".locks", "submit-run-"+hex.EncodeToString(key[:])+".lock"), 0)
}

// CheckAlreadySubmitted checks if files exist in .submitted/ folder (prevents resubmission)
// NEW HYBRID APPROACH: Hidden folder check
func (us *Storage) CheckAlreadySubmitted(taskRef, window string) (bool, error) {
	files, err := us.GetEvidenceFilesFromSubfolder(taskRef, window, naming.SubfolderSubmitted)
	if err != nil {
		return false, err
	}
	return len(files) > 0, nil
}

// getEvidenceWindowDir returns the directory new files and records of a task
// window go to.
func (us *Storage) getEvidenceWindowDir(taskRef, window string) string {
	evidenceBase := us.evidenceRoot()
	dir, err := naming.EvidenceWindowDir(evidenceBase, taskRef, window)
	if err != nil {
		// The task's folder cannot be used: read nothing rather than a folder
		// that may be another task's.
		return filepath.Join(evidenceBase, ".unassigned", taskRef, window)
	}
	return dir
}

// PrepareEvidenceArchive creates the directory retrieval writes a task window's
// files to: the one already holding them, else where new evidence goes.
func (us *Storage) PrepareEvidenceArchive(taskRef, window string) (string, error) {
	if err := us.CheckTaskFolders(taskRef, window); err != nil {
		return "", err
	}
	dir := us.getEvidenceSubfolderDir(taskRef, window, naming.SubfolderArchive)
	taskDir := filepath.Dir(filepath.Dir(dir))
	root := filepath.Dir(taskDir)
	if err := os.Mkdir(root, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	for _, path := range []string{taskDir, filepath.Dir(dir), dir, filepath.Join(dir, submissionMetadataDir)} {
		if err := naming.CheckEvidenceLinks(root, path); err != nil {
			return "", err
		}
		if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", err
		}
		target, err := ResolveEvidencePath(root, path)
		if err != nil {
			return "", err
		}
		info, err := os.Stat(target)
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return "", fmt.Errorf("evidence path %s must be a directory", path)
		}
	}
	return dir, nil
}

// ResolveEvidencePath checks an existing path below the selected evidence root.
func ResolveEvidencePath(evidenceRoot, path string) (string, error) {
	if err := naming.CheckEvidenceLinks(evidenceRoot, path); err != nil {
		return "", err
	}
	if _, err := os.Stat(path); err != nil {
		return "", fmt.Errorf("inspect %s: %w", path, err)
	}
	return path, nil
}

const retrievalStageMarker = ".grctool-retrieval"
const retrievalStageVersion = "grctool retrieval stage v1\n"

// NewRetrievalStage creates a marked private directory under the current archive lease.
func NewRetrievalStage(dir string) (string, error) {
	stage, err := os.MkdirTemp(dir, fmt.Sprintf(".retrieval-%d-", os.Getpid()))
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(stage, retrievalStageMarker), []byte(retrievalStageVersion), 0600); err != nil {
		_ = os.Remove(stage)
		return "", err
	}
	return stage, nil
}

func retrievalStagePID(dir string, entry os.DirEntry) (int, bool) {
	if !entry.IsDir() || !strings.HasPrefix(entry.Name(), ".retrieval-") {
		return 0, false
	}
	pidText, nonce, found := strings.Cut(strings.TrimPrefix(entry.Name(), ".retrieval-"), "-")
	pid, err := strconv.Atoi(pidText)
	if _, nonceErr := strconv.ParseUint(nonce, 10, 64); !found || err != nil || pid <= 0 || nonceErr != nil {
		return 0, false
	}
	marker := filepath.Join(dir, entry.Name(), retrievalStageMarker)
	info, err := os.Lstat(marker)
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(retrievalStageVersion)) {
		return 0, false
	}
	data, err := naming.ReadRegularFile(marker)
	return pid, err == nil && string(data) == retrievalStageVersion
}

// IsRetrievalStage recognizes private directories that retrieval can clean up.
func IsRetrievalStage(dir string, entry os.DirEntry) bool {
	_, owned := retrievalStagePID(dir, entry)
	return owned
}

// BeginArchiveRetrieval protects live staging files while stale files are removed.
// Its lease is independent of the archive data lock.
func (us *Storage) BeginArchiveRetrieval(dir string) (*filelock.Lock, error) {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	lockPath := func(pid int) string {
		key := sha256.Sum256([]byte(resolved + "\x00" + strconv.Itoa(pid)))
		return filepath.Join(us.dataDir, ".locks", "retrieval-"+hex.EncodeToString(key[:])+".lock")
	}
	lease, err := filelock.Acquire(lockPath(os.Getpid()), filelock.DefaultTimeout)
	if err != nil {
		return nil, err
	}
	if err := cleanRetrievalTemps(dir, lockPath); err != nil {
		_ = lease.Release()
		return nil, err
	}
	return lease, nil
}

func cleanRetrievalTemps(dir string, lockPath func(int) string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		pid, owned := retrievalStagePID(dir, entry)
		if !owned {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		if pid == os.Getpid() {
			if err := os.RemoveAll(path); err != nil {
				return err
			}
			continue
		}
		old, err := filelock.Acquire(lockPath(pid), 0)
		if errors.Is(err, filelock.ErrTimeout) {
			continue
		}
		if err != nil {
			return err
		}
		if err := errors.Join(os.RemoveAll(path), old.Release()); err != nil {
			return err
		}
	}
	return nil
}

// IsSubmissionMetadataName reports names reserved for submission metadata.
func IsSubmissionMetadataName(name string) bool {
	switch strings.ToLower(name) {
	case submissionFilename, validationFilename, historyFilename, batchStorageDir,
		"provenance.yaml", "collection_plan.yaml", "collection_plan.md", "collection_plan_metadata.yaml", "submission_history.json":
		return true
	}
	return false
}

// getEvidenceSubfolderDir returns the evidence directory path for a task/window/subfolder
// subfolder can be ".submitted" or "archive"
func (us *Storage) getEvidenceSubfolderDir(taskRef, window, subfolder string) string {
	if subfolder == naming.SubfolderArchive {
		return filepath.Join(us.archiveWindowDir(taskRef, window), subfolder)
	}
	windowDir := us.getEvidenceWindowDir(taskRef, window)
	return filepath.Join(windowDir, subfolder)
}

// InitializeSubmissionMetadata creates the .submission directory structure
func (us *Storage) InitializeSubmissionMetadata(taskRef, window string) error {
	evidenceDir := us.getEvidenceWindowDir(taskRef, window)
	submissionDir := filepath.Join(evidenceDir, submissionMetadataDir)

	// Create .submission directory
	if err := os.MkdirAll(submissionDir, 0700); err != nil {
		return fmt.Errorf("failed to create submission directory: %w", err)
	}

	// Initialize empty submission if it doesn't exist
	submissionPath := filepath.Join(submissionDir, submissionFilename)
	if _, err := os.Stat(submissionPath); os.IsNotExist(err) {
		submission := &models.EvidenceSubmission{
			TaskRef:          taskRef,
			Window:           window,
			Status:           "draft",
			CreatedAt:        time.Now(),
			ValidationStatus: "pending",
			EvidenceFiles:    []models.EvidenceFileRef{},
		}
		if err := us.SaveSubmission(submission); err != nil {
			return err
		}
	}

	return nil
}

// SubmissionExists checks if submission metadata exists for a task/window
func (us *Storage) SubmissionExists(taskRef, window string) bool {
	for _, dir := range us.windowDirs(taskRef, window) {
		if _, err := os.Stat(filepath.Join(dir, submissionMetadataDir, submissionFilename)); err == nil {
			return true
		}
	}
	return false
}
