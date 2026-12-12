// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package requests

import (
	"slices"

	"github.com/grctool/grctool/internal/naming"
)

// WindowState is how a window's evidence files compare with its record.
type WindowState struct {
	// HasEvidence is true when the window has a file, submitted and archived
	// files included.
	HasEvidence bool
	// OutOfDate is true when the files differ from those the stored
	// evaluation covered. Evaluations stored without checksums are never out
	// of date.
	OutOfDate bool
}

// CheckWindow reads the window's files and compares them with the record. Pass
// a zero record for a window that has none.
func CheckWindow(dataDir string, taskRef, window string, rec Collection) (WindowState, error) {
	dir, err := EvidenceWindowDir(dataDir, taskRef, window)
	if err != nil {
		return WindowState{}, err
	}
	files, err := naming.WindowFiles(dir)
	if err != nil {
		return WindowState{}, err
	}
	state := WindowState{HasEvidence: len(files) > 0}
	if rec.Evaluation == nil || len(rec.Evaluation.Files) == 0 {
		return state, nil
	}
	current, err := naming.SumWindowFiles(dir)
	if err != nil {
		return WindowState{}, err
	}
	state.OutOfDate = !slices.Equal(current, rec.Evaluation.Files)
	return state, nil
}
