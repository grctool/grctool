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
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	// TaskDirNameFormat is the format string for evidence task directory names.
	// Format: {SanitizedTaskName}_{ReferenceID}_{TugboatID}
	TaskDirNameFormat = "%s_%s_%s"

	// TaskDirNamePattern is the regex pattern for parsing evidence task directory names.
	// Matches: TaskName_ET-XXXX_TugboatID
	TaskDirNamePattern = `(?s)^(.+)_(ET-\d{4})_(\d+)$`

	// MaxTaskNameLength is the maximum length for sanitized task names.
	MaxTaskNameLength = 100

	// SubfolderSubmitted is the hidden folder for submitted files (moved after upload to prevent resubmission)
	SubfolderSubmitted = ".submitted"

	// SubfolderArchive is the folder for evidence synced FROM Tugboat
	SubfolderArchive = "archive"
)

var (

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

// MatchesTaskRef reports whether a folder name belongs to the task, judged by
// the name alone. See ClassifyFolder.
func MatchesTaskRef(dirName, taskRef string) bool {
	ref, form := ClassifyFolder(dirName, noRecords)
	return taskRef != "" && form != UnclearFolder && (ref == taskRef || otherSchemeMatch(dirName, taskRef))
}

// ExtractTaskRef returns the task reference a folder name belongs to, judged by
// the name alone, or "" when it names none. See ClassifyFolder.
func ExtractTaskRef(dirName string) string {
	ref, _ := ClassifyFolder(dirName, noRecords)
	return ref
}

func noRecords() TaskRecords { return nil }

// EvidenceWindowDir is where one window of a task's evidence is written. Every
// command that writes a window uses it; TaskWindowFiles reads one.
//
// The layout is <evidenceRoot>/<ref>/<window>. A window that already exists in
// an older directory stays there, so evidence is never split or moved. If the
// window exists in more than one directory, the first that holds evidence wins,
// older directories before <ref>.
func EvidenceWindowDir(evidenceRoot, taskRef, window string) (string, error) {
	if err := checkComponents(taskRef, window); err != nil {
		return "", err
	}
	folders, err := ReadFolders(evidenceRoot)
	if err != nil {
		return "", err
	}
	// Nothing is read from or written to a window that says it is another one.
	if misplaced := folders.Misplaced(taskRef, window); len(misplaced) > 0 {
		return "", misplaced[0]
	}
	dirs := folders.TaskDirs(taskRef)
	first := ""
	for _, dir := range dirs {
		candidate := filepath.Join(dir, window)
		if err := CheckEvidenceLinks(evidenceRoot, candidate); err != nil {
			return "", err
		}
		if info, err := os.Stat(candidate); err != nil || !info.IsDir() {
			continue
		}
		// A window that cannot be read is not passed over.
		if files, err := WindowFiles(candidate); err != nil || HasEvidence(files) {
			return candidate, nil
		}
		if first == "" {
			first = candidate
		}
	}
	if first != "" {
		return first, nil
	}
	// Never write into a <ref> folder that turned out to be another's, or
	// unclear: the evidence would not be read back.
	if _, err := os.Lstat(filepath.Join(evidenceRoot, taskRef)); err == nil {
		switch owner := ownerOf(evidenceRoot, taskRef, recordsOf(evidenceRoot)); {
		case owner.form == UnclearFolder:
			return "", fmt.Errorf("cannot use evidence/%s: %s", taskRef, owner.unclear)
		case owner.ref != "" && owner.ref != taskRef:
			return "", fmt.Errorf("cannot use %s: its files record %s; move them into evidence/%s/",
				filepath.Join(evidenceRoot, taskRef), owner.ref, owner.ref)
		}
	}
	return filepath.Join(evidenceRoot, taskRef, window), nil
}

// PlainWindowDir is the place of a task window below a folder that is not the
// evidence folder: <root>/<ref>/<window>. Nothing below root is read.
func PlainWindowDir(root, taskRef, window string) (string, error) {
	if err := checkComponents(taskRef, window); err != nil {
		return "", err
	}
	return filepath.Join(root, taskRef, window), nil
}
