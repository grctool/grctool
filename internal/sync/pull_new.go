// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package sync

// Importing a record for the first time needs its collection, the ledgers and
// the provider's state file, so new records are imported in batches: each of
// these is read and written a fixed number of times for a batch, not for each
// record. The workspace lock is released between batches.
//
// A run can be ended at any moment. The references are in the ledgers before a
// record carries one, and the state names what is being imported before it is
// there. A record that was written before its last synced copy has none on the
// next run, which then compares it with the provider's: equal ones are taken
// over, an edit on one side is kept, and edits on both are a conflict (R3).

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/interfaces"
)

// newRecordBatch is the smallest batch. Batches limit how long other commands
// wait for the workspace lock.
const newRecordBatch = 100

// batchSize grows with the collection, which every batch has to read: the
// reading then stays in proportion to the records imported, and the lock is
// held for little longer than the reading takes.
func (c *cycle) batchSize(kind string) int {
	held, err := c.collection(kind)
	if err != nil {
		return newRecordBatch
	}
	return max(newRecordBatch, len(held.records)/4)
}

type batchIdentity interface {
	BindBatch(work func(bind func(entity any) error, save func() error) error) error
}

type newRecordStore interface {
	recordFiles
	SaveNew(entity any) error
}

// newRecord is one record of a batch and what became of it.
type newRecord struct {
	change   interfaces.ChangeEntry
	record   *RemoteRecord
	entity   any
	err      error
	stateErr error
}

func (c *cycle) batchesNew() bool {
	_, identity := c.o.identity.(batchIdentity)
	_, store := c.o.storage.(newRecordStore)
	return identity && store && c.tracking()
}

// pullNew imports the next records without a local one, starting at pulls[from],
// and adds them to done by their index in pulls.
func (c *cycle) pullNew(ctx context.Context, pulls []pullItem, from int, done map[int]*newRecord) {
	var batch []*newRecord
	size := c.batchSize(pulls[from].entry.EntityType)
	for i := from; i < len(pulls) && len(batch) < size; i++ {
		item := pulls[i]
		if item.compared != "" {
			continue
		}
		n := &newRecord{change: item.entry, record: item.record}
		if n.record == nil {
			n.record, n.err = c.inventoryRecord(ctx, n.change.EntityType, n.change.EntityID)
		}
		if n.err != nil {
			n.err = fmt.Errorf("pull %s %s: %w", n.change.EntityType, n.change.EntityID, n.err)
		} else {
			n.change.Hash = n.record.Hash
		}
		batch = append(batch, n)
		done[i] = n
	}

	identity, _ := c.o.identity.(batchIdentity)
	err := identity.BindBatch(func(bind func(any) error, save func() error) error {
		now := time.Now()
		c.prepareNew(batch, bind, now)
		if err := save(); err != nil {
			return err
		}
		c.saveNew(batch, now)
		return nil
	})
	if err != nil {
		for _, n := range batch {
			if n.err == nil {
				n.err = allocateError(n.change.EntityType, err)
			}
		}
	}
}

// prepareNew builds the records of a batch and gives them their references,
// from the collections as they are now that the lock is held.
func (c *cycle) prepareNew(batch []*newRecord, bind func(any) error, now time.Time) {
	stored := map[string]bool{} // remote records that have a local one
	read := map[string]error{}  // by kind
	for _, n := range batch {
		kind := n.change.EntityType
		if n.err != nil {
			continue
		}
		if _, ok := read[kind]; !ok {
			delete(c.cache, kind)
			held, err := c.collection(kind)
			read[kind] = err
			if err == nil {
				for _, entity := range held.records {
					parts := partsOf(entity)
					c.used[kind+"/"+parts.id], c.used[kind+"/"+parts.ref] = true, true
					stored[stateKey(kind, c.externalID(entity))] = true
				}
			}
		}
		key := stateKey(kind, n.change.EntityID)
		files := c.unreadable(kind)
		switch {
		case read[kind] != nil:
			n.err = read[kind]
		case stored[key]:
			n.err = errLocalChanged
		case len(files) > 0:
			n.err = unreadableError(kind, files)
		}
		if n.err != nil {
			continue
		}
		entity := c.pulledEntity(n.change, nil, n.record.Entity, n.record, now)
		if err := bind(entity); err != nil {
			n.err = allocateError(kind, err)
			continue
		}
		parts := partsOf(entity)
		c.used[kind+"/"+parts.id], c.used[kind+"/"+parts.ref] = true, true
		stored[key], n.entity = true, entity
	}
}

// unreadableError refuses an import: a new record could be one of those that
// did not load, and saving it could replace that file.
func unreadableError(kind string, files []string) error {
	return fmt.Errorf("not imported while a local %s file cannot be read; repair or move it: %s", kind, strings.Join(files, ", "))
}

// saveNew writes the prepared records of a batch, then their last synced
// copies. One record that cannot be saved does not stop the others.
func (c *cycle) saveNew(batch []*newRecord, now time.Time) {
	store, _ := c.o.storage.(newRecordStore)
	marks, copies := map[string]func(*EntityState){}, map[string]func(*EntityState){}
	for _, n := range batch {
		if n.err == nil {
			marks[stateKey(n.change.EntityType, n.change.EntityID)] = func(s *EntityState) {
				s.Imported, s.ImportedAt = partsOf(n.entity).id, now
			}
		}
	}
	if len(marks) == 0 {
		return
	}
	earlier := map[string]EntityState{}
	for key := range marks {
		if state := c.states[key]; state != nil {
			earlier[key] = *state
		}
	}
	// Who was imported from what cannot be learned from the files afterwards.
	// Failing to save it stops nothing: it is saved again below, and only that
	// failure is reported.
	_ = c.updateStates(marks) // #nosec G104 -- The write below repeats this one and reports its failure.
	for _, n := range batch {
		if n.err != nil {
			continue
		}
		key := stateKey(n.change.EntityType, n.change.EntityID)
		if n.err = store.SaveNew(n.entity); n.err != nil {
			copies[key] = func(s *EntityState) { s.Imported, s.ImportedAt = earlier[key].Imported, earlier[key].ImportedAt }
			continue
		}
		c.put(n.entity)
		parts := partsOf(n.entity)
		c.linked[key], c.localIDs[key] = []string{parts.name()}, parts.id
		copies[key] = func(s *EntityState) { c.notePull(s, n.entity, n.record, true, now) }
	}
	if err := c.updateStates(copies); err != nil {
		for _, n := range batch {
			if n.err == nil {
				n.stateErr = err
			}
		}
	}
}
