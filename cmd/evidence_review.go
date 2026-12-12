// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/models"
	"github.com/grctool/grctool/internal/naming"
	"github.com/grctool/grctool/internal/notevidence"
	"github.com/grctool/grctool/internal/requests"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

const (
	reviewContentLines = 20
	reviewContentBytes = 2000

	// statusOutOfDate marks a stored evaluation whose files have changed.
	statusOutOfDate = "out_of_date"
)

// reviewWindow picks the window reviewed when --window is not given: the
// current quarter when it has evidence or a record, else the window of the
// task's collection interval when that does, else the current quarter.
func reviewWindow(dataDir string, task *domain.EvidenceTask, cols requests.Collections) string {
	quarter := getCurrentQuarter()
	candidates := []string{quarter}
	if own, err := requests.WindowFor(task.CollectionInterval, time.Now()); err == nil {
		candidates = append(candidates, own)
	}
	for _, window := range candidates {
		if _, ok := cols.Find(task.ReferenceID, window); ok {
			return window
		}
		if dir, err := requests.EvidenceWindowDir(dataDir, task.ReferenceID, window); err == nil {
			if info, err := os.Stat(dir); err == nil && info.IsDir() {
				return window
			}
		}
	}
	return quarter
}

// displayStoredEvaluation shows the evaluation stored by evidence update or
// evidence evaluate, and returns it in the shape the recommendation uses.
func displayStoredEvaluation(cmd *cobra.Command, rec requests.Collection, state requests.WindowState) *models.ValidationResult {
	cmd.Println("📊 EVALUATION STATUS")
	cmd.Println(strings.Repeat("─", 67))
	outOfDate := state.OutOfDate
	if outOfDate {
		if state.Rejected != "" {
			cmd.Println("⚠️  OUT OF DATE: a file in this window holds no evidence.")
		} else {
			cmd.Println("⚠️  OUT OF DATE: the evidence changed after this evaluation.")
		}
		cmd.Printf("Evaluate again with: grctool evidence evaluate %s --window %s\n\n", rec.TaskRef, rec.Window)
	}

	result := rec.Evaluation
	if result == nil {
		status := "fail"
		if rec.Pass {
			status = "pass"
		}
		cmd.Printf("Overall Score: %.1f/100 %s %s\n", rec.Score, getStatusIcon(status), strings.ToUpper(status))
		cmd.Println("Dimension scores were not stored with this evaluation.")
		cmd.Println()
		return &models.ValidationResult{Status: status, CompletenessScore: rec.Score, ReadyForSubmission: rec.Pass}
	}

	status := string(result.OverallStatus)
	verdict := getStatusIcon(status) + " " + strings.ToUpper(status)
	if outOfDate {
		verdict = "OUT OF DATE"
	}
	cmd.Printf("Overall Score: %.1f/100 %s (evaluated %s)\n\n", result.OverallScore,
		verdict, result.EvaluatedAt.UTC().Format("2006-01-02"))
	cmd.Println("Dimension Scores:")
	for _, d := range []struct {
		name  string
		score models.DimensionScore
	}{
		{"Completeness", result.Completeness},
		{"Requirements Match", result.RequirementsMatch},
		{"Quality", result.QualityScore},
		{"Control Alignment", result.ControlAlignment},
	} {
		cmd.Printf("  %-20s %5.1f/%.0f  (weight %.0f%%)  %s\n",
			d.name, d.score.Score, d.score.MaxScore, d.score.Weight*100, d.score.Status)
	}
	if len(result.Issues) > 0 {
		cmd.Println("\nIssues:")
		for _, issue := range result.Issues {
			cmd.Printf("  [%s] %s\n", strings.ToUpper(string(issue.Severity)), issue.Message)
		}
	} else {
		cmd.Println("\nNo issues found ✓")
	}
	cmd.Println()

	if outOfDate {
		return &models.ValidationResult{Status: statusOutOfDate, CompletenessScore: result.OverallScore}
	}
	return &models.ValidationResult{
		Status:             status,
		CompletenessScore:  result.OverallScore,
		ReadyForSubmission: result.Passed(),
		Errors:             convertIssuesToValidationErrors(result.Issues),
	}
}

// displayEvidenceContent shows the start of every evidence file of the window,
// with where it is, when it was last changed and its format.
func displayEvidenceContent(cmd *cobra.Command, files []naming.WindowFile) {
	cmd.Println("📄 EVIDENCE CONTENT")
	cmd.Println(strings.Repeat("─", 67))
	shown := 0
	for _, file := range files {
		data, err := os.ReadFile(file.Path)
		if err != nil {
			cmd.Printf("--- %s: cannot read: %v\n", file.Name, err)
			continue
		}
		shown++
		cmd.Printf("--- %s [%s, %s, %s]\n", file.Name, file.State,
			file.ModTime.UTC().Format("2006-01-02"), requests.FileFormat(file.Name))
		cmd.Println(excerpt(data))
		if reason := notevidence.Reason(data); reason != "" {
			cmd.Printf("  ⚠️  %s: %s.\n", file.Name, reason)
		}
	}
	if shown == 0 {
		cmd.Println("  No evidence files to show")
	}
	cmd.Println()
}

// currentFileRefs lists the files not yet submitted, as the files summary
// shows them.
func currentFileRefs(files []naming.WindowFile) []models.EvidenceFileRef {
	var refs []models.EvidenceFileRef
	for _, file := range files {
		if file.State == naming.StateCurrent {
			refs = append(refs, models.EvidenceFileRef{Filename: file.Name, SizeBytes: file.Size})
		}
	}
	return refs
}

// excerpt is the first lines of a text file, saying when there is more.
func excerpt(data []byte) string {
	if !utf8.Valid(data) || strings.ContainsRune(string(data), 0) {
		return fmt.Sprintf("  (binary file, %s)", formatFileSize(int64(len(data))))
	}
	text := strings.TrimRight(string(data), "\n")
	cut := false
	if lines := strings.Split(text, "\n"); len(lines) > reviewContentLines {
		text, cut = strings.Join(lines[:reviewContentLines], "\n"), true
	}
	if len(text) > reviewContentBytes {
		text, cut = strings.ToValidUTF8(text[:reviewContentBytes], ""), true
	}
	if cut {
		text += fmt.Sprintf("\n  ... (truncated; %s in the file)", formatFileSize(int64(len(data))))
	}
	return text
}

// packageSuggestion is the package command for the period of a request that
// asks for the task, preferring a period named like the window.
func packageSuggestion(dataDir, taskRef, window string) (string, error) {
	catalog, err := requests.LoadCatalog(dataDir)
	if err != nil {
		return "", err
	}
	period := "<period>"
	for _, request := range catalog.Requests {
		if slices.Contains(request.TaskRefs, taskRef) && period != window {
			period = request.Period
		}
	}
	return fmt.Sprintf("grctool evidence package --period %s --output auditor-package.zip", shellWord(period)), nil
}

// shellWord quotes a value that a shell would not take as one word.
func shellWord(value string) string {
	if value == "<period>" || !strings.ContainsAny(value, " \t'\"$`\\;&|<>()*?[]{}~#!") {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

// displayEvidenceSources names what the evidence was collected from.
func displayEvidenceSources(cmd *cobra.Command, windowDir string, rec requests.Collection, hasRecord bool, collected string) {
	cmd.Println("🔎 SOURCES")
	cmd.Println(strings.Repeat("─", 67))
	found := false
	cmd.Printf("  Collected: %s\n", collected)
	if hasRecord {
		for _, run := range rec.ToolRuns {
			found = true
			line := "  • " + run.Name
			if source := strings.TrimSpace(run.Source["type"] + " " + run.Source["resource"]); source != "" {
				line += " from " + source
			}
			var params []string
			for k, v := range run.Params {
				params = append(params, k+"="+v)
			}
			sort.Strings(params)
			if len(params) > 0 {
				line += " (" + strings.Join(params, ", ") + ")"
			}
			cmd.Println(line)
		}
	}
	var generation models.GenerationMetadata
	if data, err := naming.ReadRegularFile(filepath.Join(windowDir, ".generation", "metadata.yaml")); err == nil &&
		yaml.Unmarshal(data, &generation) == nil {
		for _, tool := range generation.ToolsUsed {
			found = true
			cmd.Printf("  • %s (recorded at generation by %s)\n", tool, generation.GeneratedBy)
		}
	}
	if !found {
		cmd.Println("  No tool source is recorded for this window")
	}
	cmd.Println()
}
