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
	"context"
	"fmt"
	"math"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/services/validation"
	"github.com/grctool/grctool/internal/storage"
	"github.com/spf13/cobra"
)

// validateDataCmd represents the validate-data command
var validateDataCmd = &cobra.Command{
	Use:   "validate-data",
	Short: "Check the stored policies, controls and evidence tasks",
	Long: `Check the records in the local data folder, whether they came from a provider or
were written here. No provider is called.

- Every policy, control and evidence task should have an ID, a name and a description
- Policies should have substantial content (10+ lines, many with 100+ lines)
- Every control should be linked to one or more policies
- Links between records should lead to a stored record, and files should be readable

The report counts the records and issues of each provider by the provider IDs
stored with the records, and the records without a provider. A record that two
providers have is counted for both. --detailed and --json name, for each issue,
the record and its ID at each provider.`,
	RunE: runValidateData,
}

func init() {
	rootCmd.AddCommand(validateDataCmd)
	validateDataCmd.Flags().Bool("detailed", false, "show detailed validation results")
	validateDataCmd.Flags().Bool("json", false, "output results as JSON")
	validateDataCmd.Flags().String("output", "", "output file path for detailed report")
	validateDataCmd.Flags().Float64("fail-below", 0, "fail when the completeness score is below this percent (0 does not fail on score; omit the flag to use validation.fail_below from config)")
}

func runValidateData(cmd *cobra.Command, args []string) error {
	ctx := context.Background()

	// Parse flags
	detailed, _ := cmd.Flags().GetBool("detailed")
	jsonOutput, _ := cmd.Flags().GetBool("json")
	outputFile, _ := cmd.Flags().GetString("output")
	failBelow, _ := cmd.Flags().GetFloat64("fail-below")

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}
	if !cmd.Flags().Changed("fail-below") {
		failBelow = cfg.Validation.FailBelow
	}
	if math.IsNaN(failBelow) || math.IsInf(failBelow, 0) || failBelow < 0 || failBelow > 100 {
		return fmt.Errorf("fail-below must be between 0 and 100")
	}

	// Initialize validation service
	validationService, err := initializeValidationService()
	if err != nil {
		return err
	}

	// Build options
	options := validation.ValidationOptions{
		Detailed:   detailed,
		JSONOutput: jsonOutput,
		OutputFile: outputFile,
		Format:     "text",
		FailBelow:  failBelow,
	}

	if jsonOutput {
		options.Format = "json"
	}

	// Generate report
	report, err := validationService.GenerateReport(ctx, options)
	if err != nil {
		return fmt.Errorf("validation failed: %w", err)
	}
	entityFiles, err := storage.NewStorage(cfg.Storage)
	if err != nil {
		return fmt.Errorf("failed to inspect entity files: %w", err)
	}
	files, err := entityFiles.ClassifyEntityFiles()
	if err != nil {
		return fmt.Errorf("failed to inspect entity files: %w", err)
	}
	for _, path := range files.Corrupt {
		report.Issues = append(report.Issues, validation.ValidationIssue{
			Type: "critical", Category: "file", Description: "corrupt entity file " + path,
		})
	}
	for _, path := range files.Missing {
		report.Issues = append(report.Issues, validation.ValidationIssue{
			Type: "critical", Category: "file", Description: "missing entity file " + path,
		})
	}
	for _, path := range files.MarkdownUnverified {
		report.Issues = append(report.Issues, validation.ValidationIssue{
			Type: "warning", Category: "file",
			Description: "markdown not verified " + path + " (other synced entities of this type have markdown)",
		})
	}
	// The recorded link edits are read by saves, so a damaged file is as bad as
	// a damaged record.
	if _, err := entityFiles.LoadLinkEdits(); err != nil {
		report.Issues = append(report.Issues, validation.ValidationIssue{
			Type: "critical", Category: "file", Description: err.Error(),
		})
		report.Summary.Status = "fail"
		report.Summary.CriticalIssues++
		if !jsonOutput {
			cmd.Printf("corrupt: %v\n", err)
		}
	}
	if len(files.Corrupt) > 0 || len(files.Missing) > 0 {
		report.Summary.Status = "fail"
		report.Summary.CriticalIssues += len(files.Corrupt) + len(files.Missing)
	} else if len(files.MarkdownUnverified) > 0 && report.Summary.Status == "pass" {
		report.Summary.Status = "warning"
		report.Summary.Warnings += len(files.MarkdownUnverified)
	}

	// Output results
	if jsonOutput {
		content, err := validationService.FormatReport(report, "json")
		if err != nil {
			return fmt.Errorf("failed to format JSON: %w", err)
		}
		cmd.Print(content)
	} else {
		for _, path := range files.Corrupt {
			cmd.Printf("corrupt: %s\n", path)
		}
		for _, path := range files.Missing {
			cmd.Printf("missing: %s\n", path)
		}
		for _, path := range files.MarkdownUnverified {
			cmd.Printf("markdown not verified: %s (other synced entities of this type have markdown)\n", path)
		}
		// Display text summary
		displayValidationSummary(cmd, report, detailed)

		// Save detailed report if requested
		if outputFile != "" {
			if err := validationService.SaveReport(report, outputFile, "text"); err != nil {
				return fmt.Errorf("failed to save report: %w", err)
			}
			cmd.Printf("Detailed validation report written to: %s\n", outputFile)
		}
	}

	// Return error code based on validation results
	if report.Summary.Status == "fail" {
		if report.Summary.CriticalIssues == 0 {
			return fmt.Errorf("data validation failed: score %.1f%% is below the threshold %.1f%%", report.Summary.OverallScore, failBelow)
		}
		return fmt.Errorf("data validation failed: %d critical issues found", report.Summary.CriticalIssues)
	}

	return nil
}

// Helper functions

func initializeValidationService() (validation.Service, error) {
	// Load configuration
	cfg, err := config.Load()
	if err != nil {
		return nil, fmt.Errorf("failed to load config: %w", err)
	}

	// Initialize storage with full config to support custom paths
	storage, err := storage.NewStorage(cfg.Storage)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize storage: %w", err)
	}

	// Initialize logger
	consoleLoggerCfg := cfg.Logging.Loggers["console"]
	log, err := logger.New((&consoleLoggerCfg).ToLoggerConfig())
	if err != nil {
		return nil, fmt.Errorf("failed to initialize logger: %w", err)
	}

	// Initialize validation service
	validationService, err := validation.NewService(storage, cfg, log)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize validation service: %w", err)
	}

	return validationService, nil
}

func displayValidationSummary(cmd *cobra.Command, report *validation.ValidationReport, detailed bool) {
	// Display summary
	cmd.Printf("=== DATA VALIDATION REPORT ===\n\n")
	cmd.Printf("Overall Status: %s\n", report.Summary.Status)
	cmd.Printf("Overall Score: %.1f%%\n", report.Summary.OverallScore)
	cmd.Printf("Total Entities: %d policies, %d controls, %d evidence tasks\n",
		report.Summary.TotalPolicies, report.Summary.TotalControls, report.Summary.TotalEvidenceTasks)
	cmd.Printf("Issues: %d critical, %d warnings\n\n", report.Summary.CriticalIssues, report.Summary.Warnings)

	cmd.Printf("Records by Provider:\n")
	for _, line := range report.ProviderLines() {
		cmd.Printf("  %s\n", line)
	}
	cmd.Println()

	// Display detailed validation results
	cmd.Printf("Policy Validation:\n")
	cmd.Printf("  Content Completeness: %.1f%% (%d/%d with content)\n",
		report.Policies.ContentCompleteness,
		report.Policies.WithContent,
		report.Policies.WithContent+report.Policies.MissingContent)
	cmd.Printf("  Content volume: %d substantial (10+ lines), %d extensive (100+ lines)\n",
		report.Policies.WithSubstantialContent,
		report.Policies.WithExtensiveContent)

	cmd.Printf("Control Validation:\n")
	cmd.Printf("  Linkage Completeness: %.1f%% (%d/%d with policy links)\n",
		report.Controls.LinkageCompleteness,
		report.Controls.WithPolicyLinks,
		report.Controls.WithPolicyLinks+report.Controls.MissingPolicyLinks)

	cmd.Printf("Evidence Validation:\n")
	cmd.Printf("  Content Completeness: %.1f%% (%d/%d with guidance)\n",
		report.Evidence.ContentCompleteness,
		report.Evidence.WithGuidance,
		report.Evidence.WithGuidance+report.Evidence.MissingGuidance)

	if detailed && len(report.Issues) > 0 {
		cmd.Printf("\nDetailed Issues:\n")
		for i, issue := range report.Issues {
			if i >= 20 { // Limit display
				cmd.Printf("... and %d more issues\n", len(report.Issues)-20)
				break
			}
			cmd.Printf("  [%s] %s: %s\n", issue.Type, issue.Category, issue.Text())
		}
	}
}
