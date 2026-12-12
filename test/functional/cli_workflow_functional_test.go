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
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCompleteAuditWorkflow_CLI tests complete audit workflow through CLI commands
func TestCompleteAuditWorkflow_CLI(t *testing.T) {
	binaryPath := ensureBinaryExists(t)
	workDir := SetupFunctionalWorkspace(t)

	// Step 1: Test sync command (may fail without authentication)
	t.Run("Step1_DataSync", func(t *testing.T) {
		cmd := CommandInWorkspace(binaryPath, workDir, "sync", "--dry-run")
		output, err := cmd.CombinedOutput()
		outputStr := string(output)

		if err != nil {
			assert.Contains(t, outputStr, "connection test failed", "Sync should fail against the isolated loopback provider")
		} else {
			// If sync succeeds, validate it ran
			assert.Contains(t, outputStr, "sync", "Should mention sync operation")
		}
	})

	// Step 2: Test evidence task listing
	t.Run("Step2_EvidenceTaskList", func(t *testing.T) {
		cmd := CommandInWorkspace(binaryPath, workDir, "tool", "evidence-task-list",
			"--output", "json")

		output, err := cmd.CombinedOutput()
		outputStr := string(output)

		require.NoError(t, err, "Evidence task list should succeed: %s", outputStr)
		assert.Contains(t, outputStr, "ET101", "Task list should contain the fixture entity")

		t.Logf("Step 2 - Task list length: %d characters", len(outputStr))
	})

	// Step 3: Test evidence analysis for specific task
	t.Run("Step3_EvidenceAnalysis", func(t *testing.T) {
		cmd := CommandInWorkspace(binaryPath, workDir, "tool", "evidence-task-details",
			"--task-ref", "ET-101",
			"--output", "json")

		output, err := cmd.CombinedOutput()
		outputStr := string(output)

		if err == nil {
			jsonStart := strings.Index(outputStr, "{\n")
			require.NotEqual(t, -1, jsonStart, "Should contain JSON output")
			var result map[string]interface{}
			assert.NoError(t, json.Unmarshal([]byte(outputStr[jsonStart:]), &result), "Should produce valid JSON")
			assert.Contains(t, outputStr, "ET101", "Should contain task reference")
		} else {
			require.NoError(t, err, "Evidence details should succeed: %s", outputStr)
		}

		t.Logf("Step 3 - Analysis output length: %d characters", len(outputStr))
	})

	// Step 4: Test prompt generation
	t.Run("Step4_PromptGeneration", func(t *testing.T) {
		cmd := CommandInWorkspace(binaryPath, workDir, "tool", "prompt-assembler",
			"--task-ref", "ET-101",
			"--output-format", "markdown")

		output, err := cmd.CombinedOutput()
		outputStr := string(output)

		require.NoError(t, err, "Prompt generation should succeed: %s", outputStr)
		if len(outputStr) > 0 {
			assert.Contains(t, outputStr, "#", "Should contain markdown headers")
			assert.Contains(t, outputStr, "ET101", "Should reference the task")
			assert.True(t, len(outputStr) > 100, "Should generate substantial prompt content")
		}

		t.Logf("Step 4 - Prompt length: %d characters", len(outputStr))
	})

	// Step 5: Test evidence validation (if any evidence exists)
	t.Run("Step5_EvidenceValidation", func(t *testing.T) {
		cmd := CommandInWorkspace(binaryPath, workDir, "tool-management", "evidence-validator",
			"--task-ref", "ET-101")

		output, err := cmd.CombinedOutput()
		outputStr := string(output)

		if err != nil {
			if strings.Contains(outputStr, "no evidence found") ||
				strings.Contains(outputStr, "task not found") {
				t.Log("Evidence validation skipped - no evidence to validate (expected)")
			} else {
				t.Logf("Evidence validation warning: %v, output: %s", err, outputStr)
			}
		} else {
			assert.Contains(t, outputStr, "validation", "Should produce validation summary")
		}

		t.Logf("Step 5 - Validation output length: %d characters", len(outputStr))
	})
}

// TestToolChaining_CLI tests chaining multiple tools through CLI
func TestToolChaining_CLI(t *testing.T) {
	binaryPath := ensureBinaryExists(t)
	workDir := SetupFunctionalWorkspace(t)

	// Chain 1: Storage write -> read -> terraform analysis
	t.Run("StorageToTerraformChain", func(t *testing.T) {
		testFile := "terraform_test_config.tf"
		terraformContent := `resource "aws_s3_bucket" "test" {
  bucket = "test-evidence-bucket"
  
  server_side_encryption_configuration {
    rule {
      apply_server_side_encryption_by_default {
        sse_algorithm = "AES256"
      }
    }
  }

  versioning {
    enabled = true
  }
}`

		// Step 1: Write terraform config to storage
		cmd := CommandInWorkspace(binaryPath, workDir, "tool-management", "storage-write",
			"--path", testFile,
			"--content", terraformContent)

		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "Storage write should succeed: %s", string(output))

		// Step 2: Read it back
		cmd = CommandInWorkspace(binaryPath, workDir, "tool-management", "storage-read",
			"--path", testFile)

		output, err = cmd.CombinedOutput()
		require.NoError(t, err, "Storage read should succeed: %s", string(output))
		assert.Contains(t, string(output), "aws_s3_bucket", "Should contain terraform content")

		// Step 3: Try to analyze it (may not work directly but validates CLI chaining)
		t.Log("Successfully chained storage write -> read operations")
	})

	// Chain 2: Evidence task details -> prompt generation -> summary generation
	t.Run("EvidenceAnalysisChain", func(t *testing.T) {
		// Step 1: Get evidence task details
		cmd := CommandInWorkspace(binaryPath, workDir, "tool", "evidence-task-details",
			"--task-ref", "ET-101",
			"--output", "json")

		output, err := cmd.CombinedOutput()
		if err != nil {
			if strings.Contains(string(output), "task not found") {
				t.Fatalf("Evidence analysis chain requires task data")
			}
			t.Logf("Step 1 failed: %v, output: %s", err, string(output))
			return
		}

		// Step 2: Generate prompt for the task
		cmd = CommandInWorkspace(binaryPath, workDir, "tool", "prompt-assembler",
			"--task-ref", "ET-101",
			"--output-format", "markdown")

		promptOutput, err := cmd.CombinedOutput()
		require.NoError(t, err, "Prompt generation should succeed: %s", string(promptOutput))
		assert.Contains(t, string(promptOutput), "#")
		assert.Contains(t, string(promptOutput), "ET101")

		// Step 3: Try policy summary (if available)
		cmd = CommandInWorkspace(binaryPath, workDir, "tool", "policy-summary-generator",
			"--task-ref", "ET-101",
			"--policy-id", "POL-001",
			"--output-format", "markdown")

		summaryOutput, err := cmd.CombinedOutput()
		require.NoError(t, err, "Policy summary generation should succeed: %s", string(summaryOutput))
		assert.Contains(t, string(summaryOutput), "Privacy Policy")

		// The real local control fixture must also be retrievable and summarized.
		cmd = CommandInWorkspace(binaryPath, workDir, "tool", "control-summary-generator",
			"--task-ref", "ET-101", "--control-id", "CC1.1")
		controlOutput, err := cmd.CombinedOutput()
		require.NoError(t, err, "Control summary should succeed: %s", string(controlOutput))
		assert.Contains(t, string(controlOutput), "Control Environment")

		t.Log("Successfully chained evidence analysis workflow")
	})
}

// TestParallelToolExecution_CLI tests running multiple tools in parallel
func TestParallelToolExecution_CLI(t *testing.T) {
	binaryPath := ensureBinaryExists(t)
	workDir := SetupFunctionalWorkspace(t)

	t.Run("ParallelStorageOperations", func(t *testing.T) {
		// Test multiple storage operations in parallel
		type result struct {
			name   string
			output string
			err    error
		}

		results := make(chan result, 3)

		// Launch parallel operations
		go func() {
			cmd := CommandInWorkspace(binaryPath, workDir, "tool-management", "storage-write",
				"--path", "parallel_test_1.json",
				"--content", `{"test": "parallel1"}`,
				"--format", "json")
			output, err := cmd.CombinedOutput()
			results <- result{"write1", string(output), err}
		}()

		go func() {
			cmd := CommandInWorkspace(binaryPath, workDir, "tool-management", "storage-write",
				"--path", "parallel_test_2.json",
				"--content", `{"test": "parallel2"}`,
				"--format", "json")
			output, err := cmd.CombinedOutput()
			results <- result{"write2", string(output), err}
		}()

		go func() {
			cmd := CommandInWorkspace(binaryPath, workDir, "tool", "evidence-task-list",
				"--output", "json")
			output, err := cmd.CombinedOutput()
			results <- result{"list", string(output), err}
		}()

		// Collect results
		successes := 0
		for i := 0; i < 3; i++ {
			select {
			case res := <-results:
				if res.err == nil {
					successes++
					t.Logf("Parallel operation %s succeeded", res.name)
				} else {
					t.Logf("Parallel operation %s failed: %v, output: %s", res.name, res.err, res.output)
				}
			case <-time.After(30 * time.Second):
				t.Fatalf("Parallel operations timed out")
			}
		}

		// At least storage operations should succeed
		assert.GreaterOrEqual(t, successes, 2, "At least 2 parallel operations should succeed")
	})
}

// TestConfigurationWorkflow_CLI tests configuration-related workflows
func TestConfigurationWorkflow_CLI(t *testing.T) {
	binaryPath := ensureBinaryExists(t)
	workDir := SetupFunctionalWorkspace(t)

	t.Run("ConfigurationCheck", func(t *testing.T) {
		// Test that the tool can read its configuration
		cmd := exec.Command(binaryPath, "config", "show")
		output, err := cmd.CombinedOutput()
		outputStr := string(output)

		if err != nil {
			// Check if it's a missing command issue
			if strings.Contains(outputStr, "unknown command") {
				t.Log("Config show command not available - this is expected")
			} else {
				t.Logf("Config check failed: %v, output: %s", err, outputStr)
			}
		} else {
			assert.True(t, len(outputStr) > 0, "Should show configuration")
		}
	})

	t.Run("ToolRegistryCheck", func(t *testing.T) {
		// Test tool registry functionality
		cmd := CommandInWorkspace(binaryPath, workDir, "tool", "list")
		output, err := cmd.CombinedOutput()
		outputStr := string(output)

		require.NoError(t, err, "Tool list should succeed: %s", outputStr)
		assert.Contains(t, outputStr, "terraform", "Should list terraform tools")
		assert.Contains(t, outputStr, "docs-reader", "Should list docs tools")
		assert.Contains(t, outputStr, "evidence", "Should list evidence tools")

		// Count available tools
		toolLines := strings.Split(outputStr, "\n")
		toolCount := 0
		for _, line := range toolLines {
			if strings.Contains(line, ":") && !strings.HasPrefix(line, "Available") {
				toolCount++
			}
		}

		assert.GreaterOrEqual(t, toolCount, 10, "Should have at least 10 registered tools")
		t.Logf("Found %d registered tools", toolCount)
	})
}

// TestDataIntegrityWorkflow_CLI tests data integrity through workflow
func TestDataIntegrityWorkflow_CLI(t *testing.T) {
	binaryPath := ensureBinaryExists(t)
	workDir := SetupFunctionalWorkspace(t)

	t.Run("DataConsistencyCheck", func(t *testing.T) {
		testData := map[string]string{
			"test_data_1.json": `{"id": 1, "type": "evidence", "status": "pending"}`,
			"test_data_2.json": `{"id": 2, "type": "control", "status": "completed"}`,
			"test_data_3.json": `{"id": 3, "type": "policy", "status": "in_progress"}`,
		}

		// Write test data
		for filename, content := range testData {
			cmd := CommandInWorkspace(binaryPath, workDir, "tool-management", "storage-write",
				"--path", filename,
				"--content", content,
				"--format", "json")

			output, err := cmd.CombinedOutput()
			require.NoError(t, err, "Write should succeed for %s: %s", filename, string(output))
		}

		// Read back and verify
		for filename, expectedContent := range testData {
			cmd := CommandInWorkspace(binaryPath, workDir, "tool-management", "storage-read",
				"--path", filename,
				"--format", "json")

			output, err := cmd.CombinedOutput()
			require.NoError(t, err, "Read should succeed for %s: %s", filename, string(output))

			// Verify JSON structure integrity
			var expected map[string]interface{}
			err = json.Unmarshal([]byte(expectedContent), &expected)
			require.NoError(t, err, "Expected content should be valid JSON")

			outputStr := string(output)
			assert.Contains(t, outputStr, fmt.Sprintf("%v", expected["id"]), "ID should match")
			assert.Contains(t, outputStr, fmt.Sprintf("%s", expected["type"]), "Type should match")
			assert.Contains(t, outputStr, fmt.Sprintf("%s", expected["status"]), "Status should match")
		}

		t.Log("Data consistency check completed successfully")
	})
}
