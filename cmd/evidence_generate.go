// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/events"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/requests"
	"github.com/grctool/grctool/internal/services/evidence"
	"github.com/grctool/grctool/internal/storage"
	"github.com/grctool/grctool/internal/tools"
	"github.com/spf13/cobra"
)

// toolsThatAct write files, change records or run other commands. They are no
// source of data for a prompt.
var toolsThatAct = []string{"evidence-generator", "evidence-writer", "grctool-run", "storage-write", "tugboat-sync-wrapper"}

// csvTemplateHead goes before the outline of a task when the evidence is to be
// CSV.
const csvTemplateHead = "# CSV evidence for {{TASK_REF}}, {{WINDOW}}\n\n" +
	"Write one CSV file with this header and one row per evidence item.\n\n" +
	"```csv\n" + evidence.CSVEvidenceHeader + "\n```\n\n" +
	"The outline below says what the rows have to cover.\n\n---\n\n"

// checkGenerateOptions refuses what cannot be done, before anything is written.
func checkGenerateOptions(options *evidence.BulkGenerationOptions, args []string, cfg *config.Config) error {
	if options.All && len(args) > 0 {
		return fmt.Errorf("give a task or --all, not both")
	}
	options.Format = strings.ToLower(strings.TrimSpace(options.Format))
	if options.Format != "csv" && options.Format != "markdown" {
		return fmt.Errorf("--format %q is not supported; use csv or markdown", options.Format)
	}
	var names []string
	for _, name := range options.Tools {
		name = strings.TrimSpace(name)
		if name == "" || slices.Contains(names, name) {
			continue
		}
		if _, err := tools.GetTool(name); err != nil {
			return fmt.Errorf("--tools names %q, which is not a tool; 'grctool tool list' shows them", name)
		}
		if slices.Contains(toolsThatAct, name) {
			return fmt.Errorf("--tools names %s, which changes data or runs commands and is no source of evidence", name)
		}
		names = append(names, name)
	}
	options.Tools = names
	if options.OutputDir == "" {
		return nil
	}
	inside, err := requests.InDataFolder(cfg.Storage.DataDir, options.OutputDir)
	if err != nil {
		return fmt.Errorf("--output-dir %s: %w", options.OutputDir, err)
	}
	if inside {
		return fmt.Errorf("--output-dir %s is inside the data folder %s; choose another folder, or leave the flag out to write to the task's evidence window", options.OutputDir, cfg.Storage.DataDir)
	}
	if err := os.MkdirAll(options.OutputDir, 0o700); err != nil {
		return fmt.Errorf("--output-dir %s cannot be used: %w", options.OutputDir, err)
	}
	return nil
}

// assembleTaskContext writes the prompt, instructions and template of one task
// and, when asked, the output of its tools.
func assembleTaskContext(task *domain.EvidenceTask, window string, options evidence.BulkGenerationOptions, cfg *config.Config, store *storage.Storage) (*AssemblyPaths, error) {
	assembled, err := generateAssemblyContext(task, window, options, cfg, store)
	if err != nil {
		return nil, fmt.Errorf("failed to generate assembly context: %w", err)
	}
	if options.OutputDir != "" {
		assembled.ClaudeInstructions += fmt.Sprintf("\nThese files are outside the data folder. grctool reads finished evidence only from evidence/%s/%s/ in the data folder.\n", task.ReferenceID, window)
	}
	paths, err := saveAssemblyContext(task, window, assembled, cfg.Storage.DataDir)
	if err != nil {
		return nil, fmt.Errorf("failed to save assembly context: %w", err)
	}
	if options.OutputDir == "" { // Otherwise the data folder has nothing new.
		events.Raise(events.PostGenerate)
	}
	toolNote := "\n## Tool data of this run\n\n- None was collected.\n\nAny file already in .context/tool_outputs/ is from an earlier run and may be out of date. Do not use it as evidence.\n"
	if options.WithToolData {
		paths.Data = collectToolData(task, assembled.ApplicableTools, cfg.Evidence.Generation.MaxToolCalls, paths.ToolDataDir, cfg)
		toolNote = paths.Data.markdown()
	}
	instructions := assembled.ClaudeInstructions + toolNote
	if err := os.WriteFile(paths.InstructionsFile, []byte(instructions), 0o600); err != nil {
		return nil, fmt.Errorf("failed to save instructions: %w", err)
	}
	return paths, nil
}

// replacedNote says that an earlier context is gone.
func (p *AssemblyPaths) replacedNote() string {
	if p.Replaced.IsZero() {
		return ""
	}
	return "Replaced the earlier context, written " + p.Replaced.Format(time.DateTime)
}

// toolData is what came of the tools of one task.
type toolData struct {
	Saved  []string
	Failed []string // "name: reason"
	NotRun []string // over the limit
	Limit  int
}

// collectToolData runs at most limit tools and saves what each returns. One
// that fails does not stop the others.
func collectToolData(task *domain.EvidenceTask, names []string, limit int, dir string, cfg *config.Config) toolData {
	data := toolData{Limit: limit}
	for i, name := range names {
		if i >= limit {
			data.NotRun = append(data.NotRun, names[i:]...)
			break
		}
		result, _, err := tools.ExecuteTool(context.Background(), name, createToolRequestForEvidence(task, name, cfg))
		if err == nil {
			err = os.WriteFile(filepath.Join(dir, name+".json"), []byte(result), 0o600)
		}
		if err != nil {
			data.Failed = append(data.Failed, name+": "+logger.SafeText(err.Error()))
			continue
		}
		data.Saved = append(data.Saved, name)
	}
	return data
}

func (d toolData) notRunText() string {
	return fmt.Sprintf("%s (evidence.generation.max_tool_calls is %d)", strings.Join(d.NotRun, ", "), d.Limit)
}

func (d toolData) print(cmd *cobra.Command, indent, dir string) {
	if len(d.Saved)+len(d.Failed)+len(d.NotRun) == 0 {
		cmd.PrintErrf("%s⚠️  No tool fits the text of this task, so none was run. Name tools with --tools.\n", indent)
		return
	}
	if len(d.Saved) > 0 {
		cmd.Printf("%s🔧 Tool data collected in: %s (%s)\n", indent, dir, strings.Join(d.Saved, ", "))
	}
	for _, failure := range d.Failed {
		cmd.PrintErrf("%s⚠️  Tool failed: %s\n", indent, failure)
	}
	if len(d.NotRun) > 0 {
		cmd.PrintErrf("%s⚠️  Not run: %s\n", indent, d.notRunText())
	}
}

// markdown is what the writer is told. Files of tools that are not named as
// collected are from an earlier run.
func (d toolData) markdown() string {
	var out strings.Builder
	out.WriteString("\n## Tool data of this run\n\n")
	for _, name := range d.Saved {
		fmt.Fprintf(&out, "- Collected: .context/tool_outputs/%s.json\n", name)
	}
	for _, failure := range d.Failed {
		fmt.Fprintf(&out, "- Missing, the tool failed: %s\n", strings.Join(strings.Fields(failure), " "))
	}
	if len(d.NotRun) > 0 {
		fmt.Fprintf(&out, "- Missing, not run: %s\n", d.notRunText())
	}
	if len(d.Saved)+len(d.Failed)+len(d.NotRun) == 0 {
		out.WriteString("- None: no tool fits the text of this task.\n")
	}
	out.WriteString("\nAny other file in .context/tool_outputs/ is from an earlier run and may be out of date. Do not use it as evidence.\n")
	return out.String()
}
