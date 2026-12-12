// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/events"
	"github.com/grctool/grctool/internal/naming"
	"github.com/grctool/grctool/internal/registry"
	"github.com/grctool/grctool/internal/storage"
	"github.com/grctool/grctool/internal/tugboat"
	tugboatModels "github.com/grctool/grctool/internal/tugboat/models"
	"github.com/spf13/cobra"
)

// Predefined categories for evidence filtering
var evidenceCategories = map[string][]string{
	"risk":          {"risk", "assessment", "hartford", "insurance", "policy renewal"},
	"access-review": {"access review", "user access", "quarterly review", "ET-0050"},
	"training":      {"training", "awareness", "onboarding"},
	"termination":   {"terminated", "offboarding", "access removal"},
}

var evidenceDownloadCmd = &cobra.Command{
	Use:   "download [task-ref]",
	Short: "Download evidence submissions from Tugboat Logic",
	Long: `Downloads evidence submissions for a specific task or filtered set of tasks.

The task identifier can be:
  - ET reference: ET-0001, ET-0050 (case-insensitive)
  - Tugboat task ID: 327992 (numeric)

Use --category or --search to download evidence for multiple tasks at once.

Examples:
  # Download all evidence for a specific task
  grctool evidence download ET-0050

  # Download evidence for a date range
  grctool evidence download ET-0050 --start-date 2025-07-01 --end-date 2025-09-30

  # List available submissions without downloading
  grctool evidence download ET-0050 --list-only

  # Download all risk assessment evidence
  grctool evidence download --category risk

  # Download all access review evidence
  grctool evidence download --category access-review

  # Search by keyword
  grctool evidence download --search "Hartford"

  # Download for all tasks
  grctool evidence download --all`,
	Args: cobra.MaximumNArgs(1),
	RunE: runEvidenceDownload,
}

func init() {
	evidenceCmd.AddCommand(evidenceDownloadCmd)

	evidenceDownloadCmd.Flags().String("start-date", "", "start of date range (YYYY-MM-DD)")
	evidenceDownloadCmd.Flags().String("end-date", "", "end of date range (YYYY-MM-DD)")
	evidenceDownloadCmd.Flags().String("window", "", "collection window (e.g., 2025-Q3)")
	evidenceDownloadCmd.Flags().Bool("list-only", false, "list submissions without downloading")
	evidenceDownloadCmd.Flags().String("type", "", "filter by attachment type: file, url, or text")
	evidenceDownloadCmd.Flags().String("output", "table", "output format: table, json, quiet")
	evidenceDownloadCmd.Flags().Bool("all", false, "download for all tasks")
	evidenceDownloadCmd.Flags().Bool("force", false, "re-download existing files")
	evidenceDownloadCmd.Flags().String("category", "", "filter by category: risk, access-review, training, termination")
	evidenceDownloadCmd.Flags().String("search", "", "search task names by keyword pattern")

	// Tab completion for task references
	evidenceDownloadCmd.ValidArgsFunction = func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		if len(args) == 0 {
			return completeTaskRefs(cmd, args, toComplete)
		}
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
}

// downloadStats tracks download progress
type downloadStats struct {
	TasksProcessed  int
	Downloaded      int
	Skipped         int
	URLReferences   int
	TextSubmissions int
	Errors          int
	TotalBytes      int64
}

func runEvidenceDownload(cmd *cobra.Command, args []string) error {
	// Get flags
	startDate, _ := cmd.Flags().GetString("start-date")
	endDate, _ := cmd.Flags().GetString("end-date")
	window, _ := cmd.Flags().GetString("window")
	listOnly, _ := cmd.Flags().GetBool("list-only")
	typeFilter, _ := cmd.Flags().GetString("type")
	outputFormat, _ := cmd.Flags().GetString("output")
	downloadAll, _ := cmd.Flags().GetBool("all")
	force, _ := cmd.Flags().GetBool("force")
	category, _ := cmd.Flags().GetString("category")
	search, _ := cmd.Flags().GetString("search")

	// Validate flags
	if typeFilter != "" && typeFilter != "file" && typeFilter != "url" && typeFilter != "text" {
		return fmt.Errorf("invalid type filter: %s (must be 'file', 'url', or 'text')", typeFilter)
	}

	if category != "" {
		if _, ok := evidenceCategories[category]; !ok {
			return fmt.Errorf("invalid category: %s\nValid categories: risk, access-review, training, termination", category)
		}
	}

	// Load config
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}
	if err := cfg.RequireTugboat("evidence download"); err != nil {
		return err
	}

	// Initialize storage
	stor, err := storage.NewStorage(cfg.Storage)
	if err != nil {
		return fmt.Errorf("failed to initialize storage: %w", err)
	}

	// Determine target tasks
	var tasks []domain.EvidenceTask

	if len(args) == 1 {
		// Single task specified
		task, err := stor.GetEvidenceTask(args[0])
		if err != nil {
			return fmt.Errorf("task not found: %w\n\nPossible solutions:\n  • Run: grctool sync\n  • Verify task exists in Tugboat Logic\n  • List tasks: grctool evidence list", err)
		}
		tasks = []domain.EvidenceTask{*task}
	} else if category != "" || search != "" || downloadAll {
		// Multiple tasks - filter by category/search
		allTasks, err := stor.GetAllEvidenceTasks()
		if err != nil {
			return fmt.Errorf("failed to get evidence tasks: %w", err)
		}
		tasks = filterTasks(allTasks, category, search, downloadAll)
		if len(tasks) == 0 {
			if category != "" {
				return fmt.Errorf("no tasks found matching category: %s", category)
			}
			if search != "" {
				return fmt.Errorf("no tasks found matching search: %s", search)
			}
			return fmt.Errorf("no tasks found")
		}
	} else {
		return fmt.Errorf("specify a task reference, --category, --search, or --all")
	}

	// Initialize Tugboat client
	tugboatClient := tugboat.NewClient(&cfg.Tugboat, nil)

	// Load registry for reference IDs
	evidenceRegistry := registry.NewEvidenceTaskRegistry(cfg.Storage.DataDir)
	if err := evidenceRegistry.LoadRegistry(); err != nil {
		return fmt.Errorf("failed to load registry: %w", err)
	}

	ctx := context.Background()
	stats := &downloadStats{}

	// Process each task
	for _, task := range tasks {
		ref, ok := evidenceRegistry.GetReference(task.ID)
		if !ok {
			ref = fmt.Sprintf("TASK-%s", task.ID)
		}

		// Tugboat attachment APIs key on the numeric Tugboat task ID. Domain
		// task IDs are strings (FEAT-004 ID unification); for Tugboat-sourced
		// tasks the string ID is the numeric Tugboat ID.
		taskIDInt, convErr := strconv.Atoi(task.ID)
		if convErr != nil {
			cmd.Printf("  ⚠️  Skipping task with non-numeric ID %q: %v\n", task.ID, convErr)
			stats.Errors++
			continue
		}

		if outputFormat == "table" {
			cmd.Printf("\n📋 %s (%s)\n", task.Name, ref)
		}

		// Query attachments
		var attachments []tugboatModels.EvidenceAttachment
		if window != "" {
			// Convert window (e.g., 2025-Q3) to date range
			start, end := windowToDateRange(window)
			attachments, err = tugboatClient.GetEvidenceAttachmentsByTaskAndWindow(ctx, taskIDInt, start, end)
		} else if startDate != "" || endDate != "" {
			// Use specified date range (default to wide range if one is missing)
			if startDate == "" {
				startDate = "2013-01-01"
			}
			if endDate == "" {
				endDate = "2099-12-31"
			}
			attachments, err = tugboatClient.GetEvidenceAttachmentsByTaskAndWindow(ctx, taskIDInt, startDate, endDate)
		} else {
			// Get all attachments
			attachments, err = tugboatClient.GetEvidenceAttachmentsByTask(ctx, taskIDInt)
		}

		if err != nil {
			cmd.Printf("  ⚠️  Failed to query: %v\n", err)
			stats.Errors++
			continue
		}

		// Filter by type if specified
		if typeFilter != "" {
			attachments = filterAttachmentsByType(attachments, typeFilter)
		}

		if len(attachments) == 0 {
			if listOnly && outputFormat == "json" {
				displaySubmissions(cmd, ref, task.Name, attachments, outputFormat)
			} else if outputFormat == "table" {
				cmd.Println("  No submissions found")
			}
			continue
		}

		stats.TasksProcessed++

		if listOnly {
			// List mode - display submissions without downloading
			displaySubmissions(cmd, ref, task.Name, attachments, outputFormat)
		} else {
			// Download mode
			taskStats := downloadAttachments(ctx, cmd, cfg, tugboatClient, &task, ref, attachments, force, outputFormat)
			stats.Downloaded += taskStats.Downloaded
			stats.Skipped += taskStats.Skipped
			stats.URLReferences += taskStats.URLReferences
			stats.TextSubmissions += taskStats.TextSubmissions
			stats.Errors += taskStats.Errors
			stats.TotalBytes += taskStats.TotalBytes
		}
	}

	// Summary
	if outputFormat == "table" {
		cmd.Println()
		cmd.Println("═══════════════════════════════════════════════════════")
		if listOnly {
			cmd.Printf("Tasks scanned: %d\n", stats.TasksProcessed)
		} else {
			cmd.Printf("Tasks processed: %d\n", stats.TasksProcessed)
			cmd.Printf("Files downloaded: %d (%s)\n", stats.Downloaded, formatDownloadBytes(stats.TotalBytes))
			if stats.Skipped > 0 {
				cmd.Printf("Files skipped (existing): %d\n", stats.Skipped)
			}
			if stats.URLReferences > 0 {
				cmd.Printf("URL content downloaded: %d\n", stats.URLReferences)
			}
			if stats.TextSubmissions > 0 {
				cmd.Printf("Text submissions saved: %d\n", stats.TextSubmissions)
			}
			if stats.Errors > 0 {
				cmd.Printf("Errors: %d\n", stats.Errors)
			}
		}
	}

	if stats.Errors > 0 {
		return fmt.Errorf("evidence download encountered %d error(s)", stats.Errors)
	}
	return nil
}

// filterTasks filters tasks by category, search term, or returns all
func filterTasks(tasks []domain.EvidenceTask, category, search string, all bool) []domain.EvidenceTask {
	if all {
		return tasks
	}

	var filtered []domain.EvidenceTask

	for _, task := range tasks {
		taskNameLower := strings.ToLower(task.Name)
		taskRefLower := strings.ToLower(task.ReferenceID)

		if category != "" {
			keywords := evidenceCategories[category]
			for _, kw := range keywords {
				if strings.Contains(taskNameLower, strings.ToLower(kw)) ||
					strings.Contains(taskRefLower, strings.ToLower(kw)) {
					filtered = append(filtered, task)
					break
				}
			}
		} else if search != "" {
			searchLower := strings.ToLower(search)
			if strings.Contains(taskNameLower, searchLower) ||
				strings.Contains(taskRefLower, searchLower) {
				filtered = append(filtered, task)
			}
		}
	}

	return filtered
}

// filterAttachmentsByType filters attachments by type (file, url, or text)
func filterAttachmentsByType(attachments []tugboatModels.EvidenceAttachment, typeFilter string) []tugboatModels.EvidenceAttachment {
	var filtered []tugboatModels.EvidenceAttachment
	for _, att := range attachments {
		switch typeFilter {
		case "file":
			// File attachments can have type="file" or type="automated"
			if att.Attachment != nil {
				filtered = append(filtered, att)
			}
		case "url":
			if att.Type == "url" && att.URL != "" {
				filtered = append(filtered, att)
			}
		case "text":
			// Text-only submissions: no file attachment and no URL, but has notes
			hasFile := att.Attachment != nil
			hasURL := att.Type == "url" && att.URL != ""
			if !hasFile && !hasURL && att.Notes != "" {
				filtered = append(filtered, att)
			}
		}
	}
	return filtered
}

// windowToDateRange converts a window like "2025-Q3" to start and end dates
func windowToDateRange(window string) (string, string) {
	// Parse window format: YYYY-Qn
	re := regexp.MustCompile(`^(\d{4})-Q([1-4])$`)
	matches := re.FindStringSubmatch(window)
	if len(matches) != 3 {
		// Default to wide range if parsing fails
		return "2013-01-01", "2099-12-31"
	}

	year := matches[1]
	quarter, _ := strconv.Atoi(matches[2])

	var startMonth, endMonth int
	switch quarter {
	case 1:
		startMonth, endMonth = 1, 3
	case 2:
		startMonth, endMonth = 4, 6
	case 3:
		startMonth, endMonth = 7, 9
	case 4:
		startMonth, endMonth = 10, 12
	}

	startDate := fmt.Sprintf("%s-%02d-01", year, startMonth)
	// Get last day of end month
	endYear, _ := strconv.Atoi(year)
	lastDay := time.Date(endYear, time.Month(endMonth+1), 0, 0, 0, 0, 0, time.UTC).Day()
	endDate := fmt.Sprintf("%s-%02d-%02d", year, endMonth, lastDay)

	return startDate, endDate
}

// submissionRow is the common per-submission row model shared by the table and JSON
// list renderers, so both stay in sync with the same attachment classification.
type submissionRow struct {
	ID          int    `json:"id"`
	Type        string `json:"type"`
	Collected   string `json:"collected"`
	Description string `json:"description"`
	Size        string `json:"size"`
}

// submissionTotals aggregates row counts by type.
type submissionTotals struct {
	Submissions int `json:"submissions"`
	Files       int `json:"files"`
	URLs        int `json:"urls"`
	Text        int `json:"text"`
}

// submissionsListDocument is the top-level JSON document emitted for
// `evidence download --list-only --output json`, one per task.
type submissionsListDocument struct {
	TaskRef     string           `json:"task_ref"`
	TaskName    string           `json:"task_name"`
	Submissions []submissionRow  `json:"submissions"`
	Totals      submissionTotals `json:"totals"`
}

// buildSubmissionRows classifies attachments into row models, matching the
// same file/url/text precedence used when downloading.
func buildSubmissionRows(attachments []tugboatModels.EvidenceAttachment) ([]submissionRow, submissionTotals) {
	rows := make([]submissionRow, 0, len(attachments))
	var totals submissionTotals

	for _, att := range attachments {
		switch {
		case att.Attachment != nil:
			// File attachment (type can be "file", "automated", or other)
			totals.Files++
			filename := att.Attachment.OriginalFilename
			if filename == "" {
				filename = "unknown"
			}
			rows = append(rows, submissionRow{ID: att.ID, Type: "file", Collected: att.Collected, Description: filename, Size: "-"})
		case att.Type == "url" && att.URL != "":
			totals.URLs++
			rows = append(rows, submissionRow{ID: att.ID, Type: "url", Collected: att.Collected, Description: att.URL, Size: "-"})
		case att.Notes != "":
			totals.Text++
			notes := strings.ReplaceAll(att.Notes, "\n", " ")
			notes = strings.ReplaceAll(notes, "\r", " ")
			rows = append(rows, submissionRow{ID: att.ID, Type: "text", Collected: att.Collected, Description: notes, Size: "-"})
		}
	}

	totals.Submissions = len(attachments)
	return rows, totals
}

// displaySubmissions shows a list of submissions, either as a human-readable
// table or as a parseable JSON document (grouped by task) for scripting.
func displaySubmissions(cmd *cobra.Command, taskRef, taskName string, attachments []tugboatModels.EvidenceAttachment, format string) {
	rows, totals := buildSubmissionRows(attachments)

	if format == "json" {
		doc := submissionsListDocument{
			TaskRef:     taskRef,
			TaskName:    taskName,
			Submissions: rows,
			Totals:      totals,
		}
		data, err := json.MarshalIndent(&doc, "", "  ")
		if err != nil {
			return
		}
		fmt.Fprintln(cmd.OutOrStdout(), string(data))
		return
	}

	if format != "table" {
		return
	}

	cmd.Printf("\n  %-8s %-6s %-12s %-40s %s\n", "ID", "Type", "Collected", "Filename/Description", "Size")
	cmd.Printf("  %-8s %-6s %-12s %-40s %s\n", "--------", "------", "------------", "----------------------------------------", "--------")

	for _, row := range rows {
		desc := row.Description
		if len(desc) > 40 {
			desc = desc[:37] + "..."
		}
		cmd.Printf("  %-8d %-6s %-12s %-40s %s\n", row.ID, row.Type, row.Collected, desc, row.Size)
	}

	cmd.Printf("\n  Total: %d submissions (%d files, %d URLs, %d text)\n", totals.Submissions, totals.Files, totals.URLs, totals.Text)
}

// downloadAttachments downloads all attachments for a task
func downloadAttachments(ctx context.Context, cmd *cobra.Command, cfg *config.Config, client *tugboat.Client, task *domain.EvidenceTask, ref string, attachments []tugboatModels.EvidenceAttachment, force bool, format string) *downloadStats {
	stats := &downloadStats{}

	// Group attachments by window
	windowMap := make(map[string][]tugboatModels.EvidenceAttachment)
	for _, att := range attachments {
		window := getWindowFromDate(att.Collected)
		windowMap[window] = append(windowMap[window], att)
	}

	for window, windowAttachments := range windowMap {
		// Create directory
		windowDir, err := naming.EvidenceWindowDir(filepath.Join(cfg.Storage.DataDir, "evidence"), ref, window)
		if err != nil {
			cmd.Printf("  ⚠️  Failed to locate directory: %v\n", err)
			stats.Errors++
			continue
		}
		evidenceDir := filepath.Join(windowDir, naming.SubfolderArchive)
		if err := os.MkdirAll(evidenceDir, 0700); err != nil {
			cmd.Printf("  ⚠️  Failed to create directory: %v\n", err)
			stats.Errors++
			continue
		}

		if format != "quiet" {
			cmd.Printf("  📁 %s (%d items)\n", window, len(windowAttachments))
		}

		for i, att := range windowAttachments {
			if att.Attachment != nil {
				// File attachment (type can be "file", "automated", or other)
				filename := att.Attachment.OriginalFilename
				if filename == "" {
					filename = fmt.Sprintf("attachment_%d", att.ID)
				}
				destPath := filepath.Join(evidenceDir, filename)
				provenancePath := destPath + provenanceSidecarSuffix

				// Check if file exists
				if !force {
					if _, err := os.Stat(destPath); err == nil {
						writeAttachmentProvenanceIfMissing(&att, provenancePath)
						if format != "quiet" {
							cmd.Printf("     [%d/%d] %s (skipped - exists)\n", i+1, len(windowAttachments), filename)
						}
						stats.Skipped++
						continue
					}
				}

				// Download
				if format != "quiet" {
					cmd.Printf("     [%d/%d] %s", i+1, len(windowAttachments), filename)
				}

				if err := client.DownloadAttachment(ctx, att.ID, destPath); err != nil {
					if format != "quiet" {
						cmd.Printf(" ❌ %v\n", err)
					}
					stats.Errors++
					continue
				}

				// Get file size
				if info, err := os.Stat(destPath); err == nil {
					stats.TotalBytes += info.Size()
					if format != "quiet" {
						cmd.Printf(" ✓ %s\n", formatDownloadBytes(info.Size()))
					}
				} else if format != "quiet" {
					cmd.Println(" ✓")
				}

				if data, err := buildAttachmentProvenance(&att); err == nil {
					_ = os.WriteFile(provenancePath, data, 0600)
				}

				stats.Downloaded++

			} else if att.Type == "url" && att.URL != "" {
				// Download content from URL
				fallbackName := fmt.Sprintf("url_%d", att.ID)

				if format != "quiet" {
					cmd.Printf("     [%d/%d] %s", i+1, len(windowAttachments), att.URL)
				}

				result, err := client.DownloadFromURL(ctx, att.URL, evidenceDir, fallbackName)
				if err != nil {
					if format != "quiet" {
						cmd.Printf(" ❌ %v\n", err)
					}
					// Fall back to saving URL reference file
					refFilename := fmt.Sprintf("url_reference_%d.txt", att.ID)
					refPath := filepath.Join(evidenceDir, refFilename)
					urlContent := fmt.Sprintf("URL: %s\nNotes: %s\nCollected: %s\nDownload Error: %v\n", att.URL, att.Notes, att.Collected, err)
					if writeErr := os.WriteFile(refPath, []byte(urlContent), 0600); writeErr == nil {
						stats.URLReferences++
					} else {
						stats.Errors++
					}
					continue
				}

				stats.TotalBytes += result.BytesWritten
				if format != "quiet" {
					cmd.Printf(" → %s ✓ %s\n", result.Filename, formatDownloadBytes(result.BytesWritten))
				}
				stats.URLReferences++
			} else if att.Notes != "" {
				// Text-only submission - save notes as markdown
				filename := fmt.Sprintf("submission_%d.md", att.ID)
				destPath := filepath.Join(evidenceDir, filename)

				// Check if file exists
				if !force {
					if _, err := os.Stat(destPath); err == nil {
						if format != "quiet" {
							cmd.Printf("     [%d/%d] %s (skipped - exists)\n", i+1, len(windowAttachments), filename)
						}
						stats.Skipped++
						continue
					}
				}

				if format != "quiet" {
					cmd.Printf("     [%d/%d] %s", i+1, len(windowAttachments), filename)
				}

				content := buildSubmissionMarkdown(&att)
				if err := os.WriteFile(destPath, []byte(content), 0600); err != nil {
					if format != "quiet" {
						cmd.Printf(" (error: %v)\n", err)
					}
					stats.Errors++
					continue
				}

				if format != "quiet" {
					cmd.Println(" (text)")
				}
				stats.TextSubmissions++
			}
		}
	}

	if stats.Downloaded+stats.URLReferences > 0 {
		events.Raise(events.PostGenerate)
	}
	return stats
}

// getWindowFromDate converts a date string (YYYY-MM-DD) to a window identifier (YYYY-Qn)
func getWindowFromDate(dateStr string) string {
	t, err := time.Parse("2006-01-02", dateStr)
	if err != nil {
		t = time.Now()
	}

	year := t.Year()
	month := t.Month()

	var quarter int
	switch {
	case month >= 1 && month <= 3:
		quarter = 1
	case month >= 4 && month <= 6:
		quarter = 2
	case month >= 7 && month <= 9:
		quarter = 3
	default:
		quarter = 4
	}

	return fmt.Sprintf("%d-Q%d", year, quarter)
}

// provenanceSidecarSuffix is appended to a downloaded file's name to derive its provenance sidecar path.
const provenanceSidecarSuffix = ".provenance.json"

// attachmentProvenance records the origin of a downloaded file attachment for audit purposes.
type attachmentProvenance struct {
	SubmissionID     int    `json:"submission_id"`
	Submitter        string `json:"submitter,omitempty"`
	Collected        string `json:"collected,omitempty"`
	SubmittedOn      string `json:"submitted_on,omitempty"`
	OriginalFilename string `json:"original_filename,omitempty"`
}

// buildAttachmentProvenance builds the provenance sidecar contents for a downloaded file attachment.
func buildAttachmentProvenance(att *tugboatModels.EvidenceAttachment) ([]byte, error) {
	prov := attachmentProvenance{
		SubmissionID: att.ID,
		Collected:    att.Collected,
		SubmittedOn:  att.Created,
	}
	if att.Owner != nil {
		prov.Submitter = att.Owner.DisplayName
	}
	if att.Attachment != nil {
		prov.OriginalFilename = att.Attachment.OriginalFilename
	}
	return json.MarshalIndent(&prov, "", "  ")
}

// writeAttachmentProvenanceIfMissing backfills a provenance sidecar for a previously downloaded
// file attachment that predates provenance tracking, without touching the downloaded file itself.
func writeAttachmentProvenanceIfMissing(att *tugboatModels.EvidenceAttachment, provenancePath string) {
	if _, err := os.Stat(provenancePath); err == nil {
		return
	}
	data, err := buildAttachmentProvenance(att)
	if err != nil {
		return
	}
	_ = os.WriteFile(provenancePath, data, 0600)
}

// formatDownloadBytes formats bytes into human-readable format
func formatDownloadBytes(bytes int64) string {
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

// buildSubmissionMarkdown creates a markdown file for a text-only submission
func buildSubmissionMarkdown(att *tugboatModels.EvidenceAttachment) string {
	var sb strings.Builder

	sb.WriteString("# Evidence Submission\n\n")

	// Submitter info
	if att.Owner != nil {
		sb.WriteString(fmt.Sprintf("**Submitted by:** %s\n", att.Owner.DisplayName))
	}

	// Dates
	if att.Created != "" {
		// Parse and format the created date
		if t, err := time.Parse(time.RFC3339, att.Created); err == nil {
			sb.WriteString(fmt.Sprintf("**Submitted on:** %s\n", t.Format("2006-01-02")))
		} else {
			sb.WriteString(fmt.Sprintf("**Submitted on:** %s\n", att.Created))
		}
	}
	if att.Collected != "" {
		sb.WriteString(fmt.Sprintf("**Collected:** %s\n", att.Collected))
	}

	// Integration info if present
	if att.IntegrationType != "" {
		sb.WriteString(fmt.Sprintf("**Source:** %s", att.IntegrationType))
		if att.IntegrationSubtype != "" {
			sb.WriteString(fmt.Sprintf(" (%s)", att.IntegrationSubtype))
		}
		sb.WriteString("\n")
	}

	sb.WriteString("\n---\n\n")

	// Notes content
	sb.WriteString("## Notes\n\n")
	if att.Notes != "" {
		sb.WriteString(att.Notes)
	} else {
		sb.WriteString("*No notes provided*")
	}
	sb.WriteString("\n\n")

	// URL if present
	if att.URL != "" {
		sb.WriteString("---\n\n")
		sb.WriteString(fmt.Sprintf("**URL:** %s\n\n", att.URL))
	}

	sb.WriteString("---\n\n")
	sb.WriteString(fmt.Sprintf("*Submission ID: %d*\n", att.ID))

	return sb.String()
}

// isTextOnlySubmission checks if a submission has no downloadable file or URL but has content
func isTextOnlySubmission(att *tugboatModels.EvidenceAttachment) bool {
	hasFile := att.Type == "file" && att.Attachment != nil
	hasURL := att.Type == "url" && att.URL != ""
	hasContent := att.Notes != ""

	return !hasFile && !hasURL && hasContent
}
