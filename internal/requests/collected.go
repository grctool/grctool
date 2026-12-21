// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package requests

import (
	"path/filepath"

	"github.com/grctool/grctool/internal/naming"
)

// CollectedTimes are the collection times recorded for the files of a task.
type CollectedTimes = naming.CollectedTimes

// ReadCollectedTimes reads what was recorded when the window's files were
// written: by the evidence writer, or by the tools evidence update ran.
func ReadCollectedTimes(dataDir, taskRef, window string) (CollectedTimes, error) {
	folders, err := naming.ReadFolders(filepath.Join(dataDir, "evidence"))
	if err != nil {
		return CollectedTimes{}, err
	}
	files, err := folders.WindowFiles(taskRef, window)
	if err != nil {
		return CollectedTimes{}, err
	}
	return folders.CollectedTimes(taskRef, naming.WindowsOf(window, files)...), nil
}
