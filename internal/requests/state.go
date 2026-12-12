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
	var current []naming.FileSum
	if naming.Unreadable(files) == nil && rec.Evaluation != nil && len(rec.Evaluation.Files) > 0 {
		if current, err = naming.SumFiles(files); err != nil {
			return WindowState{}, err
		}
	}
	return windowState(files, current, rec), nil
}

// windowState compares files, and their sums in SumFiles order, with a record.
func windowState(files []naming.WindowFile, current []naming.FileSum, rec Collection) WindowState {
	state := WindowState{HasEvidence: naming.HasEvidence(files), Unreadable: naming.Unreadable(files)}
	if state.Unreadable != nil || rec.Evaluation == nil {
		return state
	}
	// Earlier builds listed the collection plan with the evidence. Such an
	// entry is dropped unless a file that counts now has its name.
	covered := slices.DeleteFunc(slices.Clone(rec.Evaluation.Files), func(sum naming.FileSum) bool {
		return naming.IsPlanFile(sum.Name) && !slices.ContainsFunc(files, func(file naming.WindowFile) bool {
			return file.Name == sum.Name
		})
	})
	if len(covered) == 0 {
		return state
	}
	covered = naming.SortSums(covered)
	state.OutOfDate = !slices.Equal(current, covered)
	return state
}
