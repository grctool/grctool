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
	// Unreadable names a file that cannot be read, so the stored evaluation
	// cannot be checked.
	Unreadable error
}

// CheckWindow reads the window's files and compares them with the record. Pass
// a zero record for a window that has none.
func CheckWindow(dataDir string, taskRef, window string, rec Collection) (WindowState, error) {
	files, err := WindowFiles(dataDir, taskRef, window)
	if err != nil {
		return WindowState{}, err
	}
	state := WindowState{HasEvidence: naming.HasEvidence(files), Unreadable: naming.Unreadable(files)}
	if state.Unreadable != nil || rec.Evaluation == nil {
		return state, nil
	}
	// Earlier builds listed the collection plan with the evidence.
	covered := slices.DeleteFunc(slices.Clone(rec.Evaluation.Files), func(sum naming.FileSum) bool {
		return naming.IsPlanFile(sum.Name)
	})
	if len(covered) == 0 {
		return state, nil
	}
	current, err := naming.SumFiles(files)
	if err != nil {
		return WindowState{}, err
	}
	state.OutOfDate = !slices.Equal(current, covered)
	return state, nil
}
