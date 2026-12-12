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
// external ID for this provider it is. Only an early Tugboat record, which
// names no provider at all, is recognized by its own number.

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
	externalID = strings.TrimSpace(externalID)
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
		case domain.SameExternalID(external[provider], externalID):
			if linked == nil || id == externalID {
				linked = &items[i]
			}
		case provider == tugboatProvider && id == externalID && isEarlyTugboat(id, external, meta):
			early = &items[i]
		}
	}
	if linked != nil {
		id, _, _, _ := identityOf(linked)
		return linked, id, nil
	}
	unreadable := us.mayHold(problems, externalID, apart)
	if early != nil && unreadable == nil {
		return early, externalID, nil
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
	return nil, id, unreadable
}

// mayHold returns an UnreadableError if one of the files that cannot be read
// may hold the record. The name a file is saved under says the ID of its
// record, so one that names another ID does not.
func (us *Storage) mayHold(problems []FileProblem, externalID, apart string) error {
	var files []string
	for _, problem := range problems {
		_, named, _, _, err := us.filenameGenerator.ParseFilename(filepath.Base(problem.Path))
		if err != nil || named == "" || strings.Contains(externalID, "_") ||
			named == externalID || strings.HasPrefix(named, apart) {
			files = append(files, problem.Path)
		}
	}
	if len(files) == 0 {
		return nil
	}
	return &UnreadableError{Files: files}
}

// UnreadableError says that it is not known whether a record is stored,
// because these files may hold it.
type UnreadableError struct{ Files []string }

func (e *UnreadableError) Error() string {
	return fmt.Sprintf("a local file that may hold it cannot be read; repair or move it: %s", strings.Join(e.Files, ", "))
}

// FindControl returns the control with this ID, or nil if none is stored. An
// error means that a file which cannot be read may hold it.
func (us *Storage) FindControl(id string) (*domain.Control, error) {
	controls, problems, err := recordsFor[domain.Control](us, us.controlsPath(), id)
	if err != nil {
		return nil, err
	}
	for i := range controls {
		if controls[i].ID == id {
			return &controls[i], nil
		}
	}
	return nil, us.mayHold(problems, id, id)
}

// byExternalID returns the record that this ID of the provider names. Not
// finding it is ErrNotFound only when every file could be read: the name of a
// file does not say which providers know its record.
func byExternalID[T any](items []T, problems []FileProblem, what, provider, externalID string) (*T, error) {
	for i := range items {
		if _, _, external, _ := identityOf(&items[i]); domain.SameExternalID(external[provider], externalID) {
			return &items[i], nil
		}
	}
	if len(problems) > 0 {
		unreadable := &UnreadableError{}
		for _, problem := range problems {
			unreadable.Files = append(unreadable.Files, problem.Path)
		}
		return nil, fmt.Errorf("%s of provider %q with external ID %q: %w", what, provider, externalID, unreadable)
	}
	return nil, fmt.Errorf("%s %w for provider %q with external ID %q", what, domain.ErrNotFound, provider, externalID)
}

// isEarlyTugboat reports whether a record was stored by a version before
// v0.0.5, which did not write external IDs: its own ID is the Tugboat number.
// That is certain only of a record that says nothing about any provider. Links
// and sync metadata, empty ones too, are signs that it is, or was, another
// provider's: unlinking leaves them.
func isEarlyTugboat(id string, external map[string]string, meta *domain.SyncMetadata) bool {
	return id != "" && strings.Trim(id, "0123456789") == "" && external == nil && meta == nil
}

// ProviderTaskID is the ID the provider has for the task, or empty when the
// task is not known to be the provider's.
func ProviderTaskID(task domain.EvidenceTask, provider string) string {
	return ProviderID(&task, provider)
}

// ProviderID is ProviderTaskID for a pointer to a record of any kind.
func ProviderID(record any, provider string) string {
	id, _, external, meta := identityOf(record)
	if given := domain.ExternalID(external, provider); given != "" {
		return given
	}
	if provider == tugboatProvider && isEarlyTugboat(id, external, meta) {
		return id
	}
	return ""
}

// LocalTask returns the task that is this record of the provider, as
// ProviderEvidenceTask finds it, or nil.
func LocalTask(tasks []domain.EvidenceTask, provider, externalID string) *domain.EvidenceTask {
	var early *domain.EvidenceTask
	for i := range tasks {
		task := &tasks[i]
		if domain.SameExternalID(task.ExternalIDs[provider], externalID) {
			return task
		}
		if domain.SameExternalID(ProviderTaskID(*task, provider), externalID) {
			early = task
		}
	}
	return early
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
