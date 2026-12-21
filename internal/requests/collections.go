// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package requests

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/models"
)

// ToolRun is one tool execution stored on a collection record.
type ToolRun struct {
	Name   string            `json:"name"`
	Params map[string]string `json:"params,omitempty"`
	Source map[string]string `json:"source,omitempty"`
	// SHA256 is the digest of the output saved in the window.
	SHA256 string `json:"sha256,omitempty"`
	// File is the name the output was saved under, when the usual name of the
	// tool's file was taken.
	File string `json:"file,omitempty"`
}

// FileName is the window file that holds this run's output.
func (r ToolRun) FileName() string {
	if r.File != "" {
		return r.File
	}
	return ToolFileName(r.Name)
}

// Collection is one captured window for one evidence task. Later windows are
// appended. A second record for the same task and window is not written.
type Collection struct {
	TaskRef     string    `json:"task_ref"`
	Window      string    `json:"window"`
	CollectedAt time.Time `json:"collected_at,omitzero"`
	Tools       []string  `json:"tools,omitempty"`
	ToolRuns    []ToolRun `json:"tool_runs,omitempty"`
	Summary     string    `json:"summary,omitempty"`
	// SummaryVersion says how Summary was made. Records without it were written
	// by earlier versions, which cut tool output short.
	SummaryVersion int     `json:"summary_version,omitempty"`
	Score          float64 `json:"score,omitempty"`
	Pass           bool    `json:"pass,omitempty"`
	Evaluated      bool    `json:"evaluated"`
	// Formats are the file formats of the window's evidence, such as "md".
	Formats []string `json:"formats,omitempty"`
	// Evaluation is the full result behind Score and Pass. Records written
	// before it was stored have only those two.
	Evaluation *models.EvaluationResult `json:"evaluation,omitempty"`
}

// digestSummaryVersion marks a summary made of readable digests.
const digestSummaryVersion = 2

// Collections is the package record of what was gathered, separate from the
// evidence files themselves.
type Collections struct {
	Records []Collection `json:"records"`
}

func collectionsPath(dataDir string) string {
	return filepath.Join(dataDir, "docs", "evidence_collections.json")
}

// LoadCollections reads the package records. A missing file is empty.
func LoadCollections(dataDir string) (Collections, error) {
	data, err := os.ReadFile(collectionsPath(dataDir))
	if err != nil {
		if os.IsNotExist(err) {
			return Collections{}, nil
		}
		return Collections{}, fmt.Errorf("read evidence collections: %w", err)
	}
	var cols Collections
	if err := json.Unmarshal(data, &cols); err != nil {
		return Collections{}, fmt.Errorf("parse evidence collections: %w", err)
	}
	for i := range cols.Records {
		cols.Records[i].correct()
	}
	return cols, nil
}

// correct mends what earlier versions stored: a warning was recorded as a pass,
// and scoring a window nobody collected recorded the time of that as its
// collection.
func (c *Collection) correct() {
	if c.Evaluation != nil {
		c.Pass = c.Evaluation.Passed()
	} else if c.Score < passMark {
		c.Pass = false
	}
	if len(c.Tools) == 0 && len(c.ToolRuns) == 0 && c.Summary == "" {
		c.CollectedAt = time.Time{}
	}
}

// notPassed says that the stored evaluation did not pass, or returns "".
func (c Collection) notPassed() string {
	switch {
	case !c.Evaluated || c.Pass:
		return ""
	case c.Score < passMark:
		return fmt.Sprintf("Did not pass: the score %.1f is below the pass mark of %d.", c.Score, passMark)
	}
	return fmt.Sprintf("Did not pass: the score %.1f meets the pass mark of %d, but a high-severity or critical issue stops it passing.", c.Score, passMark)
}

// passMark is the lowest score that passes.
const passMark = 70

// SaveCollections writes the package records atomically.
func SaveCollections(dataDir string, cols Collections) error {
	if cols.Records == nil {
		cols.Records = []Collection{}
	}
	data, err := json.MarshalIndent(cols, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	path := collectionsPath(dataDir)
	return config.WriteNewFile(path, data, 0o600)
}

// Find returns the record for a task and window.
func (c Collections) Find(taskRef, window string) (Collection, bool) {
	for _, rec := range c.Records {
		if rec.TaskRef == taskRef && rec.Window == window {
			return rec, true
		}
	}
	return Collection{}, false
}

// ForTasks returns the records for those tasks in collection-period order.
// An empty task list returns no records.
func (c Collections) ForTasks(taskRefs []string) []Collection {
	if len(taskRefs) == 0 {
		return nil
	}
	allow := map[string]bool{}
	for _, ref := range taskRefs {
		allow[ref] = true
	}
	var out []Collection
	for _, rec := range c.Records {
		if allow[rec.TaskRef] {
			out = append(out, rec)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		ti, okI := WindowStart(out[i].Window)
		tj, okJ := WindowStart(out[j].Window)
		if okI && okJ && !ti.Equal(tj) {
			return ti.Before(tj)
		}
		if okI != okJ {
			return okI
		}
		if out[i].Window != out[j].Window {
			return out[i].Window < out[j].Window
		}
		if out[i].TaskRef != out[j].TaskRef {
			return out[i].TaskRef < out[j].TaskRef
		}
		return out[i].CollectedAt.Before(out[j].CollectedAt)
	})
	return out
}

// Put inserts or replaces the record for its task and window.
func (c *Collections) Put(rec Collection) {
	for i := range c.Records {
		if c.Records[i].TaskRef == rec.TaskRef && c.Records[i].Window == rec.Window {
			c.Records[i] = rec
			return
		}
	}
	c.Records = append(c.Records, rec)
}
