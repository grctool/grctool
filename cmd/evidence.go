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
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/formatters"
	"github.com/grctool/grctool/internal/interpolation"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/models"
	"github.com/grctool/grctool/internal/naming"
	"github.com/grctool/grctool/internal/providers"
	"github.com/grctool/grctool/internal/requests"
	"github.com/grctool/grctool/internal/services"
	"github.com/grctool/grctool/internal/services/evidence"
	"github.com/grctool/grctool/internal/services/submission"
	"github.com/grctool/grctool/internal/storage"
	"github.com/grctool/grctool/internal/tools"
	"github.com/grctool/grctool/internal/tugboat"
	"github.com/spf13/cobra"
)

// EvidenceGenerateOptions holds options for evidence generation
type EvidenceGenerateOptions struct {
	Format    string   `json:"format"`
	Tools     []string `json:"tools"`
	OutputDir string   `json:"output_dir"`
}

// evidenceCmd represents the evidence command
var evidenceCmd = &cobra.Command{
	Use:   "evidence",
	Short: "Evidence generation and management tools",
	Long:  `Generate security compliance evidence using automated tools including Terraform scanning, GitHub integration, and template-based prompt generation`,
}

var evidenceListCmd = &cobra.Command{
	Use:   "list",
	Short: "List evidence tasks",
	Long:  `List all evidence collection tasks from Tugboat Logic`,
	RunE:  runEvidenceList,
}

var evidenceViewCmd = &cobra.Command{
	Use:   "view [task-id]",
	Short: "View an evidence task in markdown format",
	Long: `Display an evidence task document in markdown format with full content and metadata.

The evidence task is displayed with:
- Task header with ID, framework, priority, and status information
- Full task description and collection guidance
- Collection requirements and timeline
- Related controls and policies
- Assignees and metadata

Examples:
  # View a specific evidence task by reference or ID
  grctool evidence view ET-0001
  grctool evidence view 327992

  # Save evidence task to markdown file
  grctool evidence view ET-0001 --output task-ET-0001.md`,
	Args: cobra.ExactArgs(1),
	RunE: runEvidenceView,
}

var evidenceMapCmd = &cobra.Command{
	Use:   "map",
	Short: "Map relationships between evidence tasks, controls, and policies",
	Long:  `Create a visual map showing the relationships between evidence tasks, controls, and policies.`,
	RunE:  runEvidenceMap,
}

var evidenceGenerateCmd = &cobra.Command{
	Use:   "generate [task-id]",
	Short: "Build the prompt and context a person or agent writes evidence from",
	Long: `Build the prompt, instructions and template for one evidence task, or with
--all for every pending one. No model is called and no evidence is written: a
person or an outside agent writes it.

The files go to <data_dir>/evidence/<task>/<window>/.context/. With --output-dir
they go to <output-dir>/<task>/<window>/.context/ and nothing is written in the
data folder. When the files of an earlier run are replaced, the command says so.

--format is the format the prompt, the instructions and the template ask the
writer for. Without it, evidence.generation.default_format decides.

--with-tool-data also runs tools and saves their output in tool_outputs/ beside
the prompt: those named with --tools, or else those that fit the task's text. At
most evidence.generation.max_tool_calls (default 50) run for each task. A tool
that fails or is not run is named, and the rest goes on. --tools without
--with-tool-data runs nothing. It limits the tools the prompt lists.

Examples:
  grctool evidence generate ET-0001 --window 2026-Q4 --format markdown
  grctool evidence generate --all --with-tool-data --output-dir ./prompts`,
	Args: cobra.MaximumNArgs(1),
	RunE: runEvidenceGenerate,
}

var evidenceReviewCmd = &cobra.Command{
	Use:   "review [task-id]",
	Short: "Review generated evidence",
	Long:  `Review and validate evidence that has been generated for a task.`,
	Args:  cobra.ExactArgs(1),
	RunE:  runEvidenceReview,
}

var evidenceSubmitCmd = &cobra.Command{
	Use:   "submit [task-id]",
	Short: "Upload evidence to Tugboat Logic (preview)",
	Long: `Upload the evidence files of a window to a task's Tugboat Logic collector.

Preview: uploads have only been tested against fake servers, never against the
real Tugboat Logic. Check the collector after an upload.

An upload needs all of these, in .grctool.yaml unless it says otherwise:
  tugboat.base_url          address of Tugboat Logic
  tugboat.org_id            your organization's ID
  tugboat.username          user name of the custom integration
  tugboat.password          its password, or a placeholder such as
                            ${TUGBOAT_PASSWORD}
  tugboat.collector_urls    one address per task, saved by 'evidence setup'
  TUGBOAT_API_KEY           the integration's API key, environment only
Signing in with 'auth login' does not replace the user name, password or key.

Tugboat Logic files evidence under its collected date. The date recorded when
the evidence was collected is sent if it lies in the window. For a past window
without such a date, give one with --collected-date; nothing is sent before.

A file that is sent again keeps the date it was sent with before, unless you
give another one.

Only a clear success from the collector counts as accepted, and only a clear
refusal is sent again by the next run. After any other answer, or a server
error, the file may have arrived: check the collector before you use --force.
What counts is the latest outcome at the configured collector address. When the
address changed since files of the window were sent, nothing goes to the new one
without --force.

--dry-run shows what this command would send with the same flags, and writes
nothing.

Examples:
  grctool evidence submit ET-0001 --window 2025-Q4
  grctool evidence submit ET-0001 --window 2025-Q3 --collected-date 2025-09-30`,
	Args: cobra.ExactArgs(1),
	RunE: runEvidenceSubmit,
}

func init() {
	rootCmd.AddCommand(evidenceCmd)

	evidenceCmd.AddCommand(evidenceListCmd)
	evidenceCmd.AddCommand(evidenceViewCmd)
	evidenceCmd.AddCommand(evidenceMapCmd)
	evidenceCmd.AddCommand(evidenceGenerateCmd)
	evidenceCmd.AddCommand(evidenceReviewCmd)
	evidenceCmd.AddCommand(evidenceSubmitCmd)
	evidenceCmd.AddCommand(evidenceEvaluateCmd)

	// Register completion functions for task ID arguments
	evidenceGenerateCmd.ValidArgsFunction = func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		if len(args) == 0 {
			return completeTaskRefs(cmd, args, toComplete)
		}
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	evidenceReviewCmd.ValidArgsFunction = func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		if len(args) == 0 {
			return completeTaskRefs(cmd, args, toComplete)
		}
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	evidenceSubmitCmd.ValidArgsFunction = func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		if len(args) == 0 {
			return completeTaskRefs(cmd, args, toComplete)
		}
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	evidenceEvaluateCmd.ValidArgsFunction = func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		if len(args) == 0 {
			return completeTaskRefs(cmd, args, toComplete)
		}
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	// Evidence list flags
	evidenceListCmd.Flags().StringSlice("status", []string{}, "filter by status (pending, completed, overdue)")
	evidenceListCmd.Flags().String("framework", "", "filter by framework (soc2, iso27001, etc)")
	evidenceListCmd.Flags().StringSlice("priority", []string{}, "filter by priority (high, medium, low)")
	evidenceListCmd.Flags().String("assignee", "", "filter by assignee")
	evidenceListCmd.Flags().Bool("overdue", false, "show only overdue tasks")
	evidenceListCmd.Flags().Bool("due-soon", false, "show tasks due within 7 days")
	evidenceListCmd.Flags().StringSlice("category", []string{}, "filter by category (Infrastructure, Personnel, Process, Compliance, Monitoring, Data)")
	evidenceListCmd.Flags().StringSlice("aec-status", []string{}, "filter by AEC status (enabled, disabled, na)")
	evidenceListCmd.Flags().StringSlice("collection-type", []string{}, "filter by collection type (Manual, Automated, Hybrid)")
	evidenceListCmd.Flags().Bool("sensitive", false, "show only sensitive data tasks")
	evidenceListCmd.Flags().StringSlice("complexity", []string{}, "filter by complexity level (Simple, Moderate, Complex)")

	// Evidence view flags
	evidenceViewCmd.Flags().StringP("output", "o", "", "output file path (optional)")
	evidenceViewCmd.ValidArgsFunction = func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		if len(args) == 0 {
			return completeTaskRefs(cmd, args, toComplete)
		}
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	// Evidence generate flags
	evidenceGenerateCmd.Flags().Bool("all", false, "build the context of every pending task")
	evidenceGenerateCmd.Flags().StringSlice("tools", []string{}, "tools to list in the prompt, and to run with --with-tool-data (chosen from the task text if empty)")
	evidenceGenerateCmd.Flags().String("format", "csv", "evidence format the writer is asked for (csv, markdown)")
	evidenceGenerateCmd.Flags().String("output-dir", "", "folder to write to instead of the data folder")
	evidenceGenerateCmd.Flags().String("window", "", "evidence collection window (e.g., 2025-Q4)")
	evidenceGenerateCmd.Flags().Bool("context-only", false, "leave out the next steps after the files are written")
	evidenceGenerateCmd.Flags().Bool("with-tool-data", false, "run the tools and save their output beside the prompt")

	// Evidence review flags
	evidenceReviewCmd.Flags().String("window", "", "evidence collection window (e.g., 2025-Q4)")
	evidenceReviewCmd.Flags().Bool("show-reasoning", true, "show AI reasoning process")
	evidenceReviewCmd.Flags().Bool("show-sources", true, "show evidence sources")

	// Evidence submit flags
	evidenceSubmitCmd.Flags().String("window", "", "evidence collection window (e.g., 2025-Q4)")
	evidenceSubmitCmd.Flags().String("notes", "", "submission notes for auditors")
	evidenceSubmitCmd.Flags().Bool("skip-validation", false, "skip evidence validation checks")
	evidenceSubmitCmd.Flags().Bool("dry-run", false, "preview submission without uploading to Tugboat")
	evidenceSubmitCmd.Flags().Bool("force", false, "retry pending and unknown uploads, resend accepted files when all files are accepted, or send to a changed collector address")
	evidenceSubmitCmd.Flags().String("collected-date", "", "date the evidence was collected (YYYY-MM-DD, in the window), sent with every file of this run in place of any recorded one")
	_ = evidenceSubmitCmd.MarkFlagRequired("window") // #nosec G104 -- Cobra can only fail for an unknown flag, which this command registers above.
}

func runEvidenceList(cmd *cobra.Command, args []string) error {
	ctx := context.Background()

	// Initialize service
	evidenceService, err := initializeEvidenceService()
	if err != nil {
		return err
	}

	// Build filter from flags
	filter := buildEvidenceFilterFromFlags(cmd)

	// Get filtered tasks
	tasks, err := evidenceService.ListEvidenceTasks(ctx, filter)
	if err != nil {
		return fmt.Errorf("failed to list evidence tasks: %w", err)
	}

	// Display tasks
	return displayEvidenceTasks(cmd, tasks, evidenceService, ctx)
}

func runEvidenceView(cmd *cobra.Command, args []string) error {
	taskIDOrRef := args[0]

	// Get flags
	outputFile, _ := cmd.Flags().GetString("output")

	// Load configuration
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("failed to load configuration: %w", err)
	}

	// Initialize unified storage with full config to support custom paths
	storage, err := storage.NewStorage(cfg.Storage)
	if err != nil {
		return fmt.Errorf("failed to initialize storage: %w", err)
	}

	// Get evidence task - try by reference ID first, then by numeric ID
	task, err := storage.GetEvidenceTask(taskIDOrRef)
	if err != nil {
		return fmt.Errorf("evidence task not found: %s", taskIDOrRef)
	}

	// Initialize formatter with interpolation if enabled
	var formatter *formatters.EvidenceTaskFormatter
	if cfg.Interpolation.Enabled {
		interpolatorConfig := interpolation.InterpolatorConfig{
			Variables:         cfg.Interpolation.GetFlatVariables(),
			Enabled:           true,
			OnMissingVariable: interpolation.MissingVariableIgnore,
		}
		interpolator := interpolation.NewStandardInterpolator(interpolatorConfig)
		formatter = formatters.NewEvidenceTaskFormatterWithInterpolation(interpolator)
	} else {
		formatter = formatters.NewEvidenceTaskFormatter()
	}

	// Generate markdown
	markdown := formatter.ToDocumentMarkdown(task)

	// Output markdown
	if outputFile != "" {
		// Ensure output directory exists
		if err := os.MkdirAll(filepath.Dir(outputFile), 0700); err != nil {
			return fmt.Errorf("failed to create output directory: %w", err)
		}

		// Write to file
		if err := config.WriteOutputFile(outputFile, []byte(markdown), 0o666); err != nil {
			return fmt.Errorf("failed to write output file: %w", err)
		}

		fmt.Fprintf(cmd.OutOrStdout(), "✅ Evidence task exported to: %s\n", outputFile)
	} else {
		// Print to stdout
		fmt.Fprint(cmd.OutOrStdout(), markdown)
	}

	return nil
}

func runEvidenceMap(cmd *cobra.Command, args []string) error {
	ctx := context.Background()

	// Initialize service
	evidenceService, err := initializeEvidenceService()
	if err != nil {
		return err
	}

	// Get evidence relationship mapping
	mapResult, err := evidenceService.MapEvidenceRelationships(ctx)
	if err != nil {
		return fmt.Errorf("failed to map evidence relationships: %w", err)
	}

	// Display mapping results
	return displayEvidenceMap(cmd, mapResult)
}

func runEvidenceGenerate(cmd *cobra.Command, args []string) error {
	ctx := context.Background()

	// Initialize service
	evidenceService, err := initializeEvidenceService()
	if err != nil {
		return err
	}

	// Parse flags and delegate to service
	options := evidence.BulkGenerationOptions{
		All:       cmd.Flags().Changed("all") && must(cmd.Flags().GetBool("all")),
		Tools:     must(cmd.Flags().GetStringSlice("tools")),
		Format:    must(cmd.Flags().GetString("format")),
		OutputDir: must(cmd.Flags().GetString("output-dir")),

		WithToolData: must(cmd.Flags().GetBool("with-tool-data")),
	}
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}
	if !cmd.Flags().Changed("format") {
		options.Format = cfg.Evidence.Generation.DefaultFormat
	}
	cmd.SilenceUsage = true
	if err := checkGenerateOptions(&options, args, cfg); err != nil {
		return err
	}

	return processEvidenceGeneration(cmd, evidenceService, options, args, ctx)
}

func must[T any](val T, err error) T {
	if err != nil {
		// Log the error and return zero value of T.
		lg := logger.WithComponent("cmd").WithFields(logger.Field{Key: "operation", Value: "must"})
		lg.Error("error retrieving flag value", logger.Error(err))
		var zero T
		return zero
	}
	return val
}

func processEvidenceGeneration(cmd *cobra.Command, evidenceService interface{}, options evidence.BulkGenerationOptions, args []string, ctx context.Context) error {
	// Check if --all flag is set for bulk generation
	if options.All {
		return processBulkEvidenceGeneration(cmd, evidenceService, options, ctx)
	}

	// Require task ID if not using --all
	if len(args) == 0 {
		return fmt.Errorf("task ID is required (or use --all flag)")
	}

	taskRef := args[0]
	window, _ := cmd.Flags().GetString("window")
	contextOnly, _ := cmd.Flags().GetBool("context-only")

	// Default window to current quarter if not specified
	if window == "" {
		window = getCurrentQuarter()
	}

	// Process single task
	return processSingleTaskGeneration(cmd, taskRef, window, contextOnly, options)
}

// createToolRequestForEvidence creates a tool request based on task and tool type
func createToolRequestForEvidence(task *domain.EvidenceTask, toolName string, cfg *config.Config) map[string]interface{} {
	// Create a basic request structure for the tool
	// Different tools may need different request structures
	// This creates a generic request that most tools can accept

	baseRequest := map[string]interface{}{
		"task_ref":    task.ReferenceID,
		"task_name":   task.Name,
		"description": task.Description,
		// The caller saves the result. Some tools would also save a copy of
		// their own in the data folder.
		"save_to_file": false,
	}

	// Tool-specific request customization
	switch toolName {
	case "terraform-security-indexer":
		baseRequest["query_type"] = "control_mapping"
	case "terraform-security-analyzer":
		baseRequest["security_domain"] = "all"
	case "github-permissions":
		if cfg.Evidence.Tools.GitHub.Repository != "" {
			baseRequest["repository"] = cfg.Evidence.Tools.GitHub.Repository
		}
	case "github-security-features":
		if cfg.Evidence.Tools.GitHub.Repository != "" {
			baseRequest["repository"] = cfg.Evidence.Tools.GitHub.Repository
		}
	case "github-workflow-analyzer":
		if cfg.Evidence.Tools.GitHub.Repository != "" {
			baseRequest["repository"] = cfg.Evidence.Tools.GitHub.Repository
		}
	}

	return baseRequest
}

func processSingleTaskGeneration(cmd *cobra.Command, taskRef string, window string, contextOnly bool, options evidence.BulkGenerationOptions) error {
	// Load configuration
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	// Initialize storage
	storage, err := storage.NewStorage(cfg.Storage)
	if err != nil {
		return fmt.Errorf("failed to initialize storage: %w", err)
	}

	// Load evidence task
	cmd.PrintErrf("Loading task %s...\n", taskRef)
	task, err := storage.GetEvidenceTask(taskRef)
	if err != nil {
		return fmt.Errorf("evidence task not found: %s", taskRef)
	}

	// Check if this is a Tugboat-managed task (AEC enabled + Hybrid collection)
	if isTugboatManagedTask(task) {
		displayTugboatManagedMessage(cmd, task)
		return nil // Skip assembly context generation
	}

	assemblyPaths, err := assembleTaskContext(task, window, options, cfg, storage)
	if err != nil {
		return err
	}

	// Output success with new structure
	cmd.Printf("✅ Assembly context created for %s: %s\n\n", task.ReferenceID, task.Name)
	cmd.Printf("📄 Assembly prompt: %s\n", assemblyPaths.PromptFile)
	cmd.Printf("📋 Claude instructions: %s\n", assemblyPaths.InstructionsFile)
	cmd.Printf("📝 Evidence template: %s\n", assemblyPaths.TemplateFile)
	if note := assemblyPaths.replacedNote(); note != "" {
		cmd.Printf("♻️  %s\n", note)
	}
	if options.WithToolData {
		assemblyPaths.Data.print(cmd, "", assemblyPaths.ToolDataDir)
	}

	if !contextOnly {
		cmd.Println("\nNext steps:")
		cmd.Println("  1. Ask Claude: 'Help me generate evidence for " + task.ReferenceID + "'")
		cmd.Println("  2. Claude will read the assembly prompt and guide you through:")
		cmd.Println("     - Running applicable tools")
		cmd.Println("     - Using evidence-generator for synthesis")
		cmd.Println("     - Creating comprehensive report")
	}

	return nil
}

func processBulkEvidenceGeneration(cmd *cobra.Command, evidenceService interface{}, options evidence.BulkGenerationOptions, ctx context.Context) error {
	window, _ := cmd.Flags().GetString("window")
	contextOnly, _ := cmd.Flags().GetBool("context-only")

	// Default window to current quarter if not specified
	if window == "" {
		window = getCurrentQuarter()
	}

	// Load configuration
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	// Initialize storage
	storage, err := storage.NewStorage(cfg.Storage)
	if err != nil {
		return fmt.Errorf("failed to initialize storage: %w", err)
	}

	// Type assert evidenceService to get the correct interface
	svc, ok := evidenceService.(evidence.Service)
	if !ok {
		return fmt.Errorf("invalid evidence service type")
	}

	cmd.PrintErrln("Loading pending evidence tasks...")

	// Get all pending tasks (not completed)
	filter := domain.EvidenceFilter{}
	allTasks, err := svc.ListEvidenceTasks(ctx, filter)
	if err != nil {
		return fmt.Errorf("failed to list evidence tasks: %w", err)
	}

	// Filter for non-completed tasks
	var pendingTasks []domain.EvidenceTask
	for _, task := range allTasks {
		if !task.Completed && strings.ToLower(task.Status) != "completed" {
			pendingTasks = append(pendingTasks, task)
		}
	}

	// A task whose file cannot be read is not in the list. It may be pending.
	problems, err := storage.EvidenceTaskFileProblems()
	if err != nil {
		return fmt.Errorf("failed to list evidence tasks: %w", err)
	}
	var failedTasks []string
	for _, problem := range problems {
		failedTasks = append(failedTasks, fmt.Sprintf("%s (cannot be read)", problem.Path))
	}

	if len(pendingTasks) == 0 && len(problems) == 0 {
		cmd.Println("No pending evidence tasks found.")
		return nil
	}

	cmd.Printf("Found %d pending task(s)\n\n", len(pendingTasks))
	cmd.PrintErrln("Generating comprehensive assembly contexts:")

	// Track results
	var successCount, replacedCount int
	failureCount := len(problems)

	// Process each task with assembly context
	for i, task := range pendingTasks {
		taskNum := i + 1
		cmd.Printf("  [%d/%d] %s - %s", taskNum, len(pendingTasks), task.ReferenceID, task.Name)

		assemblyPaths, err := assembleTaskContext(&task, window, options, cfg, storage)
		if err != nil {
			cmd.PrintErrf(" ⚠️  Failed: %v\n", err)
			cmd.Println()
			failureCount++
			failedTasks = append(failedTasks, fmt.Sprintf("%s (%s)", task.ReferenceID, err.Error()))
			continue
		}

		cmd.Printf(" ✅\n")
		if note := assemblyPaths.replacedNote(); note != "" {
			cmd.Printf("      ♻️  %s\n", note)
			replacedCount++
		}
		if options.WithToolData {
			assemblyPaths.Data.print(cmd, "      ", assemblyPaths.ToolDataDir)
		}
		successCount++
	}

	// Display summary
	cmd.Print("\n" + strings.Repeat("=", 60) + "\n")
	cmd.Print("Assembly Context Generation Complete\n")
	cmd.Printf("  ✅ Successful: %d tasks\n", successCount)
	if options.OutputDir != "" {
		cmd.Printf("  📁 Written to: %s\n", options.OutputDir)
	}
	if replacedCount > 0 {
		cmd.Printf("  ♻️  Replaced an earlier context: %d tasks\n", replacedCount)
	}
	if failureCount > 0 {
		cmd.Printf("  ⚠️  Failed: %d tasks\n", failureCount)
		cmd.Println("\nFailed tasks:")
		for _, task := range failedTasks {
			cmd.Printf("    - %s\n", task)
		}
	}

	if !contextOnly {
		cmd.Println("\nNext steps:")
		cmd.Println("  1. Ask Claude Code to help with evidence generation")
		cmd.Println("  2. Claude will read assembly prompts and guide you through:")
		cmd.Println("     - Running applicable tools")
		cmd.Println("     - Using evidence-generator for synthesis")
		cmd.Println("     - Creating comprehensive reports")
		cmd.Println("\n  Example: 'Help me generate all pending evidence'")
	}

	if failureCount > 0 {
		cmd.SilenceUsage = true
		return fmt.Errorf("no context was written for %d of %d tasks", failureCount, len(pendingTasks)+len(problems))
	}
	return nil
}

func runEvidenceReview(cmd *cobra.Command, args []string) error {
	// Load configuration
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	// Initialize storage
	storage, err := storage.NewStorage(cfg.Storage)
	if err != nil {
		return fmt.Errorf("failed to initialize storage: %w", err)
	}

	// Get task by reference or ID
	taskRef := args[0]
	task, err := storage.GetEvidenceTask(taskRef)
	if err != nil {
		return fmt.Errorf("evidence task not found: %s", taskRef)
	}

	cols, err := requests.LoadCollections(cfg.Storage.DataDir)
	if err != nil {
		return err
	}
	window, _ := cmd.Flags().GetString("window")
	if window == "" {
		window = reviewWindow(cfg.Storage.DataDir, task, cols)
	}
	windowDir, err := requests.EvidenceWindowDir(cfg.Storage.DataDir, task.ReferenceID, window)
	if err != nil {
		return err
	}

	// Display review header
	displayReviewHeader(cmd, task, window)

	// 1. Display evidence files summary
	windowFiles, err := requests.WindowFiles(cfg.Storage.DataDir, task.ReferenceID, window)
	if err != nil {
		return err
	}
	if unreadableErr := naming.Unreadable(windowFiles); unreadableErr != nil {
		return unreadableErr
	}
	files := currentFileRefs(windowFiles)
	hasFiles := len(files) > 0
	displayEvidenceFiles(cmd, files, nil)

	displayEvidenceContent(cmd, windowFiles)

	// 2. Display the stored evaluation, or a submission validation result
	rec, hasRecord := cols.Find(task.ReferenceID, window)
	state, err := requests.CheckWindow(cfg.Storage.DataDir, task.ReferenceID, window, rec)
	if err != nil {
		return err
	}
	var validationResult *models.ValidationResult
	switch {
	case hasRecord && rec.Evaluated && !state.HasEvidence:
		cmd.Println("📊 EVALUATION STATUS")
		cmd.Println(strings.Repeat("─", 67))
		cmd.Println("No evidence files remain in this window, so the stored evaluation no longer applies.")
		cmd.Println()
	case hasRecord && rec.Evaluated:
		validationResult = displayStoredEvaluation(cmd, rec, state.OutOfDate)
	default:
		var validationErr error
		validationResult, validationErr = storage.LoadValidationResult(task.ReferenceID, window)
		displayValidationStatus(cmd, validationResult, validationErr)
	}
	if show, _ := cmd.Flags().GetBool("show-sources"); show {
		times, timesErr := requests.ReadCollectedTimes(cfg.Storage.DataDir, task.ReferenceID, window)
		if timesErr != nil {
			return timesErr
		}
		sums, sumErr := naming.SumFiles(windowFiles)
		if sumErr != nil {
			return sumErr
		}
		displayEvidenceSources(cmd, windowDir, rec, hasRecord, times.WindowText(sums))
	}

	// 3. Display requirements checklist
	displayRequirementsChecklist(cmd, task, hasFiles)

	// 4. Display control alignment
	displayControlAlignment(cmd, task, storage)

	// 5. Display submission recommendation
	alreadySubmitted, _ := storage.CheckAlreadySubmitted(task.ReferenceID, window)
	packageCommand := ""
	if cfg.RequireTugboat("evidence submit") != nil || cfg.RequireTugboatOrg("evidence submit") != nil {
		if packageCommand, err = packageSuggestion(cfg.Storage.DataDir, task.ReferenceID, window); err != nil {
			return err
		}
	}
	displaySubmissionRecommendation(cmd, task, window, hasFiles, hasRecord && rec.Evaluated, validationResult, alreadySubmitted, packageCommand)

	return nil
}

func runEvidenceSubmit(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()

	// Get flags
	window, _ := cmd.Flags().GetString("window")
	notes, _ := cmd.Flags().GetString("notes")
	skipValidation, _ := cmd.Flags().GetBool("skip-validation")
	dryRun, _ := cmd.Flags().GetBool("dry-run")
	force, _ := cmd.Flags().GetBool("force")
	collectedDate, _ := cmd.Flags().GetString("collected-date")

	taskRef := args[0]

	// Load configuration
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}
	if !dryRun {
		if requireErr := cfg.RequireTugboat("evidence submit"); requireErr != nil {
			return requireErr
		}
		if orgErr := cfg.RequireTugboatOrg("evidence submit"); orgErr != nil {
			return orgErr
		}
	}

	// Initialize storage
	storage, err := storage.NewStorage(cfg.Storage)
	if err != nil {
		return fmt.Errorf("failed to initialize storage: %w", err)
	}

	// Initialize submission service — prefer registry-based path, fall back to direct client
	var submissionService *submission.SubmissionService
	if reg := providers.GlobalRegistry(); reg != nil {
		if svc, newErr := submission.NewSubmissionServiceWithRegistry(storage, reg, "tugboat", cfg.Tugboat.CollectorURLs); newErr == nil {
			submissionService = svc
		}
	}
	if submissionService == nil {
		// Fallback: direct Tugboat client (backward compat, or no registry). A
		// preview needs none.
		var tugboatClient *tugboat.Client
		if !dryRun {
			tugboatClient = tugboat.NewClient(&cfg.Tugboat, nil)
		}
		submissionService = submission.NewSubmissionService(
			storage,
			tugboatClient,
			cfg.Tugboat.OrgID,
			cfg.Tugboat.CollectorURLs,
		)
	}

	request := &submission.SubmitRequest{
		TaskRef: taskRef, Window: window, Notes: notes, SkipValidation: skipValidation,
		SubmittedBy: "grctool-cli", ArchiveAccepted: true, Force: force, CollectedDate: collectedDate,
	}
	if !dryRun {
		resp, submitErr := submissionService.Submit(ctx, request)
		if resp != nil {
			displaySubmissionChecks(cmd, resp.ValidationResult)
			if resp.Status != "" {
				cmd.Printf("Status: %s\n", resp.Status)
			}
			if resp.Submission != nil {
				displayUploads(cmd, resp.Submission.Uploads)
				cmd.Printf("Files submitted: %d\n", resp.AcceptedCount)
			}
			for _, notice := range resp.Notices {
				cmd.Println(notice)
			}
			if resp.Success {
				cmd.Println(resp.Message)
			} else if submitErr == nil {
				submitErr = fmt.Errorf("%s", resp.Message)
			}
		}
		return submitErr
	}

	preview, err := submissionService.Preview(request)
	if err != nil {
		return fmt.Errorf("failed to preview the submission: %w", err)
	}
	displaySubmissionChecks(cmd, preview.Validation)
	cmd.Printf("📁 Evidence directory: data/evidence/%s/%s (root)\n", preview.TaskRef, window)
	cmd.Printf("📄 Files to submit: %d\n\n", len(preview.Files))
	for i, file := range preview.Files {
		cmd.Printf("  %d. %s (%d bytes, collected %s)\n", i+1, file.Filename, file.SizeBytes, file.Collected)
	}
	displayUploads(cmd, preview.Uploads)
	for _, notice := range preview.Notices {
		cmd.Println(notice)
	}
	if preview.Stopped != nil {
		cmd.PrintErrf("⚠️  Warning: the run would stop: %v\n", preview.Stopped)
	}
	cmd.Println()

	cmd.PrintErrln("🔍 Dry-run mode - no files will be uploaded")
	if preview.CollectorURL != "" {
		cmd.Printf("Would submit to: %s\n", logger.SafeURLText(preview.CollectorURL))
	} else {
		cmd.PrintErrf("⚠️  Warning: No collector URL configured for %s\n", preview.TaskRef)
		cmd.PrintErrln("Add to .grctool.yaml under tugboat.collector_urls")
	}
	return nil
}

func displayUploads(cmd *cobra.Command, uploads []models.EvidenceUpload) {
	for _, upload := range uploads {
		cmd.Printf("%s: %s (%s)\n", upload.Filename, upload.Status, upload.Reason)
	}
}

func displaySubmissionChecks(cmd *cobra.Command, result *models.ValidationResult) {
	if result == nil {
		return
	}
	for _, warning := range result.WarningsList {
		cmd.PrintErrf("Warning: %s %s\n", warning.Field, warning.Message)
	}
	for _, problem := range result.Errors {
		cmd.PrintErrf("Validation error: %s\n", problem.Message)
		if problem.Suggestion != "" {
			cmd.PrintErrln(problem.Suggestion)
		}
	}
}

// Helper functions

func initializeEvidenceService() (evidence.Service, error) {
	// Load configuration
	cfg, err := config.Load()
	if err != nil {
		return nil, fmt.Errorf("failed to load config: %w", err)
	}

	// Initialize data service
	storage, err := storage.NewStorage(cfg.Storage)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize storage: %w", err)
	}

	dataService := services.NewDataService(storage)
	consoleLoggerCfg := cfg.Logging.Loggers["console"]
	log, err := logger.New((&consoleLoggerCfg).ToLoggerConfig())
	if err != nil {
		return nil, fmt.Errorf("failed to initialize logger: %w", err)
	}

	// Initialize evidence service
	evidenceService, err := evidence.NewService(dataService, cfg, log)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize evidence service: %w", err)
	}

	return evidenceService, nil
}

func buildEvidenceFilterFromFlags(cmd *cobra.Command) domain.EvidenceFilter {
	status, _ := cmd.Flags().GetStringSlice("status")
	framework, _ := cmd.Flags().GetString("framework")
	priority, _ := cmd.Flags().GetStringSlice("priority")
	assignedTo, _ := cmd.Flags().GetString("assignee")
	overdue, _ := cmd.Flags().GetBool("overdue")
	dueSoon, _ := cmd.Flags().GetBool("due-soon")
	category, _ := cmd.Flags().GetStringSlice("category")
	aecStatus, _ := cmd.Flags().GetStringSlice("aec-status")
	collectionType, _ := cmd.Flags().GetStringSlice("collection-type")
	sensitiveOnly, _ := cmd.Flags().GetBool("sensitive")
	complexity, _ := cmd.Flags().GetStringSlice("complexity")

	// Build filter
	filter := domain.EvidenceFilter{
		Status:          status,
		Framework:       framework,
		Priority:        priority,
		AssignedTo:      assignedTo,
		Category:        category,
		AecStatus:       aecStatus,
		CollectionType:  collectionType,
		ComplexityLevel: complexity,
	}

	// Set sensitive filter if requested
	if sensitiveOnly {
		sensitiveBool := true
		filter.Sensitive = &sensitiveBool
	}

	// Add date filters for overdue and due soon
	now := time.Now()
	if overdue {
		filter.DueBefore = &now
	}
	if dueSoon {
		dueSoonDate := now.AddDate(0, 0, 7)
		filter.DueAfter = &now
		filter.DueBefore = &dueSoonDate
	}

	return filter
}

func displayEvidenceTasks(cmd *cobra.Command, tasks []domain.EvidenceTask, evidenceService evidence.Service, ctx context.Context) error {
	if len(tasks) == 0 {
		cmd.Println("No evidence tasks found matching the specified criteria.")
		return nil
	}

	// Display summary
	cmd.Printf("Found %d evidence task(s)\n\n", len(tasks))

	// Create tabwriter for formatted output
	w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "REF\tID\tNAME\tCATEGORY\tFRAMEWORK\tSTATUS\tAEC\tTYPE\tPRIORITY\tDUE DATE\tASSIGNEE\tURL")
	fmt.Fprintln(w, "---\t--\t----\t--------\t---------\t------\t---\t----\t--------\t--------\t--------\t---")

	now := time.Now()
	for _, task := range tasks {
		dueDateStr := "N/A"
		if task.NextDue != nil {
			dueDateStr = task.NextDue.Format("2006-01-02")
			// Mark overdue tasks
			if task.NextDue.Before(now) {
				dueDateStr += " ⚠️"
			}
		}

		// Get assignee information from task details
		assigneeStr := "N/A"
		if len(task.Assignees) > 0 {
			// Show first assignee, or count if multiple
			if len(task.Assignees) == 1 && task.Assignees[0].Name != "" {
				assigneeStr = task.Assignees[0].Name
			} else if len(task.Assignees) > 1 {
				assigneeStr = fmt.Sprintf("%d assigned", len(task.Assignees))
			}
		}

		// Truncate long names
		name := task.Name
		if len(name) > 32 {
			name = name[:29] + "..."
		}

		// Get reference ID (assign one if not set)
		refID := task.ReferenceID
		if refID == "" {
			// Generate a reference ID based on task ID if not available
			// Generate a reference ID based on task ID if not available
			if idNum, err := strconv.Atoi(task.ID); err == nil {
				refID = fmt.Sprintf("ET-%04d", idNum-327991) // Offset to start from ET-0001
			} else {
				refID = fmt.Sprintf("ET-%s", task.ID)
			}
		}

		// Get category with intelligent assignment
		category := task.GetCategory()

		// Get AEC status display
		aecStatus := task.GetAecStatusDisplay()
		// Truncate AEC status for display
		if len(aecStatus) > 8 {
			switch aecStatus {
			case "Enabled":
				aecStatus = "✅"
			case "Disabled":
				aecStatus = "⏸️"
			case "Not Available":
				aecStatus = "❌"
			default:
				aecStatus = aecStatus[:5] + "..."
			}
		}

		// Get collection type
		collectionType := task.GetCollectionType()

		// Format URL for display
		urlDisplay := "N/A"
		if task.TugboatURL != "" {
			// Show clickable link indicator with hyperlink support for modern terminals
			// Format: ESC]8;;URL\aVISIBLE_TEXT\aESC]8;;\a
			urlDisplay = fmt.Sprintf("\x1b]8;;%s\x1b\\🔗 View\x1b]8;;\x1b\\", task.TugboatURL)
		}

		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			refID, task.ID, name, category, task.Framework, task.Status, aecStatus, collectionType, task.Priority, dueDateStr, assigneeStr, urlDisplay)
	}

	if err := w.Flush(); err != nil {
		return fmt.Errorf("write evidence task table: %w", err)
	}
	cmd.Println()

	// Show summary stats
	summary, err := evidenceService.GetEvidenceTaskSummary(ctx)
	if err == nil {
		cmd.Printf("Summary: %d total, %d overdue, %d due soon\n", summary.Total, summary.Overdue, summary.DueSoon)
	}

	return nil
}

func displayEvidenceMap(cmd *cobra.Command, mapResult *evidence.EvidenceMapResult) error {
	cmd.Println("Mapping Evidence Task Relationships")

	if len(mapResult.Tasks) == 0 {
		cmd.Println("No evidence tasks found.")
		return nil
	}

	cmd.Printf("Found %d tasks, %d controls, %d policies\n\n",
		mapResult.Summary.TotalTasks, mapResult.Summary.TotalControls, mapResult.Summary.TotalPolicies)

	// Display framework summary
	cmd.Println("**Tasks by Framework:**")
	for framework, count := range mapResult.Summary.FrameworkCounts {
		cmd.Printf("   %s: %d tasks\n", framework, count)
	}
	cmd.Println()

	// Show detailed mapping for each framework
	for framework, frameworkTasks := range mapResult.FrameworkGroups {
		cmd.Printf("**%s Framework**\n", framework)
		cmd.Printf("   Tasks: %d\n", len(frameworkTasks))

		// Show sample tasks
		cmd.Printf("   Sample Tasks:\n")
		displayCount := len(frameworkTasks)
		if displayCount > 5 {
			displayCount = 5
		}

		for i := 0; i < displayCount; i++ {
			task := frameworkTasks[i]
			cmd.Printf("      %s. %s [%s]\n", task.ID, task.Name, task.Status)
		}

		if len(frameworkTasks) > 5 {
			cmd.Printf("      ... and %d more\n", len(frameworkTasks)-5)
		}

		cmd.Println()
	}

	// Show relationship statistics
	cmd.Println("**Relationship Overview:**")
	cmd.Printf("   Total task-to-control/policy relationships: %d\n", mapResult.TotalRelationships)
	cmd.Printf("   Average relationships per task: %.1f\n", mapResult.Summary.AverageRelationships)

	// Summary recommendations
	cmd.Println("\n**Recommendations:**")
	if mapResult.Summary.OverdueCount > 0 {
		cmd.Printf("   • Address %d overdue tasks\n", mapResult.Summary.OverdueCount)
	}
	cmd.Println("   • Use 'grctool evidence generate <task-id>' to create evidence and assembly context")

	return nil
}

// Evidence context generation helpers

// AssemblyContext holds all materials for evidence assembly
type AssemblyContext struct {
	Task                *domain.EvidenceTask
	Window              string
	ComprehensivePrompt string // From prompt-assembler
	ClaudeInstructions  string // How to use materials
	EvidenceTemplate    string // Structure guide
	ApplicableTools     []string
	OutputDir           string // where to write instead of the data folder
}

// AssemblyPaths holds file paths for saved assembly materials
type AssemblyPaths struct {
	PromptFile       string
	InstructionsFile string
	TemplateFile     string
	ToolDataDir      string
	Replaced         time.Time // when the context this one replaced was written
	Data             toolData  // with --with-tool-data
}

// PromptAssemblerOutput holds the result from prompt-assembler tool
type PromptAssemblerOutput struct {
	Prompt string
	Data   map[string]interface{}
}

func getCurrentQuarter() string {
	now := time.Now()
	quarter := (int(now.Month())-1)/3 + 1
	return fmt.Sprintf("%d-Q%d", now.Year(), quarter)
}

func identifyApplicableTools(task *domain.EvidenceTask) []string {
	var tools []string

	// Combine task name and description for keyword matching
	searchText := strings.ToLower(task.Name + " " + task.Description)

	// Tool patterns - map keywords to tool names
	toolPatterns := map[string][]string{
		"github-permissions":          {"github", "repository", "access control", "permissions", "team"},
		"github-repo-analyzer":        {"github", "repository", "branch protection", "security"},
		"github-workflow-analyzer":    {"github", "ci/cd", "workflow", "pipeline", "actions"},
		"terraform-security-indexer":  {"terraform", "infrastructure", "iac", "security"},
		"terraform-security-analyzer": {"terraform", "cloud", "aws", "gcp", "azure"},
		"google-workspace":            {"google", "drive", "docs", "sheets", "forms", "workspace"},
		"atmos-stack-analyzer":        {"atmos", "stack", "environment"},
	}

	// Check each tool pattern
	for tool, keywords := range toolPatterns {
		for _, keyword := range keywords {
			if strings.Contains(searchText, keyword) {
				tools = append(tools, tool)
				break
			}
		}
	}

	return tools
}

func saveEvidenceContext(task *domain.EvidenceTask, window string, contextMarkdown string, dataDir string) (string, error) {
	// Create evidence directory structure
	windowDir, err := requests.EvidenceWindowDir(dataDir, task.ReferenceID, window)
	if err != nil {
		return "", err
	}
	contextDir := filepath.Join(windowDir, ".context")

	// Create .context directory
	if err := os.MkdirAll(contextDir, 0700); err != nil {
		return "", fmt.Errorf("failed to create context directory: %w", err)
	}

	// Write context file
	contextPath := filepath.Join(contextDir, "generation-context.md")
	if err := os.WriteFile(contextPath, []byte(contextMarkdown), 0600); err != nil {
		return "", fmt.Errorf("failed to write context file: %w", err)
	}

	return contextPath, nil
}

// isTugboatManagedTask checks if a task is managed by Tugboat (AEC enabled + Hybrid collection)
func isTugboatManagedTask(task *domain.EvidenceTask) bool {
	// Check if AEC (Automated Evidence Collection) is enabled
	if task.AecStatus != nil && task.AecStatus.Status == "enabled" {
		// Check if collection type is Hybrid (indicating Tugboat collects it)
		collectionType := task.GetCollectionType()
		if collectionType == "Hybrid" {
			return true
		}
	}
	return false
}

// displayTugboatManagedMessage shows guidance for Tugboat-managed evidence tasks
func displayTugboatManagedMessage(cmd *cobra.Command, task *domain.EvidenceTask) {
	cmd.Println()
	cmd.Println("═══════════════════════════════════════════════════════════════════")
	cmd.Printf("📋 Task: %s - %s\n", task.ReferenceID, task.Name)
	cmd.Println("═══════════════════════════════════════════════════════════════════")
	cmd.Println()
	cmd.Println("ℹ️  This evidence is collected directly in Tugboat Logic.")
	cmd.Println()
	cmd.Println("This task has Automated Evidence Collection (AEC) enabled and uses")
	cmd.Println("Tugboat's data collection system. Evidence should be provided through")
	cmd.Println("Tugboat's interface rather than using grctool automation.")
	cmd.Println()

	// Show what data is needed
	if task.Description != "" || task.Guidance != "" {
		cmd.Println("📝 What's needed:")
		cmd.Println()
		if task.Description != "" {
			cmd.Printf("   %s\n", task.Description)
			cmd.Println()
		}
		if task.Guidance != "" {
			cmd.Println("   Guidance:")
			cmd.Printf("   %s\n", task.Guidance)
			cmd.Println()
		}
	}

	cmd.Println("🔗 How to provide this evidence:")
	cmd.Println()
	cmd.Println("   1. Log into Tugboat Logic web interface")

	if task.TugboatURL != "" {
		cmd.Printf("   2. Navigate to this task: %s\n", task.TugboatURL)
	} else {
		cmd.Printf("   2. Navigate to evidence task %s\n", task.ReferenceID)
	}

	cmd.Println("   3. Use Tugboat's data upload or integration features to provide:")
	cmd.Println()

	// Category-specific guidance
	category := task.GetCategory()
	switch category {
	case "Personnel":
		cmd.Println("      • Upload CSV or Excel file with employee/contractor data")
		cmd.Println("      • Required fields: Name, Start Date, Title, Department")
		cmd.Println("      • Include termination dates for separated personnel")
		cmd.Println("      • Use your HRIS system export or generate from HR database")
	case "Process":
		cmd.Println("      • Upload policy documents, procedures, or reports")
		cmd.Println("      • Provide signed acknowledgments or approvals")
		cmd.Println("      • Include meeting minutes or review documentation")
	case "Infrastructure":
		cmd.Println("      • Upload system configuration files or screenshots")
		cmd.Println("      • Provide scan results or monitoring reports")
		cmd.Println("      • Include audit logs or access control lists")
	default:
		cmd.Println("      • Follow the task guidance above for required data format")
		cmd.Println("      • Upload supporting documents or evidence files")
		cmd.Println("      • Ensure all required fields are included")
	}

	cmd.Println()

	// Show related controls for context
	if len(task.RelatedControls) > 0 {
		cmd.Println("📊 Related controls:")
		cmd.Println()
		for i, ctrl := range task.RelatedControls {
			if i < 5 { // Limit to first 5 controls
				cmd.Printf("   • %s: %s\n", ctrl.ReferenceID, ctrl.Name)
			}
		}
		if len(task.RelatedControls) > 5 {
			cmd.Printf("   ... and %d more\n", len(task.RelatedControls)-5)
		}
		cmd.Println()
	}

	cmd.Println("═══════════════════════════════════════════════════════════════════")
	cmd.Println()
	cmd.Println("💡 Note: grctool automation is designed for infrastructure-sourced")
	cmd.Println("   evidence (GitHub, Terraform, docs). For HRIS and manual uploads,")
	cmd.Println("   use Tugboat Logic's web interface directly.")
	cmd.Println()
}

// generateAssemblyContext generates a comprehensive assembly context for evidence collection
func generateAssemblyContext(task *domain.EvidenceTask, window string, options evidence.BulkGenerationOptions, cfg *config.Config, storage *storage.Storage) (*AssemblyContext, error) {
	// 1. Call prompt-assembler tool to get comprehensive prompt
	promptOutput, err := executePromptAssembler(task, options)
	if err != nil {
		return nil, fmt.Errorf("prompt-assembler failed: %w", err)
	}

	// 2. Generate Claude-specific instructions
	claudeInstructions := evidence.GenerateClaudeInstructions(task, window, options.Format)

	// 3. Select/generate evidence template based on task category
	evidenceTemplate := evidence.SelectEvidenceTemplate(task)
	if options.Format == "csv" {
		evidenceTemplate = csvTemplateHead + evidenceTemplate
	}

	// 4. Identify applicable tools (from prompt or config)
	applicableTools := identifyApplicableToolsForAssembly(task, options.Tools)

	return &AssemblyContext{
		Task:                task,
		Window:              window,
		ComprehensivePrompt: promptOutput.Prompt,
		ClaudeInstructions:  claudeInstructions,
		EvidenceTemplate:    evidenceTemplate,
		ApplicableTools:     applicableTools,
		OutputDir:           options.OutputDir,
	}, nil
}

// executePromptAssembler calls the prompt-assembler tool to generate a comprehensive prompt
func executePromptAssembler(task *domain.EvidenceTask, options evidence.BulkGenerationOptions) (*PromptAssemblerOutput, error) {
	// Get prompt-assembler tool from registry
	tool, err := tools.GetTool("prompt-assembler")
	if err != nil {
		return nil, fmt.Errorf("prompt-assembler tool not found: %w", err)
	}

	// Prepare request parameters
	params := map[string]interface{}{
		"task_ref":         task.ReferenceID,
		"context_level":    "comprehensive", // Always comprehensive
		"include_examples": true,
		"output_format":    options.Format,
		"tools":            options.Tools,
		// The copy goes to the data folder.
		"save_to_file": options.OutputDir == "",
	}

	// Execute tool
	ctx := context.Background()
	result, _, err := tool.Execute(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("failed to execute prompt-assembler: %w", err)
	}

	// Parse the JSON result
	var responseData struct {
		Success        bool                   `json:"success"`
		PromptText     string                 `json:"prompt_text"`
		FilePath       string                 `json:"file_path"`
		PromptMetadata map[string]interface{} `json:"prompt_metadata"`
	}

	// Try to parse as JSON first
	if err := parseJSONResult(result, &responseData); err == nil && responseData.Success {
		// Extract prompt from parsed response
		output := &PromptAssemblerOutput{
			Prompt: responseData.PromptText,
			Data: map[string]interface{}{
				"file_path": responseData.FilePath,
				"metadata":  responseData.PromptMetadata,
			},
		}
		return output, nil
	}

	// Fallback: treat the entire result as the prompt text
	output := &PromptAssemblerOutput{
		Prompt: result,
		Data:   make(map[string]interface{}),
	}

	return output, nil
}

// identifyApplicableToolsForAssembly identifies applicable tools for evidence assembly
func identifyApplicableToolsForAssembly(task *domain.EvidenceTask, tools []string) []string {
	// If tools explicitly specified, use those
	if len(tools) > 0 {
		return tools
	}

	// Otherwise, infer from task metadata or description
	applicableTools := []string{}

	// Check task name and description for tool hints
	taskText := strings.ToLower(task.Name + " " + task.Description)

	// Infrastructure tools
	if strings.Contains(taskText, "terraform") || strings.Contains(taskText, "infrastructure") {
		applicableTools = append(applicableTools, "terraform-security-indexer", "terraform-security-analyzer")
	}

	// GitHub tools
	if strings.Contains(taskText, "github") || strings.Contains(taskText, "repository") || strings.Contains(taskText, "code review") {
		applicableTools = append(applicableTools, "github-permissions", "github-security-features", "github-workflow-analyzer")
	}

	// Google Workspace tools
	if strings.Contains(taskText, "google") || strings.Contains(taskText, "workspace") || strings.Contains(taskText, "drive") {
		applicableTools = append(applicableTools, "google-workspace")
	}

	// Documentation tools
	if strings.Contains(taskText, "documentation") || strings.Contains(taskText, "policy") {
		applicableTools = append(applicableTools, "docs-reader")
	}

	return applicableTools
}

// parseJSONResult attempts to parse a JSON string into the provided struct
func parseJSONResult(jsonStr string, target interface{}) error {
	return json.Unmarshal([]byte(jsonStr), target)
}

// saveAssemblyContext persists all assembly materials to disk
func saveAssemblyContext(task *domain.EvidenceTask, window string, ctx *AssemblyContext, dataDir string) (*AssemblyPaths, error) {
	// Determine evidence directory path
	var windowDir string
	var err error
	if ctx.OutputDir != "" {
		windowDir, err = naming.PlainWindowDir(ctx.OutputDir, task.ReferenceID, window)
	} else {
		windowDir, err = requests.EvidenceWindowDir(dataDir, task.ReferenceID, window)
	}
	if err != nil {
		return nil, err
	}
	contextDir := filepath.Join(windowDir, ".context")

	// Create directories (hybrid approach - working files go to root)
	if err := os.MkdirAll(contextDir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create context directory: %w", err)
	}
	// Ensure window root exists for evidence files
	if err := os.MkdirAll(windowDir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create window directory: %w", err)
	}

	assemblyPaths := &AssemblyPaths{
		PromptFile:       filepath.Join(contextDir, "assembly-prompt.md"),
		InstructionsFile: filepath.Join(contextDir, "claude-instructions.md"),
		TemplateFile:     filepath.Join(contextDir, "evidence-template.md"),
		ToolDataDir:      filepath.Join(contextDir, "tool_outputs"),
	}

	if info, err := os.Stat(assemblyPaths.PromptFile); err == nil {
		assemblyPaths.Replaced = info.ModTime()
	}

	// Save assembly prompt
	if err := os.WriteFile(assemblyPaths.PromptFile, []byte(ctx.ComprehensivePrompt), 0600); err != nil {
		return nil, fmt.Errorf("failed to save assembly prompt: %w", err)
	}

	// Save Claude instructions
	if err := os.WriteFile(assemblyPaths.InstructionsFile, []byte(ctx.ClaudeInstructions), 0600); err != nil {
		return nil, fmt.Errorf("failed to save instructions: %w", err)
	}

	// Save evidence template (with variables applied)
	templateContent := evidence.ApplyTemplateVariables(ctx.EvidenceTemplate, task, window)
	if err := os.WriteFile(assemblyPaths.TemplateFile, []byte(templateContent), 0600); err != nil {
		return nil, fmt.Errorf("failed to save template: %w", err)
	}

	// Create tool outputs directory
	if err := os.MkdirAll(assemblyPaths.ToolDataDir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create tool outputs directory: %w", err)
	}

	return assemblyPaths, nil
}

// ============================================================================
// Evidence Review Display Functions
// ============================================================================

func displayReviewHeader(cmd *cobra.Command, task *domain.EvidenceTask, window string) {
	separator := strings.Repeat("=", 67)
	cmd.Println(separator)
	cmd.Printf("Evidence Review: %s (%s)\n", task.ReferenceID, window)
	cmd.Println(task.Name)
	cmd.Println(separator)
	cmd.Println()
}

func displayEvidenceFiles(cmd *cobra.Command, files []models.EvidenceFileRef, err error) {
	cmd.Println("📁 EVIDENCE FILES (Root Directory)")
	cmd.Println(strings.Repeat("─", 67))

	if err != nil || len(files) == 0 {
		cmd.Println("  ⚠️  No evidence files found in root directory")
		cmd.Println("     Run 'grctool evidence generate' first")
		cmd.Println()
		return
	}

	var totalSize int64
	for _, file := range files {
		// Format size
		sizeStr := formatFileSize(file.SizeBytes)

		// Display file
		cmd.Printf("  ✓ %-40s (%8s)\n",
			truncateFileName(file.Filename, 40),
			sizeStr)
		totalSize += file.SizeBytes
	}

	cmd.Printf("\nTotal: %d files (%s)\n\n", len(files), formatFileSize(totalSize))
}

func displayValidationStatus(cmd *cobra.Command, result *models.ValidationResult, err error) {
	cmd.Println("📊 EVALUATION STATUS")
	cmd.Println(strings.Repeat("─", 67))

	if err != nil || result == nil {
		cmd.Println("  ⚠️  No evaluation results found")
		cmd.Println("     Run 'grctool evidence evaluate' for detailed scoring")
		cmd.Println()
		return
	}

	// Overall score and status
	statusIcon := getStatusIcon(result.Status)
	cmd.Printf("Overall Score: %.1f/100 %s %s\n\n",
		result.CompletenessScore,
		statusIcon,
		strings.ToUpper(result.Status))

	// Dimension scores (if available from checks)
	cmd.Println("Dimension Scores:")
	displayDimensionScores(cmd, result)

	// Issues summary
	if len(result.Errors) > 0 || len(result.WarningsList) > 0 {
		cmd.Printf("\nIssues Found: %d errors, %d warnings\n",
			len(result.Errors), len(result.WarningsList))

		// Display errors
		for _, err := range result.Errors {
			cmd.Printf("  ❌ [%s] %s\n", strings.ToUpper(err.Severity), err.Message)
		}

		// Display warnings
		for _, warn := range result.WarningsList {
			cmd.Printf("  ⚠️  [%s] %s\n", strings.ToUpper(warn.Severity), warn.Message)
		}
	} else {
		cmd.Println("\nNo issues found ✓")
	}

	cmd.Println()
}

func displayDimensionScores(cmd *cobra.Command, result *models.ValidationResult) {
	// Parse dimension scores from checks if available
	dimensions := make(map[string]float64)
	dimensionMax := make(map[string]float64)

	// Default dimensions
	dimensionMax["Completeness"] = 30.0
	dimensionMax["Requirements Match"] = 30.0
	dimensionMax["Quality"] = 20.0
	dimensionMax["Control Alignment"] = 20.0

	// Try to extract from checks
	for _, check := range result.Checks {
		// Parse check name for dimension
		checkLower := strings.ToLower(check.Name)
		if strings.Contains(checkLower, "completeness") {
			if check.Status == "passed" {
				dimensions["Completeness"] += 10.0
			}
		} else if strings.Contains(checkLower, "requirement") {
			if check.Status == "passed" {
				dimensions["Requirements Match"] += 10.0
			}
		} else if strings.Contains(checkLower, "quality") || strings.Contains(checkLower, "format") {
			if check.Status == "passed" {
				dimensions["Quality"] += 10.0
			}
		} else if strings.Contains(checkLower, "control") {
			if check.Status == "passed" {
				dimensions["Control Alignment"] += 10.0
			}
		}
	}

	// If no checks, estimate from overall score
	if len(dimensions) == 0 && result.CompletenessScore > 0 {
		// Distribute overall score proportionally
		dimensions["Completeness"] = result.CompletenessScore * 0.30
		dimensions["Requirements Match"] = result.CompletenessScore * 0.30
		dimensions["Quality"] = result.CompletenessScore * 0.20
		dimensions["Control Alignment"] = result.CompletenessScore * 0.20
	}

	// Display dimensions
	for _, dimName := range []string{"Completeness", "Requirements Match", "Quality", "Control Alignment"} {
		score := dimensions[dimName]
		maxScore := dimensionMax[dimName]
		percentage := 0.0
		if maxScore > 0 {
			percentage = (score / maxScore) * 100
		}

		status := getScoreStatus(percentage)
		cmd.Printf("  %-20s %5.1f/%.0f  (%3.0f%%)  %s\n",
			dimName,
			score,
			maxScore,
			percentage,
			status)
	}
}

func displayRequirementsChecklist(cmd *cobra.Command, task *domain.EvidenceTask, hasFiles bool) {
	cmd.Println("📋 REQUIREMENTS CHECKLIST")
	cmd.Println(strings.Repeat("─", 67))
	cmd.Println("This evidence should demonstrate:")

	// Parse requirements from task description and guidance
	requirements := extractRequirements(task)

	if len(requirements) == 0 {
		cmd.Println("  • Compliance with related controls")
		cmd.Println("  • Evidence of implemented security measures")
		if hasFiles {
			cmd.Println("  ✓ Evidence files present")
		} else {
			cmd.Println("  ⚠️  No evidence files found")
		}
	} else {
		for _, req := range requirements {
			cmd.Printf("  • %s\n", req)
		}
		if !hasFiles {
			cmd.Println("  ⚠️  No evidence files found")
		}
	}

	cmd.Println()
}

func displayControlAlignment(cmd *cobra.Command, task *domain.EvidenceTask, storage *storage.Storage) {
	cmd.Println("🎯 CONTROL ALIGNMENT")
	cmd.Println(strings.Repeat("─", 67))

	// A synced task lists control ids; some records embed the controls.
	var lines []string
	seen := map[string]bool{}
	for _, control := range task.RelatedControls {
		seen[control.ID], seen[control.ReferenceID] = true, true
		lines = append(lines, fmt.Sprintf("%s - %s", control.ReferenceID, control.Name))
	}
	for _, controlID := range task.Controls {
		if seen[controlID] {
			continue
		}
		seen[controlID] = true
		if control, err := storage.GetControl(controlID); err == nil {
			lines = append(lines, fmt.Sprintf("%s - %s", control.ReferenceID, control.Name))
		} else {
			lines = append(lines, controlID)
		}
	}
	if len(lines) == 0 {
		cmd.Println("  No controls mapped to this evidence task")
		cmd.Println()
		return
	}

	cmd.Println("Supports controls:")
	for _, line := range lines {
		cmd.Printf("  • %s\n", line)
	}

	cmd.Println()
}

func displaySubmissionRecommendation(cmd *cobra.Command, task *domain.EvidenceTask, window string, hasFiles bool, evaluated bool, result *models.ValidationResult, alreadySubmitted bool, packageCommand string) {
	// packageCommand is set when Tugboat is not, and there is nothing to submit to.
	local := packageCommand != ""
	// Check if ready
	outOfDate := result != nil && result.Status == statusOutOfDate
	isReady := hasFiles && evaluated && result != nil && result.ReadyForSubmission

	if alreadySubmitted && local {
		cmd.Println("📦 STATUS: ALREADY SENT")
		cmd.Println(strings.Repeat("─", 67))
		cmd.Println("Evidence for this window was sent earlier. Files are in .submitted/ folder.")
		cmd.Println()
		cmd.Println("To package it for your auditor, run: " + packageCommand)
		cmd.Println(strings.Repeat("=", 67))
		return
	}

	if alreadySubmitted {
		cmd.Println("📦 STATUS: ALREADY SUBMITTED")
		cmd.Println(strings.Repeat("─", 67))
		cmd.Println("Evidence for this window has already been submitted to Tugboat.")
		cmd.Println("Files are in .submitted/ folder.")
		cmd.Println()
		cmd.Println("To resubmit:")
		cmd.Println("  1. Move files from .submitted/ back to root directory")
		cmd.Println("  2. Run: grctool evidence submit " + task.ReferenceID + " --window " + window)
		cmd.Println(strings.Repeat("=", 67))
		return
	}

	// Nobody has scored these files, so nothing says they are ready.
	if hasFiles && !evaluated {
		cmd.Println("⚠️  RECOMMENDATION: NOT EVALUATED")
		cmd.Println(strings.Repeat("─", 67))
		cmd.Println("This evidence has not been scored against the task.")
		cmd.Println()
		next := fmt.Sprintf("grctool evidence submit %s --window %s", task.ReferenceID, window)
		if local {
			next = packageCommand
		}
		cmd.Println("Next steps:")
		cmd.Printf("  1. Run: grctool evidence evaluate %s --window %s\n", task.ReferenceID, window)
		cmd.Printf("  2. If it passes, run: %s\n", next)
		cmd.Println(strings.Repeat("=", 67))
		return
	}

	switch {
	case isReady && local:
		cmd.Println("✅ RECOMMENDATION: READY TO PACKAGE")
	case isReady:
		cmd.Println("✅ RECOMMENDATION: READY TO SUBMIT")
	case local:
		cmd.Println("⚠️  RECOMMENDATION: NOT READY TO PACKAGE")
	default:
		cmd.Println("⚠️  RECOMMENDATION: NOT READY FOR SUBMISSION")
	}
	cmd.Println(strings.Repeat("─", 67))

	if isReady {
		if local {
			cmd.Println("This evidence is ready to go into a package for your auditor.")
		} else {
			cmd.Println("This evidence is ready for submission to Tugboat Logic.")
		}
		cmd.Println()
		cmd.Println("Reasons:")
		cmd.Println("  ✓ All required files present")
		if result != nil {
			cmd.Printf("  ✓ Meets quality threshold (%.0f/100)\n", result.CompletenessScore)
		}
		cmd.Println("  ✓ Addresses key requirements")
		cmd.Println()
		cmd.Println("Next steps:")
		cmd.Println("  1. Review files one more time if desired")
		if local {
			cmd.Println("  2. Run: " + packageCommand)
		} else {
			cmd.Printf("  2. Run: grctool evidence submit %s --window %s\n", task.ReferenceID, window)
			cmd.Println("  3. Files will be automatically moved to .submitted/ after upload")
		}
	} else {
		if local {
			cmd.Println("This evidence needs additional work before it is packaged.")
		} else {
			cmd.Println("This evidence needs additional work before submission.")
		}
		cmd.Println()
		cmd.Println("Reasons:")
		if !hasFiles {
			cmd.Println("  ❌ No evidence files found")
		}
		if outOfDate {
			cmd.Println("  ❌ The evaluation is out of date")
		} else if evaluated && result != nil && !result.ReadyForSubmission {
			for _, reason := range notPassedReasons(result) {
				cmd.Println("  ❌ " + reason)
			}
		}
		cmd.Println()
		cmd.Println("Next steps:")
		if !hasFiles {
			cmd.Printf("  1. Run: grctool evidence generate %s --window %s\n", task.ReferenceID, window)
		} else {
			if !outOfDate {
				cmd.Println("  1. Address validation errors")
			}
			cmd.Printf("  2. Run: grctool evidence evaluate %s --window %s\n", task.ReferenceID, window)
			if local {
				cmd.Println("  3. Review the evidence again, then run: " + packageCommand)
			} else {
				cmd.Println("  3. Review results and resubmit")
			}
		}
	}

	cmd.Println(strings.Repeat("=", 67))
}

// notPassedReasons says why an evaluation did not pass, by the rules of
// EvaluationResult.DetermineStatus: a critical issue fails it, so does a score
// below the pass mark, and a high-severity issue keeps a passing score from
// passing.
func notPassedReasons(result *models.ValidationResult) []string {
	const passMark = 70.0
	var critical, high []string
	for _, issue := range result.Errors {
		switch models.IssueSeverity(issue.Severity) {
		case models.IssueCritical:
			critical = append(critical, issue.Message)
		case models.IssueHigh:
			high = append(high, issue.Message)
		}
	}
	counted := func(n int, kind string) string {
		if n == 1 {
			return "1 " + kind + " issue"
		}
		return fmt.Sprintf("%d %s issues", n, kind)
	}
	var reasons []string
	if len(critical) > 0 {
		reasons = append(reasons, counted(len(critical), "critical")+", which fails an evaluation at any score: "+strings.Join(critical, "; "))
	}
	switch stops := " it passing: "; {
	case result.CompletenessScore < passMark:
		reasons = append(reasons, fmt.Sprintf("Score %.0f/100 is below the pass mark of %.0f", result.CompletenessScore, passMark))
		if len(high) > 0 {
			reasons = append(reasons, counted(len(high), "high-severity")+": "+strings.Join(high, "; "))
		}
	case len(high) > 0 && len(critical) == 0:
		verb := " stops"
		if len(high) > 1 {
			verb = " stop"
		}
		reasons = append(reasons, fmt.Sprintf("Score %.0f/100 meets the pass mark of %.0f, but %s%s%s%s",
			result.CompletenessScore, passMark, counted(len(high), "high-severity"), verb, stops, strings.Join(high, "; ")))
	}
	if len(reasons) == 0 {
		reasons = append(reasons, fmt.Sprintf("The evaluation did not pass (%.0f/100)", result.CompletenessScore))
	}
	return reasons
}

// Helper functions for formatting

func formatFileSize(bytes int64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	div, exp := int64(unit), 0
	for n := bytes / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(bytes)/float64(div), "KMGTPE"[exp])
}

func getStatusIcon(status string) string {
	switch strings.ToLower(status) {
	case "passed", "pass":
		return "✓"
	case "failed", "fail":
		return "✗"
	case "warning":
		return "⚠️"
	default:
		return "○"
	}
}

func getScoreStatus(percentage float64) string {
	if percentage >= 90 {
		return "✓ pass"
	} else if percentage >= 70 {
		return "✓ pass"
	} else if percentage >= 50 {
		return "⚠ warning"
	}
	return "✗ fail"
}

func truncateFileName(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen-3] + "..."
}

func extractRequirements(task *domain.EvidenceTask) []string {
	requirements := []string{}

	// Parse from description
	desc := strings.ToLower(task.Description + " " + task.Guidance)

	// Common requirement patterns
	if strings.Contains(desc, "access") {
		requirements = append(requirements, "Access control documentation")
	}
	if strings.Contains(desc, "approval") {
		requirements = append(requirements, "Approval workflow evidence")
	}
	if strings.Contains(desc, "configuration") {
		requirements = append(requirements, "System configuration details")
	}
	if strings.Contains(desc, "log") {
		requirements = append(requirements, "Audit log examples")
	}
	if strings.Contains(desc, "policy") {
		requirements = append(requirements, "Policy documentation")
	}
	if strings.Contains(desc, "procedure") {
		requirements = append(requirements, "Procedural documentation")
	}
	if strings.Contains(desc, "training") {
		requirements = append(requirements, "Training records")
	}
	if strings.Contains(desc, "review") {
		requirements = append(requirements, "Review documentation")
	}

	return requirements
}
