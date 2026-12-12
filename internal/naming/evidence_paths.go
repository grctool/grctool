// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Package naming provides unified naming conventions for GRCTool directory structures.
package naming

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	// TaskDirNameFormat is the format string for evidence task directory names.
	// Format: {SanitizedTaskName}_{ReferenceID}_{TugboatID}
	TaskDirNameFormat = "%s_%s_%s"

	// TaskDirNamePattern is the regex pattern for parsing evidence task directory names.
	// Matches: TaskName_ET-XXXX_TugboatID
	TaskDirNamePattern = `^(.+)_(ET-\d{4})_(\d+)$`

	// MaxTaskNameLength is the maximum length for sanitized task names.
	MaxTaskNameLength = 100

	// SubfolderSubmitted is the hidden folder for submitted files (moved after upload to prevent resubmission)
	SubfolderSubmitted = ".submitted"

	// SubfolderArchive is the folder for evidence synced FROM Tugboat
	SubfolderArchive = "archive"
)

var (
	// refDirRegex matches a generation directory whose id is not numeric,
	// such as a native task's {name}_{ref}_local-99.
	refDirRegex = regexp.MustCompile(`^.*_(ET-\d{4})_[^_]+$`)

	// taskDirRegex is compiled once for parsing directory names.
	taskDirRegex = regexp.MustCompile(TaskDirNamePattern)

	// unsafeCharsRegex matches characters that are not safe for filesystem names.
	unsafeCharsRegex = regexp.MustCompile(`[^a-zA-Z0-9\s\-_()\[\]]`)

	// multipleUnderscoresRegex matches consecutive underscores.
	multipleUnderscoresRegex = regexp.MustCompile(`_{2,}`)
)

// GetEvidenceTaskDirName generates a standardized directory name for an evidence task.
// The format is: {SanitizedTaskName}_{ReferenceID}_{TugboatID}
// Example: "GitHub Access Controls_ET-0001_328031"
func GetEvidenceTaskDirName(taskName, taskRef, tugboatID string) string {
	sanitized := SanitizeTaskName(taskName)
	return fmt.Sprintf(TaskDirNameFormat, sanitized, taskRef, tugboatID)
}

// ParseEvidenceTaskDirName parses a directory name back into its components.
// Returns the task name, task reference ID, and Tugboat ID.
// If the directory name doesn't match the expected pattern, returns empty strings.
func ParseEvidenceTaskDirName(dirName string) (name string, ref string, tugboatID string) {
	matches := taskDirRegex.FindStringSubmatch(dirName)
	if len(matches) < 4 {
		return "", "", ""
	}

	// Convert underscores back to spaces for the name
	name = strings.ReplaceAll(matches[1], "_", " ")
	ref = matches[2]
	tugboatID = matches[3]

	return name, ref, tugboatID
}

// SanitizeTaskName converts a task name into a filesystem-safe format.
// Rules:
// - Keeps only alphanumeric characters, spaces, hyphens, underscores, parentheses, and brackets
// - Replaces unsafe characters (and spaces) with underscores
// - Removes consecutive underscores
// - Trims leading/trailing underscores
// - Limits length to MaxTaskNameLength characters
func SanitizeTaskName(name string) string {
	// Replace unsafe characters with underscores
	safe := unsafeCharsRegex.ReplaceAllString(name, "_")

	// Replace spaces with underscores
	safe = strings.ReplaceAll(safe, " ", "_")

	// Remove multiple consecutive underscores
	safe = multipleUnderscoresRegex.ReplaceAllString(safe, "_")

	// Trim underscores from start and end
	safe = strings.Trim(safe, "_")

	// Limit length
	if len(safe) > MaxTaskNameLength {
		safe = safe[:MaxTaskNameLength]
		// Ensure we don't end with an underscore after truncation
		safe = strings.TrimSuffix(safe, "_")
	}

	return safe
}

// MatchesTaskRef checks if a directory name contains the given task reference.
// This is useful for finding directories when you only have the reference ID.
// Returns true if:
//   - The directory name exactly matches the task reference (e.g., "ET-0001")
//   - The directory name contains the task reference in the generation position
//     (e.g., "TaskName_ET-0001_328031" or "TaskName_ET-0001_local-99")
func MatchesTaskRef(dirName, taskRef string) bool {
	if taskRef == "" {
		return false
	}
	if dirName == taskRef {
		return true
	}
	// Try parsing to see if the reference matches
	_, ref, _ := ParseEvidenceTaskDirName(dirName)
	if ref == taskRef {
		return true
	}
	// Generation directories are {name}_{ref}_{id}. The id is not always numeric.
	return strings.Contains(dirName, "_"+taskRef+"_")
}

// ExtractTaskRef extracts the task reference ID from a directory name.
// Returns empty string if no valid reference is found.
func ExtractTaskRef(dirName string) string {
	matches := taskDirRegex.FindStringSubmatch(dirName)
	if len(matches) < 3 {
		// Try to match just the reference ID if directory is exactly the ref
		refPattern := regexp.MustCompile(`^(ET-\d{4})$`)
		refMatches := refPattern.FindStringSubmatch(dirName)
		if len(refMatches) >= 2 {
			return refMatches[1]
		}
		if native := refDirRegex.FindStringSubmatch(dirName); len(native) >= 2 {
			return native[1]
		}
		return ""
	}
	// Reference is now in position 2 (TaskName_ET-XXXX_TugboatID)
	return matches[2]
}

// EvidenceTaskDirs returns the existing directories under evidenceRoot that hold
// a task's evidence: older {name}_{ref}_{id} directories first, then the <ref>
// directory. A missing evidence root has none.
func EvidenceTaskDirs(evidenceRoot, taskRef string) ([]string, error) {
	entries, err := os.ReadDir(evidenceRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() && MatchesTaskRef(entry.Name(), taskRef) {
			names = append(names, entry.Name())
		}
	}
	sort.Slice(names, func(i, j int) bool {
		if (names[i] == taskRef) != (names[j] == taskRef) {
			return names[j] == taskRef
		}
		return names[i] < names[j]
	})
	dirs := make([]string, len(names))
	for i, name := range names {
		dirs[i] = filepath.Join(evidenceRoot, name)
	}
	return dirs, nil
}

// EvidenceWindowDir is where one window of a task's evidence lives. Every
// command that reads or writes a window uses it.
//
// The layout is <evidenceRoot>/<ref>/<window>. A window that already exists in
// an older {name}_{ref}_{id} directory stays there, so evidence is never split
// or moved. If the window exists in more than one directory, the first that
// holds evidence wins, older directories before <ref>; a directory holding only
// pipeline state does not outrank one holding evidence.
func EvidenceWindowDir(evidenceRoot, taskRef, window string) (string, error) {
	for _, part := range []string{taskRef, window} {
		if part == "" || part == "." || part == ".." || strings.ContainsAny(part, `/\`) {
			return "", fmt.Errorf("invalid evidence path component %q", part)
		}
	}
	dirs, err := EvidenceTaskDirs(evidenceRoot, taskRef)
	if err != nil {
		return "", err
	}
	first := ""
	for _, dir := range dirs {
		candidate := filepath.Join(dir, window)
		if info, err := os.Stat(candidate); err != nil || !info.IsDir() {
			continue
		}
		found, err := holdsEvidence(candidate)
		if err != nil {
			return "", err
		}
		if found {
			return candidate, nil
		}
		if first == "" {
			first = candidate
		}
	}
	if first != "" {
		return first, nil
	}
	return filepath.Join(evidenceRoot, taskRef, window), nil
}

// holdsEvidence reports whether a window directory has a file that is evidence:
// a visible file, including ones already moved to .submitted/.
func holdsEvidence(windowDir string) (bool, error) {
	found := false
	err := filepath.WalkDir(windowDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		hidden := strings.HasPrefix(d.Name(), ".")
		if d.IsDir() {
			if path != windowDir && hidden && d.Name() != SubfolderSubmitted {
				return filepath.SkipDir
			}
			return nil
		}
		if !hidden {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found, err
}
