// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package requests

import (
	"os"
	"path/filepath"
	"sort"
	"unicode"

	"github.com/grctool/grctool/internal/naming"
)

// CaptureDir is the evidence directory a capture writes into. An existing
// generation directory is reused. A new numeric-id task uses the same
// {name}_{ref}_{id} directory evidence generation creates. Otherwise the
// directory is the task reference, which the scanner also matches.
func CaptureDir(dataDir, taskRef, taskName, taskID string) (string, error) {
	dirs, err := matchingEvidenceDirs(dataDir, taskRef)
	if err != nil {
		return "", err
	}
	if len(dirs) > 0 {
		return dirs[0], nil
	}
	root := filepath.Join(dataDir, "evidence")
	if taskName != "" && numericID(taskID) {
		return filepath.Join(root, naming.GetEvidenceTaskDirName(taskName, taskRef, taskID)), nil
	}
	return filepath.Join(root, taskRef), nil
}

func numericID(id string) bool {
	if id == "" {
		return false
	}
	for _, r := range id {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

// matchingEvidenceDirs returns task evidence directories, generation-style
// names before a bare reference directory.
func matchingEvidenceDirs(dataDir, taskRef string) ([]string, error) {
	root := filepath.Join(dataDir, "evidence")
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var dirs []string
	for _, entry := range entries {
		if entry.IsDir() && naming.MatchesTaskRef(entry.Name(), taskRef) {
			dirs = append(dirs, filepath.Join(root, entry.Name()))
		}
	}
	sort.Slice(dirs, func(i, j int) bool {
		bi, bj := filepath.Base(dirs[i]), filepath.Base(dirs[j])
		bareI, bareJ := bi == taskRef, bj == taskRef
		if bareI != bareJ {
			return !bareI
		}
		return bi < bj
	})
	return dirs, nil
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
