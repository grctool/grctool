// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package requests

import (
	"os"
	"path/filepath"

	"github.com/grctool/grctool/internal/naming"
)

// EvidenceWindowDir is the directory of one task window under a data directory.
// See naming.EvidenceWindowDir for the rule.
func EvidenceWindowDir(dataDir, taskRef, window string) (string, error) {
	return naming.EvidenceWindowDir(filepath.Join(dataDir, "evidence"), taskRef, window)
}

func matchingEvidenceDirs(dataDir, taskRef string) ([]string, error) {
	return naming.EvidenceTaskDirs(filepath.Join(dataDir, "evidence"), taskRef)
}

func resolveRawSource(dataDir, taskRef, window, rel string) string {
	dirs, err := matchingEvidenceDirs(dataDir, taskRef)
	if err == nil {
		for _, dir := range dirs {
			candidate := filepath.Join(dir, window, filepath.FromSlash(rel))
			info, statErr := os.Stat(candidate)
			if statErr == nil && !info.IsDir() {
				return candidate
			}
		}
	}
	return filepath.Join(dataDir, "evidence", taskRef, window, filepath.FromSlash(rel))
}
