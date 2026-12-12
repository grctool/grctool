// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package requests

import (
	"path/filepath"

	"github.com/grctool/grctool/internal/naming"
)

// EvidenceWindowDir is where one task window under a data directory is written.
// See naming.EvidenceWindowDir for the rule.
func EvidenceWindowDir(dataDir, taskRef, window string) (string, error) {
	return naming.EvidenceWindowDir(filepath.Join(dataDir, "evidence"), taskRef, window)
}

// WindowFiles is every file of a task window. See naming.TaskWindowFiles.
func WindowFiles(dataDir, taskRef, window string) ([]naming.WindowFile, error) {
	return naming.TaskWindowFiles(filepath.Join(dataDir, "evidence"), taskRef, window)
}
