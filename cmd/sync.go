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
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/appcontext"
	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/events"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/services"
	"github.com/grctool/grctool/internal/storage"
	"github.com/grctool/grctool/internal/tugboat"
	"github.com/grctool/grctool/internal/vcr"
	"github.com/spf13/cobra"
)

// syncCmd represents the sync command
var syncCmd = &cobra.Command{
	Use:   "sync",
	Short: "Synchronize data from Tugboat Logic",
	Long: `Download and store policies, controls, and evidence tasks from Tugboat Logic.

This command connects to your Tugboat Logic instance and downloads all relevant data
for local processing and evidence collection. The data is stored locally to improve
performance and enable offline work.`,
	RunE: runSync,
}

// syncValidateCmd represents the sync validate command
var syncValidateCmd = &cobra.Command{
	Use:   "validate",
	Short: "Validate synchronized data integrity",
	Long: `Validate the integrity and consistency of locally synchronized data.

This command checks that the local data is consistent with remote data,
validates relationships between entities, and identifies any data integrity issues.`,
	RunE: runSyncValidate,
}

// syncSummaryCmd represents the sync summary command
var syncSummaryCmd = &cobra.Command{
	Use:   "summary",
	Short: "Show sync summary and statistics",
	Long: `Display a summary of the last sync operation including counts,
timing information, and data freshness indicators.`,
	RunE: runSyncSummary,
}

func init() {
	rootCmd.AddCommand(syncCmd)
	syncCmd.AddCommand(syncValidateCmd)
	syncCmd.AddCommand(syncSummaryCmd)

	// Sync options
	syncCmd.Flags().Bool("incremental", false, "same as a sync without it: every sync reads every record and writes only those that changed")
	syncCmd.Flags().Bool("policies", false, "sync policies only")
	syncCmd.Flags().Bool("procedures", false, "not supported: the command stops without syncing anything")
	syncCmd.Flags().Bool("evidence", false, "sync evidence tasks only")
	syncCmd.Flags().Bool("controls", false, "sync controls only")
	syncCmd.Flags().Bool("dry-run", false, "show what would be synced without making changes")
	syncCmd.Flags().Bool("force", false, "same as a sync without it: every sync reads every record")

	// Sync validate options
	syncValidateCmd.Flags().Bool("policies", false, "validate policies only")
	syncValidateCmd.Flags().Bool("controls", false, "validate controls only")
	syncValidateCmd.Flags().Bool("evidence", false, "validate evidence tasks only")
	syncValidateCmd.Flags().String("framework", "", "validate specific framework only")
	syncValidateCmd.Flags().Bool("json", false, "output validation results as JSON")

}

func runSync(cmd *cobra.Command, args []string) error {
	// A sync without procedures is not what was asked for, so nothing is done.
	if procedures, _ := cmd.Flags().GetBool("procedures"); procedures {
		return errors.New("grctool cannot sync procedures; nothing was synced. Run the command without --procedures")
	}

	// Create context with basic enrichment
	ctx := context.Background()
	ctx = appcontext.EnrichContext(ctx, cmd)
	ctx = appcontext.WithRequestID(ctx, appcontext.GenerateRequestID())

	// Load configuration
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("failed to load configuration: %w", err)
	}
	if requireErr := cfg.RequireTugboat("sync"); requireErr != nil {
		return requireErr
	}
	ctx = appcontext.WithConfig(ctx, cfg)

	// Set up logger and add to context
	log := logger.WithComponent("sync")
	ctx = appcontext.WithLogger(ctx, log)
	cmd.SetContext(ctx) // Update command context with everything

	policies, _ := cmd.Flags().GetBool("policies")
	evidence, _ := cmd.Flags().GetBool("evidence")
	controls, _ := cmd.Flags().GetBool("controls")
	dryRun, _ := cmd.Flags().GetBool("dry-run")

	cmd.PrintErrln("🔄 Starting Tugboat Logic sync with new architecture...")
	log.Info("starting sync operation",
		logger.Field{Key: "policies", Value: policies},
		logger.Field{Key: "evidence", Value: evidence},
		logger.Field{Key: "controls", Value: controls},
		logger.Field{Key: "dry_run", Value: dryRun},
	)

	if dryRun {
		cmd.PrintErrln("🔍 Dry run mode - no changes will be made")
	}

	// Get configuration from context (with type assertion)
	cfgInterface := appcontext.GetConfig(ctx)
	if cfgInterface == nil {
		return fmt.Errorf("configuration not found in context")
	}
	cfg, ok := cfgInterface.(*config.Config)
	if !ok {
		return fmt.Errorf("configuration has wrong type in context")
	}

	// Determine what to sync before any network call. Dry-run prints this
	// preview and returns without a client, so a missing org never becomes
	// a request for a hard-coded or empty org.
	syncAll := !policies && !evidence && !controls
	syncOptions := services.SyncOptions{
		OrgID:     cfg.Tugboat.OrgID,
		Framework: "", // Sync all frameworks
		Policies:  syncAll || policies,
		Controls:  syncAll || controls,
		Evidence:  syncAll || evidence,
	}

	if dryRun {
		cmd.Println("📋 Dry run - would sync:")
		if syncOptions.Policies {
			cmd.Println("  ✓ Policies")
		}
		if syncOptions.Controls {
			cmd.Println("  ✓ Controls")
		}
		if syncOptions.Evidence {
			cmd.Println("  ✓ Evidence tasks")
		}
		if syncAll {
			cmd.Println("  ✓ Submissions")
		}
		return nil
	}

	if orgErr := cfg.RequireTugboatOrg("sync"); orgErr != nil {
		return orgErr
	}

	// Get VCR config from context (with type assertion) or environment
	var vcrConfig *vcr.Config
	vcrInterface := appcontext.GetVCRConfig(ctx)
	if vcrInterface != nil {
		vcrConfig, _ = vcrInterface.(*vcr.Config)
	}
	if vcrConfig == nil {
		// Check environment for VCR_MODE (test/dev only)
		vcrConfig = vcr.FromEnvironment()
	}

	// Initialize Tugboat client
	client := tugboat.NewClient(&cfg.Tugboat, vcrConfig)
	defer client.Close()

	// Test connection
	cmd.PrintErrln("🔗 Testing connection to Tugboat Logic...")
	if connectionErr := client.TestConnection(ctx); connectionErr != nil {
		log.Error("connection test failed", logger.Error(connectionErr))
		return fmt.Errorf("connection test failed: %w", connectionErr)
	}
	cmd.PrintErrln("✅ Connection successful")

	// Initialize unified storage with full config to support custom paths
	storage, err := storage.NewStorage(cfg.Storage)
	if err != nil {
		log.Error("failed to initialize unified storage", logger.Error(err))
		return fmt.Errorf("failed to initialize unified storage: %w", err)
	}

	// Initialize sync service with logger from context
	syncService := services.NewSyncService(client, storage, cfg, log)

	// Perform the sync using the new service
	cmd.PrintErrln("🚀 Starting sync with new service architecture...")
	result, err := syncService.SyncAll(ctx, syncOptions)
	if err != nil {
		return fmt.Errorf("sync failed: %w", err)
	}

	// Display results
	if len(result.Errors) == 0 {
		cmd.Printf("✅ Sync completed in %v\n", result.Duration)
	} else {
		cmd.Printf("⚠️  Sync finished with errors in %v\n", result.Duration)
	}
	cmd.Println("📊 Sync Results:")

	if syncOptions.Policies {
		cmd.Printf("  📋 Policies: %d total, %d synced, %d detailed, %d errors\n",
			result.Policies.Total, result.Policies.Synced, result.Policies.Detailed, result.Policies.Errors)
	}

	if syncOptions.Controls {
		cmd.Printf("  🛡️  Controls: %d total, %d synced, %d detailed, %d errors\n",
			result.Controls.Total, result.Controls.Synced, result.Controls.Detailed, result.Controls.Errors)
	}

	if syncOptions.Evidence {
		cmd.Printf("  📝 Evidence Tasks: %d total, %d synced, %d detailed, %d errors\n",
			result.EvidenceTasks.Total, result.EvidenceTasks.Synced, result.EvidenceTasks.Detailed, result.EvidenceTasks.Errors)
	}

	// A full sync also saves what was submitted.
	if syncAll {
		submissions := syncSubmittedFiles(ctx, cmd, cfg, storage, client, log)
		cmd.Printf("  📎 Submissions: %d listed, %d saved, %d unchanged, %d not saved",
			submissions.Listed, submissions.saved(), submissions.Skipped, submissions.Errors)
		if submissions.Withdrawn > 0 {
			cmd.Printf(", %d withdrawn at the provider", submissions.Withdrawn)
		}
		cmd.Println()
		if submissions.Errors > 0 {
			result.Errors = append(result.Errors, fmt.Sprintf("%d submitted file(s) or task(s) not saved; see the messages above", submissions.Errors))
		}
	}

	for _, note := range result.Notes {
		cmd.Println("ℹ️  " + note)
	}

	if len(result.Errors) > 0 {
		cmd.PrintErrf("⚠️  Encountered %d errors during sync:\n", len(result.Errors))
		for _, errMsg := range result.Errors {
			cmd.PrintErrf("  - %s\n", errMsg)
		}
	}

	// Update last sync time
	syncKey := "full_sync"
	if len(result.Errors) > 0 {
		syncKey = "partial_sync"
	}
	if err := storage.SetSyncTime(syncKey, time.Now()); err != nil {
		cmd.PrintErrf("⚠️  Warning: failed to save sync time: %v\n", err)
	}

	if len(result.Errors) > 0 {
		cmd.PrintErrln("⚠️  Sync finished with errors; recorded as partial")
	} else {
		cmd.Println("✅ Sync completed successfully with new architecture")
	}
	// The schedules run after the command, unless this sync is part of a
	// schedule run.
	events.Raise(events.PostSync)
	if len(result.Errors) > 0 {
		cmd.SilenceUsage = true
		return fmt.Errorf("the sync is not complete; what could be synced is saved: %s", strings.Join(result.Errors, "; "))
	}
	return nil
}

func runSyncValidate(cmd *cobra.Command, args []string) error {
	ctx := context.Background()

	// Get flags
	policies, _ := cmd.Flags().GetBool("policies")
	controls, _ := cmd.Flags().GetBool("controls")
	evidence, _ := cmd.Flags().GetBool("evidence")
	framework, _ := cmd.Flags().GetString("framework")
	jsonOutput, _ := cmd.Flags().GetBool("json")

	// Load configuration. Local checks run even when Tugboat is not
	// configured; remote checks are then reported as not run.
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("failed to load configuration: %w", err)
	}
	var client *tugboat.Client
	// A base URL without an org still runs the local checks. Remote checks
	// need both, and stay skipped when the org is missing.
	if cfg.TugboatConfigured() && !config.IsPlaceholderOrgID(cfg.Tugboat.OrgID) {
		if requireErr := cfg.RequireTugboat("sync validate"); requireErr != nil {
			return requireErr
		}
		client = tugboat.NewClient(&cfg.Tugboat, vcr.FromEnvironment())
		defer client.Close()
	}

	// Initialize unified storage with full config to support custom paths
	storage, err := storage.NewStorage(cfg.Storage)
	if err != nil {
		return fmt.Errorf("failed to initialize domain storage: %w", err)
	}

	// Initialize sync service
	syncService := services.NewSyncService(client, storage, cfg, logger.WithComponent("sync"))

	// Prepare sync options for validation
	syncOptions := services.SyncOptions{
		OrgID:     cfg.Tugboat.OrgID,
		Framework: framework,
		Policies:  policies,
		Controls:  controls,
		Evidence:  evidence,
	}

	if !jsonOutput {
		cmd.PrintErrln("🔍 Validating synchronized data...")
	}

	// Perform validation
	result, err := syncService.ValidateSync(ctx, syncOptions)
	if err != nil {
		return fmt.Errorf("validation failed: %w", err)
	}

	// Output results
	if jsonOutput {
		jsonData, err := json.MarshalIndent(result, "", "  ")
		if err != nil {
			return fmt.Errorf("failed to marshal validation results: %w", err)
		}
		cmd.Println(string(jsonData))
	} else {
		printSyncValidationResults(cmd, result)
	}

	// Return error if validation found issues
	if result["status"] == "error" {
		return fmt.Errorf("validation found critical issues")
	}

	return nil
}

func runSyncSummary(cmd *cobra.Command, args []string) error {
	ctx := context.Background()

	// Load configuration
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("failed to load configuration: %w", err)
	}

	// Check environment for VCR_MODE (test/dev only)
	vcrConfig := vcr.FromEnvironment()

	// Initialize Tugboat client
	client := tugboat.NewClient(&cfg.Tugboat, vcrConfig)
	defer client.Close()

	// Initialize unified storage with full config to support custom paths
	storage, err := storage.NewStorage(cfg.Storage)
	if err != nil {
		return fmt.Errorf("failed to initialize domain storage: %w", err)
	}

	// Initialize sync service
	syncService := services.NewSyncService(client, storage, cfg, logger.WithComponent("sync"))

	// Get sync summary
	summary, err := syncService.GetSyncSummary(ctx)
	if err != nil {
		return fmt.Errorf("failed to get sync summary: %w", err)
	}

	// Display summary
	printSyncSummary(cmd, summary)

	return nil
}

// printSyncValidationResults prints validation results in a human-readable format
func printSyncValidationResults(cmd *cobra.Command, result map[string]interface{}) {
	status := result["status"].(string)
	duration := result["duration"].(string)

	cmd.Printf("Sync Validation Results (took %s)\n", duration)
	cmd.Println("=====================================")

	// Overall status
	var statusIcon string
	switch status {
	case "valid":
		statusIcon = "✅"
	case "warning":
		statusIcon = "⚠️"
	case "error":
		statusIcon = "❌"
	default:
		statusIcon = "❓"
	}

	cmd.Printf("%s Overall Status: %s\n\n", statusIcon, status)

	checks, ok := result["checks"].(map[string]interface{})
	if ok {
		cmd.Println("Local checks:")
		printOrderedValidationChecks(cmd, checks, func(status string) bool {
			return status != "skipped"
		})
	}

	if skipped, ok := result["remote_skipped"].([]map[string]string); ok && len(skipped) > 0 {
		cmd.Println("Remote checks not run:")
		for _, entry := range skipped {
			cmd.Printf("  - %s: %s\n", entry["check"], entry["reason"])
		}
		cmd.Println()
	}

	// Errors
	if errors, ok := result["errors"].([]string); ok && len(errors) > 0 {
		cmd.Println("Errors:")
		for _, err := range errors {
			cmd.Printf("  - %s\n", err)
		}
		cmd.Println()
	}

	// Warnings
	if warnings, ok := result["warnings"].([]string); ok && len(warnings) > 0 {
		cmd.Println("Warnings:")
		for _, warning := range warnings {
			cmd.Printf("  - %s\n", warning)
		}
		cmd.Println()
	}
}

// printSyncSummary prints sync summary in a human-readable format
func printSyncSummary(cmd *cobra.Command, summary map[string]interface{}) {
	cmd.Println("Sync Summary")
	cmd.Println("============")

	syncStatus, _ := summary["sync_status"].(string)
	if lastSync, ok := summary["last_sync"].(time.Time); ok {
		switch {
		case syncStatus == "unknown":
			cmd.Println("📅 Last Sync: unknown")
		case lastSync.IsZero():
			cmd.Println("📅 Last Sync: Never")
		default:
			cmd.Printf("📅 Last Sync: %s\n", lastSync.Format("2006-01-02 15:04:05"))
		}
	}

	if status, ok := summary["sync_status"].(string); ok {
		var statusIcon string
		switch status {
		case "completed":
			statusIcon = "✅"
		case "failed":
			statusIcon = "❌"
		case "in_progress":
			statusIcon = "🔄"
		case "never_synced":
			statusIcon = "⏳"
		case "partial":
			statusIcon = "⚠️"
		case "unknown":
			statusIcon = "❓"
		default:
			statusIcon = "❓"
		}
		cmd.Printf("📊 Status: %s %s\n", statusIcon, status)
	}

	if freshness, ok := summary["data_freshness"].(string); ok {
		cmd.Printf("⏰ Data Freshness: %s\n", freshness)
	}

	cmd.Println("\n📈 Data Counts:")
	if policies, ok := summary["total_policies"].(int); ok {
		cmd.Printf("  📋 Policies: %d\n", policies)
	}
	if controls, ok := summary["total_controls"].(int); ok {
		cmd.Printf("  🛡️  Controls: %d\n", controls)
	}
	if evidenceTasks, ok := summary["total_evidence_tasks"].(int); ok {
		cmd.Printf("  📝 Evidence Tasks: %d\n", evidenceTasks)
	}

	if warnings, ok := summary["sync_warnings"].([]string); ok && len(warnings) > 0 {
		cmd.Println("\nSync metadata warnings:")
		for _, warning := range warnings {
			cmd.Printf("  - %s\n", warning)
		}
	}
}

func printNamedFiles(cmd *cobra.Command, kind string, value interface{}) {
	switch files := value.(type) {
	case []string:
		for _, path := range files {
			cmd.Printf("     %s: %s\n", kind, path)
		}
	case []interface{}:
		for _, item := range files {
			cmd.Printf("     %s: %v\n", kind, item)
		}
	}
}

func printOrderedValidationChecks(cmd *cobra.Command, checks map[string]interface{}, include func(status string) bool) {
	names := []string{"data_integrity", "policy_validation", "control_validation", "evidence_validation"}
	for _, checkName := range names {
		checkData, exists := checks[checkName]
		if !exists {
			continue
		}
		checkMap, ok := checkData.(map[string]interface{})
		if !ok {
			continue
		}
		checkStatus, _ := checkMap["status"].(string)
		if !include(checkStatus) {
			continue
		}
		var checkIcon string
		switch checkStatus {
		case "valid":
			checkIcon = "✅"
		case "warning":
			checkIcon = "⚠️"
		case "error":
			checkIcon = "❌"
		default:
			checkIcon = "❓"
		}
		cmd.Printf("  %s %s\n", checkIcon, checkName)
		if localMsg, exists := checkMap["local_message"]; exists {
			cmd.Printf("     %s\n", localMsg)
		}
		if message, exists := checkMap["message"]; exists {
			cmd.Printf("     %s\n", message)
		} else if errMsg, exists := checkMap["error"]; exists {
			cmd.Printf("     %s\n", errMsg)
		}
		printNamedFiles(cmd, "broken link", checkMap["broken_control_refs"])
		printNamedFiles(cmd, "note", checkMap["inconsistencies"])
		printNamedFiles(cmd, "missing", checkMap["missing_files"])
		printNamedFiles(cmd, "extra", checkMap["extra_files"])
		printNamedFiles(cmd, "corrupt", checkMap["corrupt_files"])
		printNamedFiles(cmd, "markdown not verified", checkMap["markdown_unverified"])
		if checkMap["local_count"] != nil && checkMap["remote_count"] != nil {
			cmd.Printf("     Local: %v, Remote: %v\n", checkMap["local_count"], checkMap["remote_count"])
		}
	}
	cmd.Println()
}
