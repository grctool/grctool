// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/events"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/models"
	"github.com/grctool/grctool/internal/requests"
	"github.com/grctool/grctool/internal/services"
	"github.com/grctool/grctool/internal/storage"
	"github.com/grctool/grctool/internal/tools"
	"github.com/spf13/cobra"
)

func init() {
	cmd := &cobra.Command{
		Use:   "update",
		Short: "Capture and evaluate evidence missing from the current window",
		Long: `Find evidence tasks that have nothing in the current collection window,
run the tools already mapped to those tasks, and evaluate the result.

Tasks that already have evidence and a stored evaluation are skipped. When the
files changed since that evaluation, they are evaluated again without being
collected again. A window whose files were all deleted is collected again.
Files in .submitted/ and archive/ count as evidence.
This command does not submit evidence and it does not call a model.`,
		RunE: runEvidenceUpdate,
	}
	cmd.Flags().String("period", "", "audit period whose mapped tasks are in scope (not needed with --task or --all-tasks)")
	cmd.Flags().String("window", "", "override the current window for every selected task")
	cmd.Flags().String("task", "", "limit the run to one task reference")
	cmd.Flags().Bool("all-tasks", false, "include tasks that are not mapped to a request")
	cmd.Flags().Bool("dry-run", false, "print the plan and write nothing")
	cmd.Flags().String("output", "table", "output format: table or json")
	evidenceCmd.AddCommand(cmd)
}

func runEvidenceUpdate(cmd *cobra.Command, _ []string) error {
	cfg, _, cat, tasks, err := loadRequestContext()
	if err != nil {
		return exitCoded(cmd, 2, err)
	}
	window, _ := cmd.Flags().GetString("window")
	taskRef, _ := cmd.Flags().GetString("task")
	all, _ := cmd.Flags().GetBool("all-tasks")
	// The period says which tasks are in scope. A run that names them needs none.
	period := ""
	if cmd.Flags().Changed("period") || (taskRef == "" && !all) {
		if period, err = resolvePeriod(cmd, cfg); err != nil {
			return exitCoded(cmd, 2, err)
		}
	}
	dry, _ := cmd.Flags().GetBool("dry-run")
	rows, code, err := requests.RunUpdate(cmd.Context(), requests.UpdateRequest{
		DataDir:  cfg.Storage.DataDir,
		Now:      time.Now().UTC(),
		Period:   period,
		Window:   window,
		TaskRef:  taskRef,
		AllTasks: all,
		DryRun:   dry,
		Catalog:  cat,
		Tasks:    tasks,
		Mappings: toolMappings(cfg),
		Collect:  toolCollector{dataDir: cfg.Storage.DataDir},
		Evaluate: windowEvaluator{cfg: cfg},
	})
	if err != nil {
		if code == 0 {
			code = 2
		}
		return exitCoded(cmd, code, err)
	}
	if wantJSON(cmd) {
		if err := writeJSON(cmd.OutOrStdout(), rows); err != nil {
			return err
		}
	} else {
		var table [][]string
		for _, row := range rows {
			table = append(table, []string{row.TaskRef, row.Window, string(row.Action), strings.Join(row.Tools, ","), fmt.Sprintf("%.1f", row.Score), row.Error})
		}
		printTable(cmd.OutOrStdout(), "TASK\tWINDOW\tACTION\tTOOLS\tSCORE\tERROR", table)
	}
	if code != 0 {
		return exitCoded(cmd, code, fmt.Errorf("evidence update finished with blocked or failed tasks"))
	}
	return nil
}

type toolCollector struct {
	dataDir string
}

func (c toolCollector) Collect(ctx context.Context, taskRef, window string, names []string) (string, []requests.ToolRun, error) {
	var runs []requests.ToolRun
	type pending struct {
		name string
		body string
	}
	var files []pending
	var parts []string
	for _, name := range names {
		params := map[string]interface{}{"task_ref": taskRef}
		body, source, err := tools.ExecuteTool(ctx, name, params)
		if err != nil {
			return "", nil, fmt.Errorf("%s: %w", name, err)
		}
		run := requests.ToolRun{Name: name, Params: map[string]string{"task_ref": taskRef}}
		attr := name
		if source != nil {
			src := map[string]string{}
			if source.Type != "" {
				src["type"] = source.Type
				attr = name + " (" + source.Type + ")"
			}
			if source.Resource != "" {
				src["resource"] = source.Resource
				if attr == name {
					attr = name + " (" + source.Resource + ")"
				} else {
					attr += " " + source.Resource
				}
			}
			if len(src) > 0 {
				run.Source = src
			}
		}
		runs = append(runs, run)
		parts = append(parts, attr+": "+requests.Digest(body))
		files = append(files, pending{name: name, body: body})
	}
	windowDir, err := requests.EvidenceWindowDir(c.dataDir, taskRef, window)
	if err != nil {
		return "", nil, err
	}
	if err := os.MkdirAll(windowDir, 0o750); err != nil {
		return "", nil, err
	}
	var written []string
	for _, file := range files {
		path := filepath.Join(windowDir, requests.ToolFileName(file.name))
		if err := os.WriteFile(path, []byte(file.body), 0o600); err != nil {
			for _, path := range written {
				_ = os.Remove(path)
			}
			return "", nil, err
		}
		written = append(written, path)
	}
	if len(written) > 0 {
		events.Raise(events.PostGenerate)
	}
	return strings.Join(parts, "\n\n"), runs, nil
}

type windowEvaluator struct{ cfg *config.Config }

func (e windowEvaluator) Evaluate(ctx context.Context, taskRef, window string) (float64, bool, error) {
	result, err := e.EvaluateDetailed(ctx, taskRef, window)
	if err != nil {
		return 0, false, err
	}
	pass := result.OverallStatus == models.EvaluationPass || result.OverallStatus == models.EvaluationWarning
	return result.OverallScore, pass, nil
}

// EvaluateDetailed returns the whole result, which evidence update stores.
func (e windowEvaluator) EvaluateDetailed(ctx context.Context, taskRef, window string) (*models.EvaluationResult, error) {
	consoleLoggerCfg := e.cfg.Logging.Loggers["console"]
	log, err := logger.New((&consoleLoggerCfg).ToLoggerConfig())
	if err != nil {
		return nil, err
	}
	store, err := storage.NewStorage(e.cfg.Storage)
	if err != nil {
		return nil, err
	}
	evidenceDir := filepath.Join(e.cfg.Storage.DataDir, "evidence")
	scanner := services.NewEvidenceScanner(evidenceDir, &storageAdapterEvaluate{storage: store}, log)
	evaluator := services.NewEvidenceEvaluatorService(evidenceDir, store, scanner, log)
	return evaluator.EvaluateWindow(ctx, taskRef, window)
}
