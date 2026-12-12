// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"fmt"

	"github.com/grctool/grctool/internal/domain"
)

// RecordFiles loads a collection of "policy", "control" or "evidence_task"
// records once, each with the file it is in, so that one of them can be read
// again without loading the rest. unreadable names the files that did not load.
func (us *Storage) RecordFiles(kind string) (records []any, files, unreadable []string, err error) {
	switch kind {
	case "policy":
		return recordFiles[domain.Policy](us.fileStorage, us.policiesPath())
	case "control":
		return recordFiles[domain.Control](us.fileStorage, us.controlsPath())
	case "evidence_task":
		return recordFiles[domain.EvidenceTask](us.fileStorage, us.evidenceTasksPath())
	}
	return nil, nil, nil, fmt.Errorf("unknown entity kind %q", kind)
}

// RecordFile reads one record from a file RecordFiles named.
func (us *Storage) RecordFile(kind, file string) (any, error) {
	switch kind {
	case "policy":
		var p domain.Policy
		return &p, us.fileStorage.Load(us.policiesPath(), file, &p)
	case "control":
		var c domain.Control
		return &c, us.fileStorage.Load(us.controlsPath(), file, &c)
	case "evidence_task":
		var t domain.EvidenceTask
		return &t, us.fileStorage.Load(us.evidenceTasksPath(), file, &t)
	}
	return nil, fmt.Errorf("unknown entity kind %q", kind)
}

func recordFiles[T any](fs *FileStorage, collection string) ([]any, []string, []string, error) {
	items, names, problems, err := loadNamed[T](fs, collection)
	var records []any
	for i := range items {
		records = append(records, &items[i])
	}
	var unreadable []string
	for _, problem := range problems {
		unreadable = append(unreadable, problem.Path)
	}
	return records, names, unreadable, err
}
