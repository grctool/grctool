// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package naming

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// Which task a folder under evidence/ belongs to is decided here and nowhere
// else. A reference found somewhere inside a name never decides it.

// FolderForm is how a folder under the evidence root names its task.
type FolderForm int

const (
	// NotTaskFolder names no task.
	NotTaskFolder FolderForm = iota
	// ReferenceFolder is <ref>.
	ReferenceFolder
	// GenerationFolder is <name>_<ref>_<id>; the last reference and ID decide.
	GenerationFolder
	// LegacyFolder is <ref>_<name>.
	LegacyFolder
	// UnclearFolder could belong to more than one task, or to none. It is
	// reported and left alone.
	UnclearFolder
)

var (
	refOnlyRegex    = regexp.MustCompile(`^ET-\d{4,}$`)
	refTokenRegex   = regexp.MustCompile(`ET-\d{4,}`)
	LegacyDirRegex  = regexp.MustCompile(`^(ET-\d{4,})_(.+)$`)
	lastRefDirRegex = regexp.MustCompile(`^.*_(ET-\d{4,})_(.+)$`)
	taskIDRegex     = regexp.MustCompile(`^(\d+|local-[0-9A-Za-z]+)$`)
)

// TaskRecords maps a task reference to the IDs its task records have.
type TaskRecords map[string]map[string]bool

// ClassifyFolder decides which task a folder name belongs to. records is read
// only when the name alone does not settle it.
func ClassifyFolder(name string, records func() TaskRecords) (string, FolderForm) {
	if strings.HasPrefix(name, ".") {
		return "", NotTaskFolder
	}
	if refOnlyRegex.MatchString(name) {
		return name, ReferenceFolder
	}
	legacy := ""
	if m := LegacyDirRegex.FindStringSubmatch(name); m != nil {
		legacy = m[1]
	}
	if m := lastRefDirRegex.FindStringSubmatch(name); m != nil {
		ref, id := m[1], m[2]
		if taskIDRegex.MatchString(id) || records()[ref][id] {
			// The name also starts with another task's reference: the task
			// records, when there are any, must confirm the ending.
			if legacy != "" && legacy != ref {
				if known := records(); len(known) > 0 && !known[ref][id] {
					return "", UnclearFolder
				}
			}
			return ref, GenerationFolder
		}
	}
	if legacy != "" {
		return legacy, LegacyFolder
	}
	if refTokenRegex.MatchString(name) {
		return "", UnclearFolder
	}
	return "", NotTaskFolder
}

var (
	taskRecordDirs sync.Map // evidence root -> directory of task records
	reported       sync.Map // unclear folder paths already reported
)

// RegisterTaskRecords tells the classifier where a data directory keeps its
// task records, when that is not <dataDir>/docs/evidence_tasks/json.
func RegisterTaskRecords(dataDir, recordsDir string) {
	taskRecordDirs.Store(filepath.Clean(filepath.Join(dataDir, "evidence")), filepath.Clean(recordsDir))
}

// loadTaskRecords reads the task records that belong to an evidence root.
func loadTaskRecords(evidenceRoot string) TaskRecords {
	dir := filepath.Join(filepath.Dir(filepath.Clean(evidenceRoot)), "docs", "evidence_tasks", "json")
	if registered, ok := taskRecordDirs.Load(filepath.Clean(evidenceRoot)); ok {
		dir = registered.(string)
	}
	records := TaskRecords{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return records
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		var task struct {
			ID        any    `json:"id"`
			Reference string `json:"reference_id"`
		}
		if json.Unmarshal(data, &task) != nil || task.Reference == "" || task.ID == nil {
			continue
		}
		id := fmt.Sprint(task.ID)
		if number, ok := task.ID.(float64); ok {
			id = fmt.Sprintf("%.0f", number)
		}
		if records[task.Reference] == nil {
			records[task.Reference] = map[string]bool{}
		}
		records[task.Reference][id] = true
	}
	return records
}

// TaskFolder decides which task the folder name under evidenceRoot belongs to,
// checking the task records. An unclear folder is reported once on stderr.
func TaskFolder(evidenceRoot, name string) (string, FolderForm) {
	var records TaskRecords
	ref, form := ClassifyFolder(name, func() TaskRecords {
		if records == nil {
			records = loadTaskRecords(evidenceRoot)
		}
		return records
	})
	if form == UnclearFolder {
		path := filepath.Join(evidenceRoot, name)
		if _, done := reported.LoadOrStore(path, true); !done {
			fmt.Fprintf(os.Stderr, "Warning: cannot tell which task the evidence folder %q belongs to; leaving it alone\n", path)
		}
	}
	return ref, form
}

// EvidenceTaskDirs returns the existing directories under evidenceRoot that hold
// a task's evidence: older directories first, then the <ref> directory. A
// symbolic link to a directory counts, and so does a broken link with a task's
// name, so that reading it fails instead of finding nothing. A missing evidence
// root has none.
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
		if !entry.IsDir() {
			if entry.Type()&os.ModeSymlink == 0 {
				continue
			}
			if info, err := os.Stat(filepath.Join(evidenceRoot, entry.Name())); err == nil && !info.IsDir() {
				continue
			}
		}
		if ref, form := TaskFolder(evidenceRoot, entry.Name()); form != UnclearFolder &&
			(ref == taskRef || otherSchemeMatch(entry.Name(), taskRef)) {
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

// otherSchemeMatch handles a reference that is not ET-numbered: the folder is
// the reference itself or ends with it and an ID.
func otherSchemeMatch(name, taskRef string) bool {
	if taskRef == "" || refOnlyRegex.MatchString(taskRef) {
		return false
	}
	if name == taskRef {
		return true
	}
	i := strings.LastIndex(name, "_"+taskRef+"_")
	return i >= 0 && taskIDRegex.MatchString(name[i+len(taskRef)+2:])
}
