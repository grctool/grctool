// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package naming

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

// Which task a folder under evidence/ belongs to is decided here and nowhere
// else. What grctool wrote inside the folder decides; failing that, the folder
// name checked against the task records. A reference found somewhere inside a
// name never decides it by itself.

// FolderForm is how a folder under the evidence root names its task.
type FolderForm int

const (
	// NotTaskFolder names no task.
	NotTaskFolder FolderForm = iota
	// ReferenceFolder is <ref>.
	ReferenceFolder
	// GenerationFolder is <name>_<ref>_<id>, or any other name of a folder
	// whose own metadata says which task wrote it.
	GenerationFolder
	// LegacyFolder is <ref>_<name>.
	LegacyFolder
	// UnclearFolder could belong to more than one task. It is named to the user
	// and left alone.
	UnclearFolder
)

var (
	refOnlyRegex  = regexp.MustCompile(`^ET-\d{4,}$`)
	refTokenRegex = regexp.MustCompile(`ET-\d{4,}`)
	// LegacyDirRegex matches <ref>_<name>.
	LegacyDirRegex  = regexp.MustCompile(`(?s)^(ET-\d{4,})_(.+)$`)
	lastRefDirRegex = regexp.MustCompile(`(?s)^(.*)_(ET-\d{4,})_(.+)$`)
	taskIDRegex     = regexp.MustCompile(`^(\d+|local-[0-9A-Za-z]+)$`)
)

// TaskRecord is what the task records say about one reference.
type TaskRecord struct {
	IDs   map[string]bool
	Names map[string]bool // sanitized and lower-cased
}

// TaskRecords maps a task reference to its records.
type TaskRecords map[string]TaskRecord

func nameKey(name string) string { return strings.ToLower(SanitizeTaskName(name)) }

// ClassifyFolder reads a folder name against the task records. A record that is
// missing or has a new ID does not rule a reading out: when two readings remain
// and the records do not pick exactly one, the folder is unclear. records is
// read only when the name alone does not settle it.
func ClassifyFolder(name string, records func() TaskRecords) (string, FolderForm) {
	ref, form, _ := readName(name, records)
	return ref, form
}

// readName is ClassifyFolder, also returning the tasks an unclear name could be.
func readName(name string, records func() TaskRecords) (string, FolderForm, []string) {
	if strings.HasPrefix(name, ".") {
		return "", NotTaskFolder, nil
	}
	if refOnlyRegex.MatchString(name) {
		return name, ReferenceFolder, nil
	}
	legacy, rest := "", ""
	if m := LegacyDirRegex.FindStringSubmatch(name); m != nil {
		legacy, rest = m[1], m[2]
	}
	if m := lastRefDirRegex.FindStringSubmatch(name); m != nil {
		prefix, ref, id := m[1], m[2], m[3]
		idShaped := taskIDRegex.MatchString(id)
		confirmed := func() bool {
			record := records()[ref]
			return record.IDs[id] || (prefix != "" && record.Names[nameKey(prefix)])
		}
		switch {
		case legacy == "" || legacy == ref:
			// One task is named. An ending that is no task ID needs the records.
			if idShaped || confirmed() {
				return ref, GenerationFolder, nil
			}
			return "", UnclearFolder, []string{ref}
		default:
			// Two tasks are named. The records must pick exactly one reading.
			asGeneration := confirmed()
			asLegacy := records()[legacy].Names[nameKey(rest)]
			switch {
			case asGeneration && !asLegacy:
				return ref, GenerationFolder, nil
			case asLegacy && !asGeneration:
				return legacy, LegacyFolder, nil
			}
			return "", UnclearFolder, []string{legacy, ref}
		}
	}
	if legacy != "" {
		return legacy, LegacyFolder, nil
	}
	if tokens := refTokenRegex.FindAllString(name, -1); len(tokens) > 0 {
		sort.Strings(tokens)
		return "", UnclearFolder, slices.Compact(tokens)
	}
	return "", NotTaskFolder, nil
}

// UnclearTaskFolder is a folder that no one task can be given.
type UnclearTaskFolder struct {
	Path       string
	Candidates []string
	Reason     string
	Remedy     string
}

// String says which folder it is, what it could be, and how to settle it.
func (u UnclearTaskFolder) String() string {
	return fmt.Sprintf("cannot tell which task the evidence folder %q belongs to (it could be %s): %s. It is not read as any task's evidence. %s",
		u.Path, strings.Join(u.Candidates, " or "), u.Reason, u.Remedy)
}

type folderOwner struct {
	ref     string
	form    FolderForm
	unclear UnclearTaskFolder
}

var (
	taskRecordDirs sync.Map // evidence root -> directory of task records
	recordedOwners sync.Map // folder path -> map[ref][]place; ownership does not change within a command
	warned         sync.Map
)

// warnOnce prints a warning on stderr the first time.
func warnOnce(message string) {
	if _, done := warned.LoadOrStore(message, true); !done {
		fmt.Fprintf(os.Stderr, "Warning: %s\n", message)
	}
}

// ReadRegularFile reads a record, plan or metadata file. Anything that is not a
// regular file is skipped with a warning, since reading it could wait forever.
func ReadRegularFile(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		warnOnce(fmt.Sprintf("skipping %s: it is not a regular file", path))
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	return os.ReadFile(path)
}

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
		data, err := ReadRegularFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		var task struct {
			ID        any    `json:"id"`
			Reference string `json:"reference_id"`
			Name      string `json:"name"`
		}
		if json.Unmarshal(data, &task) != nil || task.Reference == "" {
			continue
		}
		record, ok := records[task.Reference]
		if !ok {
			record = TaskRecord{IDs: map[string]bool{}, Names: map[string]bool{}}
			records[task.Reference] = record
		}
		if number, ok := task.ID.(float64); ok {
			record.IDs[fmt.Sprintf("%.0f", number)] = true
		} else if task.ID != nil {
			record.IDs[fmt.Sprint(task.ID)] = true
		}
		if key := nameKey(task.Name); key != "" {
			record.Names[key] = true
		}
	}
	return records
}

// recordedTasks returns the tasks grctool recorded inside a folder, each with
// the places that record it. Missing or damaged metadata says nothing.
func recordedTasks(folder string) map[string][]string {
	if cached, ok := recordedOwners.Load(folder); ok {
		return cached.(map[string][]string)
	}
	found := map[string][]string{}
	windows, err := os.ReadDir(folder)
	if err != nil {
		return found
	}
	for _, window := range windows {
		if strings.HasPrefix(window.Name(), ".") {
			continue
		}
		dir := filepath.Join(folder, window.Name())
		for _, rel := range []string{
			filepath.Join(".generation", "metadata.yaml"),
			filepath.Join(SubfolderSubmitted, ".generation", "metadata.yaml"),
			"collection_plan_metadata.yaml",
		} {
			data, err := ReadRegularFile(filepath.Join(dir, rel))
			if err != nil {
				continue
			}
			var meta struct {
				TaskRef string `yaml:"task_ref"`
			}
			if yaml.Unmarshal(data, &meta) != nil {
				continue
			}
			ref := strings.TrimSpace(meta.TaskRef)
			if ref == "" || strings.ContainsAny(ref, "/\\\n") {
				continue
			}
			if !slices.Contains(found[ref], window.Name()) {
				found[ref] = append(found[ref], window.Name())
			}
		}
	}
	// Kept for the life of the command: what grctool writes into a folder
	// later is for the task the folder was already given to.
	recordedOwners.Store(folder, found)
	return found
}

// ownerOf decides which task the folder name under evidenceRoot belongs to.
func ownerOf(evidenceRoot, name string) folderOwner {
	if strings.HasPrefix(name, ".") {
		return folderOwner{form: NotTaskFolder}
	}
	path := filepath.Join(evidenceRoot, name)
	recorded := recordedTasks(path)

	if len(recorded) == 1 {
		for ref := range recorded {
			form := GenerationFolder
			switch m := LegacyDirRegex.FindStringSubmatch(name); {
			case name == ref:
				form = ReferenceFolder
			case m != nil && m[1] == ref:
				// <ref>_<name>, unless it is this task's own <name>_<ref>_<id>.
				if last := lastRefDirRegex.FindStringSubmatch(name); last == nil || last[2] != ref {
					form = LegacyFolder
				}
			}
			return folderOwner{ref: ref, form: form}
		}
	}
	if len(recorded) > 1 {
		var refs, says []string
		places := map[string]int{}
		for ref := range recorded {
			refs = append(refs, ref)
		}
		sort.Strings(refs)
		for _, ref := range refs {
			says = append(says, fmt.Sprintf("%s in %s", ref, strings.Join(recorded[ref], ", ")))
			for _, window := range recorded[ref] {
				places[window]++
			}
		}
		remedy := "Move each window into evidence/<ref>/ of the task it records."
		for _, count := range places {
			if count > 1 {
				remedy = "In the window that records two tasks, delete the metadata naming the wrong one, then move each window into evidence/<ref>/ of its task."
			}
		}
		return folderOwner{form: UnclearFolder, unclear: UnclearTaskFolder{
			Path: path, Candidates: refs,
			Reason: "its files record " + strings.Join(says, " and "), Remedy: remedy,
		}}
	}

	var records TaskRecords
	ref, form, candidates := readName(name, func() TaskRecords {
		if records == nil {
			records = loadTaskRecords(evidenceRoot)
		}
		return records
	})
	if form == UnclearFolder {
		return folderOwner{form: form, unclear: UnclearTaskFolder{
			Path: path, Candidates: candidates,
			Reason: "its name does not settle it and it holds no record of its task",
			Remedy: "To settle it, move its window folders into evidence/<ref>/ of the task they belong to.",
		}}
	}
	return folderOwner{ref: ref, form: form}
}

// TaskFolder decides which task the folder name under evidenceRoot belongs to.
// An unclear folder is reported on stderr.
func TaskFolder(evidenceRoot, name string) (string, FolderForm) {
	owner := ownerOf(evidenceRoot, name)
	if owner.form == UnclearFolder {
		warnOnce(owner.unclear.String())
	}
	return owner.ref, owner.form
}

// UnclearFolderReason returns why a folder is unclear, if it is.
func UnclearFolderReason(evidenceRoot, name string) (UnclearTaskFolder, bool) {
	owner := ownerOf(evidenceRoot, name)
	return owner.unclear, owner.form == UnclearFolder
}

// taskFolderEntries lists the directories and links to directories under an
// evidence root. A broken link is listed too, so that reading it fails instead
// of finding nothing.
func taskFolderEntries(evidenceRoot string) ([]string, error) {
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
		names = append(names, entry.Name())
	}
	return names, nil
}

// UnclearFolders lists the unclear folders that could belong to the task.
func UnclearFolders(evidenceRoot, taskRef string) ([]UnclearTaskFolder, error) {
	names, err := taskFolderEntries(evidenceRoot)
	if err != nil {
		return nil, err
	}
	var out []UnclearTaskFolder
	for _, name := range names {
		if owner := ownerOf(evidenceRoot, name); owner.form == UnclearFolder &&
			slices.Contains(owner.unclear.Candidates, taskRef) {
			out = append(out, owner.unclear)
		}
	}
	return out, nil
}

// EvidenceTaskDirs returns the existing directories under evidenceRoot that hold
// a task's evidence: older directories first, then the <ref> directory. A
// symbolic link to a directory counts. Unclear folders that could be the task's
// are reported on stderr and left out. A missing evidence root has none.
func EvidenceTaskDirs(evidenceRoot, taskRef string) ([]string, error) {
	entries, err := taskFolderEntries(evidenceRoot)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, name := range entries {
		owner := ownerOf(evidenceRoot, name)
		switch {
		case owner.form == UnclearFolder:
			if slices.Contains(owner.unclear.Candidates, taskRef) {
				warnOnce(owner.unclear.String())
			}
		case owner.ref == taskRef && taskRef != "", owner.form == NotTaskFolder && otherSchemeMatch(name, taskRef):
			names = append(names, name)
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
