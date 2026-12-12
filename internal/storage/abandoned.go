// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// abandoned is a record or a document being written, which the rename to its
// own name never followed.
var abandoned = regexp.MustCompile(`^.+\.(json|md)\.[0-9]+\.tmp$`)

const abandonedAge = time.Hour

// removeAbandoned removes, before the first save to a collection, what ended
// commands left beside its records while writing them. A command writes a
// record in an instant, and under the data lock, so an hour is ample. Failing
// to remove one is no reason not to save.
func (us *Storage) removeAbandoned(collection string) {
	if _, done := us.cleaned.LoadOrStore(collection, true); done {
		return
	}
	RemoveAbandoned(filepath.Join(us.fileStorage.baseDir, collection))
}

// RemoveAbandoned removes such files from one folder of records or documents.
func RemoveAbandoned(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !abandoned.MatchString(entry.Name()) {
			continue
		}
		if info, err := entry.Info(); err == nil && time.Since(info.ModTime()) > abandonedAge {
			_ = os.Remove(filepath.Join(dir, entry.Name())) // #nosec G104 -- A leftover that stays is harmless.
		}
	}
}
