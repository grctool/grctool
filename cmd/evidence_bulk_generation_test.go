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
