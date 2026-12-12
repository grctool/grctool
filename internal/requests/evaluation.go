// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package requests

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/filelock"
	"github.com/grctool/grctool/internal/models"
	"github.com/grctool/grctool/internal/naming"
	"github.com/grctool/grctool/internal/registry"
)

// SaveEvaluation stores a window's evaluation on its collection record, where
// evidence update, evidence review and evidence package read it. A window that
// has no record yet gets one, dated by its newest evidence file.
func SaveEvaluation(dataDir string, result *models.EvaluationResult) error {
	return filelock.With(registry.LockPath(dataDir), 30*time.Second, func() error {
		cols, err := LoadCollections(dataDir)
		if err != nil {
			return err
		}
		rec, ok := cols.Find(result.TaskRef, result.Window)
		if !ok {
			rec = Collection{TaskRef: result.TaskRef, Window: result.Window}
		}
		formats, newest := windowContents(dataDir, result.TaskRef, result.Window)
		applyEvaluation(&rec, result)
		rec.Formats = formats
		if rec.CollectedAt.IsZero() {
			rec.CollectedAt = newest
		}
		cols.Put(rec)
		return SaveCollections(dataDir, cols)
	})
}

func applyEvaluation(rec *Collection, result *models.EvaluationResult) {
	rec.Evaluated = true
	rec.Score = result.OverallScore
	rec.Pass = result.OverallStatus == models.EvaluationPass || result.OverallStatus == models.EvaluationWarning
	rec.Evaluation = result
}

// windowContents lists the file formats of a window's evidence, submitted files
// included, and the newest modification time among them.
func windowContents(dataDir, taskRef, window string) ([]string, time.Time) {
	var newest time.Time
	dir, err := EvidenceWindowDir(dataDir, taskRef, window)
	if err != nil {
		return nil, newest
	}
	seen := map[string]bool{}
	for _, sub := range []string{dir, filepath.Join(dir, naming.SubfolderSubmitted)} {
		entries, err := os.ReadDir(sub)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "collection_plan") {
				continue
			}
			format := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
			if format == "" {
				format = "unknown"
			}
			seen[format] = true
			if info, err := entry.Info(); err == nil && info.ModTime().After(newest) {
				newest = info.ModTime().UTC()
			}
		}
	}
	formats := make([]string, 0, len(seen))
	for f := range seen {
		formats = append(formats, f)
	}
	sort.Strings(formats)
	return formats, newest
}
