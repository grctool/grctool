// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package requests

import (
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/models"
	"github.com/grctool/grctool/internal/naming"
	"gopkg.in/yaml.v3"
)

// CollectedTimes are the collection times recorded for one window of a task.
// Nothing here is derived from a file's date or from when it was scored.
type CollectedTimes struct{ records []collectedRecord }

// collectedRecord is what one record says: when its run was, and when each of
// the files was written.
type collectedRecord struct {
	at    time.Time
	files []collectedFile
}

// collectedFile is one file of a record. A record made by an earlier version
// may have no checksum for it.
type collectedFile struct {
	name, sum string
	at        time.Time
}

// sameRun is how far apart the records of one evidence writer run can be.
const sameRun = time.Minute

// File is when a file of the window was collected, if that is recorded. A
// record with a checksum counts only for those bytes. One without counts for
// the name, unless another record shows that those were other bytes.
func (c CollectedTimes) File(name, sha256 string) (time.Time, bool) {
	var found, replaced time.Time
	matched := false
	each := func(visit func(collectedFile)) {
		for _, record := range c.records {
			for _, file := range record.files {
				if file.name == name && !file.at.IsZero() {
					visit(file)
				}
			}
		}
	}
	each(func(file collectedFile) {
		switch {
		case file.sum == "":
		case strings.EqualFold(file.sum, sha256):
			matched = true
			found = later(found, file.at)
		default:
			replaced = later(replaced, file.at)
		}
	})
	each(func(file collectedFile) {
		if file.sum == "" && (matched || replaced.IsZero() || file.at.After(replaced.Add(sameRun))) {
			found = later(found, file.at)
		}
	})
	return found, !found.IsZero()
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// Window is when the window was last collected, if that is recorded. A record
// whose files were all replaced since says nothing about the files there are.
func (c CollectedTimes) Window(files []naming.FileSum) (time.Time, bool) {
	var found time.Time
	for _, record := range c.records {
		holds := len(record.files) == 0
		for _, file := range record.files {
			present := false
			for _, current := range files {
				if at, ok := c.File(file.name, current.SHA256); current.Name == file.name {
					present = true
					if ok {
						holds, found = true, later(found, at)
					}
				}
			}
			holds = holds || !present
		}
		if holds {
			found = later(found, record.at)
		}
	}
	return found, !found.IsZero()
}

// WindowText is Window for display.
func (c CollectedTimes) WindowText(files []naming.FileSum) string {
	at, ok := c.Window(files)
	if !ok {
		return "not recorded"
	}
	return at.UTC().Format(time.RFC3339)
}

// ReadCollectedTimes reads what was recorded when the window's files were
// written: by the evidence writer, or by the tools evidence update ran.
func ReadCollectedTimes(dataDir, taskRef, window string) (CollectedTimes, error) {
	cols, err := LoadCollections(dataDir)
	if err != nil {
		return CollectedTimes{}, err
	}
	folders, err := naming.ReadFolders(filepath.Join(dataDir, "evidence"))
	if err != nil {
		return CollectedTimes{}, err
	}
	return collectedTimes(cols, folders, taskRef, window), nil
}

func collectedTimes(cols Collections, folders naming.Folders, taskRef, window string) CollectedTimes {
	var times CollectedTimes
	rec, _ := cols.Find(taskRef, window)
	collected := collectedRecord{at: rec.CollectedAt}
	for _, run := range rec.ToolRuns {
		collected.files = append(collected.files, collectedFile{run.FileName(), run.SHA256, rec.CollectedAt})
	}
	for _, tool := range rec.Tools {
		name := ToolFileName(tool)
		if slices.ContainsFunc(rec.ToolRuns, func(run ToolRun) bool { return run.Name == tool }) {
			continue
		}
		if !slices.ContainsFunc(collected.files, func(file collectedFile) bool { return file.name == name }) {
			collected.files = append(collected.files, collectedFile{name, "", rec.CollectedAt})
		}
	}
	times.records = append(times.records, collected)
	for _, dir := range folders.WindowDirs(taskRef, window) {
		var generated models.GenerationMetadata
		if data, err := naming.ReadRegularFile(filepath.Join(dir, ".generation", "metadata.yaml")); err == nil && yaml.Unmarshal(data, &generated) == nil {
			record := collectedRecord{at: generated.GeneratedAt}
			for _, file := range generated.FilesGenerated {
				record.files = append(record.files, collectedFile{windowPath(file.Path, window), plainSum(file.Checksum), file.GeneratedAt})
			}
			times.records = append(times.records, record)
		}
		var plan struct {
			Entries []struct {
				Filename    string    `yaml:"filename"`
				Checksum    string    `yaml:"checksum"`
				CollectedAt time.Time `yaml:"collected_at"`
			} `yaml:"entries"`
		}
		if data, err := naming.ReadRegularFile(filepath.Join(dir, "collection_plan_metadata.yaml")); err == nil && yaml.Unmarshal(data, &plan) == nil {
			var record collectedRecord
			for _, entry := range plan.Entries {
				record.files = append(record.files, collectedFile{windowPath(entry.Filename, window), plainSum(entry.Checksum), entry.CollectedAt})
			}
			times.records = append(times.records, record)
		}
	}
	return times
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
