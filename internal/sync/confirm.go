// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package sync

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/interfaces"
)

// TextConfirmer is a provider whose pulls never change the name or content of
// an existing local policy unless the operator accepts that very change.
type TextConfirmer interface {
	ConfirmsPolicyText() bool
}

// WaitingChange is a change to an existing local policy that was not applied,
// because nobody has accepted it.
type WaitingChange struct {
	Reference  string `json:"reference"`
	ExternalID string `json:"external_id"`
	// Accept is REFERENCE=CHANGE. It accepts this change and no other, and in
	// the same form keeps the local text over it.
	Accept string `json:"accept"`
	// Fields shows the local text and what accepting would write, or the
	// remote text when accepting would change nothing local.
	Fields []FieldDiff `json:"fields"`
	Notes  []string    `json:"notes,omitempty"`
}

// SetAcceptance names the waiting changes the operator accepts in this run, as
// reference or ID to change.
func (o *SyncOrchestrator) SetAcceptance(accept map[string]string) {
	o.accept = accept
}

// SetKeepLocal names the waiting changes over which the local text is to be
// sent, as reference or ID to change. A run with any does only that.
func (o *SyncOrchestrator) SetKeepLocal(keep map[string]string) {
	o.keep = keep
}

// confirms reports whether pulls into this local entity need the operator.
func (c *cycle) confirms(local any) bool {
	provider, ok := c.sp.(TextConfirmer)
	_, policy := local.(*domain.Policy)
	return ok && policy && provider.ConfirmsPolicyText()
}

// textChange is what applying record would do to a policy's name and content.
type textChange struct {
	// change identifies the local text, what applying would write and the
	// remote record it comes from.
	change        string
	before, after map[string]string
	// remote is the text against the local one as the provider would show it,
	// for a record whose application would change no local text.
	localSent, remote map[string]string
	note              string
}

func (t textChange) changesText() bool { return !maps.Equal(t.before, t.after) }

// diff is what the operator is shown.
func (t textChange) diff() []FieldDiff {
	if t.changesText() {
		return diffFields(t.before, t.after)
	}
	return diffFields(t.localSent, t.remote)
}

func (c *cycle) textChangeOf(item pullItem, local any, record *RemoteRecord) textChange {
	merged, lost, err := c.mergePull(item.entry, local, record.Entity)
	before, after := local.(*domain.Policy), merged.(*domain.Policy)
	out := textChange{
		before:    map[string]string{"title": before.Name, "content": before.Content},
		after:     map[string]string{"title": after.Name, "content": after.Content},
		localSent: c.fields.SyncFields(local),
	}
	out.remote = record.fieldsAgainst(out.localSent)
	data, _ := json.Marshal([]any{out.before, out.after, record.Hash})
	out.change = fmt.Sprintf("%x", sha256.Sum256(data))[:12]
	switch {
	case len(lost) > 0:
		out.note = "accepting replaces template variables: " + strings.Join(lost, ", ")
	case err != nil:
		out.note = "accepting takes the Doc's text as it is: " + err.Error()
	}
	return out
}

// accepted reports whether the operator accepted exactly this change.
func (c *cycle) accepted(local any, change string) bool {
	parts := partsOf(local)
	for name, shown := range c.o.accept {
		if shown == change && (strings.EqualFold(name, parts.ref) || strings.EqualFold(name, parts.id)) {
			c.usedAccept = append(c.usedAccept, name)
			return true
		}
	}
	return false
}

func waitingChange(local any, externalID string, diff textChange, notes ...string) WaitingChange {
	parts := partsOf(local)
	waiting := WaitingChange{
		Reference: parts.name(), ExternalID: externalID,
		Accept: parts.name() + "=" + diff.change, Fields: diff.diff(),
	}
	for _, note := range append(notes, diff.note) {
		if note != "" {
			waiting.Notes = append(waiting.Notes, note)
		}
	}
	return waiting
}

// holdForAccept reports whether the pull must not be applied, and lists it.
func (c *cycle) holdForAccept(ctx context.Context, item *pullItem) bool {
	entry := item.entry
	local := c.load(entry.EntityType, entry.EntityID)
	if local == nil || !c.confirms(local) {
		return false
	}
	if item.record == nil {
		item.record = c.readRecord(ctx, *item, local)
		if item.record == nil {
			return true
		}
		item.compared = revision(local)
	}
	diff := c.textChangeOf(*item, local, item.record)
	if !item.conflict && !diff.changesText() || c.accepted(local, diff.change) {
		return false
	}
	c.result.Waiting = append(c.result.Waiting, waitingChange(local, entry.EntityID, diff, item.note))
	c.result.SkippedCount++
	c.hold(entry)
	c.setPending(entry)
	c.runLog.recordSkipped(c.name, entry.EntityType, entry.EntityID,
		DirectionInbound, "waiting for the operator to accept the change")
	return true
}

// resolveConfirmed is what resolving a conflict may do to a policy whose pulls
// need the operator. A conflict policy overwrites neither side of it: the
// conflict stays one, or becomes a pull, which applyPulls holds or applies.
// It reports false for the latter.
func (c *cycle) resolveConfirmed(p pendingConflict, policy ConflictPolicy, winner string, pulls *[]pullItem) bool {
	if !c.confirms(p.local) {
		return true
	}
	item := pullItem{entry: p.change, compared: p.compared, record: p.record, beforeHash: p.conflict.LocalHash, conflict: true}
	accepted := p.record != nil && len(c.o.accept) > 0 && c.accepted(p.local, c.textChangeOf(item, p.local, p.record).change)
	if !accepted {
		if winner != "remote" && winner != "local" {
			return true
		}
		item.note = fmt.Sprintf("conflict policy %s does not apply to the text of an existing policy from Google Drive; "+
			"both copies differ", policy)
	}
	*pulls = append(*pulls, item)
	return false
}

// unusedAcceptances fails the run for every change that was accepted and not
// applied.
func (c *cycle) unusedAcceptances() {
	for _, name := range slices.Sorted(maps.Keys(c.o.accept)) {
		if slices.Contains(c.usedAccept, name) {
			continue
		}
		reason := "no change is waiting for it"
		if slices.ContainsFunc(c.result.Waiting, func(w WaitingChange) bool { return strings.EqualFold(w.Reference, name) }) ||
			slices.ContainsFunc(c.result.ManualConflicts, func(m ManualConflict) bool { return strings.EqualFold(m.Reference, name) }) {
			reason = "what would change is not what was shown; the difference is listed above"
		}
		c.fail("", name, fmt.Errorf("--accept %s: nothing was applied: %s", name, reason))
	}
}

// offerAccept tells how a conflict's remote version can be accepted, showing
// what that would write.
func (c *cycle) offerAccept(p pendingConflict) {
	if !c.confirms(p.local) || p.record == nil {
		return
	}
	diff := c.textChangeOf(pullItem{entry: p.change}, p.local, p.record)
	detail := &c.result.ManualConflicts[len(c.result.ManualConflicts)-1]
	detail.Accept = partsOf(p.local).name() + "=" + diff.change
	detail.Fields = diff.diff()
}

// keepLocal sends the named policies' local text over the remote changes that
// were shown, and does nothing else.
func (c *cycle) keepLocal(ctx context.Context) {
	for _, name := range slices.Sorted(maps.Keys(c.o.keep)) {
		if err := c.keepOne(ctx, name, c.o.keep[name]); err != nil {
			c.fail("policy", name, fmt.Errorf("--keep-local %s: nothing was sent: %w", name, err))
		}
	}
}

var errNothingWaiting = errors.New("no change is waiting for it")

func (c *cycle) keepOne(ctx context.Context, name, shown string) error {
	var local any
	for _, entity := range c.locals() {
		if parts := partsOf(entity); parts.kind == "policy" &&
			(strings.EqualFold(name, parts.ref) || strings.EqualFold(name, parts.id)) {
			local = entity
		}
	}
	if local == nil || !c.confirms(local) || !c.tracking() || !c.includes(local, "policy") {
		return errNothingWaiting
	}
	parts := partsOf(local)
	externalID := c.externalID(local)
	key := stateKey(parts.kind, externalID)
	if externalID == "" || c.doubled[parts.kind+"/"+parts.id] || c.skip[key] {
		return errNothingWaiting
	}
	record, err := c.read(ctx, local, externalID)
	if err != nil {
		return err
	}
	localFields := c.fields.SyncFields(local)
	state := c.states[key]
	if state != nil && state.Fields != nil {
		if normalizer, ok := c.sp.(interface {
			NormalizeSyncedFields(any, map[string]string, *RemoteRecord) map[string]string
		}); ok {
			state.Fields = normalizer.NormalizeSyncedFields(local, state.Fields, record)
		}
		if !record.differsFrom(state.remoteFields()) {
			return errNothingWaiting // only the local side can have changed
		}
	}
	if !record.differsFrom(localFields) {
		return errNothingWaiting
	}
	entry := interfaces.ChangeEntry{EntityType: parts.kind, EntityID: externalID, ChangeType: "updated", Hash: record.Hash}
	diff := c.textChangeOf(pullItem{entry: entry}, local, record)
	if diff.change != shown {
		c.result.Waiting = append(c.result.Waiting, waitingChange(local, externalID, diff))
		return errors.New("what would change is not what was shown; the difference is listed above")
	}
	expected := record.fieldsAgainst(localFields)
	names := ChangedFields(expected, localFields)
	if c.o.preview {
		c.plan(DirectionOutbound, "update", parts.kind, parts.name(), externalID, names)
		return nil
	}
	if c.changedSince(local) {
		return errors.New("the local policy changed during the run")
	}
	out := c.write(ctx, local, externalID, names, expected)
	switch {
	case out.changed != nil:
		return errors.New("the Doc changed while it was being written; run the sync to see it")
	case !out.done:
		return out.err
	}
	// commit records what is not confirmed.
	if c.commit(local, externalID, names, expected, out) {
		c.result.PushCount++
		c.runLog.recordPush(c.name, parts.kind, parts.id, record.Hash, contentHashOf(local))
		c.runLog.annotate(fieldChanges(names, expected, localFields), "local text kept over the remote change")
	}
	return nil
}
