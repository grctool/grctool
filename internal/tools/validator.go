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
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/storage"
)

// ValidationError represents a validation error with detailed context
type ValidationError struct {
	Field   string `json:"field"`
	Value   string `json:"value"`
	Rule    string `json:"rule"`
	Message string `json:"message"`
}

// Error implements the error interface
func (v ValidationError) Error() string {
	return fmt.Sprintf("validation error on field '%s': %s", v.Field, v.Message)
}

// ValidationResult contains the results of input validation
type ValidationResult struct {
	Valid      bool              `json:"valid"`
	Errors     []ValidationError `json:"errors,omitempty"`
	Warnings   []ValidationError `json:"warnings,omitempty"`
	Normalized map[string]string `json:"normalized,omitempty"`
}

// Validator provides input validation and path safety checks
type Validator struct {
	dataDir string
	storage *storage.Storage
}

// NewValidator creates a new validator with the specified data directory
func NewValidator(dataDir string) *Validator {
	// Initialize storage for task-reference resolution. Ignore errors for now
	// to maintain backward compatibility; a nil storage degrades
	// ValidateTaskReference to an explicit error rather than a panic.
	st, _ := storage.NewStorage(config.StorageConfig{DataDir: dataDir})

	return &Validator{
		dataDir: dataDir,
		storage: st,
	}
}

// ValidateTaskReference validates and normalizes task references
func (v *Validator) ValidateTaskReference(taskRef string) (*ValidationResult, error) {
	result := &ValidationResult{
		Valid:      true,
		Errors:     []ValidationError{},
		Warnings:   []ValidationError{},
		Normalized: make(map[string]string),
	}

	if taskRef == "" {
		result.Valid = false
		result.Errors = append(result.Errors, ValidationError{
			Field:   "task_ref",
			Value:   taskRef,
			Rule:    "required",
			Message: "task reference is required",
		})
		return result, nil
	}

	// Normalize task reference
	normalized, warning, err := v.normalizeTaskReference(taskRef)
	if err != nil {
		result.Valid = false
		result.Errors = append(result.Errors, ValidationError{
			Field:   "task_ref",
			Value:   taskRef,
			Rule:    "format",
			Message: err.Error(),
		})
		return result, nil
	}

	result.Normalized["task_ref"] = normalized

	if warning != "" {
		result.Warnings = append(result.Warnings, ValidationError{
			Field:   "task_ref",
			Value:   taskRef,
			Rule:    "format",
			Message: warning,
		})
	}

	return result, nil
}

// normalizeTaskReference resolves a task reference to its canonical task ID
// using the internal/storage resolver, which understands native references
// (ET-1, ET1, ET 1), raw task IDs, and provider external IDs. It never
// derives a task ID from an arithmetic offset; an unresolvable reference is
// reported via the resolver's not-found error.
func (v *Validator) normalizeTaskReference(taskRef string) (string, string, error) {
	trimmed := strings.TrimSpace(taskRef)

	if v.storage == nil {
		return "", "", fmt.Errorf("evidence task storage unavailable for data directory %q", v.dataDir)
	}

	task, err := v.storage.GetEvidenceTask(trimmed)
	if err != nil {
		return "", "", err
	}

	if task.ID == trimmed {
		return task.ID, "", nil
	}

	return task.ID, fmt.Sprintf("resolved %s to task ID %s", trimmed, task.ID), nil
}

// NormalizeReferenceID normalizes reference IDs to standardized format
// Evidence: ET-0001, ET-0104 (4-digit zero-padded)
// Policy: POL-0001, POL-0002 (4-digit zero-padded)
// Control: AC-01, CC-01_1, SO-19 (2-digit zero-padded, underscore for subsections)
func (v *Validator) NormalizeReferenceID(refID string, docType string) (string, error) {
	return domain.NormalizeReferenceID(refID, docType)
}

// ValidatePathSafety ensures paths are safe and within allowed boundaries
func (v *Validator) ValidatePathSafety(path string) (*ValidationResult, error) {
	result := &ValidationResult{
		Valid:      true,
		Errors:     []ValidationError{},
		Warnings:   []ValidationError{},
		Normalized: make(map[string]string),
	}

	if path == "" {
		result.Valid = false
		result.Errors = append(result.Errors, ValidationError{
			Field:   "path",
			Value:   path,
			Rule:    "required",
			Message: "path is required",
		})
		return result, nil
	}

	// Clean and normalize the path
	cleanPath := filepath.Clean(path)
	result.Normalized["path"] = cleanPath

	// Check for path traversal attempts
	if strings.Contains(cleanPath, "..") {
		result.Valid = false
		result.Errors = append(result.Errors, ValidationError{
			Field:   "path",
			Value:   path,
			Rule:    "no_traversal",
			Message: "path traversal not allowed (contains '..')",
		})
		return result, nil
	}

	// Check for absolute paths when relative expected
	if filepath.IsAbs(cleanPath) {
		result.Valid = false
		result.Errors = append(result.Errors, ValidationError{
			Field:   "path",
			Value:   path,
			Rule:    "relative_only",
			Message: "absolute paths not allowed, use relative paths under data directory",
		})
		return result, nil
	}

	// Ensure path would be under data directory
	if v.dataDir != "" {
		fullPath := filepath.Join(v.dataDir, cleanPath)
		absDataDir, err := filepath.Abs(v.dataDir)
		if err != nil {
			return result, fmt.Errorf("failed to resolve data directory: %w", err)
		}

		absFullPath, err := filepath.Abs(fullPath)
		if err != nil {
			return result, fmt.Errorf("failed to resolve full path: %w", err)
		}

		// Check if the resolved path is under data directory
		if !strings.HasPrefix(absFullPath, absDataDir+string(filepath.Separator)) &&
			absFullPath != absDataDir {
			result.Valid = false
			result.Errors = append(result.Errors, ValidationError{
				Field:   "path",
				Value:   path,
				Rule:    "under_data_dir",
				Message: fmt.Sprintf("path must be under data directory: %s", absDataDir),
			})
			return result, nil
		}
	}

	// Check for potentially dangerous paths
	dangerousPaths := []string{
		"/etc", "/proc", "/sys", "/dev",
		"etc/", "proc/", "sys/", "dev/",
		".ssh", ".git", ".env",
	}

	lowerPath := strings.ToLower(cleanPath)
	for _, dangerous := range dangerousPaths {
		if strings.Contains(lowerPath, dangerous) {
			result.Valid = false
			result.Errors = append(result.Errors, ValidationError{
				Field:   "path",
				Value:   path,
				Rule:    "no_dangerous_paths",
				Message: fmt.Sprintf("path contains potentially dangerous component: %s", dangerous),
			})
			return result, nil
		}
	}

	return result, nil
}

// ValidateParameters validates a map of parameters
func (v *Validator) ValidateParameters(params map[string]interface{}, rules map[string]ValidationRule) (*ValidationResult, error) {
	result := &ValidationResult{
		Valid:      true,
		Errors:     []ValidationError{},
		Warnings:   []ValidationError{},
		Normalized: make(map[string]string),
	}

	// Check required parameters
	for field, rule := range rules {
		value, exists := params[field]

		if rule.Required && !exists {
			result.Valid = false
			result.Errors = append(result.Errors, ValidationError{
				Field:   field,
				Value:   "",
				Rule:    "required",
				Message: fmt.Sprintf("required parameter '%s' is missing", field),
			})
			continue
		}

		if !exists {
			continue // Skip validation for optional missing parameters
		}

		// Validate parameter value
		if err := v.validateParameterValue(field, value, rule, result); err != nil {
			return result, err
		}
	}

	return result, nil
}

// ValidationRule defines validation rules for parameters
type ValidationRule struct {
	Required      bool     `json:"required"`
	Type          string   `json:"type"` // "string", "int", "float", "bool", "path"
	MinLength     int      `json:"min_length,omitempty"`
	MaxLength     int      `json:"max_length,omitempty"`
	Pattern       string   `json:"pattern,omitempty"`
	AllowedValues []string `json:"allowed_values,omitempty"`
	PathSafety    bool     `json:"path_safety,omitempty"`
	// Range bounds an "int" or "float" value, inclusive. MinLength and
	// MaxLength count characters and do not limit a number's value.
	Range *NumberRange `json:"range,omitempty"`
}

// NumberRange is an inclusive numeric range.
type NumberRange struct {
	Min float64 `json:"min"`
	Max float64 `json:"max"`
}

// validateParameterValue validates a single parameter value
func (v *Validator) validateParameterValue(field string, value interface{}, rule ValidationRule, result *ValidationResult) error {
	valueStr := fmt.Sprintf("%v", value)

	// Type validation
	switch rule.Type {
	case "string":
		if _, ok := value.(string); !ok {
			result.Valid = false
			result.Errors = append(result.Errors, ValidationError{
				Field:   field,
				Value:   valueStr,
				Rule:    "type",
				Message: "must be a string",
			})
		}
	case "int":
		if _, err := strconv.Atoi(valueStr); err != nil {
			result.Valid = false
			result.Errors = append(result.Errors, ValidationError{
				Field:   field,
				Value:   valueStr,
				Rule:    "type",
				Message: "must be an integer",
			})
		}
	case "float":
		if _, err := strconv.ParseFloat(valueStr, 64); err != nil {
			result.Valid = false
			result.Errors = append(result.Errors, ValidationError{
				Field:   field,
				Value:   valueStr,
				Rule:    "type",
				Message: "must be a number",
			})
		}
	case "bool":
		if _, err := strconv.ParseBool(valueStr); err != nil {
			result.Valid = false
			result.Errors = append(result.Errors, ValidationError{
				Field:   field,
				Value:   valueStr,
				Rule:    "type",
				Message: "must be a boolean",
			})
		}
	case "path":
		if rule.PathSafety {
			pathResult, err := v.ValidatePathSafety(valueStr)
			if err != nil {
				return err
			}
			if !pathResult.Valid {
				result.Valid = false
				result.Errors = append(result.Errors, pathResult.Errors...)
			}
			if pathResult.Normalized["path"] != "" {
				result.Normalized[field] = pathResult.Normalized["path"]
			}
		}
	}

	// Range validation for numbers. A value that is not a number was already
	// reported by the type check.
	if rule.Range != nil {
		if n, err := strconv.ParseFloat(valueStr, 64); err == nil && !(n >= rule.Range.Min && n <= rule.Range.Max) {
			result.Valid = false
			result.Errors = append(result.Errors, ValidationError{
				Field:   field,
				Value:   valueStr,
				Rule:    "range",
				Message: fmt.Sprintf("must be between %v and %v", rule.Range.Min, rule.Range.Max),
			})
		}
	}

	// Length validation for strings
	if rule.MinLength > 0 && len(valueStr) < rule.MinLength {
		result.Valid = false
		result.Errors = append(result.Errors, ValidationError{
			Field:   field,
			Value:   valueStr,
			Rule:    "min_length",
			Message: fmt.Sprintf("must be at least %d characters long", rule.MinLength),
		})
	}

	if rule.MaxLength > 0 && len(valueStr) > rule.MaxLength {
		result.Valid = false
		result.Errors = append(result.Errors, ValidationError{
			Field:   field,
			Value:   valueStr,
			Rule:    "max_length",
			Message: fmt.Sprintf("must be no more than %d characters long", rule.MaxLength),
		})
	}

	// Pattern validation
	if rule.Pattern != "" {
		matched, err := regexp.MatchString(rule.Pattern, valueStr)
		if err != nil {
			return fmt.Errorf("invalid regex pattern: %w", err)
		}
		if !matched {
			result.Valid = false
			result.Errors = append(result.Errors, ValidationError{
				Field:   field,
				Value:   valueStr,
				Rule:    "pattern",
				Message: fmt.Sprintf("does not match required pattern: %s", rule.Pattern),
			})
		}
	}

	// Allowed values validation
	if len(rule.AllowedValues) > 0 {
		found := false
		for _, allowed := range rule.AllowedValues {
			if valueStr == allowed {
				found = true
				break
			}
		}
		if !found {
			result.Valid = false
			result.Errors = append(result.Errors, ValidationError{
				Field:   field,
				Value:   valueStr,
				Rule:    "allowed_values",
				Message: fmt.Sprintf("must be one of: %s", strings.Join(rule.AllowedValues, ", ")),
			})
		}
	}

	return nil
}
