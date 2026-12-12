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

//go:build functional

package functional

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEvidenceCollection_CLI tests complete evidence collection through CLI
func TestEvidenceCollection_CLI(t *testing.T) {
	binaryPath := ensureBinaryExists(t)
	workDir := SetupFunctionalWorkspace(t)

	t.Run("Evidence Task Details", func(t *testing.T) {
		// Test evidence task details retrieval
		cmd := CommandInWorkspace(binaryPath, workDir, "tool", "evidence-task-details",
			"--task-ref", "ET-101")

		output, err := cmd.CombinedOutput()
		outputStr := string(output)

		if err != nil {
			// Check if it's a missing data error
			if strings.Contains(outputStr, "task not found") || strings.Contains(outputStr, "no such file") {
				t.Fatalf("Skipping test - requires synced evidence data")
			}
			require.NoError(t, err, "Evidence task details should succeed, output: %s", outputStr)
		}

		if strings.Contains(outputStr, "task not found") || strings.Contains(outputStr, "VALIDATION_ERROR") {
			t.Fatalf("Skipping test - task ET-101 not in workspace")
		}
		assert.Contains(t, outputStr, "ET101", "Should reference task")
		assert.Contains(t, outputStr, "CC1.1", "Task output should preserve its control reference")

		t.Logf("Evidence task details output: %s", outputStr)
	})

	t.Run("Evidence Task List", func(t *testing.T) {
		// Test evidence task list retrieval
		cmd := CommandInWorkspace(binaryPath, workDir, "tool", "evidence-task-list")

		output, err := cmd.CombinedOutput()
		outputStr := string(output)

		if err != nil {
			// Check if it's a missing data error
			if strings.Contains(outputStr, "no evidence tasks found") || strings.Contains(outputStr, "directory not found") {
				t.Fatalf("Skipping test - requires synced evidence data")
			}
			require.NoError(t, err, "Evidence task list should succeed, output: %s", outputStr)
		}

		// Validate output contains task information
		if strings.Contains(outputStr, "no evidence tasks") {
			t.Fatalf("No evidence tasks in workspace data directory")
		}
		if strings.Contains(outputStr, "[") && strings.Contains(outputStr, "task") {
			assert.True(t, len(outputStr) > 2, "Should return a task list payload")
		}

		t.Logf("Evidence task list output: %s", outputStr)
	})

	t.Run("Prompt Assembler", func(t *testing.T) {
		// Test prompt assembler for evidence collection
		cmd := CommandInWorkspace(binaryPath, workDir, "tool", "prompt-assembler",
			"--task-ref", "ET-101")

		output, err := cmd.CombinedOutput()
		outputStr := string(output)

		if err != nil {
			// Check if it's a missing data error
			if strings.Contains(outputStr, "task not found") || strings.Contains(outputStr, "no such file") {
				t.Fatalf("Skipping test - requires synced evidence data")
			}
			require.NoError(t, err, "Prompt assembler should succeed, output: %s", outputStr)
		}

		if strings.Contains(outputStr, "VALIDATION_ERROR") || strings.Contains(outputStr, "task not found") {
			t.Fatalf("Skipping prompt assembler - task ET-101 not in workspace")
		}
		if len(outputStr) > 0 {
			assert.Contains(t, outputStr, "ET101", "Should reference the task")
		}

		t.Logf("Prompt assembler output length: %d characters", len(outputStr))
	})

	t.Run("Evidence Generator", func(t *testing.T) {
		// Test evidence generation
		cmd := CommandInWorkspace(binaryPath, workDir, "tool-management", "evidence-generator",
			"--task-ref", "ET-101")

		output, err := cmd.CombinedOutput()
		outputStr := string(output)

		if err != nil {
			// Check if it's a missing data error or tool parameter issue
			if strings.Contains(outputStr, "task not found") ||
				strings.Contains(outputStr, "no such file") ||
				strings.Contains(outputStr, "parameter") {
				t.Fatalf("Skipping test - requires synced evidence data or tool parameter fix")
			}
			require.NoError(t, err, "Evidence generator should succeed, output: %s", outputStr)
		}

		// Validate output contains evidence information
		if len(outputStr) > 0 && strings.Contains(outputStr, "{") {
			assert.Contains(t, outputStr, "evidence", "Should generate evidence content")
		}

		t.Logf("Evidence generator output length: %d characters", len(outputStr))
	})
}

// TestTerraformAnalysis_CLI tests terraform analysis through CLI
func TestTerraformAnalysis_CLI(t *testing.T) {
	binaryPath := ensureBinaryExists(t)
	workDir := SetupFunctionalWorkspace(t)

	terraformDir, err := filepath.Abs("../../test_data/terraform")
	require.NoError(t, err)

	t.Run("Terraform HCL Parser", func(t *testing.T) {
		cmd := CommandInWorkspace(binaryPath, workDir, "tool", "terraform-hcl-parser",
			"--scan-paths", terraformDir, "--output-format", "detailed")
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "Terraform HCL parser should succeed: %s", string(output))
		assert.Contains(t, strings.ToLower(string(output)), "resource")
	})

	t.Run("Terraform Security Analysis", func(t *testing.T) {
		cmd := CommandInWorkspace(binaryPath, workDir, "tool", "terraform-hcl-parser",
			"--scan-paths", terraformDir, "--output-format", "security-only")
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "Terraform security analysis should succeed: %s", string(output))
		assert.Contains(t, strings.ToLower(string(output)), "security")
	})

	t.Run("Terraform Resource Analysis", func(t *testing.T) {
		cmd := CommandInWorkspace(binaryPath, workDir, "tool", "terraform-hcl-parser",
			"--scan-paths", terraformDir, "--output-format", "detailed")
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "Terraform resource analysis should succeed: %s", string(output))
		assert.Contains(t, string(output), "aws_s3_bucket")
	})

}

// TestGoogleWorkspaceAnalysis_CLI tests Google Workspace analysis through CLI
func TestGoogleWorkspaceAnalysis_CLI(t *testing.T) {
	binaryPath := ensureBinaryExists(t)
	workDir := SetupFunctionalWorkspace(t)

	t.Run("Google Workspace Tool", func(t *testing.T) {
		// Missing document ID is rejected before any Google API request.
		cmd := CommandInWorkspace(binaryPath, workDir, "tool", "google-workspace", "--document-type", "drive")
		output, err := cmd.CombinedOutput()
		assert.Error(t, err)
		assert.Contains(t, string(output), `required flag(s) "document-id" not set`)

	})
}

// TestStorageOperations_CLI tests storage operations through CLI
func TestStorageOperations_CLI(t *testing.T) {
	binaryPath := ensureBinaryExists(t)
	workDir := SetupFunctionalWorkspace(t)

	testFile := fmt.Sprintf("functional_test_%d.json", time.Now().Unix())
	testContent := `{"test": "functional", "timestamp": "` + time.Now().Format(time.RFC3339) + `", "type": "evidence_collection"}`

	t.Run("Storage Write", func(t *testing.T) {
		cmd := CommandInWorkspace(binaryPath, workDir, "tool-management", "storage-write",
			"--path", testFile,
			"--content", testContent,
			"--format", "json")

		output, err := cmd.CombinedOutput()
		outputStr := string(output)

		require.NoError(t, err, "Storage write should succeed, output: %s", outputStr)
		assert.Contains(t, outputStr, "success", "Should indicate success")
	})

	t.Run("Storage Read", func(t *testing.T) {
		cmd := CommandInWorkspace(binaryPath, workDir, "tool-management", "storage-read",
			"--path", testFile,
			"--format", "json")

		output, err := cmd.CombinedOutput()
		outputStr := string(output)

		require.NoError(t, err, "Storage read should succeed, output: %s", outputStr)
		assert.Contains(t, outputStr, "functional", "Should contain test data")
		assert.Contains(t, outputStr, "evidence_collection", "Should contain test type")
	})
}

// TestDocsReader_CLI tests document reading capabilities through CLI
func TestDocsReader_CLI(t *testing.T) {
	binaryPath := ensureBinaryExists(t)
	workDir := SetupFunctionalWorkspace(t)

	t.Run("Docs Reader", func(t *testing.T) {
		// The path must be relative, under the data directory.
		docsPath := filepath.Join("docs", "guides")
		guides := filepath.Join(workDir, "data", docsPath)
		require.NoError(t, os.MkdirAll(guides, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(guides, "access.md"), []byte("# Access policy\nReview access every quarter.\n"), 0o600))
		cmd := CommandInWorkspace(binaryPath, workDir, "tool", "docs-reader", "--docs-path", docsPath, "--query", "policy")
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "Docs reader should succeed: %s", string(output))
		assert.Contains(t, string(output), "Access policy", "Should return the matching document")

	})
}
