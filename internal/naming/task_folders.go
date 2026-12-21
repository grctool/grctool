// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package naming

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

// Which task a folder under evidence/ belongs to is decided here and nowhere
// else. What grctool wrote inside the folder decides, unless the folder name
// plainly says another task, which makes it unclear. A folder with nothing
// recorded goes by its name, checked against the task records. A reference
// found somewhere inside a name never decides it by itself.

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
	typedRefRegex   = regexp.MustCompile(`(?i)^ET-?(\d+)$`)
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
	// misplaced are the folder's windows whose records name another window.
	misplaced map[string]MisplacedWindow
}

var (
	taskRecordDirs sync.Map // evidence root -> directory of task records
	warned         sync.Map
)

// Warn prints a warning on stderr the first time.
func Warn(message string) { warnOnce(message) }

// warnOnce prints a warning on stderr the first time.
func warnOnce(message string) {
	if _, done := warned.LoadOrStore(message, true); !done {
		fmt.Fprintf(os.Stderr, "Warning: %s\n", message)
	}
}

// ReadRegularFile reads a record, plan or metadata file. Anything that is not a
// regular file is skipped with a warning, since reading it could wait forever.
func ReadRegularFile(path string) ([]byte, error) {
	file, err := OpenRegularFile(path)
	if err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(file)
	return data, errors.Join(readErr, file.Close())
}

// OpenRegularFile opens a file beneath its selected parent directory.
func OpenRegularFile(path string) (file *os.File, err error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := root.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
			if file != nil {
				err = errors.Join(err, file.Close())
				file = nil
			}
		}
	}()
	name := filepath.Base(path)
	info, statErr := root.Stat(name)
	if statErr != nil {
		return nil, statErr
	}
	if !info.Mode().IsRegular() {
		warnOnce(fmt.Sprintf("skipping %s: it is not a regular file", path))
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	return root.Open(name)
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
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") || IsFilesystemMetadata(entry.Name()) {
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

// folderRecord is one file grctool wrote inside a window folder, with the task
// and the window that file names.
type folderRecord struct {
	window string // the window folder it is in
	file   string // its path under the task folder
	ref    string
	names  string // the window it names
}

// windowRecordFiles are the files in a window folder that name their task and
// window.
var windowRecordFiles = func() []string {
	files := []string{"collection_plan_metadata.yaml"}
	for _, dir := range []string{"", SubfolderSubmitted, SubfolderArchive} {
		files = append(files,
			filepath.Join(dir, ".generation", "metadata.yaml"),
			filepath.Join(dir, ".submission", "submission.yaml"),
			filepath.Join(dir, ".submission", "history.yaml"))
	}
	return files
}()

// folderRecords returns what grctool recorded inside a folder. Missing or
// damaged records say nothing.
func folderRecords(folder string, records func() TaskRecords) []folderRecord {
	windows, err := os.ReadDir(folder)
	if err != nil {
		return nil
	}
	var found []folderRecord
	for _, window := range windows {
		if strings.HasPrefix(window.Name(), ".") {
			continue
		}
		for _, rel := range windowRecordFiles {
			file := filepath.Join(window.Name(), rel)
			path := filepath.Join(folder, file)
			if _, err := os.Stat(path); err != nil {
				continue
			}
			if err := CheckEvidenceLinks(filepath.Dir(folder), path); err != nil {
				continue
			}
			data, err := ReadRegularFile(path)
			if err != nil {
				continue
			}
			var meta struct {
				TaskRef string `yaml:"task_ref"`
				Window  string `yaml:"window"`
			}
			if yaml.Unmarshal(data, &meta) != nil {
				continue
			}
			record := folderRecord{window: window.Name(), file: filepath.ToSlash(file),
				ref: recordedRef(meta.TaskRef, records), names: strings.TrimSpace(meta.Window)}
			if strings.ContainsAny(record.names, "/\\\n") {
				record.names = ""
			}
			if record.ref != "" || record.names != "" {
				found = append(found, record)
			}
		}
	}
	return found
}

// recordedRef is the task a record names. v0.0.5 recorded a submission under
// whatever the user typed, such as the task's ID. One that no task record
// explains names no task.
func recordedRef(ref string, records func() TaskRecords) string {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.ContainsAny(ref, "/\\\n") {
		return ""
	}
	if refOnlyRegex.MatchString(ref) {
		return ref
	}
	if _, ok := records()[ref]; ok {
		return ref
	}
	for known, record := range records() {
		if record.IDs[ref] {
			return known
		}
	}
	if m := typedRefRegex.FindStringSubmatch(ref); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil {
			padded := fmt.Sprintf("ET-%04d", n)
			if _, ok := records()[padded]; ok {
				return padded
			}
		}
	}
	if strings.Trim(ref, "0123456789") == "" {
		return ""
	}
	return ref
}

// MisplacedWindow is a window folder whose own records name another window.
type MisplacedWindow struct {
	Path    string
	Window  string
	Records []string // "<file> says <window>"
	Named   []string // the windows the records name
}

// Error says which files disagree and how to settle it.
func (m MisplacedWindow) Error() string {
	remedy := "If the evidence is from " + strings.Join(m.Named, " or ") + ", move the files there."
	if len(m.Named) == 1 {
		remedy = fmt.Sprintf("If the evidence is from %s, move the folder to %q.",
			m.Named[0], filepath.Join(filepath.Dir(m.Path), m.Named[0]))
	}
	return fmt.Sprintf("the evidence folder %q is not used for %s: %s. %s If it really is from %s, move those records out of the evidence folder",
		m.Path, m.Window, strings.Join(m.Records, "; "), remedy, m.Window)
}

// misplacedWindows finds the window folders whose records name another window.
func misplacedWindows(path string, records []folderRecord) map[string]MisplacedWindow {
	found := map[string]MisplacedWindow{}
	for _, record := range records {
		if record.names == "" || strings.EqualFold(record.names, record.window) {
			continue
		}
		window := found[record.window]
		window.Path, window.Window = filepath.Join(path, record.window), record.window
		window.Records = append(window.Records, record.file+" says "+record.names)
		if !slices.Contains(window.Named, record.names) {
			window.Named = append(window.Named, record.names)
		}
		found[record.window] = window
	}
	return found
}

// ownerOf decides which task the folder name under evidenceRoot belongs to.
// It reads the folder each time it is asked. A folder whose name says one task
// and whose files record another is unclear, like one that records two.
func ownerOf(evidenceRoot, name string, records func() TaskRecords) folderOwner {
	path := filepath.Join(evidenceRoot, name)
	var inside []folderRecord
	if info, err := os.Lstat(path); err == nil && info.IsDir() && !strings.HasPrefix(name, ".") {
		inside = folderRecords(path, records)
	}
	owner := ownerByRecords(path, name, inside, records)
	if owner.form != UnclearFolder {
		owner.misplaced = misplacedWindows(path, inside)
	}
	return owner
}

func ownerByRecords(path, name string, inside []folderRecord, records func() TaskRecords) folderOwner {
	if strings.HasPrefix(name, ".") {
		return folderOwner{form: NotTaskFolder}
	}
	named, nameForm, candidates := readName(name, records)
	recorded, files := map[string][]string{}, map[string][]string{}
	for _, record := range inside {
		if record.ref == "" {
			continue
		}
		if !slices.Contains(recorded[record.ref], record.window) {
			recorded[record.ref] = append(recorded[record.ref], record.window)
		}
		files[record.ref] = append(files[record.ref], record.file)
	}

	if len(recorded) == 0 {
		if nameForm == UnclearFolder {
			return folderOwner{form: nameForm, unclear: UnclearTaskFolder{
				Path: path, Candidates: candidates,
				Reason: "its name does not settle it and it holds no record of its task",
				Remedy: "To settle it, move its window folders into evidence/<ref>/ of the task they belong to.",
			}}
		}
		return folderOwner{ref: named, form: nameForm}
	}

	var refs, says []string
	for ref := range recorded {
		refs = append(refs, ref)
	}
	sort.Strings(refs)
	places := map[string]int{}
	for _, ref := range refs {
		says = append(says, fmt.Sprintf("%s in %s", ref, strings.Join(recorded[ref], ", ")))
		for _, window := range recorded[ref] {
			places[window]++
		}
	}
	unclear := func(reason, remedy string, candidates []string) folderOwner {
		sort.Strings(candidates)
		return folderOwner{form: UnclearFolder, unclear: UnclearTaskFolder{
			Path: path, Candidates: slices.Compact(candidates), Reason: reason, Remedy: remedy,
		}}
	}
	if len(refs) > 1 {
		remedy := "Move each window into evidence/<ref>/ of the task it records."
		for _, count := range places {
			if count > 1 {
				remedy = "In the window that records two tasks, move the records naming the wrong one out of the evidence folder, then move each window into evidence/<ref>/ of its task."
			}
		}
		for _, ref := range refs {
			remedy += fmt.Sprintf(" %s is named in %s.", ref, strings.Join(files[ref], ", "))
		}
		all := slices.Clone(refs)
		if named != "" {
			all = append(all, named)
		}
		return unclear("its files record "+strings.Join(says, " and "), remedy, all)
	}

	ref := refs[0]
	switch {
	case named != "" && named != ref:
		candidates = []string{named}
	case nameForm != UnclearFolder || slices.Contains(candidates, ref):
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
	said := strings.Join(candidates, " or ")
	return unclear(
		fmt.Sprintf("its name says %s but its files record %s", said, says[0]),
		fmt.Sprintf("If the files are %s's, move its window folders into evidence/%s/. If they are not, move the records naming %s out of the evidence folder (%s).", ref, ref, ref, strings.Join(files[ref], ", ")),
		append(candidates, ref))
}

// recordsOf returns a loader that reads the task records once, on first use.
func recordsOf(evidenceRoot string) func() TaskRecords {
	var records TaskRecords
	return func() TaskRecords {
		if records == nil {
			records = loadTaskRecords(evidenceRoot)
		}
		return records
	}
}

// TaskFolder decides which task the folder name under evidenceRoot belongs to.
// An unclear folder is reported on stderr.
func TaskFolder(evidenceRoot, name string) (string, FolderForm) {
	owner := ownerOf(evidenceRoot, name, recordsOf(evidenceRoot))
	if owner.form == UnclearFolder {
		warnOnce(owner.unclear.String())
	}
	return owner.ref, owner.form
}

// UnclearFolderReason returns why a folder is unclear, if it is.
func UnclearFolderReason(evidenceRoot, name string) (UnclearTaskFolder, bool) {
	owner := ownerOf(evidenceRoot, name, recordsOf(evidenceRoot))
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
		}
		names = append(names, entry.Name())
	}
	return names, nil
}

// Folders is which task each folder under an evidence root belongs to, as read
// at one moment. It serves one scan and is not kept: whatever acts later reads
// again.
type Folders struct {
	root   string
	names  []string
	owners map[string]folderOwner
}

// ReadFolders decides every folder under evidenceRoot. A missing root has none.
func ReadFolders(evidenceRoot string) (Folders, error) {
	names, err := taskFolderEntries(evidenceRoot)
	if err != nil {
		return Folders{}, err
	}
	folders := Folders{root: evidenceRoot, names: names, owners: map[string]folderOwner{}}
	records := recordsOf(evidenceRoot)
	for _, name := range names {
		folders.owners[name] = ownerOf(evidenceRoot, name, records)
	}
	return folders, nil
}

// Names lists the folders.
func (f Folders) Names() []string { return f.names }

// Owner is the task a folder belongs to. An unclear folder is reported on
// stderr.
func (f Folders) Owner(name string) (string, FolderForm) {
	owner := f.owners[name]
	if owner.form == UnclearFolder {
		warnOnce(owner.unclear.String())
	}
	return owner.ref, owner.form
}

// Unclear lists the unclear folders that could belong to the task.
func (f Folders) Unclear(taskRef string) []UnclearTaskFolder {
	var out []UnclearTaskFolder
	for _, name := range f.names {
		if owner := f.owners[name]; owner.form == UnclearFolder &&
			slices.Contains(owner.unclear.Candidates, taskRef) {
			out = append(out, owner.unclear)
		}
	}
	return out
}

// UnclearFolder says why the folder name is unclear, if it is.
func (f Folders) UnclearFolder(name string) (UnclearTaskFolder, bool) {
	owner := f.owners[name]
	return owner.unclear, owner.form == UnclearFolder
}

// TaskDirs returns the existing directories that hold a task's evidence: older
// directories first, then the <ref> directory. A symbolic link to a directory
// counts. Unclear folders that could be the task's are reported on stderr and
// left out.
func (f Folders) TaskDirs(taskRef string) []string {
	for _, folder := range f.Unclear(taskRef) {
		warnOnce(folder.String())
	}
	var names []string
	for _, name := range f.names {
		owner := f.owners[name]
		if owner.form == UnclearFolder {
			continue
		}
		if owner.ref == taskRef && taskRef != "" || owner.form == NotTaskFolder && otherSchemeMatch(name, taskRef) {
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
		dirs[i] = filepath.Join(f.root, name)
	}
	return dirs
}

// WindowDirs returns the existing directories that hold one window of a task, in
// the order of TaskDirs. A directory whose records name another window is
// reported on stderr and left out.
func (f Folders) WindowDirs(taskRef, window string) []string {
	var dirs []string
	for _, dir := range f.TaskDirs(taskRef) {
		if misplaced, is := f.owners[filepath.Base(dir)].misplaced[window]; is {
			warnOnce(misplaced.Error())
			continue
		}
		path := filepath.Join(dir, window)
		if _, err := os.Lstat(path); err == nil {
			dirs = append(dirs, path)
		}
	}
	return dirs
}

// Misplaced lists the task's folders for a window whose records name another
// window.
func (f Folders) Misplaced(taskRef, window string) []MisplacedWindow {
	var out []MisplacedWindow
	for _, dir := range f.TaskDirs(taskRef) {
		if misplaced, is := f.owners[filepath.Base(dir)].misplaced[window]; is {
			out = append(out, misplaced)
		}
	}
	return out
}

// EvidenceTaskDirs is Folders.TaskDirs of the evidence root as it is now.
func EvidenceTaskDirs(evidenceRoot, taskRef string) ([]string, error) {
	folders, err := ReadFolders(evidenceRoot)
	if err != nil {
		return nil, err
	}
	return folders.TaskDirs(taskRef), nil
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
