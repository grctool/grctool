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

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/models"
	"github.com/grctool/grctool/internal/naming"
	"github.com/grctool/grctool/internal/notevidence"
	"github.com/grctool/grctool/internal/storage"
)

// EvidenceValidatorTool performs validation checks on evidence files
type EvidenceValidatorTool struct {
	config      *config.Config
	logger      logger.Logger
	dataService DataServiceInterface
	storage     *storage.Storage
}

// NewEvidenceValidatorTool creates a new evidence validator tool
func NewEvidenceValidatorTool(cfg *config.Config, log logger.Logger) (*EvidenceValidatorTool, error) {
	// Initialize unified storage
	storage, err := storage.NewStorage(cfg.Storage)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize storage: %w", err)
	}

	dataService := &SimpleDataService{storage: storage}

	return &EvidenceValidatorTool{
		config:      cfg,
		logger:      log,
		dataService: dataService,
		storage:     storage,
	}, nil
}

// GetClaudeToolDefinition returns the tool definition for Claude
func (e *EvidenceValidatorTool) GetClaudeToolDefinition() models.ClaudeTool {
	return models.ClaudeTool{
		Name:        "evidence-validator",
		Description: "Check the text of an evidence file, or of every file in a task's newest window: format, length, placeholders, sensitive data, sources. Scores start at 100 and fall with each error and warning.",
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"task_ref": map[string]interface{}{
					"type":        "string",
					"description": "Evidence task reference (e.g., ET1, ET42) to validate evidence for",
				},
				"evidence_file": map[string]interface{}{
					"type":        "string",
					"description": "Path to evidence file to validate",
				},
				"validation_level": map[string]interface{}{
					"type":        "string",
					"description": "Level of validation to perform",
					"enum":        []string{"basic", "standard", "comprehensive"},
					"default":     "standard",
				},
			},
			"required": []string{}, // Either task_ref or evidence_file must be provided
			"oneOf": []map[string]interface{}{
				{"required": []string{"task_ref"}},
				{"required": []string{"evidence_file"}},
			},
		},
	}
}

// Execute runs the evidence validation tool
func (e *EvidenceValidatorTool) Execute(ctx context.Context, params map[string]interface{}) (string, *models.EvidenceSource, error) {
	e.logger.Info("Starting evidence validation",
		logger.Field{Key: "params", Value: params})

	// Parse parameters
	taskRef, hasTaskRef := params["task_ref"].(string)
	evidenceFile, hasEvidenceFile := params["evidence_file"].(string)
	validationLevel, _ := params["validation_level"].(string)

	// Default validation level
	if validationLevel == "" {
		validationLevel = "standard"
	}

	// Validate required parameters
	if !hasTaskRef && !hasEvidenceFile {
		return "", nil, fmt.Errorf("either task_ref or evidence_file must be specified")
	}

	var result *EvidenceValidationResult
	var err error

	if hasEvidenceFile {
		result, err = e.validateEvidenceFile(ctx, evidenceFile, validationLevel)
	} else {
		result, err = e.validateTaskEvidence(ctx, taskRef, validationLevel)
	}

	if err != nil {
		e.logger.Error("Evidence validation failed",
			logger.Field{Key: "error", Value: err})
		return "", nil, fmt.Errorf("evidence validation failed: %w", err)
	}

	// Create evidence source metadata
	source := &models.EvidenceSource{
		Type:        "evidence-validator",
		Resource:    fmt.Sprintf("Validation results for evidence (level: %s)", validationLevel),
		Content:     result.Summary,
		ExtractedAt: result.ValidatedAt,
		Metadata: map[string]interface{}{
			"validation_level":   validationLevel,
			"completeness_score": result.CompletenessScore,
			"quality_score":      result.QualityScore,
			"overall_status":     result.OverallStatus,
			"issues_count":       len(result.Issues),
			"validated_at":       result.ValidatedAt,
		},
	}

	// Format response
	response := map[string]interface{}{
		"success":            true,
		"validation_status":  result.OverallStatus,
		"completeness_score": result.CompletenessScore,
		"quality_score":      result.QualityScore,
		"issues":             result.Issues,
		"recommendations":    result.Recommendations,
		"summary":            result.Summary,
		"details":            result.Details,
		"validated_at":       result.ValidatedAt,
		"validation_level":   validationLevel,
	}

	responseJSON, err := json.MarshalIndent(response, "", "  ")
	if err != nil {
		return "", source, fmt.Errorf("failed to marshal response: %w", err)
	}

	e.logger.Info("Evidence validation completed",
		logger.Field{Key: "status", Value: result.OverallStatus},
		logger.Field{Key: "completeness", Value: result.CompletenessScore},
		logger.Field{Key: "quality", Value: result.QualityScore},
		logger.Field{Key: "issues", Value: len(result.Issues)},
	)

	return string(responseJSON), source, nil
}

// Name returns the tool name
func (e *EvidenceValidatorTool) Name() string {
	return "evidence-validator"
}

// Description returns the tool description
func (e *EvidenceValidatorTool) Description() string {
	return "Validate evidence completeness and quality with scoring and recommendations"
}

// Version returns the tool version
func (e *EvidenceValidatorTool) Version() string {
	return "1.0.0"
}

// Category returns the tool category
func (e *EvidenceValidatorTool) Category() string {
	return "evidence-management"
}

// EvidenceValidationResult represents the result of evidence validation
type EvidenceValidationResult struct {
	OverallStatus     string                 `json:"overall_status"`
	CompletenessScore float64                `json:"completeness_score"`
	QualityScore      float64                `json:"quality_score"`
	Issues            []ValidationIssue      `json:"issues"`
	Recommendations   []string               `json:"recommendations"`
	Summary           string                 `json:"summary"`
	Details           map[string]interface{} `json:"details"`
	ValidatedAt       time.Time              `json:"validated_at"`
}

// ValidationIssue represents a specific validation issue
type ValidationIssue struct {
	Type        string                 `json:"type"`     // "error", "warning", "info"
	Category    string                 `json:"category"` // "completeness", "format", "content", "compliance"
	Description string                 `json:"description"`
	Location    string                 `json:"location,omitempty"`
	Severity    string                 `json:"severity"` // "high", "medium", "low"
	Suggestion  string                 `json:"suggestion,omitempty"`
	Metadata    map[string]interface{} `json:"metadata,omitempty"`
}

// validateEvidenceFile validates a specific evidence file
func (e *EvidenceValidatorTool) validateEvidenceFile(ctx context.Context, filePath string, validationLevel string) (*EvidenceValidationResult, error) {
	// Check if file exists and is safe to read
	if !e.isPathSafe(filePath) {
		return nil, fmt.Errorf("unsafe path: %s", filePath)
	}

	// Read file content
	content, err := readLocalEvidenceFile(filePath, e.config.Storage.DataDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("evidence file does not exist: %s", filePath)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read evidence file: %w", err)
	}

	e.logger.Info("Loaded evidence file",
		logger.Field{Key: "file", Value: filePath},
		logger.Field{Key: "size", Value: len(content)})

	// Detect format
	format := e.detectFormat(filePath, string(content))

	// Create validation result
	result := &EvidenceValidationResult{
		Issues:          []ValidationIssue{},
		Recommendations: []string{},
		Details: map[string]interface{}{
			"file_path": filePath,
			"file_size": len(content),
			"format":    format,
			"task_id":   e.extractTaskIDFromContent(ctx, string(content)),
		},
		ValidatedAt: time.Now(),
	}

	e.checkContent(string(content), format, validationLevel, result)

	// Calculate scores
	e.calculateScores(result)

	// Generate summary
	e.generateSummary(result)

	return result, nil
}

// validateTaskEvidence validates evidence for a specific task
func (e *EvidenceValidatorTool) validateTaskEvidence(ctx context.Context, taskRef string, validationLevel string) (*EvidenceValidationResult, error) {
	// Resolve task ID - the data service resolves task_ref (native
	// reference, external ID, or raw task ID) via the canonical storage
	// resolver.
	task, err := e.dataService.GetEvidenceTask(ctx, taskRef)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve task ID: %w", err)
	}
	taskID := task.ID

	window, files, err := e.latestWindow(task.ReferenceID)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no evidence found for task %s", taskRef)
	}
	names := []string{}
	result := &EvidenceValidationResult{Issues: []ValidationIssue{}, Recommendations: []string{}, ValidatedAt: time.Now()}
	for _, file := range files {
		names = append(names, file.Name)
		start := len(result.Issues)
		content, readErr := naming.ReadRegularFile(file.Path)
		if readErr != nil {
			result.Issues = append(result.Issues, ValidationIssue{
				Type: "error", Category: "format", Severity: "high",
				Description: "The file cannot be read: " + readErr.Error(),
			})
		} else {
			e.checkContent(string(content), e.detectFormat(file.Path, string(content)), validationLevel, result)
		}
		for k := start; k < len(result.Issues); k++ {
			result.Issues[k].Location = file.Name
		}
	}
	result.Details = map[string]interface{}{
		"task_ref": taskRef, "task_id": taskID, "window": window, "files_count": len(files), "files": names,
	}
	if task.Framework != "" {
		result.Details["framework"] = task.Framework
	}

	// Calculate scores
	e.calculateScores(result)

	// Generate summary
	e.generateSummary(result)

	return result, nil
}

// latestWindow returns the files of the task's newest window that has any.
func (e *EvidenceValidatorTool) latestWindow(reference string) (string, []naming.WindowFile, error) {
	root := e.config.Storage.Paths.WithDefaults().ResolveRelativeTo(e.config.Storage.DataDir).Evidence
	folders, err := naming.ReadFolders(root)
	if err != nil {
		return "", nil, err
	}
	windows := map[string]bool{}
	for _, dir := range folders.TaskDirs(reference) {
		entries, readErr := os.ReadDir(dir)
		if readErr != nil {
			return "", nil, readErr
		}
		for _, entry := range entries {
			if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
				windows[entry.Name()] = true
			}
		}
	}
	names := make([]string, 0, len(windows))
	for name := range windows {
		names = append(names, name)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	for _, name := range names {
		files, err := folders.WindowFiles(reference, name)
		if err != nil {
			return "", nil, err
		}
		if len(files) > 0 {
			return name, files, nil
		}
	}
	return "", nil, nil
}

// Validation methods

// checkContent runs the checks of a validation level on one text.
func (e *EvidenceValidatorTool) checkContent(content, format, level string, result *EvidenceValidationResult) {
	if reason := notevidence.Reason([]byte(content)); reason != "" {
		result.Issues = append(result.Issues, ValidationIssue{
			Type: "error", Category: "content", Severity: "high", Description: reason, Suggestion: "Delete the file and collect the evidence again",
		})
	}
	e.validateFormat(content, format, result)
	e.validateCompleteness(content, result)
	if level == "standard" || level == "comprehensive" {
		e.validateContent(content, result)
		e.validateSources(content, result)
	}
	if level == "comprehensive" {
		e.validateCompliance(content, result)
		e.validateMetadata(content, result)
	}
}

func (e *EvidenceValidatorTool) validateFormat(content, format string, result *EvidenceValidationResult) {
	// Check if content matches expected format
	switch format {
	case "markdown":
		if !strings.Contains(content, "#") && !strings.Contains(content, "**") {
			result.Issues = append(result.Issues, ValidationIssue{
				Type:        "warning",
				Category:    "format",
				Description: "Content appears to be markdown but lacks markdown formatting",
				Severity:    "low",
				Suggestion:  "Add markdown headers and formatting for better readability",
			})
		}
	case "json":
		var jsonData interface{}
		if err := json.Unmarshal([]byte(content), &jsonData); err != nil {
			result.Issues = append(result.Issues, ValidationIssue{
				Type:        "error",
				Category:    "format",
				Description: fmt.Sprintf("Invalid JSON format: %s", err.Error()),
				Severity:    "high",
				Suggestion:  "Fix JSON syntax errors",
			})
		}
	case "csv":
		lines := strings.Split(content, "\n")
		if len(lines) < 2 {
			result.Issues = append(result.Issues, ValidationIssue{
				Type:        "warning",
				Category:    "format",
				Description: "CSV file has less than 2 lines (header and data expected)",
				Severity:    "medium",
				Suggestion:  "Add CSV header row and data rows",
			})
		}
	}
}

func (e *EvidenceValidatorTool) validateCompleteness(content string, result *EvidenceValidationResult) {
	// Check minimum content length
	if len(content) < 100 {
		result.Issues = append(result.Issues, ValidationIssue{
			Type:        "warning",
			Category:    "completeness",
			Description: fmt.Sprintf("Content is very short (%d characters)", len(content)),
			Severity:    "medium",
			Suggestion:  "Add more detailed evidence content",
		})
	}

	// Check for required sections in markdown content
	if strings.Contains(content, "#") {
		requiredSections := []string{"evidence", "compliance", "description"}
		missingCount := 0

		contentLower := strings.ToLower(content)
		for _, section := range requiredSections {
			if !strings.Contains(contentLower, section) {
				missingCount++
			}
		}

		if missingCount > 0 {
			result.Issues = append(result.Issues, ValidationIssue{
				Type:        "warning",
				Category:    "completeness",
				Description: fmt.Sprintf("Missing %d expected sections in evidence", missingCount),
				Severity:    "medium",
				Suggestion:  "Include sections for evidence description, compliance details, and supporting data",
			})
		}
	}
}

func (e *EvidenceValidatorTool) validateContent(content string, result *EvidenceValidationResult) {
	// Check for placeholder text
	placeholders := []string{"TODO", "TBD", "PLACEHOLDER", "FIXME", "XXX"}
	for _, placeholder := range placeholders {
		if strings.Contains(strings.ToUpper(content), placeholder) {
			result.Issues = append(result.Issues, ValidationIssue{
				Type:        "warning",
				Category:    "content",
				Description: fmt.Sprintf("Content contains placeholder text: %s", placeholder),
				Severity:    "medium",
				Suggestion:  "Replace placeholder text with actual evidence content",
			})
		}
	}

	// Check for sensitive data patterns (basic check)
	sensitivePatterns := []string{
		`\b\d{4}[-\s]?\d{4}[-\s]?\d{4}[-\s]?\d{4}\b`, // Credit card
		`\b\d{3}-?\d{2}-?\d{4}\b`,                    // SSN
		`password\s*[:=]\s*\S+`,                      // Password
		`api[_-]?key\s*[:=]\s*\S+`,                   // API key
	}

	for i, pattern := range sensitivePatterns {
		if matched, _ := regexp.MatchString(pattern, strings.ToLower(content)); matched {
			severityMap := []string{"high", "high", "high", "high"}
			typeMap := []string{"Credit Card", "SSN", "Password", "API Key"}

			result.Issues = append(result.Issues, ValidationIssue{
				Type:        "error",
				Category:    "content",
				Description: fmt.Sprintf("Potential sensitive data detected: %s", typeMap[i]),
				Severity:    severityMap[i],
				Suggestion:  "Remove or redact sensitive information",
			})
		}
	}
}

func (e *EvidenceValidatorTool) validateSources(content string, result *EvidenceValidationResult) {
	// Check for source citations or references
	sourceIndicators := []string{"source:", "from:", "reference:", "based on:", "according to:"}
	hasSourceIndicator := false

	contentLower := strings.ToLower(content)
	for _, indicator := range sourceIndicators {
		if strings.Contains(contentLower, indicator) {
			hasSourceIndicator = true
			break
		}
	}

	if !hasSourceIndicator {
		result.Issues = append(result.Issues, ValidationIssue{
			Type:        "warning",
			Category:    "completeness",
			Description: "Evidence lacks clear source references or citations",
			Severity:    "medium",
			Suggestion:  "Add source references to validate evidence authenticity",
		})
	}
}

func (e *EvidenceValidatorTool) validateCompliance(content string, result *EvidenceValidationResult) {
	// Check for compliance framework references
	frameworks := []string{"soc2", "iso27001", "gdpr", "hipaa", "pci", "sox"}
	hasFrameworkRef := false

	contentLower := strings.ToLower(content)
	for _, framework := range frameworks {
		if strings.Contains(contentLower, framework) {
			hasFrameworkRef = true
			break
		}
	}

	if !hasFrameworkRef {
		result.Issues = append(result.Issues, ValidationIssue{
			Type:        "info",
			Category:    "compliance",
			Description: "Evidence does not reference specific compliance frameworks",
			Severity:    "low",
			Suggestion:  "Consider adding framework-specific compliance references",
		})
	}
}

func (e *EvidenceValidatorTool) validateMetadata(content string, result *EvidenceValidationResult) {
	// Check for metadata indicators
	metadataIndicators := []string{"generated", "collected", "date:", "version:", "author:"}
	metadataCount := 0

	contentLower := strings.ToLower(content)
	for _, indicator := range metadataIndicators {
		if strings.Contains(contentLower, indicator) {
			metadataCount++
		}
	}

	if metadataCount < 2 {
		result.Issues = append(result.Issues, ValidationIssue{
			Type:        "info",
			Category:    "completeness",
			Description: "Evidence lacks sufficient metadata (date, source, version, etc.)",
			Severity:    "low",
			Suggestion:  "Add metadata including generation date, source, and version information",
		})
	}
}

// calculateScores takes 20 points for an error and 10 for a warning: from the
// completeness score for what is missing, and from the quality score for the rest.
func (e *EvidenceValidatorTool) calculateScores(result *EvidenceValidationResult) {
	errorCount, warningCount := 0, 0
	result.CompletenessScore, result.QualityScore = 100, 100
	for _, issue := range result.Issues {
		points := 0.0
		switch issue.Type {
		case "error":
			errorCount++
			points = 50
		case "warning":
			warningCount++
			points = 10
		}
		if issue.Category == "completeness" {
			result.CompletenessScore = max(0, result.CompletenessScore-points)
		} else {
			result.QualityScore = max(0, result.QualityScore-points)
		}
		if issue.Suggestion != "" && !slices.Contains(result.Recommendations, issue.Suggestion) {
			result.Recommendations = append(result.Recommendations, issue.Suggestion)
		}
	}

	// Determine overall status
	if errorCount > 0 {
		result.OverallStatus = "failed"
	} else if warningCount > 3 {
		result.OverallStatus = "needs_improvement"
	} else if warningCount > 0 {
		result.OverallStatus = "passed_with_warnings"
	} else {
		result.OverallStatus = "passed"
	}
}

func (e *EvidenceValidatorTool) generateSummary(result *EvidenceValidationResult) {
	var summary strings.Builder

	summary.WriteString(fmt.Sprintf("Evidence validation completed with status: %s\n", result.OverallStatus))
	summary.WriteString(fmt.Sprintf("Completeness Score: %.1f/100\n", result.CompletenessScore))
	summary.WriteString(fmt.Sprintf("Quality Score: %.1f/100\n", result.QualityScore))

	if len(result.Issues) > 0 {
		summary.WriteString(fmt.Sprintf("\nFound %d issues:\n", len(result.Issues)))

		errorCount := 0
		warningCount := 0
		infoCount := 0

		for _, issue := range result.Issues {
			switch issue.Type {
			case "error":
				errorCount++
			case "warning":
				warningCount++
			case "info":
				infoCount++
			}
		}

		if errorCount > 0 {
			summary.WriteString(fmt.Sprintf("- %d errors (must be fixed)\n", errorCount))
		}
		if warningCount > 0 {
			summary.WriteString(fmt.Sprintf("- %d warnings (should be addressed)\n", warningCount))
		}
		if infoCount > 0 {
			summary.WriteString(fmt.Sprintf("- %d info items (optional improvements)\n", infoCount))
		}
	} else {
		summary.WriteString("\nNo issues found.")
	}

	if len(result.Recommendations) > 0 {
		summary.WriteString(fmt.Sprintf("\n%d recommendations provided for improvement.", len(result.Recommendations)))
	}

	result.Summary = summary.String()
}

// Utility methods

func (e *EvidenceValidatorTool) isPathSafe(path string) bool {
	return isLocalEvidencePath(path, e.config.Storage.DataDir)
}

func (e *EvidenceValidatorTool) detectFormat(filePath, content string) string {
	ext := strings.ToLower(filepath.Ext(filePath))

	switch ext {
	case ".md", ".markdown":
		return "markdown"
	case ".json":
		return "json"
	case ".csv":
		return "csv"
	case ".txt":
		return "text"
	default:
		// Try to detect from content
		if strings.HasPrefix(strings.TrimSpace(content), "{") || strings.HasPrefix(strings.TrimSpace(content), "[") {
			return "json"
		}
		if strings.Contains(content, "#") && strings.Contains(content, "**") {
			return "markdown"
		}
		if strings.Contains(content, ",") && len(strings.Split(content, "\n")) > 1 {
			return "csv"
		}
		return "text"
	}
}

func (e *EvidenceValidatorTool) extractTaskIDFromContent(ctx context.Context, content string) string {
	// Try to extract task ID from content
	// Look for patterns like "ET1", "task 123", "ID: 123", etc.

	lines := strings.Split(content, "\n")
	for _, line := range lines[:min(10, len(lines))] { // Check first 10 lines
		if strings.Contains(strings.ToLower(line), "task") || strings.Contains(strings.ToLower(line), "et") {
			// Try to find ET reference
			re := regexp.MustCompile(`ET(\d+)`)
			matches := re.FindStringSubmatch(strings.ToUpper(line))
			if len(matches) > 1 {
				// Resolve the extracted ET reference through the canonical
				// storage resolver rather than an arithmetic offset.
				if task, err := e.dataService.GetEvidenceTask(ctx, matches[0]); err == nil {
					return task.ID
				}
			}
		}
	}

	return "" // Unknown task ID
}

// Helper functions
