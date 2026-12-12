// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package registry

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/grctool/grctool/internal/logger"
)

// LedgerEntry is one append-only allocation: the binding between a
// provider-native entity ID and the GRCTool-native reference allocated for it.
type LedgerEntry struct {
	EntityID  string `json:"entity_id"`
	Reference string `json:"reference"`
	Name      string `json:"name"`
	Framework string `json:"framework"`
	Status    string `json:"status"`
}

// entityInfo carries the mutable metadata of an entity. The native reference is
// deliberately absent: it is allocated by the ledger and never updated.
type entityInfo struct {
	Name      string
	Framework string
	Status    string
}

// ledgerSpec captures everything that differs between entity types. Every
// entity type (evidence tasks, policies, controls) shares one implementation of
// the append-only invariant and only supplies its reference vocabulary here.
type ledgerSpec struct {
	// component is the logging component name.
	component string

	// fileName is the ledger file name under <dataDir>/docs.
	fileName string

	// entityColumn is the CSV header of the entity ID column.
	entityColumn string

	// firstRefNum is the first candidate number for a fresh allocation.
	firstRefNum int

	// format renders a fresh native reference for a candidate number.
	format func(num int) string

	// valid reports whether a claimed native reference is well-formed.
	valid func(reference string) bool

	// allocNumber returns the allocation counter value encoded in a reference
	// that this spec could itself have produced, or 0 for any other reference.
	// It keeps the allocation counter from being dragged forward by references
	// that come from a different numbering space (for example the AC1/OM2
	// control references, which do not participate in C<n> allocation).
	allocNumber func(reference string) int

	// sortNumber returns the number used to order entries in the ledger file.
	sortNumber func(reference string) int

	// key, when set, replaces ReferenceKey as the comparison key. Two
	// references with the same key are one reference. The spelling a user
	// typed is stored as given; only comparisons use the key.
	key func(reference string) string
}

// k returns the comparison key of a reference for this spec.
func (l *referenceLedger) k(reference string) string {
	if l.spec.key != nil {
		return l.spec.key(reference)
	}
	return ReferenceKey(reference)
}

// referenceLedger is the append-only allocation ledger shared by every entity
// type. A reference is allocated once, stays bound to the entity it was
// allocated for, and is never reused or moved to a different entity. Any
// attempt to rebind an allocated reference is rejected (never silently
// applied), logged, and recorded via conflictList.
//
// Removing an entity retires its reference rather than freeing it, and the
// retirement is persisted: retired allocations are written to the ledger file
// flagged in the retired column and replayed on load. The append-only guarantee
// therefore spans process restarts, not just one process lifetime.
//
// All methods are safe for concurrent use, so a single ledger can be shared
// across concurrent multi-provider sync.
type referenceLedger struct {
	mu         sync.RWMutex
	spec       ledgerSpec
	filePath   string
	entries    map[string]*LedgerEntry // entity ID -> entry
	references map[string]string       // live reference -> entity ID
	allocated  map[string]string       // Append-only: reference -> entity ID, never deleted
	retired    map[string]*LedgerEntry // Retired reference -> last known entry of its owner
	conflicts  []ReferenceConflict     // Rejected reassignment attempts, in detection order
	nextRefNum int                     // Next candidate reference number
	dirty      bool                    // State changed since the last save
	log        logger.Logger           // Optional explicit logger
}

// newReferenceLedger creates an empty ledger rooted at dataDir.
func newReferenceLedger(dataDir string, spec ledgerSpec) *referenceLedger {
	return &referenceLedger{
		spec:       spec,
		filePath:   filepath.Join(dataDir, "docs", spec.fileName),
		entries:    make(map[string]*LedgerEntry),
		references: make(map[string]string),
		allocated:  make(map[string]string),
		retired:    make(map[string]*LedgerEntry),
		nextRefNum: spec.firstRefNum,
	}
}

// setLogger installs an explicit logger for reassignment reporting.
func (l *referenceLedger) setLogger(log logger.Logger) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.log = log
}

// path returns the ledger file path.
func (l *referenceLedger) path() string {
	return l.filePath
}

// load reads the persisted ledger.
//
// The file is the persisted allocation ledger, so rows that would reassign an
// already-allocated reference (a duplicate entity ID or a duplicate reference)
// are rejected rather than applied: the first binding wins and the offending
// row is logged and recorded as a conflict.
//
// Rows flagged in the retired column are allocations whose entity was removed.
// They are replayed into the append-only allocation map without being bound to
// a live entity, so retirement survives a save/reload cycle: the reference stays
// unavailable to any other entity, while its original owner can still reclaim
// it. Legacy files written before the retired column existed have no retired
// rows and load unchanged.
func (l *referenceLedger) load() error {
	l.mu.Lock()
	defer l.mu.Unlock()

	// Check if file exists
	if _, err := os.Stat(l.filePath); os.IsNotExist(err) {
		// File doesn't exist, start with empty ledger
		return nil
	}

	file, err := os.Open(l.filePath)
	if err != nil {
		return fmt.Errorf("failed to open registry file: %w", err)
	}
	defer file.Close()

	reader := csv.NewReader(file)

	// Read header row
	header, err := reader.Read()
	if err != nil {
		if err == io.EOF {
			// Empty file, that's okay
			return nil
		}
		return fmt.Errorf("failed to read header: %w", err)
	}

	// Validate header. Two widths are accepted: the current layout with the
	// trailing retired column, and the legacy layout without it (files written
	// before retirement was persisted). The width alone decides how rows are
	// read, so a missing column is never mistaken for data.
	expectedHeader := l.spec.header()
	legacyHeader := l.spec.legacyHeader()
	hasRetiredColumn, err := headerLayout(header, expectedHeader, legacyHeader)
	if err != nil {
		return err
	}
	columns := len(header)

	// Read entries
	for {
		record, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("failed to read registry entry: %w", err)
		}

		if len(record) != columns {
			continue // Skip malformed rows
		}

		entityID := strings.TrimSpace(record[0])
		if entityID == "" {
			continue // Skip rows with empty entity ID
		}

		reference := strings.TrimSpace(record[1])

		entry := &LedgerEntry{
			EntityID:  entityID,
			Reference: reference,
			Name:      record[2],
			Framework: record[3],
			Status:    record[4],
		}

		if hasRetiredColumn && isRetiredFlag(record[5]) {
			l.loadRetiredLocked(entry)
			continue
		}

		// Reject rows that would rebind an already-loaded allocation.
		if existing, exists := l.entries[entityID]; exists {
			if l.k(existing.Reference) != l.k(reference) {
				l.recordConflictLocked(ReferenceConflict{
					TaskID:             entityID,
					ExistingReference:  existing.Reference,
					AttemptedReference: reference,
					HolderTaskID:       l.allocated[l.k(reference)],
					Reason:             ReasonRebindEntity,
				})
			}
			continue
		}
		// A reference already allocated to a different entity is never rebound,
		// whether that entity is still live or the reference is retired.
		if holder, exists := l.allocated[l.k(reference)]; exists && holder != entityID {
			l.recordConflictLocked(ReferenceConflict{
				TaskID:             entityID,
				ExistingReference:  "",
				AttemptedReference: reference,
				HolderTaskID:       holder,
				Reason:             ReasonReferenceHeld,
			})
			continue
		}

		// Binding clears any retirement of this reference: its original owner is
		// live again.
		l.bindLocked(entityID, reference, entityInfo{
			Name:      entry.Name,
			Framework: entry.Framework,
			Status:    entry.Status,
		})
		l.advanceAllocationLocked(reference)
	}

	return nil
}

// loadRetiredLocked replays a persisted retirement: the reference stays in the
// append-only allocation map, bound to no live entity. Caller must hold the
// write lock.
func (l *referenceLedger) loadRetiredLocked(entry *LedgerEntry) {
	if entry.Reference == "" {
		return // Nothing was ever allocated, so nothing can be retired
	}

	// A live binding for this reference always wins over a retirement row.
	if _, live := l.references[l.k(entry.Reference)]; live {
		return
	}

	if holder, exists := l.allocated[l.k(entry.Reference)]; exists && holder != entry.EntityID {
		l.recordConflictLocked(ReferenceConflict{
			TaskID:             entry.EntityID,
			ExistingReference:  "",
			AttemptedReference: entry.Reference,
			HolderTaskID:       holder,
			Reason:             ReasonReferenceHeld,
		})
		return
	}

	l.allocated[l.k(entry.Reference)] = entry.EntityID
	l.retired[l.k(entry.Reference)] = entry
	l.advanceAllocationLocked(entry.Reference)
}

// advanceAllocationLocked moves the allocation counter past a reference this
// spec could have allocated. Caller must hold the write lock.
func (l *referenceLedger) advanceAllocationLocked(reference string) {
	if refNum := l.spec.allocNumber(reference); refNum >= l.nextRefNum {
		l.nextRefNum = refNum + 1
	}
}

// save writes the ledger to its CSV file. The live file is replaced via
// temp-file + rename so a crash mid-write cannot truncate the allocation
// history and cause the next load to reissue ET-0001 / P1000 / C1.
func (l *referenceLedger) save() error {
	l.mu.Lock()
	defer l.mu.Unlock()

	dir := filepath.Dir(l.filePath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("failed to create registry directory: %w", err)
	}

	var buf bytes.Buffer
	writer := csv.NewWriter(&buf)
	if err := writer.Write(l.spec.header()); err != nil {
		return fmt.Errorf("failed to write header: %w", err)
	}

	// Write live bindings and retired allocations sorted by reference number for
	// consistent ordering. Retired rows carry the reference forward so that a
	// reload cannot hand it to a different entity.
	for _, row := range l.sortedRowsLocked() {
		record := []string{
			row.entry.EntityID,
			row.entry.Reference,
			row.entry.Name,
			row.entry.Framework,
			row.entry.Status,
			strconv.FormatBool(row.retired),
		}
		if err := writer.Write(record); err != nil {
			return fmt.Errorf("failed to write registry entry: %w", err)
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return fmt.Errorf("failed to flush registry: %w", err)
	}

	tmp := fmt.Sprintf("%s.%d.tmp", l.filePath, os.Getpid())
	if err := writeFileSynced(tmp, buf.Bytes()); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("failed to write registry temp file: %w", err)
	}
	if err := os.Rename(tmp, l.filePath); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("failed to replace registry file: %w", err)
	}
	l.dirty = false
	return nil
}

// saveIfDirty saves the ledger only when something changed since it was loaded
// or last saved.
func (l *referenceLedger) saveIfDirty() error {
	l.mu.RLock()
	dirty := l.dirty
	l.mu.RUnlock()
	if !dirty {
		return nil
	}
	return l.save()
}

// register binds entityID to its authoritative native reference and returns it.
//
// claimed is the native reference the entity arrived with, if any. When the
// claim conflicts with the append-only ledger the reassignment is rejected: the
// ledger keeps (or freshly allocates) the authoritative reference, returns it,
// logs the attempt, and records it in the conflict list. The returned error, if
// any, wraps ErrReferenceReassignment and is a *ReferenceConflict.
func (l *referenceLedger) register(entityID, claimed string, info entityInfo) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.registerLocked(entityID, claimed, info)
}

// registerLocked performs registration. Caller must hold the write lock.
func (l *referenceLedger) registerLocked(entityID, claimed string, info entityInfo) (string, error) {
	claimed = strings.TrimSpace(claimed)

	// Known entity: its native reference is already allocated and immutable.
	if entry, exists := l.entries[entityID]; exists {
		if claimed != "" && l.k(claimed) != l.k(entry.Reference) {
			return entry.Reference, l.recordConflictLocked(ReferenceConflict{
				TaskID:             entityID,
				ExistingReference:  entry.Reference,
				AttemptedReference: claimed,
				HolderTaskID:       l.allocated[l.k(claimed)],
				Reason:             ReasonRebindEntity,
			})
		}

		// Update existing entry metadata (the reference is never touched)
		l.dirty = true
		entry.Name = info.Name
		entry.Framework = info.Framework
		entry.Status = info.Status
		return entry.Reference, nil
	}

	// Unknown entity carrying a native reference. This is the normal path when
	// the ledger is rebuilt from entities that were allocated in an earlier
	// run: re-record the existing allocation instead of handing out a new one.
	if claimed != "" {
		holder, isAllocated := l.allocated[l.k(claimed)]

		switch {
		case isAllocated && holder != entityID:
			// The reference belongs to another entity; never move it. The
			// entity gets a fresh append-only reference instead.
			reference := l.allocateReferenceLocked()
			l.bindLocked(entityID, reference, info)
			return reference, l.recordConflictLocked(ReferenceConflict{
				TaskID:             entityID,
				ExistingReference:  reference,
				AttemptedReference: claimed,
				HolderTaskID:       holder,
				Reason:             ReasonReferenceHeld,
			})

		case !l.spec.valid(claimed):
			reference := l.allocateReferenceLocked()
			l.bindLocked(entityID, reference, info)
			return reference, l.recordConflictLocked(ReferenceConflict{
				TaskID:             entityID,
				ExistingReference:  reference,
				AttemptedReference: claimed,
				Reason:             ReasonMalformed,
			})

		default:
			l.bindLocked(entityID, claimed, info)
			l.advanceAllocationLocked(claimed)
			return claimed, nil
		}
	}

	// Fresh allocation
	reference := l.allocateReferenceLocked()
	l.bindLocked(entityID, reference, info)
	return reference, nil
}

// bindLocked binds an entity to a native reference and records the allocation
// in the append-only ledger. Caller must hold the write lock.
func (l *referenceLedger) bindLocked(entityID, reference string, info entityInfo) {
	entry := &LedgerEntry{
		EntityID:  entityID,
		Reference: reference,
		Name:      info.Name,
		Framework: info.Framework,
		Status:    info.Status,
	}

	l.dirty = true
	l.entries[entityID] = entry
	l.references[l.k(reference)] = entityID
	l.allocated[l.k(reference)] = entityID

	// The reference is live again, so it is no longer retired. The allocation
	// itself is untouched: it stays bound to this same entity either way.
	delete(l.retired, l.k(reference))
}

// bindExisting records the reference an entity on disk already carries. A
// claim that is not well-formed is ignored (the file keeps what it says; the
// ledger does not spend a reference on it). A claim held by another entity is
// rejected and reported; unlike register, no replacement reference is
// allocated.
func (l *referenceLedger) bindExisting(entityID, claimed string, info entityInfo) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	claimed = strings.TrimSpace(claimed)
	if entityID == "" || claimed == "" || !l.spec.valid(claimed) {
		return nil
	}
	if entry, ok := l.entries[entityID]; ok {
		if l.k(entry.Reference) == l.k(claimed) {
			entry.Name, entry.Framework, entry.Status = info.Name, info.Framework, info.Status
			return nil
		}
		return l.recordConflictLocked(ReferenceConflict{
			TaskID: entityID, ExistingReference: entry.Reference,
			AttemptedReference: claimed, HolderTaskID: l.allocated[l.k(claimed)], Reason: ReasonRebindEntity,
		})
	}
	if holder, taken := l.allocated[l.k(claimed)]; taken && holder != entityID {
		if !strings.HasPrefix(holder, reservedPrefix) {
			return l.recordConflictLocked(ReferenceConflict{
				TaskID: entityID, AttemptedReference: claimed, HolderTaskID: holder, Reason: ReasonReferenceHeld,
			})
		}
		// A reservation made for an id-less file: the file now has an id.
		delete(l.allocated, l.k(claimed))
		delete(l.retired, l.k(claimed))
		l.dirty = true
	}
	l.bindLocked(entityID, claimed, info)
	l.advanceAllocationLocked(claimed)
	return nil
}

// reservedPrefix marks the synthetic owner of a reservation: a reference that
// an entity file names (in its body or its file name) but that no ledger entity
// owns. The reservation is persisted as a retired row, so it outlives the file.
const reservedPrefix = "reserved:"

// reserve marks references as allocated without binding them to an entity, so
// allocation can never return them. Well-formed references only. The
// reservation is persisted with the ledger.
func (l *referenceLedger) reserve(references []string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	for _, reference := range references {
		reference = strings.TrimSpace(reference)
		if reference == "" || !l.spec.valid(reference) {
			continue
		}
		key := l.k(reference)
		if _, taken := l.allocated[key]; !taken {
			l.dirty = true
			owner := reservedPrefix + reference
			l.allocated[key] = owner
			l.retired[key] = &LedgerEntry{EntityID: owner, Reference: reference}
		}
		l.advanceAllocationLocked(reference)
	}
}

// allocateReferenceLocked returns the next never-allocated native reference.
// Caller must hold the write lock.
func (l *referenceLedger) allocateReferenceLocked() string {
	for {
		reference := l.spec.format(l.nextRefNum)
		l.nextRefNum++
		if _, taken := l.allocated[l.k(reference)]; !taken {
			return reference
		}
	}
}

// recordConflictLocked logs and records a rejected reassignment attempt and
// returns it as an error. Caller must hold the write lock.
func (l *referenceLedger) recordConflictLocked(conflict ReferenceConflict) error {
	conflict.DetectedAt = time.Now()
	l.conflicts = append(l.conflicts, conflict)

	if log := l.loggerLocked(); log != nil {
		log.Error("Rejected native reference reassignment",
			logger.String("task_id", conflict.TaskID),
			logger.String("existing_reference", conflict.ExistingReference),
			logger.String("attempted_reference", conflict.AttemptedReference),
			logger.String("holder_task_id", conflict.HolderTaskID),
			logger.String("reason", conflict.Reason),
			logger.String("registry_file", l.filePath))
	}

	result := conflict
	return &result
}

// loggerLocked resolves the logger to use. Caller must hold the lock.
func (l *referenceLedger) loggerLocked() logger.Logger {
	if l.log != nil {
		return l.log
	}
	return logger.WithComponent(l.spec.component)
}

// conflictList returns the rejected native reference reassignment attempts
// detected by this ledger, in detection order.
func (l *referenceLedger) conflictList() []ReferenceConflict {
	l.mu.RLock()
	defer l.mu.RUnlock()

	conflicts := make([]ReferenceConflict, len(l.conflicts))
	copy(conflicts, l.conflicts)
	return conflicts
}

// reference returns the native reference allocated to an entity.
func (l *referenceLedger) reference(entityID string) (string, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	entry, exists := l.entries[entityID]
	if !exists {
		return "", false
	}
	return entry.Reference, true
}

// entityID returns the entity a live native reference is bound to.
func (l *referenceLedger) entityID(reference string) (string, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	entityID, exists := l.references[l.k(reference)]
	return entityID, exists
}

// isAllocated reports whether a native reference has ever been allocated,
// including references retired by removing their entity.
func (l *referenceLedger) isAllocated(reference string) bool {
	l.mu.RLock()
	defer l.mu.RUnlock()

	_, exists := l.allocated[l.k(reference)]
	return exists
}

// entry returns a copy of the ledger entry for an entity.
func (l *referenceLedger) entry(entityID string) (*LedgerEntry, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()

	entry, exists := l.entries[entityID]
	if !exists {
		return nil, false
	}

	copied := *entry
	return &copied, true
}

// allEntries returns copies of all entries sorted by reference number.
func (l *referenceLedger) allEntries() []*LedgerEntry {
	l.mu.RLock()
	defer l.mu.RUnlock()

	return l.sortedEntriesLocked()
}

// sortedEntriesLocked returns copies of all entries sorted by reference number.
// Caller must hold at least the read lock.
func (l *referenceLedger) sortedEntriesLocked() []*LedgerEntry {
	entries := make([]*LedgerEntry, 0, len(l.entries))
	for _, entry := range l.entries {
		copied := *entry
		entries = append(entries, &copied)
	}

	sort.Slice(entries, func(i, j int) bool {
		refNumI := l.spec.sortNumber(entries[i].Reference)
		refNumJ := l.spec.sortNumber(entries[j].Reference)
		if refNumI != refNumJ {
			return refNumI < refNumJ
		}
		return entries[i].Reference < entries[j].Reference
	})

	return entries
}

// ledgerRow is one persisted row: an allocation and whether it is retired.
type ledgerRow struct {
	entry   *LedgerEntry
	retired bool
}

// sortedRowsLocked returns every persisted allocation - live bindings and
// retired references alike - sorted by reference number. Caller must hold at
// least the read lock.
func (l *referenceLedger) sortedRowsLocked() []ledgerRow {
	rows := make([]ledgerRow, 0, len(l.entries)+len(l.retired))
	for _, entry := range l.entries {
		copied := *entry
		rows = append(rows, ledgerRow{entry: &copied})
	}
	for _, entry := range l.retired {
		copied := *entry
		rows = append(rows, ledgerRow{entry: &copied, retired: true})
	}

	sort.Slice(rows, func(i, j int) bool {
		refNumI := l.spec.sortNumber(rows[i].entry.Reference)
		refNumJ := l.spec.sortNumber(rows[j].entry.Reference)
		if refNumI != refNumJ {
			return refNumI < refNumJ
		}
		if rows[i].entry.Reference != rows[j].entry.Reference {
			return rows[i].entry.Reference < rows[j].entry.Reference
		}
		return rows[i].entry.EntityID < rows[j].entry.EntityID
	})

	return rows
}

// updateInfo updates the mutable metadata of a known entity.
// The native reference is immutable and is never changed here.
func (l *referenceLedger) updateInfo(entityID string, info entityInfo) {
	l.mu.Lock()
	defer l.mu.Unlock()

	if entry, exists := l.entries[entityID]; exists {
		entry.Name = info.Name
		entry.Framework = info.Framework
		entry.Status = info.Status
		l.dirty = true
	}
}

// remove removes an entity from the ledger (use with caution).
// The native reference it held is retired, not freed: it is kept in the
// append-only allocation ledger so it can never be handed to another entity,
// and the retirement is persisted so it survives a save/load cycle. The entity
// it was allocated for can still reclaim it by registering with it again.
func (l *referenceLedger) remove(entityID string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	entry, exists := l.entries[entityID]
	if !exists {
		return false
	}

	l.dirty = true
	delete(l.entries, entityID)
	delete(l.references, l.k(entry.Reference))

	// Retire the reference: remember its last known metadata so the retirement
	// can be persisted and replayed on the next load.
	retired := *entry
	l.retired[l.k(entry.Reference)] = &retired
	return true
}

// stats returns the statistics shared by every ledger-backed registry.
func (l *referenceLedger) stats() map[string]interface{} {
	l.mu.RLock()
	defer l.mu.RUnlock()

	return map[string]interface{}{
		"total_entries":        len(l.entries),
		"next_reference_num":   l.nextRefNum,
		"allocated_references": len(l.allocated),
		"retired_references":   len(l.retired),
		"reference_conflicts":  len(l.conflicts),
		"registry_file_path":   l.filePath,
	}
}

// highestEntityID returns the highest numeric entity ID in the ledger.
func (l *referenceLedger) highestEntityID() string {
	l.mu.RLock()
	defer l.mu.RUnlock()

	highest := 0
	highestStr := ""
	for entityID := range l.entries {
		if num, err := strconv.Atoi(entityID); err == nil && num > highest {
			highest = num
			highestStr = entityID
		} else if highestStr == "" {
			highestStr = entityID
		}
	}
	return highestStr
}

// retiredColumn is the CSV header of the column that flags a retired
// allocation: a reference whose entity was removed, kept in the ledger so it can
// never be handed to another entity.
const retiredColumn = "retired"

// header returns the CSV header for the ledger file.
func (s ledgerSpec) header() []string {
	return append(s.legacyHeader(), retiredColumn)
}

// legacyHeader returns the CSV header written before retirement was persisted.
// Files with this header are still read; they simply carry no retired rows.
func (s ledgerSpec) legacyHeader() []string {
	return []string{s.entityColumn, "reference", "name", "framework", "status"}
}

// headerLayout decides which layout a ledger file uses from its header row and
// reports whether it carries the retired column.
func headerLayout(header, expected, legacy []string) (bool, error) {
	switch len(header) {
	case len(expected):
		// Only accept the wider layout when the extra column really is the
		// retired flag, so an unrelated sixth column is not read as one.
		if strings.EqualFold(strings.TrimSpace(header[len(header)-1]), retiredColumn) {
			return true, nil
		}
	case len(legacy):
		return false, nil
	}

	return false, fmt.Errorf("invalid header: expected %v or %v, got %v", expected, legacy, header)
}

// isRetiredFlag reports whether a retired column value marks the row as a
// retired allocation. Anything that is not an affirmative flag (including the
// empty value written for live rows) means the row is a live binding.
func isRetiredFlag(value string) bool {
	retired, err := strconv.ParseBool(strings.TrimSpace(value))
	return err == nil && retired
}

// trailingNumber extracts the trailing digits of a reference (for example 123
// from "ET-0123" or 36 from "P36"), or 0 when there are none.
func trailingNumber(reference string) int {
	end := len(reference)
	start := end
	for start > 0 && reference[start-1] >= '0' && reference[start-1] <= '9' {
		start--
	}
	if start == end {
		return 0
	}

	num, err := strconv.Atoi(reference[start:end])
	if err != nil {
		return 0
	}
	return num
}

// writeFileSynced writes data and flushes it to disk before returning, so the
// rename that follows cannot publish a file whose content is still in cache.
func writeFileSynced(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
