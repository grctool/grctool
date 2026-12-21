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
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/interfaces"
	"github.com/grctool/grctool/internal/utils"
)

// Storage provides storage operations with unified filename patterns
// and implements the StorageService interface
type Storage struct {
	fileStorage       *FileStorage
	localDataStore    *LocalDataStore
	filenameGenerator *utils.FilenameGenerator
	docsDir           string // Directory for synced documents
	dataDir           string
	paths             config.StoragePaths   // Configured paths
	held              map[string]*fileIndex // by collection; see Hold
	cleaned           sync.Map              // collections removeAbandoned has seen
}

// Ensure Storage implements the StorageService interface
var _ interfaces.StorageService = (*Storage)(nil)

// NewStorage creates a new unified storage instance using StorageConfig
func NewStorage(cfg config.StorageConfig) (*Storage, error) {
	if cfg.DataDir == "" {
		return nil, fmt.Errorf("data_dir cannot be empty")
	}
	cfg.DataDir = filepath.Clean(cfg.DataDir)

	// Apply defaults and resolve paths relative to data_dir
	paths := cfg.Paths.WithDefaults().ResolveRelativeTo(cfg.DataDir)

	// Use the configured docs directory
	docsDir := paths.Docs

	// FileStorage operates within the docs directory
	fileStorage, err := NewFileStorage(docsDir)
	if err != nil {
		return nil, err
	}

	localDataStore, err := NewLocalDataStore(cfg.DataDir, paths)
	if err != nil {
		return nil, err
	}

	return &Storage{
		fileStorage:       fileStorage,
		localDataStore:    localDataStore,
		filenameGenerator: utils.NewFilenameGenerator(),
		dataDir:           cfg.DataDir,
		docsDir:           docsDir,
		paths:             paths,
	}, nil
}

// Helper methods to get relative paths for fileStorage
func (us *Storage) policiesPath() string {
	return strings.TrimPrefix(us.paths.PoliciesJSON, us.fileStorage.baseDir+"/")
}

func (us *Storage) controlsPath() string {
	return strings.TrimPrefix(us.paths.ControlsJSON, us.fileStorage.baseDir+"/")
}

func (us *Storage) evidenceTasksPath() string {
	return strings.TrimPrefix(us.paths.EvidenceTasksJSON, us.fileStorage.baseDir+"/")
}

// SavePolicy saves a policy with unified filename pattern
func (us *Storage) SavePolicy(policy *domain.Policy) error {
	return us.savePolicy(policy, false)
}

// validateEntityIDs rejects IDs that would escape the collection directory when
// interpolated into a generated filename (for example provider sheet IDs glued
// with ".." segments or claimed reference IDs from failed native loads).
func validateEntityIDs(kind, referenceID, id string) error {
	if err := utils.ValidateFilenameComponent(referenceID); err != nil {
		return fmt.Errorf("%s reference_id: %w", kind, err)
	}
	if err := utils.ValidateFilenameComponent(id); err != nil {
		return fmt.Errorf("%s id: %w", kind, err)
	}
	return nil
}

func (us *Storage) savePolicy(policy *domain.Policy, isNew bool) error {
	if policy == nil {
		return fmt.Errorf("policy cannot be nil")
	}
	if err := us.applyPolicyLinkEdits(policy); err != nil {
		return err
	}
	if err := validateEntityIDs("policy", policy.ReferenceID, policy.ID); err != nil {
		return err
	}

	// Generate unified filename
	filename := us.filenameGenerator.GenerateFilename(
		policy.ReferenceID,
		policy.ID,
		policy.Name,
		"json",
	)

	// Save using the new filename pattern
	return saveRecord(us, us.policiesPath(), filename[:len(filename)-5], policy, func(e *domain.Policy) string { return e.ID }, isNew)
}

// SaveControl saves a control with unified filename pattern
func (us *Storage) SaveControl(control *domain.Control) error {
	return us.saveControl(control, false)
}

func (us *Storage) saveControl(control *domain.Control, isNew bool) error {
	if control == nil {
		return fmt.Errorf("control cannot be nil")
	}
	if err := us.applyControlLinkEdits(control); err != nil {
		return err
	}
	if err := validateEntityIDs("control", control.ReferenceID, control.ID); err != nil {
		return err
	}

	// Generate unified filename
	filename := us.filenameGenerator.GenerateFilename(
		control.ReferenceID,
		control.ID,
		control.Name,
		"json",
	)

	// Save using the new filename pattern
	return saveRecord(us, us.controlsPath(), filename[:len(filename)-5], control, func(e *domain.Control) string { return e.ID }, isNew)
}

// SaveEvidenceTask saves an evidence task with unified filename pattern
func (us *Storage) SaveEvidenceTask(task *domain.EvidenceTask) error {
	return us.saveEvidenceTask(task, false)
}

func (us *Storage) saveEvidenceTask(task *domain.EvidenceTask, isNew bool) error {
	if task == nil {
		return fmt.Errorf("evidence task cannot be nil")
	}
	if err := us.applyTaskLinkEdits(task); err != nil {
		return err
	}
	if err := validateEntityIDs("evidence task", task.ReferenceID, task.ID); err != nil {
		return err
	}

	// Generate unified filename
	filename := us.filenameGenerator.GenerateFilename(
		task.ReferenceID,
		task.ID,
		task.Name,
		"json",
	)

	// Save using the new filename pattern
	return saveRecord(us, us.evidenceTasksPath(), filename[:len(filename)-5], task, func(e *domain.EvidenceTask) string { return e.ID }, isNew)
}

// GetPolicyByReferenceAndID retrieves a policy by reference ID and numeric ID
func (us *Storage) GetPolicyByReferenceAndID(referenceID, numericID string) (*domain.Policy, error) {
	// Try to find by parsing filenames
	ids, err := us.fileStorage.List(us.policiesPath())
	if err != nil {
		return nil, err
	}

	for _, id := range ids {
		// Check if this matches our pattern
		fullFilename := id + ".json"
		refID, numID, _, _, err := us.filenameGenerator.ParseFilename(fullFilename)
		if err == nil && refID == referenceID && numID == numericID {
			var policy domain.Policy
			if err := us.fileStorage.Load(us.policiesPath(), id, &policy); err == nil {
				return &policy, nil
			}
		}
	}

	return nil, fmt.Errorf("policy not found: %s_%s", referenceID, numericID)
}

// GetControlByReferenceAndID retrieves a control by reference ID and numeric ID
func (us *Storage) GetControlByReferenceAndID(referenceID, numericID string) (*domain.Control, error) {
	// Try to find by parsing filenames
	ids, err := us.fileStorage.List(us.controlsPath())
	if err != nil {
		return nil, err
	}

	for _, id := range ids {
		// Check if this matches our pattern
		fullFilename := id + ".json"
		refID, numID, _, _, err := us.filenameGenerator.ParseFilename(fullFilename)
		if err == nil && refID == referenceID && numID == numericID {
			var control domain.Control
			if err := us.fileStorage.Load(us.controlsPath(), id, &control); err == nil {
				return &control, nil
			}
		}
	}

	return nil, fmt.Errorf("control not found: %s_%s", referenceID, numericID)
}

// GetEvidenceTaskByReferenceAndID retrieves an evidence task by reference ID and numeric ID
func (us *Storage) GetEvidenceTaskByReferenceAndID(referenceID, numericID string) (*domain.EvidenceTask, error) {
	// Try to find by parsing filenames
	ids, err := us.fileStorage.List(us.evidenceTasksPath())
	if err != nil {
		return nil, err
	}

	for _, id := range ids {
		// Check if this matches our pattern
		fullFilename := id + ".json"
		refID, numID, _, _, err := us.filenameGenerator.ParseFilename(fullFilename)
		if err == nil && refID == referenceID && numID == numericID {
			var task domain.EvidenceTask
			if err := us.fileStorage.Load(us.evidenceTasksPath(), id, &task); err == nil {
				return &task, nil
			}
		}
	}

	return nil, fmt.Errorf("evidence task not found: %s_%s", referenceID, numericID)
}

// GetPolicyByExternalID retrieves a policy by provider name and external ID.
func (us *Storage) GetPolicyByExternalID(provider, externalID string) (*domain.Policy, error) {
	policies, problems, err := loadCollection[domain.Policy](us.fileStorage, us.policiesPath())
	if err != nil {
		return nil, err
	}
	return byExternalID(policies, problems, "policy", provider, externalID)
}

// GetControlByExternalID retrieves a control by provider name and external ID.
func (us *Storage) GetControlByExternalID(provider, externalID string) (*domain.Control, error) {
	controls, problems, err := loadCollection[domain.Control](us.fileStorage, us.controlsPath())
	if err != nil {
		return nil, err
	}
	return byExternalID(controls, problems, "control", provider, externalID)
}

// GetEvidenceTaskByExternalID retrieves an evidence task by provider name and external ID.
func (us *Storage) GetEvidenceTaskByExternalID(provider, externalID string) (*domain.EvidenceTask, error) {
	tasks, problems, err := loadCollection[domain.EvidenceTask](us.fileStorage, us.evidenceTasksPath())
	if err != nil {
		return nil, err
	}
	return byExternalID(tasks, problems, "evidence task", provider, externalID)
}

// GetPolicy retrieves a policy by ID (numeric, reference ID, or filename)
func (us *Storage) GetPolicy(id string) (*domain.Policy, error) {
	policies, _, err := recordsFor[domain.Policy](us, us.policiesPath(), id)
	if err != nil {
		return nil, err
	}

	// Try numeric/string ID first
	for _, policy := range policies {
		if policy.ID == id {
			return &policy, nil
		}
	}

	// Try reference ID (POL-001)
	for _, policy := range policies {
		if policy.ReferenceID == id {
			return &policy, nil
		}
	}

	// Try filename format (POL_001)
	convertedID := strings.ReplaceAll(id, "_", "-")
	for _, policy := range policies {
		if policy.ReferenceID == convertedID {
			return &policy, nil
		}
	}

	return nil, fmt.Errorf("policy not found: %s", id)
}

// GetControl retrieves a control by ID (numeric, reference ID, or filename)
func (us *Storage) GetControl(id string) (*domain.Control, error) {
	controls, _, err := recordsFor[domain.Control](us, us.controlsPath(), id)
	if err != nil {
		return nil, err
	}

	// Try direct ID match (string)
	for _, control := range controls {
		if control.ID == id {
			return &control, nil
		}
	}

	// Try reference ID (CC1.1)
	for _, control := range controls {
		if control.ReferenceID == id {
			return &control, nil
		}
	}

	// Try filename format (CC1_1)
	convertedID := strings.ReplaceAll(id, "_", ".")
	for _, control := range controls {
		if control.ReferenceID == convertedID {
			return &control, nil
		}
	}

	return nil, fmt.Errorf("control not found: %s", id)
}

// GetEvidenceTask retrieves an evidence task by ID, native reference
// (ET-0001, ET0001, ET 0001), or external ID. See ResolveEvidenceTask for
// the resolution order.
func (us *Storage) GetEvidenceTask(id string) (*domain.EvidenceTask, error) {
	tasks, _, err := recordsFor[domain.EvidenceTask](us, us.evidenceTasksPath(), id)
	if err != nil {
		return nil, err
	}

	return ResolveEvidenceTask(tasks, id)
}

// GetAllPolicies retrieves all policies regardless of filename format
func (us *Storage) GetAllPolicies() ([]domain.Policy, error) {
	items, _, err := loadCollection[domain.Policy](us.fileStorage, us.policiesPath())
	return items, err
}

// PolicyFileProblems lists the policy files that exist but cannot be parsed.
func (us *Storage) PolicyFileProblems() ([]FileProblem, error) {
	_, problems, err := loadCollection[domain.Policy](us.fileStorage, us.policiesPath())
	return problems, err
}

// GetAllControls retrieves all controls regardless of filename format
func (us *Storage) GetAllControls() ([]domain.Control, error) {
	items, _, err := loadCollection[domain.Control](us.fileStorage, us.controlsPath())
	return items, err
}

// ControlFileProblems lists the control files that exist but cannot be parsed.
func (us *Storage) ControlFileProblems() ([]FileProblem, error) {
	_, problems, err := loadCollection[domain.Control](us.fileStorage, us.controlsPath())
	return problems, err
}

// GetAllEvidenceTasks retrieves all evidence tasks regardless of filename format
func (us *Storage) GetAllEvidenceTasks() ([]domain.EvidenceTask, error) {
	items, _, err := loadCollection[domain.EvidenceTask](us.fileStorage, us.evidenceTasksPath())
	return items, err
}

// EvidenceTaskFileProblems lists the task files that exist but cannot be parsed.
func (us *Storage) EvidenceTaskFileProblems() ([]FileProblem, error) {
	_, problems, err := loadCollection[domain.EvidenceTask](us.fileStorage, us.evidenceTasksPath())
	return problems, err
}

// SaveEvidenceRecord saves an evidence record (no unified naming needed for records)
func (us *Storage) SaveEvidenceRecord(record *domain.EvidenceRecord) error {
	if record == nil {
		return fmt.Errorf("evidence record cannot be nil")
	}

	// Evidence records use their own ID format, no unified naming needed
	return us.fileStorage.Save("evidence_records", record.ID, record)
}

// GetEvidenceRecord retrieves an evidence record by ID
func (us *Storage) GetEvidenceRecord(id string) (*domain.EvidenceRecord, error) {
	var record domain.EvidenceRecord
	if err := us.fileStorage.Load("evidence_records", id, &record); err != nil {
		return nil, fmt.Errorf("evidence record not found: %s", id)
	}
	return &record, nil
}

// GetEvidenceRecordsByTaskID retrieves all evidence records for a specific task
func (us *Storage) GetEvidenceRecordsByTaskID(taskID string) ([]domain.EvidenceRecord, error) {
	var records []domain.EvidenceRecord

	ids, err := us.fileStorage.List("evidence_records")
	if err != nil {
		return nil, err
	}

	for _, id := range ids {
		var record domain.EvidenceRecord
		if err := us.fileStorage.Load("evidence_records", id, &record); err == nil {
			if record.TaskID == taskID {
				records = append(records, record)
			}
		}
	}

	return records, nil
}

// GetPolicySummary returns a summary of all policies
func (us *Storage) GetPolicySummary() (*domain.PolicySummary, error) {
	policies, err := us.GetAllPolicies()
	if err != nil {
		return nil, err
	}

	summary := &domain.PolicySummary{
		Total:       len(policies),
		ByFramework: make(map[string]int),
		ByStatus:    make(map[string]int),
		LastSync:    time.Now(),
	}

	for _, policy := range policies {
		if policy.Framework != "" {
			summary.ByFramework[policy.Framework]++
		}
		if policy.Status != "" {
			summary.ByStatus[policy.Status]++
		}
	}

	return summary, nil
}

// GetControlSummary returns a summary of all controls
func (us *Storage) GetControlSummary() (*domain.ControlSummary, error) {
	controls, err := us.GetAllControls()
	if err != nil {
		return nil, err
	}

	summary := &domain.ControlSummary{
		Total:       len(controls),
		ByFramework: make(map[string]int),
		ByStatus:    make(map[string]int),
		ByCategory:  make(map[string]int),
		LastSync:    time.Now(),
	}

	for _, control := range controls {
		if control.Framework != "" {
			summary.ByFramework[control.Framework]++
		}
		if control.Status != "" {
			summary.ByStatus[control.Status]++
		}
		if control.Category != "" {
			summary.ByCategory[control.Category]++
		}
	}

	return summary, nil
}

// GetEvidenceTaskSummary returns a summary of all evidence tasks
func (us *Storage) GetEvidenceTaskSummary() (*domain.EvidenceTaskSummary, error) {
	tasks, err := us.GetAllEvidenceTasks()
	if err != nil {
		return nil, err
	}

	summary := &domain.EvidenceTaskSummary{
		Total:      len(tasks),
		ByStatus:   make(map[string]int),
		ByPriority: make(map[string]int),
		LastSync:   time.Now(),
	}

	now := time.Now()
	for _, task := range tasks {
		if task.Status != "" {
			summary.ByStatus[task.Status]++
		}
		if task.Priority != "" {
			summary.ByPriority[task.Priority]++
		}

		// Count overdue and due soon
		if task.NextDue != nil {
			if task.NextDue.Before(now) {
				summary.Overdue++
			} else if task.NextDue.Before(now.AddDate(0, 0, 7)) {
				summary.DueSoon++
			}
		}
	}

	return summary, nil
}

// GetStats returns statistics about stored data
func (us *Storage) GetStats() (map[string]interface{}, error) {
	stats := make(map[string]interface{})

	// Count policies
	policies, err := us.GetAllPolicies()
	if err == nil {
		stats["policies"] = len(policies)
		stats["total_policies"] = len(policies)
	}

	// Count controls
	controls, err := us.GetAllControls()
	if err == nil {
		stats["controls"] = len(controls)
		stats["total_controls"] = len(controls)
	}

	// Count evidence tasks
	tasks, err := us.GetAllEvidenceTasks()
	if err == nil {
		stats["total_evidence_tasks"] = len(tasks)
	}

	stats["generated_at"] = time.Now()

	return stats, nil
}

// SetSyncTime stores the last sync time for a given sync type
func (us *Storage) SetSyncTime(syncType string, syncTime time.Time) error {
	return us.fileStorage.Save("sync_times", syncType, map[string]interface{}{
		"last_sync": syncTime,
		"type":      syncType,
	})
}

// ListSyncTimeKeys returns stored sync metadata record keys.
func (us *Storage) ListSyncTimeKeys() ([]string, error) {
	return us.fileStorage.List("sync_times")
}

// SyncTimeFileLabel returns the relative path label used in CLI warnings.
func SyncTimeFileLabel(syncType string) string {
	return fmt.Sprintf("sync_times/%s.json", syncType)
}

// GetSyncTime retrieves the last sync time for a given sync type
func (us *Storage) GetSyncTime(syncType string) (time.Time, error) {
	var syncData map[string]interface{}
	if err := us.fileStorage.Load("sync_times", syncType, &syncData); err != nil {
		return time.Time{}, err
	}

	if lastSyncStr, ok := syncData["last_sync"].(string); ok {
		return time.Parse(time.RFC3339, lastSyncStr)
	}

	return time.Time{}, fmt.Errorf("invalid sync time format")
}

// Clear removes all stored data (use with caution!)
func (us *Storage) Clear() error {
	// Clear local data store first
	if err := us.localDataStore.Clear(); err != nil {
		return fmt.Errorf("failed to clear local data store: %w", err)
	}

	// Clear file storage
	if err := us.fileStorage.ClearAll(); err != nil {
		return fmt.Errorf("failed to clear file storage: %w", err)
	}

	return nil
}

// GetBaseDir returns the base directory for storage
func (us *Storage) GetBaseDir() string {
	return us.localDataStore.GetBaseDir()
}
