// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package naming

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Where a window file is.
const (
	StateCurrent   = "current"
	StateSubmitted = "submitted"
	StateArchive   = "archive"
)

// WindowFile is one file of a task's window.
type WindowFile struct {
	// Name is the path within the window. A submitted file keeps the name it
	// had before it moved to .submitted/.
	Name string
	Path string
	// Folder is the task folder that holds the file.
	Folder string
	State  string
	// Plan marks the collection plan, which is kept with the evidence but is
	// not evidence by itself.
	Plan    bool
	Size    int64
	ModTime time.Time
}

// FileSum identifies one evidence file by name and content.
type FileSum struct {
	Name   string `json:"name" yaml:"name"`
	SHA256 string `json:"sha256" yaml:"sha256"`
}

// TaskWindowFiles returns every file of a task's window, from every folder that
// belongs to the task. Evaluate, the out-of-date check, update, review, status
// and package all read a window through it.
//
// Nested folders count. Hidden files and folders, other than .submitted/, do
// not. A broken link or a file that cannot be read is an error naming it.
func TaskWindowFiles(evidenceRoot, taskRef, window string) ([]WindowFile, error) {
	if err := checkComponents(taskRef, window); err != nil {
		return nil, err
	}
	dirs, err := EvidenceTaskDirs(evidenceRoot, taskRef)
	if err != nil {
		return nil, err
	}
	var files []WindowFile
	for _, dir := range dirs {
		if _, err := os.Stat(dir); err != nil {
			return nil, fmt.Errorf("cannot read evidence folder %s: %w", dir, err)
		}
		found, err := WindowFiles(filepath.Join(dir, window))
		if err != nil {
			return nil, err
		}
		for i := range found {
			found[i].Folder = filepath.Base(dir)
		}
		files = append(files, found...)
	}
	return files, nil
}

// WindowFiles lists one window directory by the rules of TaskWindowFiles. A
// missing directory has no files.
func WindowFiles(windowDir string) ([]WindowFile, error) {
	if _, err := os.Stat(windowDir); err != nil {
		if _, linkErr := os.Lstat(windowDir); os.IsNotExist(err) && os.IsNotExist(linkErr) {
			return nil, nil
		}
		return nil, fmt.Errorf("cannot read evidence folder %s: %w", windowDir, err)
	}
	var files []WindowFile
	err := listWindow(windowDir, "", StateCurrent, &files)
	return files, err
}

func listWindow(dir, prefix, state string, files *[]WindowFile) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("cannot read evidence folder %s: %w", dir, err)
	}
	for _, entry := range entries {
		name, path := entry.Name(), filepath.Join(dir, entry.Name())
		top := prefix == "" && state == StateCurrent
		submitted := top && name == SubfolderSubmitted
		if strings.HasPrefix(name, ".") && !submitted {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			return fmt.Errorf("cannot read evidence file %s: %w", path, err)
		}
		if info.IsDir() {
			sub, subState := prefix+name+"/", state
			switch {
			case submitted:
				sub, subState = "", StateSubmitted
			case top && name == SubfolderArchive:
				subState = StateArchive
			case entry.Type()&os.ModeSymlink != 0:
				return fmt.Errorf("cannot read evidence file %s: it is a link to a directory", path)
			}
			if err := listWindow(path, sub, subState, files); err != nil {
				return err
			}
			continue
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("cannot read evidence file %s: it is not a regular file", path)
		}
		f, err := os.Open(path)
		if err != nil {
			return fmt.Errorf("cannot read evidence file %s: %w", path, err)
		}
		f.Close()
		*files = append(*files, WindowFile{
			Name: prefix + name, Path: path, State: state,
			Plan: name == "collection_plan.md" || name == "collection_plan_metadata.yaml",
			Size: info.Size(), ModTime: info.ModTime(),
		})
	}
	return nil
}

// HasEvidence reports whether any of the files is evidence.
func HasEvidence(files []WindowFile) bool {
	for _, file := range files {
		if !file.Plan {
			return true
		}
	}
	return false
}

// SumFiles returns the name and SHA-256 of each file, in a stable order.
func SumFiles(files []WindowFile) ([]FileSum, error) {
	sums := make([]FileSum, 0, len(files))
	for _, file := range files {
		f, err := os.Open(file.Path)
		if err != nil {
			return nil, fmt.Errorf("cannot read evidence file %s: %w", file.Path, err)
		}
		hash := sha256.New()
		_, err = io.Copy(hash, f)
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("cannot read evidence file %s: %w", file.Path, err)
		}
		sums = append(sums, FileSum{Name: file.Name, SHA256: hex.EncodeToString(hash.Sum(nil))})
	}
	sort.Slice(sums, func(i, j int) bool {
		if sums[i].Name != sums[j].Name {
			return sums[i].Name < sums[j].Name
		}
		return sums[i].SHA256 < sums[j].SHA256
	})
	return sums, nil
}

func checkComponents(parts ...string) error {
	for _, part := range parts {
		if part == "" || part == "." || part == ".." || strings.ContainsAny(part, `/\`) {
			return fmt.Errorf("invalid evidence path component %q", part)
		}
	}
	return nil
}
