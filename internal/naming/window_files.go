// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package naming

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// WindowFile is one evidence file of a window.
type WindowFile struct {
	// Name is the path within the window. A submitted file keeps the name it
	// had before it moved to .submitted/.
	Name string
	Path string
}

// FileSum identifies one evidence file by name and content.
type FileSum struct {
	Name   string `json:"name" yaml:"name"`
	SHA256 string `json:"sha256" yaml:"sha256"`
}

// WindowFiles lists a window's evidence: its files, including those in
// .submitted/ and archive/. Hidden files, other hidden directories and the
// collection plan are not evidence. A missing window has none.
func WindowFiles(windowDir string) ([]WindowFile, error) {
	var files []WindowFile
	err := filepath.WalkDir(windowDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) && path == windowDir {
				return nil
			}
			return err
		}
		hidden := strings.HasPrefix(d.Name(), ".")
		if d.IsDir() {
			if path != windowDir && hidden && d.Name() != SubfolderSubmitted {
				return filepath.SkipDir
			}
			return nil
		}
		if hidden || d.Name() == "collection_plan.md" || d.Name() == "collection_plan_metadata.yaml" {
			return nil
		}
		if info, err := os.Stat(path); err != nil || info.IsDir() {
			return nil // a broken link or a link to a directory
		}
		rel, err := filepath.Rel(windowDir, path)
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(filepath.ToSlash(rel), SubfolderSubmitted+"/")
		files = append(files, WindowFile{Name: name, Path: path})
		return nil
	})
	return files, err
}

// SumWindowFiles returns the name and SHA-256 of every evidence file in a
// window, in a stable order.
func SumWindowFiles(windowDir string) ([]FileSum, error) {
	files, err := WindowFiles(windowDir)
	if err != nil {
		return nil, err
	}
	sums := make([]FileSum, 0, len(files))
	for _, file := range files {
		f, err := os.Open(file.Path)
		if err != nil {
			return nil, fmt.Errorf("read evidence file: %w", err)
		}
		hash := sha256.New()
		_, err = io.Copy(hash, f)
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("read evidence file %s: %w", file.Path, err)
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
