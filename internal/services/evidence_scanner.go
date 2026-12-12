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

package services

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/models"
	"github.com/grctool/grctool/internal/naming"
	"gopkg.in/yaml.v3"
)

// EvidenceScanner scans evidence directories and builds state models
type EvidenceScanner interface {
	// ScanAll scans all evidence directories and returns state for all tasks
	ScanAll(ctx context.Context) (map[string]*models.EvidenceTaskState, error)

	// ScanTask scans a specific task's evidence directory
	ScanTask(ctx context.Context, taskRef string) (*models.EvidenceTaskState, error)

	// ScanWindow scans a specific window within a task
	ScanWindow(ctx context.Context, taskRef string, window string) (*models.WindowState, error)
}

// Storage interface for loading task metadata
type Storage interface {
	GetEvidenceTask(ctx context.Context, taskID string) (*domain.EvidenceTask, error)
}

// evidenceScannerImpl implements the EvidenceScanner interface
type evidenceScannerImpl struct {
	evidenceDir string // Path to evidence directory (e.g., "data/evidence")
	storage     Storage
	logger      logger.Logger
}

// NewEvidenceScanner creates a new evidence scanner instance
func NewEvidenceScanner(evidenceDir string, storage Storage, log logger.Logger) EvidenceScanner {
	return &evidenceScannerImpl{
		evidenceDir: evidenceDir,
		storage:     storage,
		logger:      log,
	}
}

// ScanAll scans all evidence directories and returns state for all tasks
func (s *evidenceScannerImpl) ScanAll(ctx context.Context) (map[string]*models.EvidenceTaskState, error) {
	s.logger.Info("Scanning evidence directory",
		logger.Field{Key: "directory", Value: s.evidenceDir})

	// Check if evidence directory exists
	if _, err := os.Stat(s.evidenceDir); os.IsNotExist(err) {
		s.logger.Warn("Evidence directory does not exist",
			logger.Field{Key: "directory", Value: s.evidenceDir})
		return make(map[string]*models.EvidenceTaskState), nil
	}

	// Walk the evidence directory to find all task directories
	taskStates := make(map[string]*models.EvidenceTaskState)

	folders, err := naming.ReadFolders(s.evidenceDir)
	if err != nil {
		return nil, fmt.Errorf("failed to read evidence directory: %w", err)
	}

	for _, name := range folders.Names() {
		// Check context cancellation
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		// An unclear folder is reported here and counted for no task.
		taskRef, form := folders.Owner(name)
		if taskRef == "" || form == naming.UnclearFolder {
			continue
		}
		if _, done := taskStates[taskRef]; done {
			continue
		}
		s.logger.Debug("Found task directory",
			logger.Field{Key: "task_ref", Value: taskRef},
			logger.Field{Key: "directory", Value: name})

		// Scan this task
		taskState, err := s.scanTask(ctx, folders, taskRef)
		if err != nil {
			s.logger.Warn("Failed to scan task",
				logger.Field{Key: "task_ref", Value: taskRef},
				logger.Field{Key: "error", Value: err})
			continue
		}

		taskStates[taskRef] = taskState
	}

	s.logger.Info("Evidence scan complete",
		logger.Field{Key: "tasks_found", Value: len(taskStates)})

	return taskStates, nil
}

// ScanTask scans a specific task's evidence directory
func (s *evidenceScannerImpl) ScanTask(ctx context.Context, taskRef string) (*models.EvidenceTaskState, error) {
	folders, err := naming.ReadFolders(s.evidenceDir)
	if err != nil {
		return nil, fmt.Errorf("failed to find task directory: %w", err)
	}
	return s.scanTask(ctx, folders, taskRef)
}

func (s *evidenceScannerImpl) scanTask(ctx context.Context, folders naming.Folders, taskRef string) (*models.EvidenceTaskState, error) {
	s.logger.Debug("Scanning task",
		logger.Field{Key: "task_ref", Value: taskRef})

	// A task's windows may be spread over the current <ref> directory and older
	// {name}_{ref}_{id} directories.
	taskDirs := folders.TaskDirs(taskRef)

	if len(taskDirs) == 0 {
		// Task directory doesn't exist, return empty state
		s.logger.Debug("Task directory not found",
			logger.Field{Key: "task_ref", Value: taskRef})
		return s.createEmptyTaskState(taskRef), nil
	}

	// Extract task ID from reference (ET-0001 -> 1)
	taskID := extractTaskIDFromRef(taskRef)

	// Try to load task from storage for metadata
	var task *domain.EvidenceTask
	if s.storage != nil && taskID != "" {
		var err error
		task, err = s.storage.GetEvidenceTask(ctx, taskRef)
		if err != nil {
			// Older records may only be available by numeric ID.
			task, err = s.storage.GetEvidenceTask(ctx, taskID)
		}
		if err != nil {
			task = nil
			s.logger.Warn("Failed to load task from storage",
				logger.Field{Key: "task_ref", Value: taskRef},
				logger.Field{Key: "task_id", Value: taskID},
				logger.Field{Key: "error", Value: err})
		}
	}

	// Scan all window subdirectories
	windows := make(map[string]models.WindowState)
	taskName := ""
	for _, taskDir := range taskDirs {
		if name, _, _ := naming.ParseEvidenceTaskDirName(filepath.Base(taskDir)); taskName == "" {
			taskName = name
		}
		windowDirs, err := os.ReadDir(taskDir)
		if err != nil {
			return nil, fmt.Errorf("failed to read task directory: %w", err)
		}

		for _, entry := range windowDirs {
			// Check context cancellation
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}

			// Check if this looks like a window directory (2025-Q4, 2025, 2025-10, 2025-H1)
			if !entry.IsDir() || !isWindowDirectory(entry.Name()) {
				continue
			}

			windowName := entry.Name()
			if _, done := windows[windowName]; done {
				continue
			}
			windowState, err := s.scanWindow(ctx, folders, taskRef, windowName)
			if err != nil {
				s.logger.Warn("Failed to scan window",
					logger.Field{Key: "task_ref", Value: taskRef},
					logger.Field{Key: "window", Value: windowName},
					logger.Field{Key: "error", Value: err})
				continue
			}

			windows[windowName] = *windowState
		}
	}

	// Build task state
	taskState := &models.EvidenceTaskState{
		TaskRef:       taskRef,
		TaskID:        taskID,
		TaskName:      taskName,
		Windows:       windows,
		LastScannedAt: time.Now(),
	}

	// Populate fields from loaded task if available
	if task != nil {
		taskState.TaskName = task.Name
		taskState.TugboatStatus = task.Status
		taskState.TugboatCompleted = task.Completed
		taskState.Framework = task.Framework
		// Note: LastSyncedAt would come from sync metadata, not implemented here
	}

	// Determine local state based on windows
	taskState.LocalState = models.DetermineLocalState(windows)

	// Find most recent generation and submission timestamps
	taskState.LastGeneratedAt, taskState.LastSubmittedAt = s.findLatestTimestamps(windows)

	// Determine automation level
	taskState.AutomationLevel = s.determineAutomationLevel(task, windows)
	taskState.ApplicableTools = s.detectApplicableTools(task, windows)

	s.logger.Debug("Task scan complete",
		logger.Field{Key: "task_ref", Value: taskRef},
		logger.Field{Key: "windows", Value: len(windows)},
		logger.Field{Key: "local_state", Value: taskState.LocalState})

	return taskState, nil
}

// ScanWindow builds the state of one window from every folder of the task.
func (s *evidenceScannerImpl) ScanWindow(ctx context.Context, taskRef string, window string) (*models.WindowState, error) {
	folders, err := naming.ReadFolders(s.evidenceDir)
	if err != nil {
		return nil, fmt.Errorf("failed to find task directory: %w", err)
	}
	return s.scanWindow(ctx, folders, taskRef, window)
}

func (s *evidenceScannerImpl) scanWindow(ctx context.Context, folders naming.Folders, taskRef string, window string) (*models.WindowState, error) {
	s.logger.Debug("Scanning window",
		logger.Field{Key: "task_ref", Value: taskRef},
		logger.Field{Key: "window", Value: window})

	dirs := folders.TaskDirs(taskRef)
	if len(dirs) == 0 {
		return nil, fmt.Errorf("task directory not found for %s", taskRef)
	}
	var windowDirs []string
	for _, dir := range folders.WindowDirs(taskRef, window) {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			windowDirs = append(windowDirs, dir)
		}
	}
	files, err := folders.WindowFiles(taskRef, window)
	if err != nil {
		return nil, err
	}
	if len(windowDirs) == 0 {
		return nil, fmt.Errorf("window directory not found: %s", window)
	}

	state := &models.WindowState{Window: window}
	for _, file := range files {
		if file.Err != nil {
			s.logger.Warn("Cannot read evidence file", logger.Field{Key: "error", Value: file.Err})
			continue
		}
		modTime := file.ModTime
		state.Files = append(state.Files, models.FileState{
			Filename:   filepath.Base(file.Path),
			SizeBytes:  file.Size,
			ModifiedAt: modTime,
		})
		state.TotalBytes += file.Size
		updateTimestamps(&state.OldestFile, &state.NewestFile, &modTime, &modTime)
	}
	state.FileCount = len(state.Files)
	s.readWindowMetadata(windowDirs, state)
	return state, nil
}

// readWindowMetadata adds what a window's directories record about generation,
// validation and submission.
func (s *evidenceScannerImpl) readWindowMetadata(windowDirs []string, state *models.WindowState) {
	for _, dir := range windowDirs {
		if s.readValidationMetadata(dir) != nil && state.SubmissionStatus == "" {
			state.SubmissionStatus = "validated"
		}
		meta, err := s.readGenerationMetadata(dir)
		if err != nil || meta == nil {
			continue
		}
		state.HasGenerationMeta = true
		state.GenerationMethod = meta.GenerationMethod
		state.GeneratedAt = &meta.GeneratedAt
		state.GeneratedBy = meta.GeneratedBy
		state.ToolsUsed = meta.ToolsUsed
		for i := range state.Files {
			for _, generated := range meta.FilesGenerated {
				if state.Files[i].Filename == filepath.Base(generated.Path) {
					state.Files[i].IsGenerated = true
					state.Files[i].Checksum = generated.Checksum
					break
				}
			}
		}
	}
	// Submission records: the latest upload attempt, stored at a window root;
	// then .submitted/; then what was retrieved into archive/.
	for _, subfolder := range []string{"", naming.SubfolderSubmitted, naming.SubfolderArchive} {
		var latest *models.EvidenceSubmission
		for _, dir := range windowDirs {
			meta, err := s.readSubmissionMetadata(filepath.Join(dir, subfolder))
			if err == nil && meta != nil && (latest == nil || meta.CreatedAt.After(latest.CreatedAt)) {
				latest = meta
			}
		}
		if latest == nil {
			continue
		}
		state.HasSubmissionMeta = true
		state.SubmissionStatus = latest.Status
		if latest.Status != "retrieved" {
			state.SubmittedAt = latest.SubmittedAt
		}
		state.SubmissionID = latest.SubmissionID
		return
	}
}

// readGenerationMetadata reads .generation/metadata.yaml
func (s *evidenceScannerImpl) readGenerationMetadata(windowDir string) (*models.GenerationMetadata, error) {
	metadataPath := filepath.Join(windowDir, ".generation", "metadata.yaml")

	// Check if file exists
	if _, err := os.Stat(metadataPath); os.IsNotExist(err) {
		return nil, nil // Not an error, just no metadata
	}

	// Read and unmarshal YAML
	data, err := naming.ReadRegularFile(metadataPath)
	if err != nil {
		return nil, fmt.Errorf("reading generation metadata: %w", err)
	}

	var metadata models.GenerationMetadata
	if err := yaml.Unmarshal(data, &metadata); err != nil {
		return nil, fmt.Errorf("parsing generation metadata: %w", err)
	}

	return &metadata, nil
}

// readSubmissionMetadata reads .submission/submission.yaml
func (s *evidenceScannerImpl) readSubmissionMetadata(windowDir string) (*models.EvidenceSubmission, error) {
	metadataPath := filepath.Join(windowDir, ".submission", "submission.yaml")

	// Check if file exists
	if _, err := os.Stat(metadataPath); os.IsNotExist(err) {
		return nil, nil // Not an error, just no metadata
	}

	// Read and unmarshal YAML
	data, err := naming.ReadRegularFile(metadataPath)
	if err != nil {
		return nil, fmt.Errorf("reading submission metadata: %w", err)
	}

	var metadata models.EvidenceSubmission
	if err := yaml.Unmarshal(data, &metadata); err != nil {
		return nil, fmt.Errorf("parsing submission metadata: %w", err)
	}

	return &metadata, nil
}

// readValidationMetadata reads .validation/validation.yaml
func (s *evidenceScannerImpl) readValidationMetadata(windowDir string) *models.ValidationResult {
	metadataPath := filepath.Join(windowDir, ".validation", "validation.yaml")

	// Check if file exists
	if _, err := os.Stat(metadataPath); os.IsNotExist(err) {
		return nil // Not an error, just no metadata
	}

	// Read and unmarshal YAML
	data, err := naming.ReadRegularFile(metadataPath)
	if err != nil {
		return nil
	}

	var metadata models.ValidationResult
	if err := yaml.Unmarshal(data, &metadata); err != nil {
		return nil
	}

	return &metadata
}

// createEmptyTaskState creates an empty task state for a task with no evidence
func (s *evidenceScannerImpl) createEmptyTaskState(taskRef string) *models.EvidenceTaskState {
	taskID := extractTaskIDFromRef(taskRef)
	return &models.EvidenceTaskState{
		TaskRef:          taskRef,
		TaskID:           taskID,
		TaskName:         "",
		TugboatStatus:    "",
		TugboatCompleted: false,
		LocalState:       models.StateNoEvidence,
		Windows:          make(map[string]models.WindowState),
		AutomationLevel:  models.AutomationUnknown,
		ApplicableTools:  []string{},
		LastScannedAt:    time.Now(),
	}
}

// findLatestTimestamps finds the most recent generation and submission timestamps across windows
func (s *evidenceScannerImpl) findLatestTimestamps(windows map[string]models.WindowState) (*time.Time, *time.Time) {
	var latestGenerated, latestSubmitted *time.Time

	for _, window := range windows {
		if window.GeneratedAt != nil {
			if latestGenerated == nil || window.GeneratedAt.After(*latestGenerated) {
				latestGenerated = window.GeneratedAt
			}
		}

		if window.SubmittedAt != nil {
			if latestSubmitted == nil || window.SubmittedAt.After(*latestSubmitted) {
				latestSubmitted = window.SubmittedAt
			}
		}
	}

	return latestGenerated, latestSubmitted
}

// determineAutomationLevel determines the automation level based on task and windows
func (s *evidenceScannerImpl) determineAutomationLevel(task *domain.EvidenceTask, windows map[string]models.WindowState) models.AutomationCapability {
	// Collect all tools used across windows
	toolsUsed := make(map[string]bool)
	for _, window := range windows {
		for _, tool := range window.ToolsUsed {
			toolsUsed[tool] = true
		}
	}

	var toolsList []string
	for tool := range toolsUsed {
		toolsList = append(toolsList, tool)
	}

	// If we have task info, use it to determine automation capability
	if task != nil {
		return models.DetermineAutomationCapability(toolsList, task.Description)
	}

	// Fallback logic based on tools used
	if len(toolsList) == 0 {
		return models.AutomationUnknown
	}

	return models.DetermineAutomationCapability(toolsList, "")
}

// detectApplicableTools detects applicable tools based on task and existing evidence
func (s *evidenceScannerImpl) detectApplicableTools(task *domain.EvidenceTask, windows map[string]models.WindowState) []string {
	toolsMap := make(map[string]bool)

	// Collect tools from existing evidence
	for _, window := range windows {
		for _, tool := range window.ToolsUsed {
			toolsMap[tool] = true
		}
	}

	// If we have task info, detect additional applicable tools based on keywords
	if task != nil {
		taskText := strings.ToLower(task.Name + " " + task.Description)

		// GitHub tools
		if strings.Contains(taskText, "github") || strings.Contains(taskText, "repository") ||
			strings.Contains(taskText, "access") || strings.Contains(taskText, "permissions") {
			toolsMap["github-permissions"] = true
		}

		// Terraform tools
		if strings.Contains(taskText, "terraform") || strings.Contains(taskText, "infrastructure") ||
			strings.Contains(taskText, "iam") || strings.Contains(taskText, "security") {
			toolsMap["terraform-hcl-parser"] = true
		}

		// Google Workspace tools
		if strings.Contains(taskText, "google") || strings.Contains(taskText, "workspace") ||
			strings.Contains(taskText, "drive") || strings.Contains(taskText, "docs") {
			toolsMap["google-workspace"] = true
		}

		// Atmos tools
		if strings.Contains(taskText, "atmos") || strings.Contains(taskText, "stack") ||
			strings.Contains(taskText, "multi-environment") {
			toolsMap["atmos-stack-analyzer"] = true
		}
	}

	// Convert map to slice
	var tools []string
	for tool := range toolsMap {
		tools = append(tools, tool)
	}
	sort.Strings(tools)

	return tools
}

// Helper functions

// extractTaskIDFromRef extracts the numeric task ID from a reference (ET-0001 -> "1")
// Returns "" if the reference format is not recognized
func extractTaskIDFromRef(taskRef string) string {
	re := regexp.MustCompile(`^ET-(\d+)$`)
	matches := re.FindStringSubmatch(taskRef)
	if len(matches) < 2 {
		return ""
	}

	id, err := strconv.Atoi(matches[1])
	if err != nil {
		return "0"
	}
	return strconv.Itoa(id)
}

// isWindowDirectory checks if a directory name looks like a window (2025-Q4, 2025, 2025-10, 2025-H1)
func isWindowDirectory(name string) bool {
	// Year only: 2025
	if regexp.MustCompile(`^\d{4}$`).MatchString(name) {
		return true
	}

	// Quarterly: 2025-Q4
	if regexp.MustCompile(`^\d{4}-Q[1-4]$`).MatchString(name) {
		return true
	}

	// Monthly: 2025-01 to 2025-12
	if monthMatch := regexp.MustCompile(`^\d{4}-(0[1-9]|1[0-2])$`).MatchString(name); monthMatch {
		return true
	}

	// Half-yearly: 2025-H1
	if regexp.MustCompile(`^\d{4}-H[1-2]$`).MatchString(name) {
		return true
	}

	return false
}

// updateTimestamps helper to update oldest and newest timestamps
func updateTimestamps(oldestFile, newestFile **time.Time, oldest, newest *time.Time) {
	if oldest != nil && (*oldestFile == nil || oldest.Before(**oldestFile)) {
		*oldestFile = oldest
	}
	if newest != nil && (*newestFile == nil || newest.After(**newestFile)) {
		*newestFile = newest
	}
}
