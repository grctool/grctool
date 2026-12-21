// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package naming

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/domain"
	"gopkg.in/yaml.v3"
)

// CollectedTimes are the collection times recorded for the files of a task.
// Nothing here is derived from a file's date or from when it was scored.
type CollectedTimes struct{ files []collectedFile }

// collectedFile is what one record says about one file. A record made by an
// earlier version may have no checksum for it.
type collectedFile struct {
	name, sum string
	at        time.Time
}

// sameRun is how far apart the records of one evidence writer run can be.
const sameRun = time.Minute

// ToolFileName is the file evidence update writes a tool's output to.
func ToolFileName(tool string) string {
	return strings.NewReplacer("/", "-", " ", "-").Replace(tool) + ".txt"
}

func (c CollectedTimes) names(name string) bool {
	return slices.ContainsFunc(c.files, func(file collectedFile) bool { return file.name == name && !file.at.IsZero() })
}

// File is when a file was collected, if that is recorded. A record with a
// checksum counts only for those bytes. One without counts for the name, unless
// another record shows that those were other bytes.
func (c CollectedTimes) File(name, sum string) (time.Time, bool) {
	var found, replaced time.Time
	matched := false
	for _, file := range c.files {
		switch {
		case file.name != name || file.at.IsZero() || file.sum == "":
		case strings.EqualFold(file.sum, sum):
			matched = true
			found = later(found, file.at)
		default:
			replaced = later(replaced, file.at)
		}
	}
	for _, file := range c.files {
		if file.name == name && !file.at.IsZero() && file.sum == "" &&
			(matched || replaced.IsZero() || file.at.After(replaced.Add(sameRun))) {
			found = later(found, file.at)
		}
	}
	return found, !found.IsZero()
}

// Window is the latest recorded collection time of the files.
func (c CollectedTimes) Window(files []FileSum) (time.Time, bool) {
	var found time.Time
	for _, file := range files {
		if at, ok := c.File(file.Name, file.SHA256); ok {
			found = later(found, at)
		}
	}
	return found, !found.IsZero()
}

// WindowText is Window for display.
func (c CollectedTimes) WindowText(files []FileSum) string {
	at, ok := c.Window(files)
	if !ok {
		return "not recorded"
	}
	return at.UTC().Format(time.RFC3339)
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// WindowsOf is a window and every other window folder its files are under.
func WindowsOf(window string, files []WindowFile) []string {
	windows := []string{window}
	for _, file := range files {
		if file.Window != "" && !slices.Contains(windows, file.Window) {
			windows = append(windows, file.Window)
		}
	}
	return windows
}

// toolRecord is the part of an evidence update record that dates files.
type toolRecord struct {
	TaskRef     string    `json:"task_ref"`
	Window      string    `json:"window"`
	CollectedAt time.Time `json:"collected_at"`
	Tools       []string  `json:"tools"`
	ToolRuns    []struct {
		Name   string `json:"name"`
		SHA256 string `json:"sha256"`
	} `json:"tool_runs"`
}

// toolRecords reads <data_dir>/docs/evidence_collections.json. One that cannot
// be read dates nothing; the commands that use its records report it.
func (f Folders) toolRecords(taskRef string) []toolRecord {
	data, err := os.ReadFile(filepath.Join(filepath.Dir(f.root), "docs", "evidence_collections.json"))
	if err != nil {
		return nil
	}
	var stored struct {
		Records []toolRecord `json:"records"`
	}
	if json.Unmarshal(data, &stored) != nil {
		return nil
	}
	return slices.DeleteFunc(stored.Records, func(record toolRecord) bool { return record.TaskRef != taskRef })
}

// CollectedTimes reads what was recorded about the files under these window
// folders of a task: by the evidence writer, or by the tools evidence update
// ran.
func (f Folders) CollectedTimes(taskRef string, windows ...string) CollectedTimes {
	var times CollectedTimes
	records := f.toolRecords(taskRef)
	for _, window := range windows {
		times.files = append(times.files, f.recorded(records, taskRef, window)...)
	}
	return times
}

func (f Folders) recorded(records []toolRecord, taskRef, window string) []collectedFile {
	var files []collectedFile
	for _, record := range records {
		if record.Window != window {
			continue
		}
		var run []string
		for _, tool := range record.ToolRuns {
			run = append(run, ToolFileName(tool.Name))
			files = append(files, collectedFile{ToolFileName(tool.Name), tool.SHA256, record.CollectedAt})
		}
		for _, tool := range record.Tools {
			if name := ToolFileName(tool); !slices.Contains(run, name) {
				files = append(files, collectedFile{name, "", record.CollectedAt})
			}
		}
	}
	for _, dir := range f.WindowDirs(taskRef, window) {
		// Part of models.GenerationMetadata; models imports this package.
		var generated struct {
			FilesGenerated []struct {
				Path        string    `yaml:"path"`
				Checksum    string    `yaml:"checksum"`
				GeneratedAt time.Time `yaml:"generated_at"`
			} `yaml:"files_generated"`
		}
		if data, err := ReadRegularFile(filepath.Join(dir, ".generation", "metadata.yaml")); err == nil && yaml.Unmarshal(data, &generated) == nil {
			for _, file := range generated.FilesGenerated {
				files = append(files, collectedFile{windowPath(file.Path, window), plainSum(file.Checksum), file.GeneratedAt})
			}
		}
		var plan struct {
			Entries []struct {
				Filename    string    `yaml:"filename"`
				Checksum    string    `yaml:"checksum"`
				CollectedAt time.Time `yaml:"collected_at"`
			} `yaml:"entries"`
		}
		if data, err := ReadRegularFile(filepath.Join(dir, "collection_plan_metadata.yaml")); err == nil && yaml.Unmarshal(data, &plan) == nil {
			for _, entry := range plan.Entries {
				files = append(files, collectedFile{windowPath(entry.Filename, window), plainSum(entry.Checksum), entry.CollectedAt})
			}
		}
	}
	return files
}

// windowNames is the window and, for one with dates, every other window folder
// of the task that has records, since they may date a file to this one.
func (f Folders) windowNames(dirs []string, records []toolRecord, window string, dated bool) []string {
	names := []string{window}
	if !dated {
		return names
	}
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue // listing the window itself reports it
		}
		for _, entry := range entries {
			name := entry.Name()
			if _, _, ok := domain.EvidenceWindowDates(name); !ok || !entry.IsDir() || slices.Contains(names, name) {
				continue
			}
			hasRecord := slices.ContainsFunc(records, func(record toolRecord) bool { return record.Window == name })
			for _, record := range []string{".generation", "collection_plan_metadata.yaml"} {
				if _, err := os.Lstat(filepath.Join(dir, name, record)); err == nil {
					hasRecord = true
				}
			}
			if hasRecord {
				names = append(names, name)
			}
		}
	}
	return names
}

// fileTime is the recorded collection time of a file that can be read.
func fileTime(times CollectedTimes, file WindowFile) (time.Time, bool) {
	// A submitted file may have been renamed; its record has the earlier name.
	name := file.Name
	if file.State == StateSubmitted {
		if m := renamedUpload.FindStringSubmatch(path.Base(name)); m != nil {
			name = path.Join(path.Dir(name), m[1]+m[3])
		}
	}
	if file.Err != nil || !times.names(file.Name) && !times.names(name) {
		return time.Time{}, false
	}
	opened, err := os.Open(file.Path)
	if err != nil {
		return time.Time{}, false
	}
	defer opened.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, opened); err != nil {
		return time.Time{}, false
	}
	sum := hex.EncodeToString(hash.Sum(nil))
	return times.File(OriginalName(file, sum), sum)
}

// windowPath is the name a file has in its window. Records hold that name, but
// some hold the path of the file with the window folder in it.
func windowPath(recorded, window string) string {
	name := path.Clean(filepath.ToSlash(recorded))
	if i := strings.LastIndex("/"+name, "/"+window+"/"); i >= 0 {
		return name[i+len(window)+1:]
	}
	if path.IsAbs(name) {
		return path.Base(name)
	}
	return name
}

// plainSum is a recorded checksum without the name of its algorithm.
func plainSum(recorded string) string {
	return strings.TrimPrefix(strings.ToLower(strings.TrimSpace(recorded)), "sha256:")
}
