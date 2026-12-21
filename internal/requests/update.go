// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package requests

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/filelock"
	"github.com/grctool/grctool/internal/models"
	"github.com/grctool/grctool/internal/naming"
	"github.com/grctool/grctool/internal/registry"
	"github.com/grctool/grctool/internal/taskref"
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
	TaskRef     string
	Window      string
	CollectedAt *time.Time
	Action      UpdateAction
	Tools       []string
	Score       float64
	Error       string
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

// reportUnclear names every unclear folder that could belong to a task of this
// run. It comes before anything can end the run or a task early.
func reportUnclear(req UpdateRequest) error {
	folders, err := naming.ReadFolders(filepath.Join(req.DataDir, "evidence"))
	if err != nil {
		return err
	}
	refs := []string{req.TaskRef}
	for _, r := range req.Catalog.InPeriod(req.Period) {
		refs = append(refs, r.TaskRefs...)
	}
	if req.AllTasks {
		for _, task := range req.Tasks {
			refs = append(refs, task.Reference)
		}
	}
	for _, ref := range refs {
		if ref != "" {
			folders.TaskDirs(ref) // warns once about each
		}
	}
	return nil
}

// RunUpdate fills gaps in the current window and evaluates what is there.
func RunUpdate(ctx context.Context, req UpdateRequest) ([]UpdateRow, int, error) {
	if err := reportUnclear(req); err != nil {
		return nil, 2, err
	}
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
		if req.Period != "" && !req.AllTasks && !mapped[task.Reference] {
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
	domainTasks := make([]domain.EvidenceTask, len(tasks))
	for i, task := range tasks {
		domainTasks[i] = domain.EvidenceTask{ID: task.ID, ReferenceID: task.Reference, ExternalIDs: task.ExternalIDs}
	}
	resolved, err := taskref.Resolve(domainTasks, ref)
	if err != nil {
		return Task{}, false
	}
	return tasks[resolvedIndex(domainTasks, resolved)], true
}

func resolvedIndex(tasks []domain.EvidenceTask, target *domain.EvidenceTask) int {
	for i := range tasks {
		if &tasks[i] == target {
			return i
		}
	}
	return -1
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
	stored, _ := cols.Find(task.Reference, window)
	state, err := CheckWindow(req.DataDir, task.Reference, window, stored)
	if err != nil {
		row.Action = ActionFailed
		row.Error = err.Error()
		return row, nil
	}
	if state.Unreadable != nil {
		row.Action = ActionFailed
		row.Error = state.Unreadable.Error()
		return row, nil
	}
	// Only evidence that is there now, with a recorded time, dates the task.
	if state.HasEvidence && state.Rejected == "" {
		at, ok, err := recordedCollection(req.DataDir, task.Reference, window)
		if err != nil {
			row.Action = ActionFailed
			row.Error = err.Error()
			return row, nil
		}
		if ok {
			row.CollectedAt = &at
		}
	}
	// A record whose files are gone is a gap, like a window never collected.
	hasEvidence := state.HasEvidence
	if hasEvidence && stored.Evaluated && !state.OutOfDate && state.Rejected == "" {
		row.Action = ActionSkipped
		row.Score = stored.Score
		return row, nil
	}
	if first, last, ok := WindowDates(window); !hasEvidence && ok &&
		(req.Now.Before(first) || !req.Now.Before(last.AddDate(0, 0, 1))) {
		row.Action = ActionBlocked
		row.Error = fmt.Sprintf("window %s is not current: evidence collected now would be dated outside it", window)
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
		if state.Rejected != "" {
			row.Action, row.Error = ActionFailed, state.Rejected
		}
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
		summary, runs, collectErr := req.Collect.Collect(ctx, task.Reference, window, row.Tools)
		if collectErr != nil {
			row.Action = ActionFailed
			row.Error = collectErr.Error()
			return row, nil
		}
		collectedAt := req.Now.UTC()
		row.CollectedAt = &collectedAt
		cols.Put(Collection{
			TaskRef:     task.Reference,
			Window:      window,
			CollectedAt: collectedAt,
			Tools:       append([]string(nil), row.Tools...),
			ToolRuns:    runs,
			Summary:     summary,
			Formats:     formatsOf(req.DataDir, task.Reference, window),
			// The summary is the digest of what was collected now.
			SummaryVersion: digestSummaryVersion,
		})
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
	rec.Formats = formatsOf(req.DataDir, task.Reference, window)
	cols.Put(rec)
	row.Score = score
	if row.Action != ActionCaptured {
		row.Action = ActionEvaluated
	}
	if state.Rejected != "" {
		row.Action, row.Error = ActionFailed, state.Rejected
	}
	return row, nil
}

// recordedCollection is the latest recorded collection time of the files now in
// the window. A file's own date says nothing: a copy changes it.
func recordedCollection(dataDir, taskRef, window string) (time.Time, bool, error) {
	times, err := ReadCollectedTimes(dataDir, taskRef, window)
	if err != nil {
		return time.Time{}, false, err
	}
	files, err := WindowFiles(dataDir, taskRef, window)
	if err != nil {
		return time.Time{}, false, err
	}
	sums, err := naming.SumFiles(files)
	if err != nil {
		return time.Time{}, false, err
	}
	latest, ok := times.Window(sums)
	return latest.UTC(), ok, nil
}

// MarkCollected records a successful local collection and computes its due date.
func MarkCollected(task *Task, at time.Time) {
	collected := at
	task.LastCollected = &collected
	task.NextDue = domain.NextDue(&collected, task.Interval)
}
