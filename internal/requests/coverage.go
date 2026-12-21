// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package requests

import (
	"strings"
	"time"
	"unicode"
)

// Task is the slice of an evidence task the request list needs.
type Task struct {
	Reference     string
	ID            string
	ExternalIDs   map[string]string
	Name          string
	Interval      string
	LastCollected *time.Time
	NextDue       *time.Time
}

// CoverageStatus says how much of a mapped request has evidence.
type CoverageStatus string

const (
	StatusCovered    CoverageStatus = "covered"             // every task has evidence
	StatusPartly     CoverageStatus = "partly covered"      // some tasks have
	StatusNoEvidence CoverageStatus = "mapped, no evidence" // no task has
)

// TaskCoverage is one mapped task and whether its window has evidence.
type TaskCoverage struct {
	TaskRef     string
	Window      string
	HasEvidence bool
	Reason      string `json:",omitempty"` // why not
}

// Covered is a request that has at least one mapped task. Status says whether
// those tasks have evidence.
type Covered struct {
	Request  Request
	TaskRefs []string
	Status   CoverageStatus
	Tasks    []TaskCoverage
}

// Coverage is the gap report for one audit period. Covered lists every mapped
// request, also those whose evidence is missing.
type Coverage struct {
	Uncovered []Request
	Covered   []Covered
	Unused    []Task
}

// CoverageInput is what a coverage report is made from.
type CoverageInput struct {
	DataDir string
	Period  string
	Window  string // for every task, instead of each task's current window
	Now     time.Time
	Catalog Catalog
	Tasks   []Task
}

// Cover reports which requests in the period have a task, which of those tasks
// have evidence in their window, and which tasks support no request in that
// period. It writes nothing.
func Cover(in CoverageInput) Coverage {
	var cov Coverage
	used := map[string]TaskCoverage{}
	for _, req := range in.Catalog.InPeriod(in.Period) {
		if len(req.TaskRefs) == 0 {
			cov.Uncovered = append(cov.Uncovered, req)
			continue
		}
		item := Covered{Request: req, TaskRefs: append([]string(nil), req.TaskRefs...), Status: StatusPartly}
		with := 0
		for _, ref := range req.TaskRefs {
			task, known := used[ref]
			if !known {
				task = taskCoverage(in, ref)
				used[ref] = task
			}
			if task.HasEvidence {
				with++
			}
			item.Tasks = append(item.Tasks, task)
		}
		switch with {
		case 0:
			item.Status = StatusNoEvidence
		case len(item.Tasks):
			item.Status = StatusCovered
		}
		cov.Covered = append(cov.Covered, item)
	}
	for _, task := range in.Tasks {
		if _, known := used[task.Reference]; !known {
			cov.Unused = append(cov.Unused, task)
		}
	}
	return cov
}

// taskCoverage looks at the window evidence package would pack. What counts as
// evidence is what evidence update takes for it.
func taskCoverage(in CoverageInput, ref string) TaskCoverage {
	out := TaskCoverage{TaskRef: ref}
	var err error
	if out.Window, err = windowForRef(PackageInput{DataDir: in.DataDir, Window: in.Window, Now: in.Now, Tasks: in.Tasks}, ref); err != nil {
		out.Reason = err.Error()
		return out
	}
	state, err := CheckWindow(in.DataDir, ref, out.Window, Collection{})
	switch {
	case err != nil:
		out.Reason = err.Error()
	case state.Unreadable != nil:
		out.Reason = state.Unreadable.Error()
	case !state.HasEvidence:
		out.Reason = "no evidence in " + out.Window
	case state.Rejected != "":
		out.Reason = state.Rejected
	default:
		out.HasEvidence = true
	}
	return out
}

// Suggestion is a title-similarity candidate. It is not a mapping.
type Suggestion struct {
	RequestID string
	TaskRef   string
	TaskName  string
	Reason    string
}

// Suggest lists tasks whose names share words with an uncovered or partly
// described request. Already-mapped pairs are omitted. Nothing is written.
func Suggest(period string, catalog Catalog, tasks []Task) []Suggestion {
	var out []Suggestion
	for _, req := range catalog.InPeriod(period) {
		mapped := map[string]bool{}
		for _, ref := range req.TaskRefs {
			mapped[ref] = true
		}
		for _, task := range tasks {
			if mapped[task.Reference] {
				continue
			}
			if !similar(req.Statement, task.Name) {
				continue
			}
			out = append(out, Suggestion{
				RequestID: req.ID,
				TaskRef:   task.Reference,
				TaskName:  task.Name,
				Reason:    "title similarity",
			})
		}
	}
	return out
}

func similar(statement, name string) bool {
	left := words(statement)
	right := words(name)
	if len(left) == 0 || len(right) == 0 {
		return false
	}
	for w := range left {
		if len(w) < 4 {
			continue
		}
		if _, ok := right[w]; ok {
			return true
		}
	}
	return false
}

func words(s string) map[string]struct{} {
	out := map[string]struct{}{}
	var b strings.Builder
	flush := func() {
		if b.Len() == 0 {
			return
		}
		out[b.String()] = struct{}{}
		b.Reset()
	}
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			continue
		}
		flush()
	}
	flush()
	return out
}
