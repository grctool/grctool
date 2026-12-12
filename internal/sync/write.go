// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package sync

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/httpretry"
	"github.com/grctool/grctool/internal/interfaces"
)

// Every write to a provider goes through this file. A record is read directly
// before it is written and compared with the version the decision was based on,
// and again before a write is sent a second time. Without conditional writes on
// the provider's side, a change made between that read and the write cannot be
// detected.

const changedNote = "the remote record changed after it was compared; nothing more was sent"

// writeOutcome is what became of a write.
type writeOutcome struct {
	done  bool          // the record holds the values sent
	after *RemoteRecord // as read back; nil if that read failed
	// changed is the record that no longer matched what was compared.
	changed *RemoteRecord
	note    string
	err     error // why it is not done, or why it could not be read back
	// stored and unstored split the values sent, when only some of them are in
	// a record that changed.
	stored, unstored []string
}

var errAlreadyApplied = errors.New("the record already holds the change")

type recordChanged struct{ record *RemoteRecord }

func (e *recordChanged) Error() string { return changedNote }

// write sends the named fields of entity to a record that still holds base.
func (c *cycle) write(ctx context.Context, entity any, externalID string, names []string, base map[string]string) writeOutcome {
	fields := c.fields.SyncFields(entity)
	read := func() (*RemoteRecord, error) { return c.read(ctx, entity, externalID) }

	before, err := read()
	if err != nil {
		return writeOutcome{err: fmt.Errorf("read the record before writing it: %w", err)}
	}
	if before.differsFrom(base) {
		if before.holds(fields, names) {
			return writeOutcome{done: true, after: before, note: "the record already held the change; nothing was sent"}
		}
		return writeOutcome{changed: before}
	}

	// gaveUp is a write that was sent and left a record which no longer holds
	// what was compared. Some of it may be ours.
	gaveUp := func(now *RemoteRecord, answer error) writeOutcome {
		out := writeOutcome{changed: now, err: answer}
		out.stored, out.unstored = written(now, names, fields, base)
		return out
	}
	resend := func() error {
		now, readErr := read()
		switch {
		case readErr != nil:
			return fmt.Errorf("read the record before sending the write again: %w", readErr)
		case now.holds(fields, names):
			return errAlreadyApplied
		case now.differsFrom(base):
			return &recordChanged{now}
		}
		return nil
	}
	writeCtx := context.WithValue(httpretry.WithRetryCheck(ctx, resend), comparedWriteKey{}, before.Fields)
	note, err := c.fields.UpdateFields(writeCtx, entity, externalID, names)

	var changed *recordChanged
	switch {
	case errors.Is(err, errAlreadyApplied):
	case errors.As(err, &changed):
		return gaveUp(changed.record, nil)
	case errors.Is(err, ErrRecordChanged):
		now, readErr := read()
		if readErr != nil {
			return writeOutcome{err: err}
		}
		out := gaveUp(now, nil)
		out.note = err.Error()
		return out
	case err != nil:
		// An error answer does not say whether the write took effect.
		now, readErr := read()
		switch {
		case readErr == nil && now.holds(fields, names):
			note = "the write was answered with an error, but the record holds it"
		case readErr == nil && now.differsFrom(base):
			return gaveUp(now, err)
		default:
			return writeOutcome{err: err}
		}
	}

	after, err := read()
	if errors.Is(err, ErrRecordChanged) {
		if now, readErr := read(); readErr == nil {
			return writeOutcome{changed: now, note: err.Error()}
		}
	}
	if err != nil {
		return writeOutcome{done: true, note: note, err: fmt.Errorf("the write was sent, but the record could not be read back: %w", err)}
	}
	return writeOutcome{done: true, after: after, note: note}
}

// written splits the values sent into those a record now holds and those it
// does not.
func written(now *RemoteRecord, names []string, fields, base map[string]string) (stored, unstored []string) {
	for _, name := range names {
		if now.Fields[name] == fields[name] && base[name] != fields[name] {
			stored = append(stored, name)
		} else if now.Fields[name] != fields[name] {
			unstored = append(unstored, name)
		}
	}
	return stored, unstored
}

type comparedWriteKey struct{}

// ComparedWriteFields returns the fields read immediately before this write,
// for adapters that need a second read to locate the row or assemble a batch.
func ComparedWriteFields(ctx context.Context) map[string]string {
	fields, _ := ctx.Value(comparedWriteKey{}).(map[string]string)
	return fields
}

// changedUnderWrite leaves a conflict for a record that no longer held what
// was compared when it came to be written.
func (c *cycle) changedUnderWrite(ctx context.Context, p pendingConflict, localFields map[string]string, out writeOutcome) {
	note := changedNote
	switch {
	case out.note != "":
		note = out.note + "; nothing more was sent"
	case out.err != nil:
		note = fmt.Sprintf("the write was answered with an error, and the record no longer holds what was compared: %v", out.err)
	}
	if len(out.stored) > 0 && len(out.unstored) > 0 {
		c.fail(p.conflict.EntityType, p.conflict.EntityID, fmt.Errorf(
			"%s %s: the update is stored only in part; stored: %s; not confirmed: %s",
			p.conflict.EntityType, p.label(), strings.Join(out.stored, ", "), strings.Join(out.unstored, ", ")))
	}
	c.result.Notes = append(c.result.Notes, fmt.Sprintf("%s %s: %s", p.conflict.EntityType, p.label(), note))
	c.manual(ctx, p, localFields, note)
}

// commit records a write and reports whether the record was read holding every
// value sent, or the provider's own form of it. Only those values join the last
// synced copy. Anything else found there is a remote change this run has not
// compared, and is left for the next. expected is what the record held before
// the write, nil for a create.
func (c *cycle) commit(entity any, externalID string, names []string, expected map[string]string, out writeOutcome) bool {
	parts := partsOf(entity)
	after := out.after
	if after == nil {
		// Nothing is known about the record now; the old copy stands, and the
		// next run compares again.
		_ = c.rewrite(parts.kind, parts.id, entity, func(stored any) { c.noteExported(stored, externalID) }) // #nosec G104 -- rewrite records a failed local write in the run and its audit log.
		c.fail(parts.kind, parts.id, fmt.Errorf("%s %s: %w", parts.kind, parts.name(), out.err))
		return false
	}

	fields := c.fields.SyncFields(entity)
	missing, other := after.unconfirmed(fields, names)
	other = slices.DeleteFunc(other, func(name string) bool { return slices.Contains(after.Converted, name) })
	var ignored []string
	for _, name := range other {
		if expected != nil && after.Fields[name] == expected[name] {
			ignored = append(ignored, name)
		}
	}
	confirmed := len(missing)+len(other) == 0

	key := stateKey(parts.kind, externalID)
	var local, remote map[string]string
	if state := c.states[key]; state != nil {
		local, remote = state.Fields, state.remoteFields()
	}
	// Without an earlier copy, one is started only from a write that is stored
	// in full.
	if local != nil || confirmed {
		local, remote = after.agreedCopy(local, fields), after.agreedCopy(remote, fields)
		for _, name := range names {
			if !slices.Contains(missing, name) && !slices.Contains(other, name) {
				local[name], remote[name] = fields[name], after.Fields[name]
			}
		}
	}
	// What did arrive is named with what did not.
	stored := slices.DeleteFunc(slices.Clone(names), func(name string) bool {
		return slices.Contains(missing, name) || slices.Contains(other, name)
	})
	also := ""
	if len(stored) > 0 {
		also = "; stored: " + strings.Join(stored, ", ")
	}
	switch {
	case len(missing) > 0:
		c.fail(parts.kind, parts.id, fmt.Errorf("%s %s: the write is not confirmed: %s answered without %s%s",
			parts.kind, parts.name(), c.name, strings.Join(missing, ", "), also))
	case len(ignored) > 0:
		c.fail(parts.kind, parts.id, fmt.Errorf("%s %s: %s did not store %s%s",
			parts.kind, parts.name(), c.name, strings.Join(ignored, ", "), also))
	case !confirmed || remote != nil && after.differsFrom(remote):
		c.result.Notes = append(c.result.Notes, fmt.Sprintf(
			"%s %s: the remote record holds something other than what was sent; the next run compares it", parts.kind, parts.name()))
	}

	agreed := remote != nil && !after.differsFrom(remote) && len(missing) == 0
	c.stamp(entity, externalID, after, agreed)
	_ = c.updateState(key, func(s *EntityState) { // #nosec G104 -- updateState records a failed save in the run and its audit log.
		s.setCopy(local, remote)
		s.Pending, s.RemoteHash = nil, ""
		if agreed {
			s.RemoteHash = after.Hash
		}
	})
	return confirmed
}

// stamp records on the stored entity what a read of its record said. The
// record's hash is stored only when the two agree, so that a record that
// differs is read again.
func (c *cycle) stamp(entity any, externalID string, record *RemoteRecord, agreed bool) {
	parts := partsOf(entity)
	_ = c.rewrite(parts.kind, parts.id, entity, func(stored any) { // #nosec G104 -- rewrite records a failed local write in the run and its audit log.
		c.noteExported(stored, externalID)
		takeOver(stored, record)
		meta := *partsOf(stored).meta
		delete(meta.ConflictStates, c.name)
		meta.ConflictState = ""
		if !agreed {
			delete(meta.ContentHash, c.name)
			return
		}
		if meta.ContentHash == nil {
			meta.ContentHash = map[string]string{}
		}
		meta.ContentHash[c.name] = record.Hash
		// A provider may tell a changed record from these.
		setRemoteState(partsOf(stored).meta, c.name, record)
	})
}

// settle records that local and record were seen to hold the same content.
func (c *cycle) settle(local any, externalID string, record *RemoteRecord) {
	fields := c.fields.SyncFields(local)
	c.stamp(local, externalID, record, true)
	_ = c.updateState(stateKey(partsOf(local).kind, externalID), func(s *EntityState) { // #nosec G104 -- updateState records a failed save in the run and its audit log.
		s.setCopy(record.agreedCopy(s.Fields, fields), record.agreedCopy(s.remoteFields(), fields))
		s.Pending, s.RemoteHash = nil, record.Hash
	})
}

// noteExported records on a stored entity that it was exported.
func (c *cycle) noteExported(entity any, externalID string) {
	parts := partsOf(entity)
	switch e := entity.(type) {
	case *domain.Policy:
		e.ExternalIDs = mergeExternalIDs(e.ExternalIDs, nil, c.name, externalID)
	case *domain.Control:
		e.ExternalIDs = mergeExternalIDs(e.ExternalIDs, nil, c.name, externalID)
	case *domain.EvidenceTask:
		e.ExternalIDs = mergeExternalIDs(e.ExternalIDs, nil, c.name, externalID)
	}
	if *parts.meta == nil {
		*parts.meta = &domain.SyncMetadata{}
	}
	if (*parts.meta).LastSyncTime == nil {
		(*parts.meta).LastSyncTime = map[string]time.Time{}
	}
	(*parts.meta).LastSyncTime[c.name] = time.Now()
	delete((*parts.meta).RemotePresence, c.name)
}

// export sends one entity: a create when it has no remote record, otherwise
// only the fields that differ from the last synced copy.
func (c *cycle) export(ctx context.Context, entity any, externalID string) {
	if !c.tracking() {
		c.exportWhole(ctx, entity, externalID)
		return
	}
	if externalID == "" {
		c.create(ctx, entity)
		return
	}
	if write := c.prepareFieldWrite(ctx, entity, externalID); write != nil && !c.changedSince(entity) {
		c.finishFieldWrite(ctx, *write, c.write(ctx, entity, externalID, write.Names, write.Expected))
	}
}

// BatchFieldWrite carries the same comparison and selected fields as an
// individual guarded write. The provider must check that comparison again.
type BatchFieldWrite struct {
	Entity   any
	ID       string
	Names    []string
	Expected map[string]string
}

// BatchFieldResult identifies an accepted write with its readback, or a
// changed record which could not safely be written.
type BatchFieldResult struct {
	Accepted       bool
	After, Changed *RemoteRecord
	Note           string
	Err            error
}

type batchFieldWriter interface {
	BatchFieldWritesSupported() bool
	UpdateSyncRecords(context.Context, []BatchFieldWrite) []BatchFieldResult
}

type fieldWrite struct {
	BatchFieldWrite
	base, fields map[string]string
}

func (c *cycle) prepareFieldWrite(ctx context.Context, entity any, externalID string) *fieldWrite {
	parts := partsOf(entity)
	fields := c.fields.SyncFields(entity)
	var base, expected map[string]string
	if state := c.states[stateKey(parts.kind, externalID)]; state != nil {
		base, expected = state.Fields, state.remoteFields()
	}
	if base == nil {
		// Without a copy nothing says which side changed, so only an equal
		// record is accepted.
		record, err := c.read(ctx, entity, externalID)
		switch {
		case err != nil:
			c.publishFailed(parts.kind, parts.id, err)
		case !record.differsFrom(fields):
			c.settle(entity, externalID, record)
			c.result.UnchangedCount++
		default:
			c.result.ConflictCount++
			change := interfaces.ChangeEntry{EntityType: parts.kind, EntityID: externalID, ChangeType: "updated"}
			c.manual(ctx, c.both(change, entity, record), fields, "there is no last synced copy and the remote record differs")
		}
		return nil
	}

	names := ChangedFields(base, fields)
	if len(names) == 0 {
		c.result.UnchangedCount++
		return nil
	}
	if c.o.preview {
		c.plan(DirectionOutbound, "update", parts.kind, parts.name(), externalID, names)
		return nil
	}
	return &fieldWrite{BatchFieldWrite{entity, externalID, names, expected}, base, fields}
}

func (c *cycle) exportBatch(ctx context.Context, provider batchFieldWriter, candidates []any) {
	var writes []fieldWrite
	for _, entity := range candidates {
		if write := c.prepareFieldWrite(ctx, entity, c.externalID(entity)); write != nil {
			writes = append(writes, *write)
		}
	}
	switch len(writes) {
	case 0:
		return
	case 1:
		write := writes[0]
		if c.changedSince(write.Entity) {
			return
		}
		c.finishFieldWrite(ctx, write, c.write(ctx, write.Entity, write.ID, write.Names, write.Expected))
		return
	}
	// Each record is read once more, just before the batch is sent.
	var unchanged []fieldWrite
	var requests []BatchFieldWrite
	for _, write := range writes {
		if !c.changedSince(write.Entity) {
			unchanged = append(unchanged, write)
			requests = append(requests, write.BatchFieldWrite)
		}
	}
	if writes = unchanged; len(writes) == 0 {
		return
	}
	results := provider.UpdateSyncRecords(ctx, requests)
	for i, write := range writes {
		if i >= len(results) {
			c.finishFieldWrite(ctx, write, writeOutcome{err: errors.New("batch response did not report an update outcome")})
			continue
		}
		result := results[i]
		out := writeOutcome{done: result.Accepted, after: result.After, changed: result.Changed, note: result.Note, err: result.Err}
		if result.Changed != nil {
			out.stored, out.unstored = written(result.Changed, write.Names, write.fields, write.base)
		}
		c.finishFieldWrite(ctx, write, out)
	}
}

func (c *cycle) finishFieldWrite(ctx context.Context, write fieldWrite, out writeOutcome) {
	entity, externalID, names, expected := write.Entity, write.ID, write.Names, write.Expected
	fields, base := write.fields, write.base
	parts := partsOf(entity)

	switch {
	case out.changed != nil:
		c.result.ConflictCount++
		change := interfaces.ChangeEntry{EntityType: parts.kind, EntityID: externalID, ChangeType: "updated"}
		c.changedUnderWrite(ctx, c.both(change, entity, out.changed), fields, out)
		return
	case !out.done:
		c.publishFailed(parts.kind, parts.id, out.err)
		return
	}
	if out.note != "" {
		c.result.Notes = append(c.result.Notes, fmt.Sprintf("%s %s: %s", parts.kind, parts.name(), out.note))
	}
	if c.commit(entity, externalID, names, expected, out) {
		c.result.PushCount++
		c.runLog.recordPush(c.name, parts.kind, parts.id, externalID, externalID)
		c.runLog.annotate(fieldChanges(names, base, fields), out.note)
	}
}

// exportWhole sends the whole entity, for providers without single fields.
func (c *cycle) exportWhole(ctx context.Context, entity any, externalID string) {
	parts := partsOf(entity)
	if c.o.preview {
		action := "update"
		if externalID == "" {
			action = "create"
		}
		c.plan(DirectionOutbound, action, parts.kind, parts.name(), externalID, nil)
		return
	}
	if err := c.push(ctx, entity); err != nil {
		c.publishFailed(parts.kind, parts.id, err)
		return
	}
	after := c.externalID(entity)
	if after != externalID && c.known(parts.kind, after) {
		c.publishFailed(parts.kind, parts.id, errKnownID(after))
		return
	}
	c.result.PushCount++
	c.runLog.recordPush(c.name, parts.kind, parts.id, externalID, after)
	if after != externalID {
		// The provider assigned a remote identifier. Persist it, or the next
		// run creates a second remote copy instead of updating this one.
		_ = c.rewrite(parts.kind, parts.id, entity, func(stored any) { c.noteExported(stored, after) }) // #nosec G104 -- rewrite records a failed local write in the run and its audit log.
	}
}

// known reports whether a remote ID was listed or is linked before this
// create: a provider that answers a create with it created nothing new.
func (c *cycle) known(kind, externalID string) bool {
	key := stateKey(kind, externalID)
	return c.listed[key] || len(c.linked[key]) > 0
}

func errKnownID(id string) error {
	return fmt.Errorf("the create was answered with record %s, which already exists; nothing was linked", id)
}

// create sends a new record. The intent is recorded first, so a create whose
// answer is lost is reported, not repeated; the new ID is stored on the entity
// before anything else is asked of the provider.
type createAttempt struct {
	entity  any
	key     string
	fields  map[string]string
	names   []string
	earlier *CreateIntent
}

func (c *cycle) prepareCreate(entity any) *createAttempt {
	parts := partsOf(entity)
	key := createKey(parts.kind, parts.id)
	if c.blocked[key] {
		return nil
	}
	fields := c.fields.SyncFields(entity)
	// An empty value writes nothing, so there is nothing to confirm.
	var names []string
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		if fields[name] != "" {
			names = append(names, name)
		}
	}
	// A record the listing did not show may be this one, and a create could be
	// answered with its ID. Only the operator can rule that out, one record at a
	// time: a server that never confirms its listing would otherwise take no
	// new record at all.
	if slices.Contains(c.partial, parts.kind) && !c.mayCreate(parts) {
		c.waiting[parts.kind] = append(c.waiting[parts.kind], parts.name())
		return nil
	}
	if c.o.preview {
		c.plan(DirectionOutbound, "create", parts.kind, parts.name(), "", names)
		return nil
	}
	if c.changedSince(entity) {
		return nil
	}
	// An earlier lost create, or an unlink, stands if this one sends nothing.
	var earlier *CreateIntent
	if state := c.states[key]; state != nil {
		earlier = state.Creating
	}
	intent := &CreateIntent{At: time.Now(), Fields: fields}
	if err := c.updateState(key, func(s *EntityState) { s.Creating = intent }); err != nil {
		return nil // already reported; nothing may be sent without the record of it
	}

	return &createAttempt{entity, key, fields, names, earlier}
}

func (c *cycle) create(ctx context.Context, entity any) {
	attempt := c.prepareCreate(entity)
	if attempt == nil {
		return
	}
	push := c.push
	if creator, ok := c.sp.(interface {
		CreateSyncRecord(context.Context, any) error
	}); ok {
		push = creator.CreateSyncRecord
	}
	c.finishCreate(ctx, *attempt, push(ctx, entity))
}

type batchCreator interface {
	CreateSyncRecords(context.Context, []any) []error
}

func (c *cycle) createBatch(ctx context.Context, provider batchCreator, candidates []any) {
	var attempts []createAttempt
	for _, entity := range candidates {
		if ctx.Err() != nil {
			break
		}
		if attempt := c.prepareCreate(entity); attempt != nil {
			attempts = append(attempts, *attempt)
		}
	}
	// Preparing the others took a while; read each once more before sending.
	var unchanged []createAttempt
	var entities []any
	for _, attempt := range attempts {
		if c.changedSince(attempt.entity) {
			_ = c.updateState(attempt.key, func(s *EntityState) { s.Creating = attempt.earlier }) // #nosec G104 -- updateState reports a failed save, and this record is skipped without being sent.
			continue
		}
		unchanged = append(unchanged, attempt)
		entities = append(entities, attempt.entity)
	}
	if attempts = unchanged; len(entities) == 0 {
		return
	}
	outcomes := provider.CreateSyncRecords(ctx, entities)
	for i, attempt := range attempts {
		if i >= len(outcomes) {
			c.finishCreate(ctx, attempt, errors.New("batch response did not report a create outcome"))
		} else {
			c.finishCreate(ctx, attempt, outcomes[i])
		}
	}
}

func (c *cycle) finishCreate(ctx context.Context, attempt createAttempt, pushErr error) {
	entity, key, fields, names, earlier := attempt.entity, attempt.key, attempt.fields, attempt.names, attempt.earlier
	parts := partsOf(entity)
	if pushErr != nil && (!errors.Is(pushErr, ErrCreated) || c.externalID(entity) == "") {
		if notCreated(pushErr) {
			_ = c.updateState(key, func(s *EntityState) { s.Creating = earlier }) // #nosec G104 -- updateState reports a failed save; the stored intent still prevents another create.
		} else {
			pushErr = fmt.Errorf("%w (the server may have created it; it is not sent again without --retry-create)", pushErr)
		}
		c.publishFailed(parts.kind, parts.id, pushErr)
		return
	}
	externalID := c.externalID(entity)
	switch {
	case externalID == "":
		c.publishFailed(parts.kind, parts.id, errors.New("the provider reported success without a record ID"))
		return
	case c.known(parts.kind, externalID):
		c.publishFailed(parts.kind, parts.id, errKnownID(externalID))
		return
	}
	if err := c.rewrite(parts.kind, parts.id, entity, func(stored any) { c.noteExported(stored, externalID) }); err != nil {
		return // the intent stays, and the next run reports the record
	}
	remote := stateKey(parts.kind, externalID)
	c.linked[remote], c.localIDs[remote] = []string{parts.name()}, parts.id
	c.dropIntent(key)

	out := writeOutcome{done: true}
	record, err := c.fields.RemoteRecord(ctx, parts.kind, externalID)
	if err != nil {
		if errors.Is(err, ErrRecordChanged) {
			if now, readErr := c.fields.RemoteRecord(ctx, parts.kind, externalID); readErr == nil {
				change := interfaces.ChangeEntry{EntityType: parts.kind, EntityID: externalID, ChangeType: "updated"}
				c.changedUnderWrite(ctx, c.both(change, entity, now), fields, writeOutcome{note: err.Error()})
			}
		}
		out.err = fmt.Errorf("%w: the record could not be read back: %w", ErrCreated, err)
	} else {
		out.after = record
	}
	if c.commit(entity, externalID, names, nil, out) {
		c.result.PushCount++
		c.runLog.recordPush(c.name, parts.kind, parts.id, "", externalID)
		c.runLog.annotate(fieldChanges(names, nil, fields), "")
	}
	if pushErr != nil {
		c.publishFailed(parts.kind, parts.id, pushErr)
	}
}

// reportWaiting says which records were not created, and why.
func (c *cycle) reportWaiting() {
	for _, kind := range slices.Sorted(maps.Keys(c.waiting)) {
		c.result.Notes = append(c.result.Notes, fmt.Sprintf(
			"no %s is created while the %s listing may be incomplete, because %s may already hold it under an ID that was not listed; waiting: %s. "+
				"Look in %s itself for a record with the same title: link one with --link REF=ID, or if there is none send one create with --retry-create REF",
			kind, kind, c.name, strings.Join(c.waiting[kind], ", "), c.name))
	}
}

// notCreated reports that a failed create certainly left nothing behind: the
// server refused it, or it never left this machine.
func notCreated(err error) bool {
	if errors.Is(err, ErrNothingSent) {
		return true
	}
	var status interface{ HTTPStatus() int }
	if errors.As(err, &status) {
		code := status.HTTPStatus()
		return code >= 400 && code < 500 && code != http.StatusRequestTimeout
	}
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial"
}

func (c *cycle) dropIntent(key string) {
	_ = c.updateState(key, func(s *EntityState) { s.Creating = nil }) // #nosec G104 -- updateState records a failed save in the run and its audit log.
}

// countUnsent counts linked records with local edits that a run which only
// publishes new entities leaves unsent.
func (c *cycle) countUnsent() {
	if !c.tracking() {
		return
	}
	count := func(entity any) {
		parts := partsOf(entity)
		if !c.includes(entity, parts.kind) {
			return
		}
		externalID := c.externalID(entity)
		key := stateKey(parts.kind, externalID)
		state := c.states[key]
		if externalID == "" || state == nil || state.Fields == nil || c.held[key] || c.skip[key] ||
			c.doubled[parts.kind+"/"+parts.id] {
			return
		}
		if len(ChangedFields(state.Fields, c.fields.SyncFields(entity))) > 0 {
			c.result.UnsentCount++
		}
	}
	for _, entity := range c.locals() {
		count(entity)
	}
}
