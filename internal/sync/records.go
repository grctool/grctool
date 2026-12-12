// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package sync

// A run loads each local collection once. What it saves replaces what it holds,
// and a record is read again from its own file before anything is applied to it
// or sent from it, so an edit made during the run is seen. A store that cannot
// read one record again is asked every time instead.

import (
	"errors"
	"fmt"

	"github.com/grctool/grctool/internal/domain"
)

// recordFiles is a store that can read one record again without the others.
type recordFiles interface {
	RecordFiles(kind string) (records []any, files, unreadable []string, err error)
	RecordFile(kind, file string) (any, error)
}

type collection struct {
	records []any
	// files names the file of a record by ID.
	files map[string]string
	// unreadable names the files that did not load.
	unreadable []string
}

func (c *cycle) collection(kind string) (*collection, error) {
	if held := c.cache[kind]; held != nil {
		return held, nil
	}
	held := &collection{files: map[string]string{}}
	store, ok := c.o.storage.(recordFiles)
	if !ok {
		records, err := c.loadAll(kind)
		held.records = records
		return held, err
	}
	records, files, unreadable, err := store.RecordFiles(kind)
	if err != nil {
		return nil, err
	}
	held.records, held.unreadable = records, unreadable
	for i, record := range records {
		held.files[partsOf(record).id] = files[i]
	}
	c.cache[kind] = held
	return held, nil
}

func (c *cycle) loadAll(kind string) ([]any, error) {
	var records []any
	switch kind {
	case "policy":
		all, err := c.o.storage.GetAllPolicies()
		for i := range all {
			records = append(records, &all[i])
		}
		return records, err
	case "control":
		all, err := c.o.storage.GetAllControls()
		for i := range all {
			records = append(records, &all[i])
		}
		return records, err
	case "evidence_task":
		all, err := c.o.storage.GetAllEvidenceTasks()
		for i := range all {
			records = append(records, &all[i])
		}
		return records, err
	}
	return nil, fmt.Errorf("unknown entity kind %q", kind)
}

// put makes what the run holds of a record the given one.
func (c *cycle) put(entity any) {
	parts := partsOf(entity)
	held := c.cache[parts.kind]
	if held == nil {
		return
	}
	// The record may have been renamed on the way, so its file is not known.
	delete(held.files, parts.id)
	for i, record := range held.records {
		if partsOf(record).id == parts.id {
			held.records[i] = entity
			return
		}
	}
	held.records = append(held.records, entity)
}

// unreadable names the local files of a kind that did not load. While there is
// one, a record that seems to be missing may be in it.
func (c *cycle) unreadable(kind string) []string {
	if held, err := c.collection(kind); err == nil {
		return held.unreadable
	}
	return nil
}

var errNotStored = errors.New("not found")

// loadByID returns the record as the run holds it.
func (c *cycle) loadByID(kind, id string) (any, error) {
	if _, ok := c.o.storage.(recordFiles); !ok {
		return c.stored(kind, id)
	}
	held, err := c.collection(kind)
	if err != nil {
		return nil, err
	}
	for _, record := range held.records {
		if partsOf(record).id == id {
			return record, nil
		}
	}
	return nil, fmt.Errorf("%s %s: %w", kind, id, errNotStored)
}

// stored asks a store that cannot name files for one record.
func (c *cycle) stored(kind, id string) (any, error) {
	var record any
	var err error
	switch kind {
	case "policy":
		if p, e := c.o.storage.GetPolicy(id); p != nil {
			record, err = p, e
		} else {
			err = e
		}
	case "control":
		if ctl, e := c.o.storage.GetControl(id); ctl != nil {
			record, err = ctl, e
		} else {
			err = e
		}
	default:
		if t, e := c.o.storage.GetEvidenceTask(id); t != nil {
			record, err = t, e
		} else {
			err = e
		}
	}
	return record, err
}

// load returns the local entity mapped to a provider record, or nil. Nil means
// that there is none only if lookupError is nil too.
func (c *cycle) load(kind, externalID string) any {
	// One provider record can be keyed in more than one way; the link index
	// says which local entity it is.
	if _, customKey := c.sp.(RecordKeyProvider); customKey {
		if id := c.localIDs[stateKey(kind, externalID)]; id != "" {
			entity, err := c.loadByID(kind, id)
			if err == nil && entity != nil && domain.SameExternalID(c.externalID(entity), externalID) {
				return entity
			}
			return nil
		}
	}
	if _, ok := c.o.storage.(recordFiles); !ok {
		return c.mapped(kind, externalID)
	}
	held, err := c.collection(kind)
	if err != nil {
		return nil
	}
	for _, record := range held.records {
		if domain.SameExternalID(partsOf(record).externalIDs[c.name], externalID) {
			return record
		}
	}
	return nil
}

func (c *cycle) mapped(kind, externalID string) any {
	var record any
	var err error
	switch kind {
	case "policy":
		p, e := c.o.storage.GetPolicyByExternalID(c.name, externalID)
		if err = e; p != nil {
			record = p
		}
	case "control":
		ctl, e := c.o.storage.GetControlByExternalID(c.name, externalID)
		if err = e; ctl != nil {
			record = ctl
		}
	case "evidence_task":
		t, e := c.o.storage.GetEvidenceTaskByExternalID(c.name, externalID)
		if err = e; t != nil {
			record = t
		}
	}
	if err == nil {
		return record
	}
	if !errors.Is(err, domain.ErrNotFound) {
		c.unmapped[kind] = err
	}
	return nil
}

// lookupError says why a record of this kind that was not found may be stored
// after all, or is nil. Such a record is neither imported again nor taken for
// deleted.
func (c *cycle) lookupError(kind string) error {
	held, err := c.collection(kind)
	switch {
	case err != nil:
		return fmt.Errorf("the local %s files cannot be read: %w", kind, err)
	case len(held.unreadable) > 0:
		return unreadableError(kind, held.unreadable)
	}
	return c.unmapped[kind]
}

// fresh reads a record from the store as it is now.
func (c *cycle) fresh(kind, id string) (any, error) {
	store, ok := c.o.storage.(recordFiles)
	if !ok {
		return c.stored(kind, id)
	}
	held, err := c.collection(kind)
	if err != nil {
		return nil, err
	}
	if file := held.files[id]; file != "" {
		if entity, err := store.RecordFile(kind, file); err == nil && partsOf(entity).id == id {
			for i, record := range held.records {
				if partsOf(record).id == id {
					held.records[i] = entity
				}
			}
			return entity, nil
		}
	}
	// Renamed, removed or new in this run.
	delete(c.cache, kind)
	return c.loadByID(kind, id)
}

// changedSince reports, with a note, that a record was edited after the given
// copy of it was read, so that nothing may be sent from that copy.
func (c *cycle) changedSince(entity any) bool {
	if _, ok := c.o.storage.(recordFiles); !ok || c.o.preview {
		return false
	}
	parts := partsOf(entity)
	now, err := c.fresh(parts.kind, parts.id)
	if err == nil && revision(now) == revision(entity) {
		return false
	}
	c.result.SkippedCount++
	c.result.Notes = append(c.result.Notes, fmt.Sprintf(
		"%s %s was changed locally during the sync; nothing was sent and it is compared again on the next run",
		parts.kind, parts.name()))
	return true
}

func (c *cycle) save(entity any) error {
	var err error
	switch e := entity.(type) {
	case *domain.Policy:
		err = c.o.storage.SavePolicy(e)
	case *domain.Control:
		err = c.o.storage.SaveControl(e)
	case *domain.EvidenceTask:
		err = c.o.storage.SaveEvidenceTask(e)
	default:
		return fmt.Errorf("unknown entity %T", entity)
	}
	if err == nil {
		c.put(entity)
	}
	return err
}
