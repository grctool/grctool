// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package requests

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/grctool/grctool/internal/models"
	"github.com/grctool/grctool/internal/naming"
	"gopkg.in/yaml.v3"
)

// Submit moves what the collector accepted into .submitted/. That is still the
// window's evidence, so a package built after submitting has it. Only the
// submission records say what was accepted; a file put there by hand is not
// copied.

// acceptedFiles returns the name and checksum of every file recorded as
// accepted for a window, in any of its folders.
func acceptedFiles(folders naming.Folders, taskRef string, windows ...string) (map[naming.FileSum]bool, error) {
	accepted := map[naming.FileSum]bool{}
	var windowDirs []string
	for _, window := range windows {
		windowDirs = append(windowDirs, folders.WindowDirs(taskRef, window)...)
	}
	for _, windowDir := range windowDirs {
		for _, dir := range []string{windowDir, filepath.Join(windowDir, naming.SubfolderSubmitted)} {
			var submission models.EvidenceSubmission
			if err := readRecord(filepath.Join(dir, ".submission", "submission.yaml"), &submission); err != nil {
				return nil, err
			}
			// Earlier versions recorded the files of a sent submission without
			// a time of acceptance.
			sent := submission.Status == "submitted" || submission.Status == "accepted"
			for _, file := range submission.EvidenceFiles {
				if (file.AcceptedAt != nil || sent) && file.ChecksumSHA256 != "" {
					accepted[naming.FileSum{Name: file.Filename, SHA256: file.ChecksumSHA256}] = true
				}
			}
			var history models.SubmissionHistory
			if err := readRecord(filepath.Join(dir, ".submission", "history.yaml"), &history); err != nil {
				return nil, err
			}
			uploads := submission.Uploads
			for _, entry := range history.Entries {
				uploads = append(uploads, entry.Uploads...)
			}
			for _, upload := range uploads {
				if upload.Status == "accepted" {
					accepted[naming.FileSum{Name: upload.Filename, SHA256: upload.SHA256}] = true
				}
			}
		}
	}
	return accepted, nil
}

// readRecord decodes a submission record. A missing one says nothing; one that
// cannot be read would leave accepted files out unnoticed, so it is an error.
func readRecord(path string, into any) error {
	data, err := naming.ReadRegularFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err == nil {
		err = yaml.Unmarshal(data, into)
	}
	if err != nil {
		return fmt.Errorf("cannot read submission record %s: %w", path, err)
	}
	return nil
}

// packaged chooses the files of a window that go into a package: the current
// ones, then those submit archived after the collector accepted them, under the
// names they were sent with.
func packaged(read *snapshot, found []naming.WindowFile, accepted map[naming.FileSum]bool) []naming.WindowFile {
	var files, submitted []naming.WindowFile
	for _, file := range found {
		switch file.State {
		case naming.StateCurrent:
			files = append(files, file)
		case naming.StateSubmitted:
			sum := read.files[file.Path].sum
			name := naming.OriginalName(file, sum)
			if file.Err == nil && accepted[naming.FileSum{Name: name, SHA256: sum}] {
				file.Name = name
				submitted = append(submitted, file)
			}
		}
	}
	return append(files, submitted...)
}
