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
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGoogleEvidenceMappingsValidation(t *testing.T) {
	log, _ := logger.NewZerologLogger(&logger.Config{
		Level:  logger.InfoLevel,
		Format: "text",
		Output: "stdout",
	})

	cfg := &config.Config{}
	loader := NewGoogleEvidenceMappingsLoader(cfg, log)

	t.Run("ValidateEmptyMappings", func(t *testing.T) {
		mappings := &GoogleEvidenceMappings{
			EvidenceMappings: make(map[string]EvidenceMapping),
		}

		err := loader.validateMappings(mappings)
		if err == nil {
			t.Error("Expected validation error for empty mappings")
		}
	})

	t.Run("ValidateTaskRefMismatch", func(t *testing.T) {
		mappings := &GoogleEvidenceMappings{
			EvidenceMappings: map[string]EvidenceMapping{
				"ET54": {
					TaskRef:    "ET55", // Mismatch
					SourceType: "google_docs",
					Documents: []DocumentConfig{
						{
							DocumentID:   "test-doc",
							DocumentType: "docs",
						},
					},
				},
			},
		}

		err := loader.validateMappings(mappings)
		if err == nil {
			t.Error("Expected validation error for task ref mismatch")
		}
	})

	t.Run("ValidateMissingSourceType", func(t *testing.T) {
		mappings := &GoogleEvidenceMappings{
			EvidenceMappings: map[string]EvidenceMapping{
				"ET54": {
					TaskRef: "ET54",
					// SourceType missing
					Documents: []DocumentConfig{
						{
							DocumentID:   "test-doc",
							DocumentType: "docs",
						},
					},
				},
			},
		}

		err := loader.validateMappings(mappings)
		if err == nil {
			t.Error("Expected validation error for missing source type")
		}
	})

	t.Run("ValidateMissingDocuments", func(t *testing.T) {
		mappings := &GoogleEvidenceMappings{
			EvidenceMappings: map[string]EvidenceMapping{
				"ET54": {
					TaskRef:    "ET54",
					SourceType: "google_docs",
					Documents:  []DocumentConfig{}, // Empty
				},
			},
		}

		err := loader.validateMappings(mappings)
		if err == nil {
			t.Error("Expected validation error for missing documents")
		}
	})
}

func TestGoogleWorkspaceToolWithMappings(t *testing.T) {
	// Create test directory
	tempDir := t.TempDir()
	credentialsPath := filepath.Join(tempDir, "credentials.json")
	err := os.WriteFile(credentialsPath, []byte("{}"), 0644)
	require.NoError(t, err)

	// Create test mappings file
	mappingsPath := filepath.Join(tempDir, "google_evidence_mappings.yaml")
	mappingsContent := `
google_workspace:
  default_extraction_rules:
    include_metadata: true
    include_revisions: false
    max_results: 20
  auth:
    credentials_path: "` + credentialsPath + `"

evidence_mappings:
  ET-101:
    task_ref: "ET-101"
    description: "Quarterly access review documentation"
    source_type: "google_workspace"
    priority: "high"
    documents:
      - document_id: "1BxiMVs0XRA5nFMdKvBdBZjgmUUqptlbs74OgvE2upms"
        document_name: "Q2 2023 Access Review"
        document_type: "sheets"
        extraction_rules:
          include_metadata: true
          sheet_range: "A1:F100"
        validation:
          min_rows: 10
          required_headers: ["Employee", "System", "Access Level"]
          min_content_length: 500

metadata:
  version: "1.0"
  created_date: "2023-01-01"
  updated_date: "2023-06-01"
  created_by: "Security Team"
  refresh_schedule:
    ET-101: "monthly"

cache_settings:
  enable_content_cache: true
  cache_duration: "24h"
  rate_limits:
    requests_per_minute: 60
    concurrent_requests: 5
`
	err = os.WriteFile(mappingsPath, []byte(mappingsContent), 0644)
	require.NoError(t, err)

	// Create test config
	cfg := &config.Config{
		Storage: config.StorageConfig{
			DataDir: tempDir,
		},
	}

	cfgLogger := &logger.Config{
		Level:  logger.ErrorLevel,
		Format: "text",
		Output: "stdout",
	}
	log, err := logger.New(cfgLogger)
	require.NoError(t, err)

	t.Run("Mappings Loader", func(t *testing.T) {
		loader := NewGoogleEvidenceMappingsLoader(cfg, log)

		// Test loading mappings
		mappings, err := loader.LoadMappings()
		require.NoError(t, err)
		assert.NotNil(t, mappings)
		assert.Equal(t, "1.0", mappings.Metadata.Version)
		assert.Len(t, mappings.EvidenceMappings, 1)

		// Test getting specific mapping
		mapping, err := loader.GetMappingForTask("ET-101")
		require.NoError(t, err)
		assert.Equal(t, "ET-101", mapping.TaskRef)
		assert.Equal(t, "high", mapping.Priority)
		assert.Len(t, mapping.Documents, 1)

		// Test mapping not found
		_, err = loader.GetMappingForTask("NONEXISTENT")
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "no mapping found")

		// Test supported task refs
		taskRefs, err := loader.GetSupportedTaskRefs()
		require.NoError(t, err)
		assert.Contains(t, taskRefs, "ET-101")

		// Test document validation
		err = loader.ValidateDocumentAccess(mapping)
		assert.NoError(t, err)

		// Test parameter transformation
		params, err := loader.TransformToGoogleAPIParams(mapping, 0)
		require.NoError(t, err)
		assert.Equal(t, "1BxiMVs0XRA5nFMdKvBdBZjgmUUqptlbs74OgvE2upms", params["document_id"])
		assert.Equal(t, "sheets", params["document_type"])
		assert.NotNil(t, params["extraction_rules"])

		extractionRules := params["extraction_rules"].(map[string]interface{})
		assert.Equal(t, true, extractionRules["include_metadata"])
		assert.Equal(t, "A1:F100", extractionRules["sheet_range"])
	})

	t.Run("Enhanced Tool with Mappings", func(t *testing.T) {
		enhancedTool := NewGoogleWorkspaceToolWithMappings(cfg, log)

		// Test getting supported evidence tasks
		tasks, err := enhancedTool.GetSupportedEvidenceTasks()
		require.NoError(t, err)
		assert.Contains(t, tasks, "ET-101")

		// Test getting task mapping info
		mapping, err := enhancedTool.GetTaskMappingInfo("ET-101")
		require.NoError(t, err)
		assert.Equal(t, "ET-101", mapping.TaskRef)

		// Test refresh mappings
		enhancedTool.RefreshMappings() // Should not error
	})

	t.Run("Document Content Validation", func(t *testing.T) {
		enhancedTool := NewGoogleWorkspaceToolWithMappings(cfg, log)

		// Create test document config
		docConfig := DocumentConfig{
			DocumentID:   "test-doc",
			DocumentName: "Test Document",
			DocumentType: "sheets",
			Validation: GoogleValidationRules{
				MinContentLength: 100,
				RequiredKeywords: []string{"access", "review"},
				MinRows:          5,
			},
		}

		// Create test evidence source with valid content (longer than 100 characters)
		source := &models.EvidenceSource{
			Content: "This document contains access review information with all required keywords. This is a comprehensive document that provides detailed access control review procedures and guidelines for security compliance. The content meets all minimum length requirements.",
			Metadata: map[string]interface{}{
				"modified_at": time.Now(),
			},
		}

		validation := enhancedTool.validateDocumentContent(docConfig, source)
		assert.True(t, validation["passed"].(bool))
		assert.Empty(t, validation["errors"].([]string))

		// Test with invalid content (too short)
		source.Content = "Short"
		validation = enhancedTool.validateDocumentContent(docConfig, source)
		assert.False(t, validation["passed"].(bool))
		errors := validation["errors"].([]string)
		assert.Len(t, errors, 1)
		assert.Contains(t, errors[0], "Content length")

		// Test with missing keywords
		source.Content = strings.Repeat("A", 200) // Long enough but missing keywords
		validation = enhancedTool.validateDocumentContent(docConfig, source)
		assert.True(t, validation["passed"].(bool)) // Passes because missing keywords are warnings, not errors
		warnings := validation["warnings"].([]string)
		assert.Len(t, warnings, 2) // Two missing keywords
	})
}

func TestExtractionRulesDefaults(t *testing.T) {
	tempDir := t.TempDir()

	// Create minimal mappings file to test defaults
	mappingsPath := filepath.Join(tempDir, "google_evidence_mappings.yaml")
	mappingsContent := `
google_workspace:
  default_extraction_rules:
    include_metadata: true
    max_results: 50

evidence_mappings:
  ET-TEST:
    task_ref: "ET-TEST"
    description: "Test mapping"
    source_type: "google_workspace"
    priority: "medium"
    documents:
      - document_id: "test-doc"
        document_name: "Test Document"
        document_type: "docs"
        # No extraction_rules specified - should inherit defaults

metadata:
  version: "1.0"
`
	err := os.WriteFile(mappingsPath, []byte(mappingsContent), 0644)
	require.NoError(t, err)

	cfg := &config.Config{
		Storage: config.StorageConfig{
			DataDir: tempDir,
		},
	}

	cfgLogger := &logger.Config{
		Level:  logger.ErrorLevel,
		Format: "text",
		Output: "stdout",
	}
	log, err := logger.New(cfgLogger)
	require.NoError(t, err)

	loader := NewGoogleEvidenceMappingsLoader(cfg, log)

	mappings, err := loader.LoadMappings()
	require.NoError(t, err)

	mapping := mappings.EvidenceMappings["ET-TEST"]
	doc := mapping.Documents[0]

	// Check that defaults were applied
	assert.True(t, doc.ExtractionRules.IncludeMetadata)
	assert.Equal(t, 50, doc.ExtractionRules.MaxResults)
}
