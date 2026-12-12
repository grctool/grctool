// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package requests

import (
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/filelock"
	"github.com/grctool/grctool/internal/models"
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
		formats := formatsOf(dataDir, result.TaskRef, result.Window)
		applyEvaluation(&rec, result)
		rec.Formats = formats
		cols.Put(rec)
		return SaveCollections(dataDir, cols)
	})
}

func applyEvaluation(rec *Collection, result *models.EvaluationResult) {
	rec.Evaluated = true
	rec.Score = result.OverallScore
	rec.Pass = result.Passed()
	rec.Evaluation = result
}

// formatsOf lists the file formats of a window's evidence.
func formatsOf(dataDir, taskRef, window string) []string {
	files, err := WindowFiles(dataDir, taskRef, window)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	for _, file := range files {
		if file.Err == nil {
			seen[FileFormat(file.Name)] = true
		}
	}
	formats := make([]string, 0, len(seen))
	for f := range seen {
		formats = append(formats, f)
	}
	sort.Strings(formats)
	return formats
}

// FileFormat is a file's format as shown for a window, such as "md".
func FileFormat(name string) string {
	if format := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), ".")); format != "" {
		return format
	}
	return "unknown"
}
