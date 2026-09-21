// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package requests

import (
	"strings"
	"unicode"
)

// Task is the slice of an evidence task the request list needs.
type Task struct {
	Reference string
	Name      string
	Interval  string
}

// Covered is a request that has at least one mapped task.
type Covered struct {
	Request  Request
	TaskRefs []string
}

// Coverage is the gap report for one audit period.
type Coverage struct {
	Uncovered []Request
	Covered   []Covered
	Unused    []Task
}

// Cover reports which requests in the period are mapped, which are not, and
// which tasks support no request in that period.
func Cover(period string, catalog Catalog, tasks []Task) Coverage {
	var cov Coverage
	used := map[string]bool{}
	for _, req := range catalog.InPeriod(period) {
		if len(req.TaskRefs) == 0 {
			cov.Uncovered = append(cov.Uncovered, req)
			continue
		}
		cov.Covered = append(cov.Covered, Covered{Request: req, TaskRefs: append([]string(nil), req.TaskRefs...)})
		for _, ref := range req.TaskRefs {
			used[ref] = true
		}
	}
	for _, task := range tasks {
		if !used[task.Reference] {
			cov.Unused = append(cov.Unused, task)
		}
	}
	return cov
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
