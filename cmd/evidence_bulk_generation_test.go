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

package cmd

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/naming"
	"github.com/grctool/grctool/internal/services/evidence"
	"github.com/grctool/grctool/internal/storage"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Test helper to setup test config and storage
func setupBulkGenerationTestEnv(t *testing.T) (string, *config.Config, *storage.Storage) {
	tempDir := t.TempDir()

	// Create necessary directories
	require.NoError(t, os.MkdirAll(filepath.Join(tempDir, "evidence_tasks"), 0755))
	require.NoError(t, os.MkdirAll(filepath.Join(tempDir, "controls"), 0755))
	require.NoError(t, os.MkdirAll(filepath.Join(tempDir, "evidence"), 0755))

	configFile := filepath.Join(tempDir, ".grctool.yaml")
	configContent := fmt.Sprintf(`
tugboat:
  base_url: "https://api-my.tugboatlogic.com"
  org_id: "13888"
  timeout: "30s"

storage:
  data_dir: "%s"
`, tempDir)

	require.NoError(t, os.WriteFile(configFile, []byte(configContent), 0644))

	// Load config using standard Load() which reads from default locations
	// We'll rely on the test setting GRCTOOL_CONFIG env var
	cfg := &config.Config{
		Storage: config.StorageConfig{
			DataDir: tempDir,
		},
		Tugboat: config.TugboatConfig{
			BaseURL: "https://api-my.tugboatlogic.com",
			OrgID:   "13888",
		},
	}

	// Initialize storage
	stor, err := storage.NewStorage(cfg.Storage)
	require.NoError(t, err)

	return tempDir, cfg, stor
}

// TestIdentifyApplicableTools tests the tool identification logic
func TestIdentifyApplicableTools(t *testing.T) {
	tests := []struct {
		name          string
		task          *domain.EvidenceTask
		expectedTools []string
	}{
		{
			name: "GitHub repository access task",
			task: &domain.EvidenceTask{
				Name:        "GitHub Repository Access Controls",
				Description: "Document github repository permissions and team access",
			},
			expectedTools: []string{"github-permissions"},
		},
		{
			name: "Terraform infrastructure task",
			task: &domain.EvidenceTask{
				Name:        "Infrastructure Security Configuration",
				Description: "Analyze terraform configurations for security controls",
			},
			expectedTools: []string{"terraform-security-indexer", "terraform-security-analyzer"},
		},
		{
			name: "CI/CD workflow task",
			task: &domain.EvidenceTask{
				Name:        "CI/CD Security Controls",
				Description: "Document GitHub Actions workflow security and approval processes",
			},
			expectedTools: []string{"github-workflow-analyzer"},
		},
		{
			name: "Google Workspace task",
			task: &domain.EvidenceTask{
				Name:        "Document Access Control",
				Description: "Review Google Drive and Docs sharing permissions",
			},
			expectedTools: []string{"google-workspace"},
		},
		{
			name: "Multi-tool task",
			task: &domain.EvidenceTask{
				Name:        "Infrastructure and Repository Security",
				Description: "Analyze terraform infrastructure and github repository security controls",
			},
			expectedTools: []string{"github-permissions", "terraform-security-indexer", "terraform-security-analyzer"},
		},
		{
			name: "Manual task (no tools)",
			task: &domain.EvidenceTask{
				Name:        "Employee Training Records",
				Description: "Collect annual compliance training completion certificates and attestations",
			},
			expectedTools: []string{}, // Should not match automated tool keywords
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tools := identifyApplicableTools(tt.task)

			// Check that all expected tools are present
			for _, expectedTool := range tt.expectedTools {
				assert.Contains(t, tools, expectedTool, "Expected tool %s to be identified", expectedTool)
			}

			// If no tools expected, verify empty
			if len(tt.expectedTools) == 0 {
				assert.Empty(t, tools, "Expected no tools to be identified")
			}
		})
	}
}

// TestFormatContextAsMarkdown tests markdown context generation
func TestFormatContextAsMarkdown(t *testing.T) {
	task := &domain.EvidenceTask{
		ReferenceID:        "ET-0001",
		Name:               "Test Evidence Task",
		Framework:          "soc2",
		Priority:           "high",
		CollectionInterval: "quarterly",
		Description:        "Test task description",
	}

	context := &evidence.EvidenceGenerationContext{
		Task:             task,
		ApplicableTools:  []string{"github-permissions", "terraform-security-indexer"},
		ExistingEvidence: []string{"2024-Q4/evidence.csv"},
		PreviousWindows:  []string{"2024-Q4"},
		SourceLocations: map[string]string{
			"GitHub":    "example/repo",
			"Terraform": "2 path(s) configured",
		},
	}

	markdown := evidence.FormatContextAsMarkdown(context, task, "2025-Q1")

	// Verify key sections are present
	assert.Contains(t, markdown, "# Evidence Generation Context: ET-0001")
	assert.Contains(t, markdown, "## Task Details")
	assert.Contains(t, markdown, "## Applicable Tools")
	assert.Contains(t, markdown, "## Required Evidence")
	assert.Contains(t, markdown, "## Available Source Data")
	assert.Contains(t, markdown, "## Previous Evidence")
	assert.Contains(t, markdown, "## Suggested Workflow")

	// Verify task details
	assert.Contains(t, markdown, "Test Evidence Task")
	assert.Contains(t, markdown, "soc2")
	assert.Contains(t, markdown, "high")

	// Verify tools listed
	assert.Contains(t, markdown, "github-permissions")
	assert.Contains(t, markdown, "terraform-security-indexer")

	// Verify evidence window
	assert.Contains(t, markdown, "2025-Q1")

	// Verify previous evidence mentioned
	assert.Contains(t, markdown, "2024-Q4/evidence.csv")

	// Verify source locations
	assert.Contains(t, markdown, "example/repo")
}

// TestGetCurrentQuarter tests quarter calculation
func TestGetCurrentQuarter(t *testing.T) {
	quarter := getCurrentQuarter()

	// Verify format: YYYY-QN
	assert.Regexp(t, `^\d{4}-Q[1-4]$`, quarter, "Quarter should match YYYY-QN format")

	// Verify year is reasonable
	year := quarter[:4]
	currentYear := time.Now().Year()
	assert.Equal(t, fmt.Sprintf("%d", currentYear), year, "Year should be current year")
}

// TestSanitizeFilename tests filename sanitization
func TestSanitizeFilename(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "clean filename",
			input:    "test-file-name",
			expected: "test-file-name",
		},
		{
			name:     "filename with spaces",
			input:    "test file name",
			expected: "test_file_name", // spaces converted to underscores for filesystem safety
		},
		{
			name:     "filename with slashes",
			input:    "test/file\\name",
			expected: "test_file_name",
		},
		{
			name:     "filename with special chars",
			input:    "test:file*name?",
			expected: "test_file_name",
		},
		{
			name:     "filename with quotes and brackets",
			input:    `test"file<name>`,
			expected: "test_file_name",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := naming.SanitizeTaskName(tt.input)
			assert.Equal(t, tt.expected, result)
		})
	}
}

// TestProcessSingleTaskGeneration tests single task generation
func TestProcessSingleTaskGeneration(t *testing.T) {
	// Setup test environment
	tempDir, _, _ := setupBulkGenerationTestEnv(t)
	defer os.RemoveAll(tempDir)

	// This would normally be created by sync, but for testing we'll skip actual file creation
	// since processSingleTaskGeneration loads via storage which needs the file

	t.Run("requires task ID", func(t *testing.T) {
		cmd := &cobra.Command{Use: "test"}
		output := &bytes.Buffer{}
		cmd.SetOut(output)
		cmd.SetErr(output)

		options := evidence.BulkGenerationOptions{}

		err := processSingleTaskGeneration(cmd, "NONEXISTENT", "2025-Q1", false, options)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "evidence task not found")
	})
}
