// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/grctool/grctool/internal/domain"
)

// tugboatProvider is the one provider whose records early versions stored
// without naming it, and whose links name a control by its Tugboat ID.
const tugboatProvider = "tugboat"

// Two providers may give unrelated records the same ID, so the ID alone never
// says that a stored record is the provider's. The record is the one whose
// external ID for this provider it is. Only an early Tugboat record, which has
// no external ID, is recognized by its own number.

// ProviderPolicy returns the stored policy that is this record of the provider,
// or nil, and the local ID it has, or gets when it is stored for the first
// time. An error means that a file which cannot be read may hold the record;
// the ID is then the one a new record would get.
func (us *Storage) ProviderPolicy(provider, externalID string) (*domain.Policy, string, error) {
	return providerRecord[domain.Policy](us, us.policiesPath(), provider, externalID)
}

// ProviderControl is ProviderPolicy for a control.
func (us *Storage) ProviderControl(provider, externalID string) (*domain.Control, string, error) {
	return providerRecord[domain.Control](us, us.controlsPath(), provider, externalID)
}

// ProviderEvidenceTask is ProviderPolicy for an evidence task.
func (us *Storage) ProviderEvidenceTask(provider, externalID string) (*domain.EvidenceTask, string, error) {
	return providerRecord[domain.EvidenceTask](us, us.evidenceTasksPath(), provider, externalID)
}

func providerRecord[T any](us *Storage, collection, provider, externalID string) (*T, string, error) {
	apart := provider + "-" + externalID
	items, problems, err := recordsFor[T](us, collection, externalID)
	if err != nil {
		return nil, externalID, err
	}
	var linked, early *T
	taken := false
	for i := range items {
		id, reference, external, meta := identityOf(&items[i])
		taken = taken || id == externalID || reference == externalID
		switch {
		case strings.TrimSpace(external[provider]) == externalID:
			if linked == nil || id == externalID {
				linked = &items[i]
			}
		case provider == tugboatProvider && id == externalID && isEarlyTugboat(id, external, meta):
			early = &items[i]
		}
	}
	if linked == nil {
		linked = early
	}
	if linked != nil {
		id, _, _, _ := identityOf(linked)
		return linked, id, nil
	}

	id := externalID
	for n := 2; taken; n++ {
		id = apart
		if n > 2 {
			id = fmt.Sprintf("%s-%d", apart, n-1)
		}
		others, _, err := recordsFor[T](us, collection, id)
		if err != nil {
			return nil, id, err
		}
		taken = false
		for i := range others {
			otherID, reference, _, _ := identityOf(&others[i])
			taken = taken || otherID == id || reference == id
		}
	}
	var files []string
	for _, problem := range problems {
		if us.mayHold(problem.Path, externalID, apart) {
			files = append(files, problem.Path)
		}
	}
	if len(files) > 0 {
		return nil, id, &UnreadableError{Files: files}
	}
	return nil, id, nil
}

// mayHold reports whether a file that cannot be read may hold the record. The
// name a file is saved under says the ID of its record, so one that names
// another ID does not.
func (us *Storage) mayHold(path, externalID, apart string) bool {
	_, named, _, _, err := us.filenameGenerator.ParseFilename(filepath.Base(path))
	return err != nil || named == "" || strings.Contains(externalID, "_") ||
		named == externalID || strings.HasPrefix(named, apart)
}

// UnreadableError says that a record was not stored because one of these files
// may hold it.
type UnreadableError struct{ Files []string }

func (e *UnreadableError) Error() string {
	return fmt.Sprintf("not stored while a local file that may hold it cannot be read; repair or move it: %s", strings.Join(e.Files, ", "))
}

// isEarlyTugboat reports whether a record without a Tugboat ID was stored by a
// version that did not write one: its own ID is the Tugboat number. A record
// that took its number from another provider is not one, and neither is one
// that was unlinked, which keeps its sync metadata.
func isEarlyTugboat(id string, external map[string]string, meta *domain.SyncMetadata) bool {
	if id == "" || strings.Trim(id, "0123456789") != "" {
		return false
	}
	others := false
	for provider, value := range external {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if provider == tugboatProvider || value == id {
			return false
		}
		others = true
	}
	return others || meta == nil
}

// LocalTask returns the task that is this record of the provider, as
// ProviderEvidenceTask finds it, or nil.
func LocalTask(tasks []domain.EvidenceTask, provider, externalID string) *domain.EvidenceTask {
	var early *domain.EvidenceTask
	for i := range tasks {
		task := &tasks[i]
		if strings.TrimSpace(task.ExternalIDs[provider]) == externalID {
			return task
		}
		if provider == tugboatProvider && task.ID == externalID && isEarlyTugboat(task.ID, task.ExternalIDs, task.SyncMetadata) {
			early = task
		}
	}
	return early
}

// namesExternal reports whether the external IDs name this record. A blank ID
// names none.
func namesExternal(external map[string]string, provider, externalID string) bool {
	return strings.TrimSpace(externalID) != "" && external[provider] == externalID
}

func identityOf(record any) (id, reference string, external map[string]string, meta *domain.SyncMetadata) {
	switch r := record.(type) {
	case *domain.Policy:
		return r.ID, r.ReferenceID, r.ExternalIDs, r.SyncMetadata
	case *domain.Control:
		return r.ID, r.ReferenceID, r.ExternalIDs, r.SyncMetadata
	case *domain.EvidenceTask:
		return r.ID, r.ReferenceID, r.ExternalIDs, r.SyncMetadata
	}
	return "", "", nil, nil
}

// checkReplaceable refuses to save the record over a file that does not hold
// it: one that cannot be read, or that holds another record.
func checkReplaceable[T any](path string, before []byte, readErr error, id string, idOf func(*T) string) error {
	if errors.Is(readErr, os.ErrNotExist) {
		return nil
	}
	var stored T
	if readErr == nil {
		readErr = decodeEntityFile(before, &stored)
	}
	if readErr != nil {
		return fmt.Errorf("%s cannot be read and was not replaced; repair or move it: %w", path, readErr)
	}
	if held := idOf(&stored); held != id {
		return fmt.Errorf("%s holds the record %q and was not replaced by %q; repair or move it", path, held, id)
	}
	return nil
}
