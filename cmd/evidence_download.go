// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/events"
	"github.com/grctool/grctool/internal/interfaces"
	"github.com/grctool/grctool/internal/models"
	"github.com/grctool/grctool/internal/naming"
	"github.com/grctool/grctool/internal/providers"
	"github.com/grctool/grctool/internal/registry"
	"github.com/grctool/grctool/internal/requests"
	"github.com/grctool/grctool/internal/storage"
	"github.com/grctool/grctool/internal/tugboat"
	tugboatModels "github.com/grctool/grctool/internal/tugboat/models"
	"github.com/spf13/cobra"
	"golang.org/x/text/unicode/norm"
)

// Predefined categories for evidence filtering
var evidenceCategories = map[string][]string{
	"risk":          {"risk", "assessment", "hartford", "insurance", "policy renewal"},
	"access-review": {"access review", "user access", "quarterly review", "ET-0050"},
	"training":      {"training", "awareness", "onboarding"},
	"termination":   {"terminated", "offboarding", "access removal"},
}

func resolveEvidenceDownloadSubmitter(reg interfaces.ProviderRegistry, requested string) (interfaces.EvidenceSubmitter, string, error) {
	if requested != "" {
		provider, err := reg.Get(requested)
		if err != nil {
			return nil, "", fmt.Errorf("provider %q is not configured; configure it under providers.providers in .grctool.yaml", requested)
		}
		if !provider.Capabilities().SupportsEvidenceTasks {
			return nil, "", fmt.Errorf("provider %q cannot retrieve evidence: it does not support evidence tasks", requested)
		}
		submitter, ok := provider.(interfaces.EvidenceSubmitter)
		if !ok {
			return nil, "", fmt.Errorf("provider %q cannot retrieve evidence: it does not implement evidence retrieval", requested)
		}
		return submitter, requested, nil
	}
	var matches []string
	var unsupported []string
	for _, name := range reg.List() {
		provider, err := reg.Get(name)
		if err != nil {
			continue
		}
		if !provider.Capabilities().SupportsEvidenceTasks {
			continue
		}
		if submitter, ok := provider.(interfaces.EvidenceSubmitter); ok && submitter != nil {
			matches = append(matches, name)
		} else {
			unsupported = append(unsupported, name)
		}
	}
	sort.Strings(matches)
	if len(matches) == 1 {
		provider, _ := reg.Get(matches[0])
		submitter := provider.(interfaces.EvidenceSubmitter)
		return submitter, matches[0], nil
	}
	if len(matches) > 1 {
		return nil, "", fmt.Errorf("multiple providers can retrieve evidence (%s); select one with --provider", strings.Join(matches, ", "))
	}
	if len(unsupported) > 0 {
		return nil, "", fmt.Errorf("configured provider(s) %s cannot retrieve evidence; configure a provider that implements evidence retrieval", strings.Join(unsupported, ", "))
	}
	return nil, "", fmt.Errorf("no configured provider can retrieve evidence; configure one under providers.providers in .grctool.yaml")
}

func noConfiguredEvidenceProviders(reg interfaces.ProviderRegistry) bool {
	return reg == nil || len(reg.List()) == 0
}

func filterAttachmentsByDateRange(attachments []interfaces.Attachment, window, startDate, endDate string) []interfaces.Attachment {
	if window != "" {
		startDate, endDate, _ = windowToDateRange(window)
	}
	var result []interfaces.Attachment
	for _, attachment := range attachments {
		date := collectedDay(attachment.CollectedDate)
		if startDate != "" && date < startDate {
			continue
		}
		if endDate != "" && date > endDate {
			continue
		}
		result = append(result, attachment)
	}
	return result
}

// collectedDay is the calendar day of a provider's collected date, which may
// carry a time. The bounds it is compared with are days.
func collectedDay(date string) string {
	date = strings.TrimSpace(date)
	if len(date) > 10 && strings.ContainsRune("Tt ", rune(date[10])) {
		return date[:10]
	}
	return date
}

// dayAfter is the next calendar day. Without one, or past the last year that has
// four digits, the bound stays as it is.
func dayAfter(date string) string {
	day, err := time.Parse(time.DateOnly, date)
	if err != nil || day.AddDate(0, 0, 1).Year() > 9999 {
		return date
	}
	return day.AddDate(0, 0, 1).Format(time.DateOnly)
}

func attachmentForDisplay(att interfaces.Attachment) tugboatModels.EvidenceAttachment {
	id, _ := strconv.Atoi(att.ID)
	model := tugboatModels.EvidenceAttachment{ID: id, Type: att.Type, URL: att.URL, Created: att.SubmittedAt, Collected: att.CollectedDate, Notes: att.Notes, IntegrationType: att.IntegrationType, IntegrationSubtype: att.IntegrationSubtype, Deleted: att.Deleted}
	if evidenceAttachmentKind(att) == "file" {
		model.Attachment = &tugboatModels.AttachmentFile{OriginalFilename: att.Filename, MimeType: att.MimeType}
	}
	if att.HasOwner || att.Owner != "" {
		model.Owner = &tugboatModels.OrganizationMember{DisplayName: att.Owner}
	}
	return model
}

var evidenceDownloadCmd = &cobra.Command{
	Use:   "download [task-ref]",
	Short: "Download evidence submissions from a configured provider",
	Long: `Downloads evidence submissions for a specific task or filtered set of tasks from a configured provider.

The task identifier can be a local ET reference or a provider-native task ID.
Use --provider when more than one configured provider can retrieve evidence.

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

var evidenceVerifyDownloadsCmd = &cobra.Command{
	Use: "verify-downloads [task-ref]", Short: "Verify checksums for retrieved evidence",
	Args: cobra.MaximumNArgs(1), RunE: runEvidenceVerifyDownloads,
}

func init() {
	evidenceCmd.AddCommand(evidenceDownloadCmd)
	evidenceCmd.AddCommand(evidenceVerifyDownloadsCmd)

	evidenceDownloadCmd.Flags().String("start-date", "", "start of date range (YYYY-MM-DD)")
	evidenceDownloadCmd.Flags().String("end-date", "", "end of date range (YYYY-MM-DD)")
	evidenceDownloadCmd.Flags().String("window", "", "collection window (e.g., 2025-Q3)")
	evidenceDownloadCmd.Flags().Bool("list-only", false, "list submissions without downloading")
	evidenceDownloadCmd.Flags().String("type", "", "filter by attachment type: file, url, or text")
	evidenceDownloadCmd.Flags().String("output", "table", "output format: table, json, quiet; json needs --list-only to print a document")
	evidenceDownloadCmd.Flags().Bool("all", false, "download for all tasks")
	evidenceDownloadCmd.Flags().Bool("force", false, "retrieve again and replace existing files, URL documents, and text")
	evidenceDownloadCmd.Flags().String("category", "", "filter by evidence category from the configuration (or a built-in category)")
	evidenceDownloadCmd.Flags().String("search", "", "search task names by keyword pattern")
	evidenceDownloadCmd.Flags().String("provider", "", "provider to retrieve evidence from")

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
	Withdrawn       int // marked deleted at the provider; not retrieved
	TotalBytes      int64
}

func runEvidenceDownload(cmd *cobra.Command, args []string) error {
	// Get flags
	startDate, _ := cmd.Flags().GetString("start-date")
	endDate, _ := cmd.Flags().GetString("end-date")
	window, _ := cmd.Flags().GetString("window")
	if err := validateEvidenceWindow(window); err != nil {
		return err
	}
	for label, value := range map[string]string{"--start-date": startDate, "--end-date": endDate} {
		if value != "" {
			if _, err := time.Parse("2006-01-02", value); err != nil {
				return fmt.Errorf("invalid %s %q: expected YYYY-MM-DD", label, value)
			}
		}
	}
	listOnly, _ := cmd.Flags().GetBool("list-only")
	typeFilter, _ := cmd.Flags().GetString("type")
	outputFormat, _ := cmd.Flags().GetString("output")
	downloadAll, _ := cmd.Flags().GetBool("all")
	force, _ := cmd.Flags().GetBool("force")
	category, _ := cmd.Flags().GetString("category")
	search, _ := cmd.Flags().GetString("search")
	providerFlag, _ := cmd.Flags().GetString("provider")
	if err := validateEvidenceDownloadSelector(args, category, search, downloadAll); err != nil {
		return err
	}

	// Validate flags
	if typeFilter != "" && typeFilter != "file" && typeFilter != "url" && typeFilter != "text" {
		return fmt.Errorf("invalid type filter: %s (must be 'file', 'url', or 'text')", typeFilter)
	}

	// Load config
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}
	categories := configuredEvidenceCategories(cfg.Evidence.DownloadCategories)
	if category != "" {
		if validateErr := validateEvidenceDownloadCategory(category, categories); validateErr != nil {
			return validateErr
		}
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
		task, getErr := stor.GetEvidenceTask(args[0])
		if getErr != nil {
			if noConfiguredEvidenceProviders(providers.GlobalRegistry()) && providerFlag == "" {
				return fmt.Errorf("no provider registry is initialized; configure one under providers.providers in .grctool.yaml")
			}
			return fmt.Errorf("task not found: %w\n\nPossible solutions:\n  • Run: grctool sync\n  • Verify task exists on the configured provider\n  • List tasks: grctool evidence list", getErr)
		}
		tasks = []domain.EvidenceTask{*task}
	} else if category != "" || search != "" || downloadAll {
		// Multiple tasks - filter by category/search
		allTasks, tasksErr := stor.GetAllEvidenceTasks()
		if tasksErr != nil {
			return fmt.Errorf("failed to get evidence tasks: %w", tasksErr)
		}
		tasks = filterTasksUsingCategories(allTasks, category, search, downloadAll, categories)
		if len(tasks) == 0 {
			return taskSelectionError(category, search)
		}
	} else {
		return fmt.Errorf("specify a task reference, --category, --search, or --all")
	}
	if providerFlag == "" && allTasksLackProviderID(tasks) {
		for _, task := range tasks {
			displayNothingLinked(cmd, task.ReferenceID, task.Name, listOnly, outputFormat,
				fmt.Sprintf("Task %s has no provider ID; nothing to download.", task.ReferenceID))
		}
		return nil
	}

	providerRegistry := providers.GlobalRegistry()
	if providerRegistry == nil {
		return fmt.Errorf("no provider registry is initialized; configure one under providers.providers in .grctool.yaml")
	}
	submitter, providerName, err := resolveEvidenceDownloadSubmitter(providerRegistry, providerFlag)
	if err != nil {
		return err
	}

	// Load registry for reference IDs
	evidenceRegistry := registry.NewEvidenceTaskRegistry(cfg.Storage.DataDir)
	if err := evidenceRegistry.LoadRegistry(); err != nil {
		return fmt.Errorf("failed to load registry: %w", err)
	}

	ctx := cmd.Context()
	stats := &downloadStats{}

	from, through := startDate, endDate
	if window != "" {
		from, through, _ = windowToDateRange(window)
	}
	// A provider that compares times would leave out most of the last day, so
	// one day more is asked for. filterAttachmentsByDateRange keeps whole days.
	listOptions := interfaces.ListOptions{CollectedFrom: from, CollectedThrough: dayAfter(through)}
	// With one task named, --window also places the submissions that carry no
	// readable date.
	placeIn := ""
	if len(args) == 1 && !listOnly {
		placeIn = window
	}
	// Process each task
	for _, task := range tasks {
		ref := task.ReferenceID
		if ref == "" {
			ref, _ = evidenceRegistry.GetReference(task.ID)
		}
		if ref == "" {
			ref = fmt.Sprintf("TASK-%s", task.ID)
		}

		providerTaskID := providerEvidenceTaskID(task, providerName)
		if providerTaskID == "" {
			displayNothingLinked(cmd, ref, task.Name, listOnly, outputFormat,
				fmt.Sprintf("  No %s task ID is linked for %s; nothing to download", providerName, ref))
			continue
		}

		if outputFormat == "table" {
			cmd.Printf("\n📋 %s (%s)\n", task.Name, ref)
		}

		// A task whose folder cannot be told gets nothing written.
		if !listOnly {
			if err := stor.CheckTaskFolders(ref, ""); err != nil {
				cmd.PrintErrf("  %v\n", err)
				stats.Errors++
				continue
			}
		}

		// Query attachments
		attachments, _, err := submitter.ListAttachments(ctx, providerTaskID, listOptions)

		if err != nil {
			cmd.PrintErrf("  ⚠️  Failed to query: %v\n", err)
			stats.Errors++
			if !errors.Is(err, interfaces.ErrListIncomplete) {
				continue
			}
		}
		attachments = filterAttachmentsByDateRange(attachments, window, startDate, endDate)
		if placeIn != "" {
			// A period query cannot be relied on to return them, so ask again
			// without one.
			all, _, err := submitter.ListAttachments(ctx, providerTaskID, interfaces.ListOptions{})
			if err != nil {
				cmd.PrintErrf("  ⚠️  Failed to query: %v\n", err)
				stats.Errors++
				if !errors.Is(err, interfaces.ErrListIncomplete) {
					continue
				}
			}
			for _, attachment := range all {
				listed := slices.ContainsFunc(attachments, func(a interfaces.Attachment) bool { return a.ID == attachment.ID })
				if _, dated := getWindowFromDate(attachment.CollectedDate); !dated && !listed {
					attachments = append(attachments, attachment)
				}
			}
		}
		selected := attachments[:0]
		for _, attachment := range attachments {
			if typeFilter == "" || evidenceAttachmentKind(attachment) == typeFilter {
				selected = append(selected, attachment)
			}
		}

		if len(selected) == 0 {
			if listOnly && outputFormat == "json" {
				displaySubmissions(cmd, ref, task.Name, nil, outputFormat)
			} else if outputFormat == "table" {
				cmd.Println("  No submissions found")
			}
			continue
		}

		stats.TasksProcessed++

		if listOnly {
			rows := make([]tugboatModels.EvidenceAttachment, 0, len(selected))
			for _, attachment := range selected {
				rows = append(rows, attachmentForDisplay(attachment))
			}
			displaySubmissions(cmd, ref, task.Name, rows, outputFormat)
		} else {
			// Download mode
			taskStats := downloadAttachmentsWithSubmitter(ctx, cmd, cfg, stor, submitter, providerName, &task, ref, selected, placeIn, force, outputFormat)
			stats.Downloaded += taskStats.Downloaded
			stats.Skipped += taskStats.Skipped
			stats.URLReferences += taskStats.URLReferences
			stats.TextSubmissions += taskStats.TextSubmissions
			stats.Errors += taskStats.Errors
			stats.Withdrawn += taskStats.Withdrawn
			stats.TotalBytes += taskStats.TotalBytes
		}
	}

	displayDownloadSummary(cmd, stats, listOnly, outputFormat)

	if stats.Errors > 0 {
		return fmt.Errorf("evidence download encountered %d error(s)", stats.Errors)
	}
	return nil
}

// displayNothingLinked reports a task the provider does not know, in the format
// the user asked for. A JSON list is the same document as any empty one.
func displayNothingLinked(cmd *cobra.Command, ref, name string, listOnly bool, format, message string) {
	switch format {
	case "quiet":
	case "json":
		cmd.PrintErrln(message)
		if listOnly {
			displaySubmissions(cmd, ref, name, nil, format)
		}
	default:
		cmd.Println(message)
	}
}

func displayDownloadSummary(cmd *cobra.Command, stats *downloadStats, listOnly bool, format string) {
	if format != "table" {
		return
	}
	cmd.Println()
	cmd.Println("═══════════════════════════════════════════════════════")
	if listOnly {
		cmd.Printf("Tasks scanned: %d\n", stats.TasksProcessed)
		return
	}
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
	if stats.Withdrawn > 0 {
		cmd.Printf("Withdrawn at the provider (not retrieved): %d\n", stats.Withdrawn)
	}
	if stats.Errors > 0 {
		cmd.Printf("Errors: %d\n", stats.Errors)
	}
}

func validateEvidenceDownloadSelector(args []string, category, search string, all bool) error {
	if len(args) == 0 && category == "" && search == "" && !all {
		return fmt.Errorf("specify a task reference, --category, --search, or --all")
	}
	if len(args) > 0 && (category != "" || search != "" || all) {
		return fmt.Errorf("use either a task reference or a bulk selector (--category, --search, --all)")
	}
	return nil
}

func validateEvidenceDownloadCategory(category string, categories map[string][]string) error {
	if category == "" {
		return nil
	}
	if _, ok := categories[category]; !ok {
		return fmt.Errorf("invalid category: %s\nValid categories: %s", category, strings.Join(sortedCategoryNames(categories), ", "))
	}
	return nil
}

func taskSelectionError(category, search string) error {
	if category != "" {
		return fmt.Errorf("no tasks found matching category: %s", category)
	}
	if search != "" {
		return fmt.Errorf("no tasks found matching search: %s", search)
	}
	return fmt.Errorf("no tasks found")
}

func allTasksLackProviderID(tasks []domain.EvidenceTask) bool {
	for _, task := range tasks {
		if hasExternalID(task.ExternalIDs) || providerEvidenceTaskID(task, "tugboat") != "" {
			return false
		}
	}
	return len(tasks) > 0
}

func providerEvidenceTaskID(task domain.EvidenceTask, providerName string) string {
	return storage.ProviderTaskID(task, providerName)
}

func validateEvidenceWindow(window string) error {
	if window != "" && !requests.ValidWindow(window) {
		return fmt.Errorf("invalid --window %q (valid forms: YYYY-Qn, YYYY-MM, YYYY-Hn, or YYYY)", window)
	}
	return nil
}

func filterTasksUsingCategories(tasks []domain.EvidenceTask, category, search string, all bool, categories map[string][]string) []domain.EvidenceTask {
	if all {
		return tasks
	}

	var filtered []domain.EvidenceTask

	for _, task := range tasks {
		taskNameLower := strings.ToLower(task.Name)
		taskRefLower := strings.ToLower(task.ReferenceID)

		if category != "" {
			keywords := categories[category]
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

func configuredEvidenceCategories(configured map[string][]string) map[string][]string {
	result := make(map[string][]string, len(evidenceCategories)+len(configured))
	for name, keywords := range evidenceCategories {
		result[name] = append([]string(nil), keywords...)
	}
	for name, keywords := range configured {
		result[name] = append([]string(nil), keywords...)
	}
	return result
}

func sortedCategoryNames(categories map[string][]string) []string {
	names := make([]string, 0, len(categories))
	for name := range categories {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// windowToDateRange converts a window like "2025-Q3" to start and end dates
func windowToDateRange(window string) (string, string, error) {
	start, end, ok := requests.WindowDates(window)
	if !ok {
		return "", "", fmt.Errorf("invalid evidence window %q", window)
	}
	return start.Format("2006-01-02"), end.Format("2006-01-02"), nil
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

func evidenceAttachmentKind(att interfaces.Attachment) string {
	switch {
	case att.HasFile, att.Filename != "", att.Type == "automated", att.Type == "file" && att.Notes == "":
		return "file"
	case att.Type == "url" && att.URL != "":
		return "url"
	case att.Notes != "":
		return "text"
	default:
		return ""
	}
}

func downloadAttachmentsWithSubmitter(ctx context.Context, cmd *cobra.Command, cfg *config.Config, stor *storage.Storage, submitter interfaces.EvidenceSubmitter, providerName string, task *domain.EvidenceTask, ref string, attachments []interfaces.Attachment, placeIn string, force bool, format string) *downloadStats {
	stats := &downloadStats{}
	windows := make(map[string][]interfaces.Attachment)
	for _, att := range attachments {
		if att.Deleted {
			// Withdrawn at the provider. It is not retrieved, and a copy
			// retrieved earlier is left as it is.
			cmd.PrintErrf("  %s: %s is withdrawn at %s; not retrieved, and any earlier copy is kept\n", ref, attachmentLabel(att), providerName)
			stats.Withdrawn++
			continue
		}
		if evidenceAttachmentKind(att) == "" {
			continue // nothing to save
		}
		window, ok := getWindowFromDate(att.CollectedDate)
		if !ok {
			// A file the user has placed stays where it was put.
			window, ok = stor.RetrievedWindow(ref, providerName, att.ID)
			switch {
			case ok && placeIn != "" && placeIn != window:
				cmd.PrintErrf("%s: %s is already filed under %s and stays there\n", ref, attachmentLabel(att), window)
			case !ok && placeIn != "":
				window, ok = placeIn, true
				cmd.PrintErrf("%s: %s has no readable collected date; filing it under %s as asked\n", ref, attachmentLabel(att), window)
			}
		}
		if !ok {
			cmd.PrintErrf("%s: %s not saved: its collected date %q cannot be read, so its period is unknown.\n"+
				"  To file it in the period it belongs to: grctool evidence download %s --window <period, such as 2025-Q3>\n",
				ref, attachmentLabel(att), att.CollectedDate, ref)
			stats.Errors++
			continue
		}
		windows[window] = append(windows[window], att)
	}
	for window, items := range windows {
		dir, err := stor.PrepareEvidenceArchive(ref, window)
		if err != nil {
			cmd.PrintErrf("Prepare archive for %s/%s: %v\n", ref, window, err)
			stats.Errors++
			continue
		}
		lease, err := stor.BeginArchiveRetrieval(dir)
		if err != nil {
			cmd.PrintErrf("Prepare retrieval for %s/%s: %v\n", ref, window, err)
			stats.Errors++
			continue
		}
		if format == "table" {
			cmd.Printf("  📁 %s (%d items)\n", window, len(items))
		}
		reserved := make(map[string]bool)
		for _, att := range items {
			kind := evidenceAttachmentKind(att)
			if kind == "" {
				continue
			}
			record, size, skipped, err := retrieveEvidenceAttachment(ctx, stor, submitter, providerName, task.ID, ref, window, cfg.Storage.DataDir, dir, att, kind, reserved, force)
			if err != nil {
				cmd.PrintErrf("%s: %s not saved: %v\n", ref, attachmentLabel(att), err)
				stats.Errors++
				continue
			}
			{
				entry := models.SubmissionHistoryEntry{SubmissionID: att.ID, SubmittedAt: record.RetrievedAt, SubmittedBy: providerName, Status: "retrieved", FileCount: 1}
				if err := stor.AddSubmissionHistoryToSubfolder(ref, window, entry, naming.SubfolderArchive); err != nil {
					cmd.PrintErrf("Save retrieval history for %s/%s/%s: %v\n", ref, window, att.ID, err)
					stats.Errors++
				}
			}
			if skipped {
				stats.Skipped++
				if format == "table" {
					cmd.Printf("     %s (skipped - verified)\n", record.Filename)
				}
				continue
			}
			switch kind {
			case "file":
				stats.Downloaded++
			case "url":
				stats.URLReferences++
			case "text":
				stats.TextSubmissions++
			}
			stats.TotalBytes += size
			if format == "table" {
				cmd.Printf("     %s ✓ %s\n", record.Filename, formatDownloadBytes(size))
			}
		}
		if err := lease.Release(); err != nil {
			cmd.PrintErrf("Release retrieval lease: %v\n", err)
			stats.Errors++
		}
	}
	if stats.Downloaded+stats.URLReferences+stats.TextSubmissions > 0 {
		events.Raise(events.PostGenerate)
	}
	return stats
}

func retrieveEvidenceAttachment(ctx context.Context, stor *storage.Storage, submitter interfaces.EvidenceSubmitter, provider, taskID, ref, window, dataDir, dir string, att interfaces.Attachment, kind string, reserved map[string]bool, force bool) (record models.RetrievedArtifact, size int64, skipped bool, err error) {
	prior, err := stor.LoadSubmissionFromSubfolder(ref, window, naming.SubfolderArchive)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return record, 0, false, err
	}
	dirRel, err := filepath.Rel(dataDir, dir)
	if err != nil {
		return record, 0, false, err
	}
	rebaseArchive(prior, dataDir, dirRel)
	existing, owners := archivedAttachment(prior, dirRel, provider, att.ID, att.URL, force)
	if existing.Filename != "" && !force {
		hash, checksumErr := archiveChecksum(filepath.Join(dir, existing.Filename))
		switch {
		case errors.Is(checksumErr, os.ErrNotExist):
			// A missing file can be retrieved again under its recorded name.
		case checksumErr != nil:
			return record, 0, false, checksumErr
		case hash != existing.SHA256:
			return record, 0, false, differingEvidenceFile(existing.Filename)
		case existing.URL == att.URL:
			if kind == "url" {
				if removeErr := removeURLReference(dir, att.ID, owners); removeErr != nil {
					return record, 0, false, removeErr
				}
			}
			return existing, 0, true, nil
		}
	}

	reader, name, expected, fetchFailure, err := openEvidenceAttachment(ctx, submitter, dir, att, kind)
	if err != nil {
		return record, 0, false, err
	}
	tmp, size, hash, err := stageEvidenceFile(dir, reader, expected)
	if err != nil {
		if existing.Filename == "" {
			reserved[archiveNameKey(availableEvidenceName(name, attachmentNameID(att.ID), owners, reserved))] = true
		}
		return record, 0, false, fmt.Errorf("%s: %w", name, err)
	}
	defer os.RemoveAll(filepath.Dir(tmp))

	err = stor.UpdateArchivedSubmission(ref, window, func(current *models.EvidenceSubmission) error {
		rebaseArchive(current, dataDir, dirRel)
		existing, owners := archivedAttachment(current, dirRel, provider, att.ID, att.URL, force)
		if fetchFailure != nil {
			name = urlReferenceName(att.ID, owners)
			return os.Rename(tmp, filepath.Join(dir, name))
		}
		if existing.Filename != "" {
			name = existing.Filename
		} else {
			name = availableEvidenceName(name, attachmentNameID(att.ID), owners, reserved)
			reserved[archiveNameKey(name)] = true
		}
		dest := filepath.Join(dir, name)
		skipped, err = publishEvidenceFile(tmp, dest, hash, force)
		if err != nil {
			return err
		}
		record = models.RetrievedArtifact{
			Provider: provider, AttachmentID: att.ID, URL: att.URL,
			Filename: name, RelativePath: filepath.Join(dirRel, name),
			SHA256: hash, RetrievedAt: time.Now().UTC(),
		}
		if kind == "file" {
			display := attachmentForDisplay(att)
			if display.Attachment.OriginalFilename == "" {
				display.Attachment.OriginalFilename = name
			}
			if saveErr := saveRetrievedProvenance(dir, name, &display, force); saveErr != nil {
				return saveErr
			}
		}
		if kind == "url" {
			if removeErr := removeURLReference(dir, att.ID, owners); removeErr != nil {
				return removeErr
			}
		}
		updateRetrievalMetadata(current, record, taskID, size)
		return nil
	})
	if fetchFailure != nil {
		return record, size, false, errors.Join(fmt.Errorf("URL document is missing (reference %s): %w", name, fetchFailure), err)
	}
	return record, size, skipped, err
}

// movedArchivePath reports whether a recorded path names this file of the
// archive at dirRel from before its task folder was moved: the same window and
// name, and nothing left where it was.
func movedArchivePath(dataDir, dirRel, recorded, name string) bool {
	was := strings.Split(filepath.ToSlash(recorded), "/")
	now := strings.Split(filepath.ToSlash(filepath.Join(dirRel, name)), "/")
	// evidence/<task folder>/<window>/archive/<name>
	if name == "" || len(was) != 5 || len(now) != 5 || was[0] != now[0] || was[1] == ".." || !slices.Equal(was[2:], now[2:]) {
		return false
	}
	_, err := os.Lstat(filepath.Join(dataDir, recorded))
	return errors.Is(err, os.ErrNotExist)
}

// rebaseArchive points records of moved files at where the files are now.
func rebaseArchive(submission *models.EvidenceSubmission, dataDir, dirRel string) {
	if submission == nil {
		return
	}
	for i := range submission.RetrievedArtifacts {
		item := &submission.RetrievedArtifacts[i]
		if movedArchivePath(dataDir, dirRel, item.RelativePath, item.Filename) {
			item.RelativePath = filepath.Join(dirRel, item.Filename)
		}
	}
	for i := range submission.EvidenceFiles {
		file := &submission.EvidenceFiles[i]
		if movedArchivePath(dataDir, dirRel, file.RelativePath, file.Filename) {
			file.RelativePath = filepath.Join(dirRel, file.Filename)
		}
	}
}

// archivedAttachment associates each basename with its first recorded artifact.
// Some older archives recorded multiple attachments against the same path.
func archivedAttachment(submission *models.EvidenceSubmission, dirRel, provider, id, source string, force bool) (models.RetrievedArtifact, map[string]bool) {
	owners := make(map[string]bool)
	var match models.RetrievedArtifact
	if submission == nil {
		return match, owners
	}
	for _, item := range submission.RetrievedArtifacts {
		name := item.Filename
		if safeEvidenceFilename(name) != name || name == "" || item.RelativePath != filepath.Join(dirRel, name) {
			continue
		}
		key := archiveNameKey(name)
		if owners[key] {
			continue
		}
		owners[key] = true
		if recordProvider(item, submission.SubmittedBy) == provider && item.AttachmentID == id &&
			(item.URL == source || force && match.URL != source) {
			match = item
		}
	}
	return match, owners
}

func recordProvider(item models.RetrievedArtifact, previousProvider string) string {
	if item.Provider != "" {
		return item.Provider
	}
	return previousProvider
}

func updateRetrievalMetadata(submission *models.EvidenceSubmission, artifact models.RetrievedArtifact, taskID string, size int64) {
	submission.TaskID = taskID
	submission.Status = "retrieved"
	if submission.CreatedAt.IsZero() {
		submission.CreatedAt = artifact.RetrievedAt
	}
	submission.SubmittedAt = nil
	updated := false
	for i, previous := range submission.RetrievedArtifacts {
		if recordProvider(previous, submission.SubmittedBy) == artifact.Provider && previous.AttachmentID == artifact.AttachmentID &&
			(previous.URL == artifact.URL || previous.RelativePath == artifact.RelativePath) {
			submission.RetrievedArtifacts[i] = artifact
			updated = true
			break
		}
	}
	if !updated {
		submission.RetrievedArtifacts = append(submission.RetrievedArtifacts, artifact)
	}
	if submission.SubmittedBy == "" {
		submission.SubmittedBy = artifact.Provider
	}
	ref := models.EvidenceFileRef{
		Filename: artifact.Filename, RelativePath: artifact.RelativePath,
		SizeBytes: size, ChecksumSHA256: artifact.SHA256, Source: artifact.Provider,
	}
	updated = false
	for i, previous := range submission.EvidenceFiles {
		if previous.RelativePath == ref.RelativePath {
			submission.EvidenceFiles[i] = ref
			updated = true
			break
		}
	}
	if !updated {
		submission.EvidenceFiles = append(submission.EvidenceFiles, ref)
	}
	submission.TotalFileCount = len(submission.EvidenceFiles)
	submission.TotalSizeBytes = 0
	for _, file := range submission.EvidenceFiles {
		submission.TotalSizeBytes += file.SizeBytes
	}
}

func openEvidenceAttachment(ctx context.Context, submitter interfaces.EvidenceSubmitter, dir string, att interfaces.Attachment, kind string) (io.ReadCloser, string, int64, error, error) {
	id := attachmentNameID(att.ID)
	switch kind {
	case "file":
		reader, filename, err := submitter.DownloadAttachment(ctx, att.ID)
		name := providerEvidenceFilename(filename)
		if name == "" {
			name = providerEvidenceFilename(att.Filename)
		}
		if name == "" {
			name = "attachment_" + id
		}
		expected := int64(-1)
		if sized, ok := reader.(interface{ ContentLength() int64 }); ok {
			expected = sized.ContentLength()
		}
		return reader, name, expected, nil, err
	case "text":
		display := attachmentForDisplay(att)
		content := buildSubmissionMarkdown(&display)
		return io.NopCloser(strings.NewReader(content)), "submission_" + id + ".md", int64(len(content)), nil, nil
	}

	// The provider picks a filename from the URL or HTTP response. Give it a
	// private directory so its choice cannot touch an existing archive file.
	reason := errors.New("provider does not support URL retrieval")
	if downloader, ok := submitter.(interfaces.EvidenceURLDownloader); ok {
		stage, err := storage.NewRetrievalStage(dir)
		if err != nil {
			return nil, "", 0, nil, err
		}
		contentDir := filepath.Join(stage, "url")
		if mkdirErr := os.Mkdir(contentDir, 0700); mkdirErr != nil {
			_ = os.RemoveAll(stage)
			return nil, "", 0, nil, mkdirErr
		}
		filename, size, err := downloader.DownloadEvidenceURL(ctx, att.URL, contentDir, "url_"+id)
		if err == nil {
			base := filepath.Base(filename)
			if filename != base || base == "." || base == ".." || base == "" {
				err = fmt.Errorf("provider returned an invalid URL filename %q", filename)
			} else {
				path := filepath.Join(contentDir, base)
				info, statErr := os.Lstat(path)
				switch {
				case statErr != nil:
					err = statErr
				case !info.Mode().IsRegular():
					err = fmt.Errorf("provider URL download is not a regular file")
				default:
					var f *os.File
					f, err = os.Open(path) // #nosec G304 -- The provider result is a basename and Lstat verifies a regular file in a fresh private temporary directory.
					if err == nil {
						name := providerEvidenceFilename(filename)
						if name == "" {
							name = "url_" + id
						}
						return stagedURLReader{f, stage}, name, size, nil, nil
					}
				}
			}
		}
		_ = os.RemoveAll(stage)
		var requestErr *url.Error
		if errors.As(err, &requestErr) {
			err = requestErr.Err
		}
		reason = err
	}
	source, _ := url.Parse(att.URL)
	displayURL := "<invalid URL>"
	if source != nil {
		source.RawQuery, source.Fragment, source.User = "", "", nil
		displayURL = source.String()
	}
	content := fmt.Sprintf(naming.MissingDocumentHeader+"URL: %s\nNotes: %s\nCollected: %s\nDownload Error: %v\n", displayURL, att.Notes, att.CollectedDate, reason)
	return io.NopCloser(strings.NewReader(content)), "url_reference_" + id + ".txt", int64(len(content)), reason, nil
}

type stagedURLReader struct {
	*os.File
	dir string
}

func (r stagedURLReader) Close() error {
	return errors.Join(r.File.Close(), os.RemoveAll(r.dir))
}

func providerEvidenceFilename(name string) string {
	name = safeEvidenceFilename(name)
	if strings.HasPrefix(strings.ToLower(name), "url_reference_") {
		return ""
	}
	return name
}

func urlReferenceName(id string, owners map[string]bool) string {
	return availableEvidenceName("url_reference_"+attachmentNameID(id)+".txt", "missing", owners, nil)
}

func removeURLReference(dir, id string, owners map[string]bool) error {
	err := os.Remove(filepath.Join(dir, urlReferenceName(id, owners)))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func safeEvidenceFilename(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, `\`, "/"))
	name = strings.ReplaceAll(name, "\x00", "")
	if name == "/" || strings.HasPrefix(name, ".") || storage.IsSubmissionMetadataName(name) || strings.HasSuffix(strings.ToLower(name), provenanceSidecarSuffix) {
		return ""
	}
	return name
}

func attachmentNameID(id string) string {
	if len(id) > 100 || strings.ContainsAny(id, "./\\\x00") || id == "" {
		sum := sha256.Sum256([]byte(id))
		return hex.EncodeToString(sum[:8])
	}
	return id
}

func archiveNameKey(name string) string {
	return norm.NFC.String(strings.ToLower(name))
}

func availableEvidenceName(name, id string, owners, reserved map[string]bool) string {
	occupied := func(name string) bool {
		key := archiveNameKey(name)
		return owners[key] || reserved[key]
	}
	if !occupied(name) {
		return name
	}
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	if len(ext) > 32 {
		base, ext = name, ""
	}
	extension := "_" + id + ext
	candidate := truncateArchiveName(base, 255-len(extension)) + extension
	for suffix := 2; occupied(candidate); suffix++ {
		extension = fmt.Sprintf("_%s_%d%s", id, suffix, ext)
		candidate = truncateArchiveName(base, 255-len(extension)) + extension
	}
	return candidate
}

func truncateArchiveName(name string, limit int) string {
	for len(name) > limit {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	return name
}

func stageEvidenceFile(dir string, reader io.ReadCloser, expected int64) (string, int64, string, error) {
	if reader == nil {
		return "", 0, "", fmt.Errorf("provider returned no content")
	}
	stage, err := storage.NewRetrievalStage(dir)
	if err != nil {
		_ = reader.Close()
		return "", 0, "", err
	}
	tmp, err := os.OpenFile(filepath.Join(stage, "content"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600) // #nosec G304 -- The new file has a constant basename in the private retrieval staging directory.
	if err != nil {
		_ = reader.Close()
		_ = os.RemoveAll(stage)
		return "", 0, "", err
	}
	h := sha256.New()
	// Cap the copy at the shared size limit so a runaway provider stream cannot
	// fill the disk; one byte past the limit makes overflow detectable.
	n, copyErr := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(reader, tugboat.MaxFileSize+1))
	err = errors.Join(copyErr, reader.Close(), tmp.Close())
	if err == nil && n > tugboat.MaxFileSize {
		err = tugboat.ErrDownloadTooLarge
	}
	if err == nil && expected >= 0 && n != expected {
		err = fmt.Errorf("incomplete evidence download: got %d bytes, expected %d", n, expected)
	}
	if err != nil {
		_ = os.RemoveAll(stage)
		return "", 0, "", fmt.Errorf("stage evidence: %w", err)
	}
	return tmp.Name(), n, hex.EncodeToString(h.Sum(nil)), nil
}

func archiveChecksum(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", naming.EvidenceLinkError(path)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular evidence file", filepath.Base(path))
	}
	return checksumFile(path)
}

func publishEvidenceFile(tmp, dest, hash string, replace bool) (bool, error) {
	if !replace {
		local, err := archiveChecksum(dest)
		switch {
		case errors.Is(err, os.ErrNotExist):
		case err != nil:
			return false, err
		case local == hash:
			return true, nil
		default:
			return false, differingEvidenceFile(filepath.Base(dest))
		}
	}
	mode, err := config.ReplacementMode(dest, 0o600)
	if err != nil {
		return false, err
	}
	if err := os.Chmod(tmp, mode); err != nil {
		return false, fmt.Errorf("set permissions for %s: %w", dest, err)
	}
	if err := os.Rename(tmp, dest); err != nil {
		return false, fmt.Errorf("publish %s: %w", filepath.Base(dest), err)
	}
	return false, nil
}

func differingEvidenceFile(name string) error {
	return fmt.Errorf("%s differs from what was retrieved; kept the local file. Use --force to replace it", name)
}

func saveRetrievedProvenance(dir, name string, att *tugboatModels.EvidenceAttachment, force bool) error {
	sidecar := name + provenanceSidecarSuffix
	if len(sidecar) > 255 {
		sum := sha256.Sum256([]byte(name))
		sidecar = fmt.Sprintf("file-%x%s", sum, provenanceSidecarSuffix)
	}
	dest := filepath.Join(dir, sidecar)
	if _, err := os.Lstat(dest); err == nil && !force {
		return nil
	}
	data, err := buildAttachmentProvenance(att)
	if err != nil {
		return err
	}
	tmp, _, hash, err := stageEvidenceFile(dir, io.NopCloser(strings.NewReader(string(data))), int64(len(data)))
	if err != nil {
		return err
	}
	defer os.RemoveAll(filepath.Dir(tmp))
	_, err = publishEvidenceFile(tmp, dest, hash, force)
	return err
}

func checksumFile(path string) (string, error) {
	file, err := os.Open(path) // #nosec G304 -- The caller opens only a regular non-symlink archive path checked by archiveChecksum.
	if err != nil {
		return "", err
	}
	defer file.Close()
	h := sha256.New()
	if _, err := io.Copy(h, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func runEvidenceVerifyDownloads(cmd *cobra.Command, args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load configuration: %w", err)
	}
	logicalRoot := filepath.Join(cfg.Storage.DataDir, "evidence")
	var selector string
	var knownTask bool
	if len(args) == 1 {
		selector = args[0]
		store, newErr := storage.NewStorage(cfg.Storage)
		if newErr != nil {
			return newErr
		}
		if task, lookupErr := store.GetEvidenceTask(selector); lookupErr == nil {
			knownTask = true
			if task.ReferenceID != "" {
				selector = task.ReferenceID
			}
		}
	}
	_, err = os.Stat(logicalRoot)
	if errors.Is(err, os.ErrNotExist) {
		if _, linkErr := os.Lstat(logicalRoot); linkErr == nil {
			return fmt.Errorf("cannot read evidence folder %s: %w", logicalRoot, err)
		}
		if selector != "" && !knownTask {
			return fmt.Errorf("unknown evidence task %q", selector)
		}
		cmd.Println("No retrieved evidence files checked.")
		return nil
	}
	if err != nil {
		return err
	}

	var problems []string
	var checked int
	scanned := map[string]bool{}
	folders, err := naming.ReadFolders(logicalRoot)
	if err != nil {
		return err
	}
	names, unclear := taskFoldersToVerify(folders, selector)
	for _, folder := range unclear {
		knownTask = true
		problems = append(problems, folder.String())
	}
	for _, name := range names {
		knownTask = true
		taskPath := filepath.Join(logicalRoot, name)
		taskDir, err := storage.ResolveEvidencePath(logicalRoot, taskPath)
		if err != nil {
			problems = append(problems, err.Error())
			continue
		}
		windows, err := os.ReadDir(taskDir)
		if err != nil {
			problems = append(problems, fmt.Sprintf("skipped %s: %v", taskPath, err))
			continue
		}
		for _, window := range windows {
			if !window.IsDir() && window.Type()&os.ModeSymlink == 0 || strings.HasPrefix(window.Name(), ".") {
				continue
			}
			windowPath := filepath.Join(taskPath, window.Name())
			if _, err := storage.ResolveEvidencePath(logicalRoot, windowPath); err != nil {
				problems = append(problems, err.Error())
				continue
			}
			archivePath := filepath.Join(windowPath, naming.SubfolderArchive)
			archive, err := storage.ResolveEvidencePath(logicalRoot, archivePath)
			if errors.Is(err, os.ErrNotExist) {
				if _, linkErr := os.Lstat(archivePath); linkErr != nil {
					continue
				}
			}
			if err != nil {
				problems = append(problems, err.Error())
				continue
			}
			if scanned[archive] {
				continue
			}
			scanned[archive] = true
			relative, err := filepath.Rel(cfg.Storage.DataDir, archivePath)
			if err != nil {
				return err
			}
			count, issues := verifyArchive(archive, relative, cfg.Storage.DataDir, logicalRoot)
			checked += count
			problems = append(problems, issues...)
		}
	}
	if selector != "" && !knownTask {
		return fmt.Errorf("unknown evidence task %q", selector)
	}
	for _, problem := range problems {
		cmd.Println(problem)
	}
	if checked == 0 {
		cmd.Println("No retrieved evidence files checked.")
	}
	if len(problems) > 0 {
		return fmt.Errorf("evidence verification found %d problem(s)", len(problems))
	}
	if checked > 0 {
		cmd.Println("All retrieved evidence checksums verified.")
	}
	return nil
}

// taskFoldersToVerify chooses the folders verify-downloads reads, by the shared
// rule of which task a folder belongs to, and the unclear ones it reports.
func taskFoldersToVerify(folders naming.Folders, selector string) (names []string, unclear []naming.UnclearTaskFolder) {
	if selector != "" {
		for _, dir := range folders.TaskDirs(selector) {
			names = append(names, filepath.Base(dir))
		}
		return names, folders.Unclear(selector)
	}
	for _, name := range folders.Names() {
		ref, form := folders.Owner(name)
		if form == naming.UnclearFolder {
			if folder, ok := folders.UnclearFolder(name); ok {
				unclear = append(unclear, folder)
			}
		} else if ref != "" || naming.ExtractTaskRef(name) != "" {
			names = append(names, name)
		}
	}
	return names, unclear
}

func verifyArchive(dir, relative, dataDir, root string) (int, []string) {
	var problems []string
	metadataDir := filepath.Join(dir, ".submission")
	metadata := filepath.Join(metadataDir, "submission.yaml")
	var submission *models.EvidenceSubmission
	for _, path := range []string{metadataDir, metadata} {
		info, err := os.Lstat(path)
		switch {
		case errors.Is(err, os.ErrNotExist):
		case err != nil:
			problems = append(problems, fmt.Sprintf("skipped %s: %v", path, err))
		case info.Mode()&os.ModeSymlink != 0:
			problems = append(problems, naming.EvidenceLinkError(path).Error())
		case path == metadata:
			submission, err = storage.LoadSubmissionMetadataFile(path)
			if err != nil {
				problems = append(problems, err.Error())
			}
			continue
		default:
			continue
		}
		break
	}
	recorded := make(map[string]bool)
	var checked int
	if submission != nil {
		for _, artifact := range submission.RetrievedArtifacts {
			name := artifact.Filename
			recordedPath := artifact.RelativePath
			if movedArchivePath(dataDir, relative, recordedPath, name) {
				recordedPath = filepath.Join(relative, name)
			}
			recordDir, err := storage.ResolveEvidencePath(root, filepath.Join(dataDir, filepath.Dir(recordedPath)))
			if name == "" || name == "." || name == ".." || filepath.Base(name) != name ||
				filepath.IsAbs(recordedPath) || filepath.Base(recordedPath) != name || err != nil || recordDir != dir {
				problems = append(problems, fmt.Sprintf("invalid recorded path for %s (%s)", name, relative))
				continue
			}
			key := archiveNameKey(name)
			if recorded[key] {
				problems = append(problems, fmt.Sprintf("duplicate recorded path: %s (attachment %s, %s)", name, artifact.AttachmentID, relative))
				continue
			}
			recorded[key] = true
			checksum, err := archiveChecksum(filepath.Join(dir, name))
			switch {
			case errors.Is(err, os.ErrNotExist):
				problems = append(problems, fmt.Sprintf("missing: %s (%s)", name, relative))
			case err != nil:
				problems = append(problems, fmt.Sprintf("cannot read: %s (%s): %v", name, relative, err))
			case checksum != artifact.SHA256:
				problems = append(problems, fmt.Sprintf("changed: %s (%s)", name, relative))
			default:
				checked++
			}
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return checked, append(problems, fmt.Sprintf("skipped archive %s: %v", relative, err))
	}
	for _, entry := range entries {
		name := entry.Name()
		switch {
		case name == ".submission", naming.IsFilesystemMetadata(name), storage.IsRetrievalStage(dir, entry):
			continue
		case entry.Type()&os.ModeSymlink != 0:
			problems = append(problems, naming.EvidenceLinkError(filepath.Join(dir, name)).Error())
		case entry.IsDir():
			problems = append(problems, "skipped archive folder: "+filepath.Join(relative, name))
		case recorded[archiveNameKey(name)], strings.HasSuffix(name, provenanceSidecarSuffix):
			continue
		case strings.HasPrefix(name, "url_reference_") && strings.HasSuffix(name, ".txt"):
			problems = append(problems, "missing URL document: "+filepath.Join(relative, name))
		default:
			problems = append(problems, "unrecorded: "+filepath.Join(relative, name))
		}
	}
	return checked, problems
}

func verifyRetrievedSubmission(dataDir string, submission *models.EvidenceSubmission) []string {
	var problems []string
	seen := make(map[string]bool)
	for _, artifact := range submission.RetrievedArtifacts {
		key := archiveNameKey(filepath.Clean(artifact.RelativePath))
		if seen[key] {
			problems = append(problems, fmt.Sprintf("duplicate recorded path: %s (attachment %s)", artifact.Filename, artifact.AttachmentID))
			continue
		}
		seen[key] = true
		if issue := verifyRecordedFile(dataDir, artifact.RelativePath, artifact.Filename, artifact.SHA256); issue != "" {
			problems = append(problems, issue)
		}
	}
	return problems
}

func verifyRecordedFile(dataDir, relativePath, filename, expected string) string {
	if filepath.IsAbs(relativePath) || relativePath == "" {
		return fmt.Sprintf("invalid recorded path for %s", filename)
	}
	root, err := filepath.Abs(dataDir)
	if err != nil {
		return fmt.Sprintf("cannot resolve data directory for %s", filename)
	}
	path := filepath.Join(root, filepath.Clean(relativePath))
	abs, err := filepath.Abs(path)
	if err != nil || (abs != root && !strings.HasPrefix(abs, root+string(filepath.Separator))) {
		return fmt.Sprintf("invalid recorded path for %s", filename)
	}
	actual, err := archiveChecksum(abs)
	if os.IsNotExist(err) {
		return fmt.Sprintf("missing: %s", filename)
	}
	if err != nil {
		return fmt.Sprintf("cannot read: %s (%v)", filename, err)
	}
	if actual != expected {
		return fmt.Sprintf("changed: %s", filename)
	}
	return ""
}

// attachmentLabel names a submission in a message. The provider chose the
// file name, so it is quoted.
func attachmentLabel(att interfaces.Attachment) string {
	switch {
	case att.Filename != "":
		return fmt.Sprintf("attachment %s (%q)", att.ID, att.Filename)
	default:
		return "attachment " + att.ID
	}
}

// getWindowFromDate converts a collected date (YYYY-MM-DD, or a timestamp that
// starts with one) to a window identifier (YYYY-Qn). It reports false for a
// date it cannot read: the period is then unknown, not the current one.
func getWindowFromDate(dateStr string) (string, bool) {
	t, err := time.Parse("2006-01-02", collectedDay(dateStr))
	if err != nil {
		return "", false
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

	return fmt.Sprintf("%d-Q%d", year, quarter), true
}

// provenanceSidecarSuffix is appended to a downloaded file's name to derive its provenance sidecar path.
const provenanceSidecarSuffix = naming.ProvenanceSuffix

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
