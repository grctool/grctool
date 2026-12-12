// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package requests

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/filelock"
	"github.com/grctool/grctool/internal/models"
	"github.com/grctool/grctool/internal/registry"
)

// UpdateAction is what evidence update did, or would do, for one task.
type UpdateAction string

const (
	ActionCaptured  UpdateAction = "captured"
	ActionEvaluated UpdateAction = "evaluated"
	ActionSkipped   UpdateAction = "skipped"
	ActionBlocked   UpdateAction = "blocked"
	ActionFailed    UpdateAction = "failed"
)

// UpdateRow is one task in an evidence update run.
type UpdateRow struct {
	TaskRef string
	Window  string
	Action  UpdateAction
	Tools   []string
	Score   float64
	Error   string
}

// Collector runs the tools mapped to a task and writes their output into the
// window directory. It returns a source-attributed summary and the tool
// parameters and source metadata to store on the package record.
type Collector interface {
	Collect(ctx context.Context, taskRef, window string, tools []string) (summary string, runs []ToolRun, err error)
}

// Evaluator scores evidence already in a window. It does not rewrite files.
type Evaluator interface {
	Evaluate(ctx context.Context, taskRef, window string) (score float64, pass bool, err error)
}

// detailedEvaluator is an Evaluator that can also return the whole result, so
// it can be stored for review.
type detailedEvaluator interface {
	EvaluateDetailed(ctx context.Context, taskRef, window string) (*models.EvaluationResult, error)
}

// UpdateRequest is one evidence-update run.
type UpdateRequest struct {
	DataDir  string
	Now      time.Time
	Period   string
	Window   string
	TaskRef  string
	AllTasks bool
	DryRun   bool
	Catalog  Catalog
	Tasks    []Task
	Mappings map[string][]string
	Collect  Collector
	Evaluate Evaluator
}

// RunUpdate fills gaps in the current window and evaluates what is there.
func RunUpdate(ctx context.Context, req UpdateRequest) ([]UpdateRow, int, error) {
	if strings.TrimSpace(req.Window) != "" && !ValidWindow(req.Window) {
		return nil, 2, fmt.Errorf("invalid window %q", req.Window)
	}
	selected, err := selectTasks(req)
	if err != nil {
		return nil, 2, err
	}
	cols, err := LoadCollections(req.DataDir)
	if err != nil {
		return nil, 2, err
	}
	before := Collections{Records: append([]Collection(nil), cols.Records...)}
	var rows []UpdateRow
	code := 0
	for _, task := range selected {
		row, err := updateOne(ctx, req, &cols, task)
		if err != nil && row.Action == "" {
			return rows, 2, err
		}
		rows = append(rows, row)
		if row.Action == ActionBlocked || row.Action == ActionFailed {
			code = 1
		}
	}
	if req.DryRun {
		return rows, code, nil
	}
	if err := mergeCollections(req.DataDir, before, cols); err != nil {
		return rows, 2, err
	}
	return rows, code, nil
}

// mergeCollections saves the records this run added or changed into the
// current file. Collecting can take a long time, so the file is not locked
// then; it is read again here, under the data-directory lock, and only the
// records that differ from what the run first loaded are written. A parallel
// run's records are kept.
func mergeCollections(dataDir string, before, after Collections) error {
	return filelock.With(registry.LockPath(dataDir), 30*time.Second, func() error {
		current, err := LoadCollections(dataDir)
		if err != nil {
			return err
		}
		for _, rec := range after.Records {
			if old, ok := before.Find(rec.TaskRef, rec.Window); ok && reflect.DeepEqual(old, rec) {
				continue
			}
			current.Put(rec)
		}
		return SaveCollections(dataDir, current)
	})
}

func selectTasks(req UpdateRequest) ([]Task, error) {
	mapped := map[string]bool{}
	for _, r := range req.Catalog.InPeriod(req.Period) {
		for _, ref := range r.TaskRefs {
			mapped[ref] = true
		}
	}
	if req.TaskRef != "" {
		task, ok := findTask(req.Tasks, req.TaskRef)
		if !ok {
			return nil, fmt.Errorf("task %s not found", req.TaskRef)
		}
		if !req.AllTasks && !mapped[task.Reference] {
			return nil, fmt.Errorf("task %s is not mapped to a request in %s", task.Reference, req.Period)
		}
		return []Task{task}, nil
	}
	var out []Task
	for _, task := range req.Tasks {
		if req.AllTasks || mapped[task.Reference] {
			out = append(out, task)
		}
	}
	return out, nil
}

func findTask(tasks []Task, ref string) (Task, bool) {
	for _, task := range tasks {
		if task.Reference == ref {
			return task, true
		}
	}
	return Task{}, false
}

func updateOne(ctx context.Context, req UpdateRequest, cols *Collections, task Task) (UpdateRow, error) {
	window := req.Window
	if window == "" {
		var err error
		window, err = WindowFor(task.Interval, req.Now)
		if err != nil {
			return UpdateRow{TaskRef: task.Reference, Action: ActionBlocked, Error: err.Error()}, nil
		}
	}
	row := UpdateRow{TaskRef: task.Reference, Window: window, Tools: append([]string(nil), req.Mappings[task.Reference]...)}
	hasRecord, evaluated := false, false
	if rec, ok := cols.Find(task.Reference, window); ok {
		hasRecord = true
		evaluated = rec.Evaluated
		row.Score = rec.Score
	}
	hasFiles, err := windowHasFiles(req.DataDir, task.Reference, window)
	if err != nil {
		return UpdateRow{}, err
	}
	hasEvidence := hasRecord || hasFiles
	if hasEvidence && evaluated {
		row.Action = ActionSkipped
		return row, nil
	}
	if req.DryRun {
		if !hasEvidence {
			if len(row.Tools) == 0 {
				row.Action = ActionBlocked
				row.Error = "no tool mapping"
				return row, nil
			}
			row.Action = ActionCaptured
			return row, nil
		}
		row.Action = ActionEvaluated
		return row, nil
	}
	if !hasEvidence {
		if len(row.Tools) == 0 {
			row.Action = ActionBlocked
			row.Error = "no tool mapping"
			return row, nil
		}
		if req.Collect == nil {
			row.Action = ActionFailed
			row.Error = "no collector configured"
			return row, nil
		}
		summary, runs, err := req.Collect.Collect(ctx, task.Reference, window, row.Tools)
		if err != nil {
			row.Action = ActionFailed
			row.Error = err.Error()
			return row, nil
		}
		cols.Put(Collection{
			TaskRef:     task.Reference,
			Window:      window,
			CollectedAt: req.Now.UTC(),
			Tools:       append([]string(nil), row.Tools...),
			ToolRuns:    runs,
			Summary:     summary,
			Formats:     formatsOf(req.DataDir, task.Reference, window),
		})
		hasEvidence = true
		row.Action = ActionCaptured
	}
	if req.Evaluate == nil {
		row.Action = ActionFailed
		row.Error = "no evaluator configured"
		return row, nil
	}
	var detail *models.EvaluationResult
	var score float64
	var pass bool
	if detailed, ok := req.Evaluate.(detailedEvaluator); ok {
		detail, err = detailed.EvaluateDetailed(ctx, task.Reference, window)
	} else {
		score, pass, err = req.Evaluate.Evaluate(ctx, task.Reference, window)
	}
	rec, ok := cols.Find(task.Reference, window)
	if !ok {
		rec = Collection{TaskRef: task.Reference, Window: window}
	}
	if err != nil {
		row.Action = ActionFailed
		row.Error = err.Error()
		return row, nil
	}
	if detail != nil {
		applyEvaluation(&rec, detail)
		score = rec.Score
	} else {
		rec.Score, rec.Pass, rec.Evaluated = score, pass, true
	}
	rec.Formats, _ = windowContents(req.DataDir, task.Reference, window)
	if rec.CollectedAt.IsZero() {
		rec.CollectedAt = req.Now.UTC()
	}
	cols.Put(rec)
	row.Score = score
	if row.Action != ActionCaptured {
		row.Action = ActionEvaluated
	}
	return row, nil
}

func formatsOf(dataDir, taskRef, window string) []string {
	formats, _ := windowContents(dataDir, taskRef, window)
	return formats
}

func windowHasFiles(dataDir, taskRef, window string) (bool, error) {
	dirs, err := matchingEvidenceDirs(dataDir, taskRef)
	if err != nil {
		return false, err
	}
	for _, dir := range dirs {
		found, err := dirHasEvidence(filepath.Join(dir, window))
		if err != nil {
			return false, err
		}
		if found {
			return true, nil
		}
	}
	return false, nil
}

func dirHasEvidence(dir string) (bool, error) {
	info, err := os.Stat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if !info.IsDir() {
		return false, nil
	}
	found := false
	err = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != dir && skippedEvidenceDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !skippedEvidenceDir(d.Name()) {
			found = true
			return fmt.Errorf("stop")
		}
		return nil
	})
	if err != nil && err.Error() != "stop" {
		return false, err
	}
	return found, nil
}

func skippedEvidenceDir(name string) bool {
	return name == ".submitted" || name == "archive" || name == ".validation" || strings.HasPrefix(name, ".")
}
