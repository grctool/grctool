// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package sync

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/interfaces"
	"github.com/grctool/grctool/internal/logger"
)

const conflictStateBoth = "both_modified"

// cycle is one provider's detect, resolve and apply run.
type cycle struct {
	o      *SyncOrchestrator
	sp     interfaces.SyncProvider
	fields FieldProvider // nil unless the provider exports single fields
	name   string
	result *OrchestratorResult
	runLog *AuditLog
	states map[string]*EntityState // empty unless tracking
	// held names entities the publish phase must not export: exporting them
	// would overwrite a remote change that has not been applied.
	held map[string]bool
	// skip names remote records that are neither imported nor written, because
	// which local entity they belong to is in doubt.
	skip map[string]bool
	// linked maps a remote record to the local entities that name it.
	linked   map[string][]string
	localIDs map[string]string
	// blocked names create intents under which nothing may be sent.
	blocked map[string]bool
	// used holds the native IDs and references of local records, and doubled
	// the IDs that two files hold, both as kind/ID.
	used, doubled map[string]bool
	// listed names the records the provider listed.
	listed map[string]bool
	// cache holds the local collections loaded this run.
	cache map[string]*collection
	// unmapped holds, by kind, why a record could not be looked up.
	unmapped map[string]error
	// unseenLinks says that links may name IDs that are not in used.
	unseenLinks bool
	// partial names the entity types whose listing may be incomplete, and
	// waiting the entities not created because of it.
	partial []string
	waiting map[string][]string
	// usedAccept names the acceptances that matched a change.
	usedAccept []string
}

// pullItem pairs a change to apply with the local content hash it replaces,
// so the audit trail can record before/after state for every pull.
type pullItem struct {
	entry      interfaces.ChangeEntry
	beforeHash string
	replayed   bool
	note       string // why a change waits, for its report
	conflict   bool   // both sides differ, whatever applying would change
	// compared is the revision of the local entity the decision was made
	// about, empty when there was none.
	compared string
	// record is the remote copy that was compared, when it has been read.
	record *RemoteRecord
}

type pendingConflict struct {
	conflict     Conflict
	change       interfaces.ChangeEntry
	local        any
	remote       map[string]string // nil when not fetched yet
	baseDetected bool
	compared     string
	record       *RemoteRecord
	// noCopy says that no last synced copy shows which side changed.
	noCopy bool
}

func (c *cycle) tracking() bool { return c.fields != nil && c.o.state != nil }

// syncFields is the view of an entity this provider compares.
func (c *cycle) syncFields(entity any) map[string]string {
	if c.fields != nil {
		return c.fields.SyncFields(entity)
	}
	return documentFields(entity)
}

func (o *SyncOrchestrator) newCycle(sp interfaces.SyncProvider, name string, runLog *AuditLog) *cycle {
	c := &cycle{
		o: o, sp: sp, name: name, runLog: runLog,
		result:   &OrchestratorResult{Provider: name},
		states:   map[string]*EntityState{},
		held:     map[string]bool{},
		skip:     map[string]bool{},
		linked:   map[string][]string{},
		localIDs: map[string]string{},
		blocked:  map[string]bool{},
		used:     map[string]bool{},
		doubled:  map[string]bool{},
		listed:   map[string]bool{},
		cache:    map[string]*collection{},
		unmapped: map[string]error{},
		waiting:  map[string][]string{},
	}
	c.fields, _ = sp.(FieldProvider)
	return c
}

// syncProvider runs one provider's cycle, recording into the given audit log
// (which may be nil).
func (o *SyncOrchestrator) syncProvider(ctx context.Context, providerName string, since time.Time, runLog *AuditLog) (*OrchestratorResult, error) {
	start := time.Now()

	sp, err := o.registry.GetSyncProvider(providerName)
	if err != nil {
		return nil, err
	}

	// Start the provider's own in-cycle audit log from empty so that only this
	// cycle's provider-side entries are harvested below.
	if src, ok := sp.(ProviderAuditSource); ok {
		src.ClearAuditLog()
	}
	defer o.harvestProviderAudit(sp, providerName, runLog)
	if preparer, ok := sp.(interface{ PrepareSync(context.Context) error }); ok && !o.preview {
		if prepareErr := preparer.PrepareSync(ctx); prepareErr != nil {
			return nil, prepareErr
		}
	}

	o.info("starting sync", logger.Field{Key: "provider", Value: providerName})

	c := o.newCycle(sp, providerName, runLog)
	if c.tracking() {
		if c.states, err = o.state.Load(providerName); err != nil {
			return nil, err
		}
	}

	if len(o.keep) > 0 {
		c.indexLinks()
		c.keepLocal(ctx)
		c.result.Duration = time.Since(start)
		return c.result, nil
	}

	// With a last synced copy to compare against, every record is looked at: a
	// time window can hide a change made in the same second as the last run, or
	// by a server with a slower clock.
	if c.tracking() {
		since = time.Time{}
	}
	changeSet, err := sp.DetectChanges(ctx, since)
	if err != nil {
		return nil, fmt.Errorf("detect changes: %w", err)
	}

	for _, change := range changeSet.Changes {
		c.listed[stateKey(change.EntityType, change.EntityID)] = true
	}
	c.partial = changeSet.Partial
	c.indexLinks()
	c.reportUnreadable()
	c.reportMissing(ctx, changeSet)
	if provider, ok := sp.(interface{ SyncInventoryErrors() []error }); ok {
		for _, err := range provider.SyncInventoryErrors() {
			c.fail("", "", err)
		}
	}
	lost := c.holdCreates(ctx, changeSet.Changes)
	pulls, conflicts := c.classify(ctx, changeSet.Changes)
	pulls = c.resolve(ctx, conflicts, pulls)
	c.applyPulls(ctx, pulls)
	c.reportCreates(lost, changeSet.Changes)
	c.unusedAcceptances()

	// Detect only reports remote changes, so a locally created entity is never
	// pushed unless we walk local storage. Bidirectional (the default) must do
	// this for unpublished locals; outbound still exports the full set.
	if o.direction.AllowsPush() && ctx.Err() == nil {
		unpublishedOnly := o.direction.normalize() != SyncDirectionOutbound
		c.publish(ctx, unpublishedOnly)
		c.reportWaiting()
		if unpublishedOnly {
			c.countUnsent()
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("sync interrupted: %w", err)
	}

	c.result.Duration = time.Since(start)
	o.info("sync complete",
		logger.Field{Key: "provider", Value: providerName},
		logger.Field{Key: "direction", Value: o.direction.String()},
		logger.Field{Key: "pulled", Value: c.result.PullCount},
		logger.Field{Key: "pushed", Value: c.result.PushCount},
		logger.Field{Key: "conflicts", Value: c.result.ConflictCount},
		logger.Field{Key: "skipped", Value: c.result.SkippedCount},
	)
	return c.result, nil
}

// classify splits the remote changes, and those still pending from earlier
// runs, into plain imports and conflicts.
func (c *cycle) classify(ctx context.Context, changes []interfaces.ChangeEntry) ([]pullItem, []pendingConflict) {
	replayed := map[string]bool{}
	seen := map[string]bool{}
	for _, change := range changes {
		seen[stateKey(change.EntityType, change.EntityID)] = true
	}
	for _, key := range slices.Sorted(maps.Keys(c.states)) {
		if pending := c.states[key].Pending; pending != nil && !seen[key] {
			changes = append(changes, pending.Change)
			replayed[key] = true
		}
	}

	var pulls []pullItem
	var conflicts []pendingConflict
	for _, change := range changes {
		key := stateKey(change.EntityType, change.EntityID)
		if c.skip[key] {
			continue
		}
		local := c.load(change.EntityType, change.EntityID)
		if !c.includes(local, change.EntityType) {
			continue
		}
		var meta *domain.SyncMetadata
		if local != nil {
			meta = *partsOf(local).meta
		}
		localHash := ""
		if meta != nil {
			localHash = meta.ContentHash[c.name]
		}
		pull := pullItem{entry: change, beforeHash: localHash, replayed: replayed[key], compared: revision(local)}
		state := c.states[key]

		if local != nil && c.tracking() {
			if state != nil && state.Fields != nil {
				c.classifyTracked(ctx, change, local, state.Fields, pull, &pulls, &conflicts)
			} else {
				c.classifyWithoutCopy(ctx, change, local, meta, pull, &pulls, &conflicts)
			}
			continue
		}

		// Nothing is decided about a record whose local copy may be in a file
		// that cannot be read. One that was never synced is refused below.
		if local == nil && state != nil && (state.Fields != nil || state.Pending != nil) {
			if err := c.lookupError(change.EntityType); err != nil {
				c.hold(change)
				c.fail(change.EntityType, change.EntityID, err)
				continue
			}
		}

		// A record that was synced before and has no local copy was deleted
		// here. It is imported again only if it has changed remotely since.
		if local == nil && state != nil && state.Fields != nil {
			if replayed[key] {
				c.clearPending(key)
				continue
			}
			if state.RemoteHash != "" && state.RemoteHash == change.Hash {
				continue
			}
		}
		if local == nil && c.tracking() {
			if scope, ok := c.sp.(interface{ IncludesRemoteRecord(any) bool }); ok {
				pull.record = c.readRecord(ctx, pull, nil)
				if pull.record == nil || !scope.IncludesRemoteRecord(pull.record.Entity) {
					continue
				}
			}
		}
		for _, d := range c.o.detector.DetectConflicts(meta, []interfaces.ChangeEntry{change}, c.name) {
			switch d.Classification {
			case ClassificationRemoteOnly, ClassificationRemoteChanged:
				pulls = append(pulls, pull)
			default:
				d.LocalModified = time.Time{}
				if local != nil && partsOf(local).updated.After(meta.LastSyncTime[c.name]) {
					d.LocalModified = partsOf(local).updated
				}
				conflicts = append(conflicts, pendingConflict{conflict: d, change: change, local: local, compared: pull.compared})
			}
		}
	}
	return pulls, conflicts
}

// revision identifies the content of a local entity, or is empty for none.
func revision(entity any) string {
	if entity == nil {
		return ""
	}
	return contentHashOf(entity)
}

// readRecord reads a listed or pending record. A record that is only pending
// and no longer exists is dropped; any other failure holds the entity back and
// fails the run.
func (c *cycle) readRecord(ctx context.Context, item pullItem, local any) *RemoteRecord {
	change := item.entry
	record, err := c.inventoryRecord(ctx, change.EntityType, change.EntityID)
	if err == nil {
		c.takeReadOnly(local, record)
		return record
	}
	if item.replayed && notFound(err) {
		c.dropGone(change)
		return nil
	}
	c.fail(change.EntityType, partsOf(local).id, fmt.Errorf("read %s %s: %w", change.EntityType, change.EntityID, err))
	c.hold(change)
	return nil
}

func notFound(err error) bool {
	var status interface{ HTTPStatus() int }
	return errors.As(err, &status) && status.HTTPStatus() == http.StatusNotFound
}

func (c *cycle) dropGone(change interfaces.ChangeEntry) {
	c.clearPending(stateKey(change.EntityType, change.EntityID))
	c.result.Notes = append(c.result.Notes, fmt.Sprintf("%s %s no longer exists remotely", change.EntityType, change.EntityID))
}

// read reads the record of a local entity. What grctool only reads is current
// after every successful read, whatever becomes of the rest.
func (c *cycle) read(ctx context.Context, local any, externalID string) (*RemoteRecord, error) {
	parts := partsOf(local)
	record, err := c.fields.RemoteRecord(ctx, parts.kind, externalID)
	if err == nil {
		c.takeReadOnly(local, record)
	}
	return record, err
}

// takeReadOnly stores what grctool only reads; local is nil for a record that
// has no local entity yet.
func (c *cycle) takeReadOnly(local any, record *RemoteRecord) {
	if local == nil || !takeOver(local, record) {
		return
	}
	parts := partsOf(local)
	_ = c.rewrite(parts.kind, parts.id, local, func(stored any) { takeOver(stored, record) }) // #nosec G104 -- rewrite records a failed local write in the run and its audit log.
}

// both is the conflict between a local entity and the remote record read.
func (c *cycle) both(change interfaces.ChangeEntry, local any, record *RemoteRecord) pendingConflict {
	change.Hash, change.ModifiedAt = record.Hash, record.Modified
	p := pendingConflict{
		conflict: Conflict{
			EntityType: change.EntityType, EntityID: change.EntityID, Provider: c.name,
			Classification: ClassificationBothChanged,
			LocalHash:      contentHashOf(local), RemoteHash: record.Hash, RemoteModified: record.Modified,
		},
		change: change, local: local, remote: record.fieldsAgainst(c.fields.SyncFields(local)),
		baseDetected: true, compared: revision(local), record: record,
	}
	if state := c.states[stateKey(change.EntityType, change.EntityID)]; state == nil || state.Fields == nil {
		p.noCopy = true
	} else {
		p.noCopy = slices.ContainsFunc(ChangedFields(c.fields.SyncFields(local), p.remote), func(name string) bool {
			_, synced := state.Fields[name]
			return !synced
		})
	}
	// The edit time is only known when the entity says it was updated after the
	// last sync.
	var lastSync time.Time
	if meta := *partsOf(local).meta; meta != nil {
		lastSync = meta.LastSyncTime[c.name]
	}
	if updated := partsOf(local).updated; updated.After(lastSync) {
		p.conflict.LocalModified = updated
	}
	return p
}

// classifyTracked decides about a record with a last synced copy, comparing the
// content of both sides with it.
func (c *cycle) classifyTracked(ctx context.Context, change interfaces.ChangeEntry, local any,
	base map[string]string, pull pullItem, pulls *[]pullItem, conflicts *[]pendingConflict) {
	key := stateKey(change.EntityType, change.EntityID)
	edited := len(ChangedFields(base, c.fields.SyncFields(local))) > 0
	// The hash is stored only when both sides agreed and covers everything
	// imported: with no local edit either, there is nothing to read.
	if !edited && change.Hash != "" && change.Hash == pull.beforeHash && !pull.replayed {
		c.withdraw(key, local)
		return
	}
	record := c.readRecord(ctx, pull, local)
	if record == nil {
		return
	}
	pull.record, pull.compared = record, revision(local)
	if normalizer, ok := c.sp.(interface {
		NormalizeSyncedFields(any, map[string]string, *RemoteRecord) map[string]string
	}); ok {
		base = normalizer.NormalizeSyncedFields(local, base, record)
		c.states[key].Fields = base
	}
	remoteBase := c.states[key].remoteFields()
	localFields := c.fields.SyncFields(local)
	if !record.differsFrom(localFields) {
		c.settle(local, change.EntityID, record) // both sides hold the same
		return
	}
	if !record.differsFrom(remoteBase) {
		c.withdraw(key, local) // only the local side can have changed
		return
	}
	// Without a local edit, a change that waits for the operator is no
	// conflict, however badly it merges.
	if c.confirms(local) && len(ChangedFields(base, localFields)) == 0 {
		*pulls = append(*pulls, pull)
		return
	}
	if _, lost, err := c.mergePull(change, local, record.Entity); len(lost) > 0 || err != nil {
		*conflicts = append(*conflicts, c.both(change, local, record))
		return
	}
	switch {
	case len(ChangedFields(base, localFields)) == 0:
		*pulls = append(*pulls, pull)
	default:
		*conflicts = append(*conflicts, c.both(change, local, record))
	}
}

// classifyWithoutCopy decides about a local record that has no last synced
// copy, as after an upgrade, from one read of the record. A differing remote
// version is imported only with proof that the local one was not edited since
// it was pulled; otherwise it is a conflict.
func (c *cycle) classifyWithoutCopy(ctx context.Context, change interfaces.ChangeEntry, local any,
	meta *domain.SyncMetadata, pull pullItem, pulls *[]pullItem, conflicts *[]pendingConflict) {
	key := stateKey(change.EntityType, change.EntityID)
	record := c.readRecord(ctx, pull, local)
	if record == nil {
		return
	}
	storedHash := ""
	if meta != nil {
		storedHash = meta.ContentHash[c.name]
	}
	// An owner only the record has is taken into the local file before anything
	// is compared, so that it never counts as seen on both sides without being
	// there.
	if policy, ok := local.(*domain.Policy); ok && policy.Owner == "" && record.Fields["owner"] != "" &&
		c.ownerNeverHeld(meta, record) {
		owner := record.Fields["owner"]
		fill := func(entity any) {
			if p, ok := entity.(*domain.Policy); ok && p.Owner == "" {
				p.Owner = owner
			}
		}
		fill(local)
		_ = c.rewrite(change.EntityType, policy.ID, local, fill) // #nosec G104 -- rewrite records a failed local write in the run and its audit log.
	}
	pull.record, pull.compared = record, revision(local)
	localFields := c.fields.SyncFields(local)

	if !record.differsFrom(localFields) {
		c.settle(local, change.EntityID, record)
		return
	}
	if _, lost, err := c.mergePull(change, local, record.Entity); len(lost) > 0 || err != nil {
		*conflicts = append(*conflicts, c.both(change, local, record))
		return
	}
	// The record as read is the one that was pulled: only the local one changed.
	asPulled := storedHash != "" && (record.Hash == storedHash || record.PulledHash == storedHash)
	if asPulled {
		c.withdraw(key, local)
		_ = c.updateState(key, func(s *EntityState) { // #nosec G104 -- updateState records a failed save in the run and its audit log.
			s.Fields, s.Remote = record.agreedCopy(record.fieldsAgainst(localFields), nil), nil
			// Whether the local value of a field the answer left out was edited
			// cannot be told, so it does not count as synced. An owner was not
			// synced by those releases.
			for _, name := range record.Unreported {
				if name != "owner" {
					delete(s.Fields, name)
				}
			}
			s.Pending, s.RemoteHash = nil, record.Hash
		})
		return
	}
	if provider, ok := c.sp.(LegacyBaselineProvider); ok {
		if provider.LegacyLocalUnchanged(ctx, local, change.EntityID) {
			*pulls = append(*pulls, pull)
			return
		}
	} else if storedHash != "" &&
		(storedHash == c.fields.PulledHash(local, change.EntityID, time.Time{}) ||
			storedHash == c.fields.PulledHash(local, change.EntityID, record.Created)) {
		*pulls = append(*pulls, pull) // the local copy is the one that was pulled
		return
	}
	*conflicts = append(*conflicts, c.both(change, local, record))
}

// ownerNeverHeld reports that nothing shows the owner was cleared here on
// purpose. A release that keeps owners records the remote version or edit time
// on what it syncs; without either, this file never held the record's owner.
func (c *cycle) ownerNeverHeld(meta *domain.SyncMetadata, record *RemoteRecord) bool {
	return meta == nil || meta.RemoteVersion[c.name] == "" && meta.RemoteModified[c.name].IsZero() &&
		meta.ContentHash[c.name] != record.Hash
}

// push sends an entity whole.
func (c *cycle) push(ctx context.Context, entity any) error {
	switch e := entity.(type) {
	case *domain.Policy:
		return c.sp.PushPolicy(ctx, e)
	case *domain.Control:
		return c.sp.PushControl(ctx, e)
	case *domain.EvidenceTask:
		return c.sp.PushEvidenceTask(ctx, e)
	}
	return fmt.Errorf("unknown entity %T", entity)
}

// policyFor returns the conflict policy of one document and, when it is the
// document's own, a note saying so.
func (c *cycle) policyFor(p pendingConflict) (ConflictPolicy, string) {
	keys := []string{p.change.EntityID}
	if p.local != nil {
		parts := partsOf(p.local)
		keys = append([]string{parts.ref, parts.id}, keys...)
	}
	if p.change.EntityType == "policy" {
		for _, key := range keys {
			if policy, ok := c.o.documentPolicies[strings.ToLower(key)]; ok && key != "" {
				return policy, "conflict policy set for this document"
			}
		}
	}
	return c.o.policy, ""
}

// resolve applies the conflict policy and returns the imports it adds.
func (c *cycle) resolve(ctx context.Context, conflicts []pendingConflict, pulls []pullItem) []pullItem {
	for _, p := range conflicts {
		conflict := p.conflict
		policy, note := c.policyFor(p)
		// Without a last synced copy only the operator's own word settles it. The
		// text of a policy from Drive waits for its own command in any case.
		if asked := c.o.explicit && policy != ConflictPolicyNewestWins; p.noCopy && !asked && policy != ConflictPolicyManual && !c.confirms(p.local) {
			note = fmt.Sprintf("%s does not decide without a last synced copy", policy)
			c.result.Notes = append(c.result.Notes, fmt.Sprintf("%s %s: %s", conflict.EntityType, p.label(), note))
			policy = ConflictPolicyManual
		}
		if policy == ConflictPolicyNewestWins {
			if why := cannotOrder(conflict); why != "" {
				policy = ConflictPolicyManual
				note = "newest_wins cannot tell " + why
				c.result.Notes = append(c.result.Notes, fmt.Sprintf("%s %s: %s", conflict.EntityType, p.label(), note))
			}
		}
		res := NewConflictResolver(policy).Resolve(conflict)
		if !c.resolveConfirmed(p, policy, res.Winner, &pulls) {
			continue
		}
		var lost []string
		if p.record != nil {
			var mergeErr error
			_, lost, mergeErr = c.mergePull(p.change, p.local, p.record.Entity)
			if mergeErr != nil {
				c.result.Notes = append(c.result.Notes, fmt.Sprintf("%s %s: %s", conflict.EntityType, p.label(), mergeErr))
				note = strings.TrimSpace(note + " " + mergeErr.Error())
			}
		}
		if len(lost) > 0 {
			msg := "remote text overlaps template variables: " + strings.Join(lost, ", ")
			if res.Winner == "remote" && c.o.direction.AllowsPull() {
				msg = "remote version replaces template variables: " + strings.Join(lost, ", ")
			}
			c.result.Notes = append(c.result.Notes, fmt.Sprintf("%s %s: %s", conflict.EntityType, p.label(), msg))
			note = strings.TrimSpace(note + " " + msg)
		}
		c.result.ConflictCount++
		c.hold(p.change)

		var localFields map[string]string
		if p.local != nil {
			localFields = c.syncFields(p.local)
		}

		switch res.Winner {
		case "remote":
			// Applying the remote side writes locally, which an outbound-only
			// run must not do; the decision is left for a bidirectional run.
			if !c.o.direction.AllowsPull() {
				c.result.SkippedCount++
				c.setPending(p.change)
				c.runLog.recordSkipped(c.name, conflict.EntityType, conflict.EntityID,
					DirectionInbound, "remote won the conflict; not applied under direction=outbound")
				continue
			}
			change := p.change
			change.ChangeType = "updated"
			change.Hash = conflict.RemoteHash
			pulls = append(pulls, pullItem{entry: change, beforeHash: conflict.LocalHash, compared: p.compared, record: p.record})
			c.result.ResolvedCount++
			c.runLog.recordConflictResolved(c.name, res, string(policy))
			var changes []FieldChange
			if p.remote != nil {
				changes = fieldChanges(ChangedFields(localFields, p.remote), localFields, p.remote)
			}
			c.runLog.annotate(changes, note)

		case "local":
			if !c.o.direction.AllowsPush() {
				c.result.SkippedCount++
				c.setPending(p.change)
				c.runLog.recordSkipped(c.name, conflict.EntityType, conflict.EntityID,
					DirectionOutbound, "local won the conflict; not pushed under direction=inbound")
				continue
			}
			c.result.ResolvedCount++
			if !c.tracking() || p.local == nil {
				if c.o.preview {
					c.plan(DirectionOutbound, "update", conflict.EntityType, p.label(), conflict.EntityID, nil)
					continue
				}
				if err := c.o.pushEntity(ctx, c.sp, conflict.EntityType, conflict.EntityID); err != nil {
					c.fail(conflict.EntityType, conflict.EntityID, err)
					continue
				}
				c.result.PushCount++
				c.runLog.recordConflictResolved(c.name, res, string(policy))
				c.runLog.annotate(nil, note)
				c.runLog.recordPush(c.name, conflict.EntityType, conflict.EntityID, conflict.RemoteHash, conflict.LocalHash)
				continue
			}
			// Local wins: make the remote copy equal in every field it carries.
			// p.remote is the version the decision was made about.
			names := ChangedFields(p.remote, localFields)
			// A converted field that neither side changed is not sent again.
			if state := c.states[stateKey(conflict.EntityType, conflict.EntityID)]; state != nil && state.Fields != nil {
				remote := state.remoteFields()
				names = slices.DeleteFunc(names, func(name string) bool {
					_, converted := state.Remote[name]
					return converted && state.Fields[name] == localFields[name] && remote[name] == p.remote[name]
				})
			}
			if c.o.preview {
				c.plan(DirectionOutbound, "update", conflict.EntityType, p.label(), conflict.EntityID, names)
				continue
			}
			if c.changedSince(p.local) {
				c.result.ResolvedCount--
				c.setPending(p.change)
				continue
			}
			if len(names) == 0 {
				c.runLog.recordConflictResolved(c.name, res, string(policy))
				c.settle(p.local, conflict.EntityID, p.record)
				continue
			}
			out := c.write(ctx, p.local, conflict.EntityID, names, p.remote)
			switch {
			case out.changed != nil:
				c.result.ResolvedCount--
				c.changedUnderWrite(ctx, c.both(p.change, p.local, out.changed), localFields, out)
				continue
			case !out.done:
				c.fail(conflict.EntityType, partsOf(p.local).id, fmt.Errorf("push %s %s: %w", conflict.EntityType, conflict.EntityID, out.err))
				c.setPending(p.change)
				continue
			}
			if out.note != "" {
				c.result.Notes = append(c.result.Notes, fmt.Sprintf("%s %s: %s", conflict.EntityType, p.label(), out.note))
				note = strings.TrimPrefix(note+"; "+out.note, "; ")
			}
			if !c.commit(p.local, conflict.EntityID, names, p.remote, out) {
				c.result.ResolvedCount--
				c.setPending(p.change)
				continue
			}
			c.result.PushCount++
			c.runLog.recordConflictResolved(c.name, res, string(policy))
			c.runLog.annotate(fieldChanges(names, p.remote, localFields), note)
			c.runLog.recordPush(c.name, conflict.EntityType, partsOf(p.local).id, conflict.RemoteHash, conflict.LocalHash)
			c.runLog.annotate(fieldChanges(names, p.remote, localFields), "")

		default:
			c.manual(ctx, p, localFields, note)
		}
	}
	return pulls
}

// cannotOrder says why the two versions of a conflict cannot be put in order
// by time, or is empty when they can. Times in the same second count as equal:
// a server commonly keeps no more than that.
func cannotOrder(conflict Conflict) string {
	switch {
	case conflict.LocalModified.IsZero():
		return "when the local copy was edited"
	case conflict.RemoteModified.IsZero():
		return "when the remote copy was edited"
	case conflict.LocalModified.Truncate(time.Second).Equal(conflict.RemoteModified.Truncate(time.Second)):
		return "which copy is newer: both were edited in the same second"
	}
	return ""
}

// label is how a conflict is named to the operator.
func (p pendingConflict) label() string {
	if p.local != nil {
		if parts := partsOf(p.local); parts.ref != "" {
			return parts.ref
		}
	}
	return p.change.EntityID
}

// manual records an unresolved conflict with both versions and keeps it
// pending until a later run settles it.
func (c *cycle) manual(ctx context.Context, p pendingConflict, localFields map[string]string, note string) {
	conflict := p.conflict
	c.result.ManualCount++

	remote := p.remote
	if remote == nil {
		entity, err := c.fetch(ctx, conflict.EntityType, conflict.EntityID)
		if err != nil {
			c.fail(conflict.EntityType, conflict.EntityID, fmt.Errorf("read the remote version of the conflict: %w", err))
		} else {
			remote = c.syncFields(entity)
		}
	}

	detail := ManualConflict{EntityType: conflict.EntityType, EntityID: conflict.EntityID, ExternalID: conflict.EntityID, NoCopy: p.noCopy}
	if p.local != nil {
		parts := partsOf(p.local)
		detail.EntityID, detail.Reference = parts.id, parts.ref
	}
	var names []string
	if remote != nil && localFields != nil {
		detail.Fields = diffFields(localFields, remote)
		names = ChangedFields(localFields, remote)
	}
	c.result.ManualConflicts = append(c.result.ManualConflicts, detail)
	c.runLog.recordConflictManual(c.name, conflict.EntityType, conflict.EntityID, conflict.LocalHash, conflict.RemoteHash)
	if c.runLog != nil {
		c.runLog.Entries[len(c.runLog.Entries)-1].Resolution = string(ConflictPolicyManual)
	}
	c.runLog.annotate(fieldChanges(names, localFields, remote), note)
	c.offerAccept(p)

	c.setPending(p.change)
	if p.local != nil && c.tracking() {
		_ = c.rewrite(conflict.EntityType, partsOf(p.local).id, p.local, func(entity any) { // #nosec G104 -- rewrite records a failed local write in the run and its audit log.
			meta := partsOf(entity).meta
			if *meta == nil {
				*meta = &domain.SyncMetadata{}
			}
			if (*meta).ConflictStates == nil {
				(*meta).ConflictStates = map[string]string{}
			}
			(*meta).ConflictStates[c.name] = conflictStateBoth
		})
	}
}

// applyPulls writes remote changes to local storage. An outbound-only run
// records what it saw and applies none of it.
func (c *cycle) applyPulls(ctx context.Context, pulls []pullItem) {
	created := map[int]*newRecord{}
	for i, item := range pulls {
		entry := item.entry
		// What a batch of this run has just stored is nobody's earlier text.
		if created[i] == nil && c.holdForAccept(ctx, &item) {
			continue
		}
		if !c.o.direction.AllowsPull() {
			c.result.SkippedCount++
			if c.tracking() {
				c.hold(entry)
				c.setPending(entry)
			}
			c.runLog.recordSkipped(c.name, entry.EntityType, entry.EntityID,
				DirectionInbound, "remote change not applied under direction=outbound")
			continue
		}
		if c.o.preview {
			c.previewPull(item)
			continue
		}
		if created[i] == nil && item.compared == "" && c.batchesNew() {
			c.pullNew(ctx, pulls, i, created)
		}
		var before, after any
		var err error
		if record := created[i]; record != nil {
			after, err = record.entity, record.err
			if record.stateErr != nil {
				c.fail("", stateKey(entry.EntityType, entry.EntityID), record.stateErr)
			}
		} else {
			before, after, err = c.pull(ctx, item)
		}
		if errors.Is(err, errLocalChanged) {
			c.hold(entry)
			c.setPending(entry)
			c.result.SkippedCount++
			c.result.Notes = append(c.result.Notes, fmt.Sprintf(
				"%s %s was changed locally during the sync; the remote change was not applied and is compared again on the next run",
				entry.EntityType, entry.EntityID))
			c.runLog.recordSkipped(c.name, entry.EntityType, entry.EntityID, DirectionInbound, "local copy changed during the sync")
			continue
		}
		if err != nil {
			if item.replayed && notFound(err) {
				c.dropGone(entry)
				continue
			}
			c.hold(entry)
			c.fail(entry.EntityType, entry.EntityID, err)
			continue
		}
		c.result.PullCount++
		c.runLog.recordPull(c.name, entry.EntityType, entry.EntityID, item.beforeHash, entry.Hash)
		afterFields := c.syncFields(after)
		var beforeFields map[string]string
		if before != nil {
			beforeFields = c.syncFields(before)
		}
		names := ChangedFields(beforeFields, afterFields)
		c.runLog.annotate(fieldChanges(names, beforeFields, afterFields), "")
	}
}

var errLocalChanged = errors.New("the local record changed during the sync")

func (c *cycle) previewPull(item pullItem) {
	entry := item.entry
	ref, action := "", "create"
	var fields []string
	if local := c.load(entry.EntityType, entry.EntityID); local != nil {
		ref, action = partsOf(local).name(), "update"
		if item.record != nil {
			localFields := c.fields.SyncFields(local)
			fields = ChangedFields(localFields, item.record.fieldsAgainst(localFields))
		}
	} else if err := c.lookupError(entry.EntityType); err != nil {
		c.fail(entry.EntityType, entry.EntityID, err)
		return
	}
	c.plan(DirectionInbound, action, entry.EntityType, ref, entry.EntityID, fields)
}

func (c *cycle) plan(direction, action, entityType, ref, externalID string, fields []string) {
	c.result.Planned = append(c.result.Planned, PlannedChange{Direction: direction, Action: action,
		EntityType: entityType, Reference: ref, ExternalID: externalID, Fields: fields})
}

// pull saves a record locally, provided the local entity is still the one the
// decision was made about. A local record already mapped to it keeps its native
// ID and reference; a new one is allocated a reference.
func (c *cycle) pull(ctx context.Context, item pullItem) (before, after any, err error) {
	change := item.entry
	now := time.Now()
	record := item.record
	var remote any
	if c.tracking() {
		// Content, hash and version all come from one read.
		if record == nil {
			record, err = c.inventoryRecord(ctx, change.EntityType, change.EntityID)
		}
		if err == nil {
			remote, change.Hash = record.Entity, record.Hash
		}
	} else {
		remote, err = c.fetch(ctx, change.EntityType, change.EntityID)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("pull %s %s: %w", change.EntityType, change.EntityID, err)
	}

	apply := func() error {
		local := c.load(change.EntityType, change.EntityID)
		if _, ok := c.o.storage.(recordFiles); ok && local != nil && !c.o.preview {
			if now, freshErr := c.fresh(partsOf(local).kind, partsOf(local).id); freshErr == nil {
				local = now
			}
		}
		if revision(local) != item.compared {
			return errLocalChanged
		}
		// A new record could be one of those that did not load, and saving it
		// could replace that file.
		if local == nil {
			if lookupErr := c.lookupError(change.EntityType); lookupErr != nil {
				return lookupErr
			}
		}
		before = local
		after = c.pulledEntity(change, local, remote, record, now)
		if local == nil && c.o.identity != nil {
			if bindErr := c.bind(after); bindErr != nil {
				return allocateError(change.EntityType, bindErr)
			}
		}
		return c.save(after)
	}
	// Allocating a reference takes the data lock itself, so only the rewrite of
	// an existing record is wrapped in it.
	if item.compared == "" {
		err = apply()
	} else {
		err = c.o.locked(apply)
	}
	if err != nil {
		return nil, nil, err
	}
	parts := partsOf(after)
	key := stateKey(change.EntityType, change.EntityID)
	if before == nil {
		c.used[parts.kind+"/"+parts.id], c.used[parts.kind+"/"+parts.ref] = true, true
		c.linked[key], c.localIDs[key] = []string{parts.name()}, parts.id
	}
	if c.tracking() {
		_ = c.updateState(key, func(s *EntityState) { // #nosec G104 -- updateState records a failed save in the run and its audit log.
			c.notePull(s, after, record, before == nil, now)
		})
	}
	return before, after, nil
}

// pulledEntity is the remote record as it is stored here: merged onto its local
// record, or with a native ID when there is none.
func (c *cycle) pulledEntity(change interfaces.ChangeEntry, local, remote any, record *RemoteRecord, now time.Time) any {
	mergedRemote, _, _ := c.mergePull(change, local, remote)
	switch r := mergedRemote.(type) {
	case *domain.Policy:
		l, _ := local.(*domain.Policy)
		merged := mergePulledPolicy(l, r, c.name, change.EntityID, pullHash(change, r.SyncMetadata, c.name), now)
		if l == nil {
			merged.ID = c.newNativeID("policy", merged.ID)
		}
		domain.ForgetDerived(merged, remote)
		if l != nil && record != nil {
			applyReportedClears(merged, r, record.Unreported)
		}
		setRemoteState(&merged.SyncMetadata, c.name, record)
		return merged
	case *domain.Control:
		l, _ := local.(*domain.Control)
		merged := mergePulledControl(l, r, c.name, change.EntityID, pullHash(change, r.SyncMetadata, c.name), now)
		if l == nil {
			merged.ID = c.newNativeID("control", merged.ID)
		}
		setRemoteState(&merged.SyncMetadata, c.name, record)
		return merged
	case *domain.EvidenceTask:
		l, _ := local.(*domain.EvidenceTask)
		merged := mergePulledTask(l, r, c.name, change.EntityID, pullHash(change, r.SyncMetadata, c.name), now)
		if l == nil {
			merged.ID = c.newNativeID("evidence_task", merged.ID)
		}
		domain.ForgetDerived(merged, remote)
		setRemoteState(&merged.SyncMetadata, c.name, record)
		return merged
	}
	return nil
}

func (c *cycle) bind(entity any) error {
	switch e := entity.(type) {
	case *domain.Policy:
		return c.o.identity.BindPolicy(e)
	case *domain.Control:
		return c.o.identity.BindControl(e)
	case *domain.EvidenceTask:
		return c.o.identity.BindEvidenceTask(e)
	}
	return fmt.Errorf("unknown entity %T", entity)
}

func allocateError(entityType string, err error) error {
	return fmt.Errorf("allocate native %s reference: %w", strings.ReplaceAll(entityType, "_", "-"), err)
}

// notePull makes a pulled record the last synced copy.
func (c *cycle) notePull(s *EntityState, entity any, record *RemoteRecord, imported bool, now time.Time) {
	common := c.fields.SyncFields(entity)
	remote := maps.Clone(common)
	for _, names := range [][]string{record.Converted, record.LocallyDerived} {
		for _, name := range names {
			remote[name] = record.Fields[name]
		}
	}
	// A value the record was not read with was not seen on both sides.
	earlier := s.remoteFields()
	for _, name := range record.Unreported {
		delete(common, name)
		delete(remote, name)
		if value, ok := s.Fields[name]; ok {
			common[name], remote[name] = value, earlier[name]
		}
	}
	s.setCopy(common, remote)
	s.Pending, s.RemoteHash = nil, record.Hash
	if imported {
		s.Imported, s.ImportedAt = partsOf(entity).id, now
	}
}

// publish exports local entities. Entity types the provider does not support
// are skipped, and one failure does not abandon the rest.
func (c *cycle) publish(ctx context.Context, unpublishedOnly bool) {
	caps := c.sp.Capabilities()
	if !caps.SupportsWrite {
		msg := fmt.Sprintf("provider %s does not support writes", c.name)
		c.result.Errors = append(c.result.Errors, msg)
		c.runLog.recordError(c.name, "", "", msg)
		return
	}

	// One batch for each type: a record is read again just before its batch is
	// sent, not before the batches that go ahead of it.
	creator, supportsBatch := c.sp.(batchCreator)
	writer, supportsUpdates := c.sp.(batchFieldWriter)
	supportsUpdates = supportsUpdates && c.tracking() && writer.BatchFieldWritesSupported()
	supportsBatch = supportsBatch && c.tracking()
	for _, kind := range []struct {
		name      string
		supported bool
		batched   bool
	}{
		{"policy", caps.SupportsPolicies, false},
		{"control", caps.SupportsControls, true},
		{"evidence_task", caps.SupportsEvidenceTasks, true},
	} {
		if !kind.supported {
			continue
		}
		held, err := c.collection(kind.name)
		if err != nil {
			c.publishFailed(kind.name, "", err)
			continue
		}
		var candidates, updates []any
		var batch, batchUpdates *[]any
		if kind.batched && supportsBatch {
			batch = &candidates
		}
		if kind.batched && supportsUpdates {
			batchUpdates = &updates
		}
		for _, entity := range slices.Clone(held.records) {
			c.publishOne(ctx, entity, unpublishedOnly, batch, batchUpdates)
		}
		if len(updates) > 0 {
			c.exportBatch(ctx, writer, updates)
		}
		if len(candidates) > 0 {
			c.createBatch(ctx, creator, candidates)
		}
	}
}

// publishOne exports one entity unless the cycle holds it back.
func (c *cycle) publishOne(ctx context.Context, entity any, unpublishedOnly bool, batch, batchUpdates *[]any) {
	parts := partsOf(entity)
	if ctx.Err() != nil || !c.includes(entity, parts.kind) || c.doubled[parts.kind+"/"+parts.id] {
		return
	}
	externalID := c.externalID(entity)
	if externalID != "" {
		key := stateKey(parts.kind, externalID)
		if unpublishedOnly || c.held[key] || c.skip[key] {
			return
		}
		if meta := *parts.meta; meta != nil && meta.ConflictStates[c.name] == conflictStateBoth {
			c.result.Notes = append(c.result.Notes,
				fmt.Sprintf("%s %s not exported: its conflict is unresolved", parts.kind, parts.name()))
			return
		}
	}
	if externalID != "" && batchUpdates != nil {
		*batchUpdates = append(*batchUpdates, entity)
		return
	}
	if externalID == "" && batch != nil {
		*batch = append(*batch, entity)
		return
	}
	c.export(ctx, entity, externalID)
}

func setRemoteState(meta **domain.SyncMetadata, provider string, record *RemoteRecord) {
	if record == nil {
		return
	}
	if *meta == nil {
		*meta = &domain.SyncMetadata{}
	}
	if record.Version != "" {
		if (*meta).RemoteVersion == nil {
			(*meta).RemoteVersion = map[string]string{}
		}
		(*meta).RemoteVersion[provider] = record.Version
	}
	if !record.Modified.IsZero() {
		if (*meta).RemoteModified == nil {
			(*meta).RemoteModified = map[string]time.Time{}
		}
		(*meta).RemoteModified[provider] = record.Modified
	}
}

func (c *cycle) hold(change interfaces.ChangeEntry) {
	c.held[stateKey(change.EntityType, change.EntityID)] = true
}

func (c *cycle) setPending(change interfaces.ChangeEntry) {
	if c.tracking() {
		_ = c.updateState(stateKey(change.EntityType, change.EntityID), func(s *EntityState) { // #nosec G104 -- updateState records a failed save in the run and its audit log.
			s.Pending = &PendingChange{Change: change}
		})
	}
}

// withdraw drops a pending change that no longer conflicts with anything, with
// the conflict it had recorded on the entity.
func (c *cycle) withdraw(key string, local any) {
	c.clearPending(key)
	parts := partsOf(local)
	if meta := *parts.meta; meta != nil && meta.ConflictStates[c.name] != "" {
		_ = c.rewrite(parts.kind, parts.id, local, func(stored any) { // #nosec G104 -- rewrite records a failed local write in the run and its audit log.
			if meta := *partsOf(stored).meta; meta != nil {
				delete(meta.ConflictStates, c.name)
				meta.ConflictState = ""
			}
		})
	}
}

func (c *cycle) clearPending(key string) {
	if state := c.states[key]; state != nil && state.Pending != nil {
		_ = c.updateState(key, func(s *EntityState) { s.Pending = nil }) // #nosec G104 -- updateState records a failed save in the run and its audit log.
	}
}

// updateState changes one entity's state. A failure to save it fails the run;
// the error is returned for callers that must not go on without it.
func (c *cycle) updateState(key string, fn func(*EntityState)) error {
	err := c.updateStates(map[string]func(*EntityState){key: fn})
	if err != nil {
		c.fail("", key, err)
	}
	return err
}

// updateStates changes the state of several entities in one write. The caller
// reports the error.
func (c *cycle) updateStates(changes map[string]func(*EntityState)) error {
	for key, fn := range changes {
		current := c.states[key]
		if current == nil {
			current = &EntityState{}
			c.states[key] = current
		}
		fn(current)
	}
	if c.o.preview {
		return nil
	}
	if err := c.o.state.UpdateAll(c.name, changes); err != nil {
		return fmt.Errorf("record sync state: %w", err)
	}
	return nil
}

func (c *cycle) fail(entityType, entityID string, err error) {
	c.result.Errors = append(c.result.Errors, err.Error())
	c.result.Failures = append(c.result.Failures, err)
	c.runLog.recordError(c.name, entityType, entityID, auditMessage(err))
}

// publishFailed collects an export failure without abandoning the run.
func (c *cycle) publishFailed(entityType, entityID string, err error) {
	c.fail(entityType, entityID, fmt.Errorf("publish %s %s to %s: %w", entityType, entityID, c.name, err))
}

func (o *SyncOrchestrator) locked(fn func() error) error {
	if o.dataLock == nil {
		return fn()
	}
	return o.dataLock(fn)
}

// rewrite re-reads a stored entity by ID, changes it and saves it under the
// data lock, so an edit made while the provider was being called is kept.
// held is used only if the store has no answer for the ID.
func (c *cycle) rewrite(entityType, id string, held any, change func(entity any)) error {
	if c.o.preview {
		return nil
	}
	err := c.o.locked(func() error {
		entity, err := c.fresh(entityType, id)
		if err != nil {
			return err
		}
		if entity == nil {
			entity = held
		}
		change(entity)
		return c.save(entity)
	})
	if err != nil {
		err = fmt.Errorf("record the sync on %s %s: %w", entityType, id, err)
		c.fail(entityType, id, err)
	}
	return err
}

func (c *cycle) fetch(ctx context.Context, entityType, externalID string) (any, error) {
	switch entityType {
	case "policy":
		return c.sp.GetPolicy(ctx, externalID)
	case "control":
		return c.sp.GetControl(ctx, externalID)
	case "evidence_task":
		return c.sp.GetEvidenceTask(ctx, externalID)
	}
	return nil, fmt.Errorf("unknown entity type: %s", entityType)
}

type entityParts struct {
	kind, id, ref, title string
	externalIDs          map[string]string
	meta                 **domain.SyncMetadata
	updated              time.Time
}

// name is how an entity is named to the operator.
func (p entityParts) name() string {
	if p.ref != "" {
		return p.ref
	}
	return p.id
}

func partsOf(entity any) entityParts {
	switch e := entity.(type) {
	case *domain.Policy:
		return entityParts{"policy", e.ID, e.ReferenceID, e.Name, e.ExternalIDs, &e.SyncMetadata, e.UpdatedAt}
	case *domain.Control:
		return entityParts{"control", e.ID, e.ReferenceID, e.Name, e.ExternalIDs, &e.SyncMetadata, time.Time{}}
	case *domain.EvidenceTask:
		return entityParts{"evidence_task", e.ID, e.ReferenceID, e.Name, e.ExternalIDs, &e.SyncMetadata, e.UpdatedAt}
	}
	return entityParts{meta: new(*domain.SyncMetadata)}
}

func contentHashOf(entity any) string {
	hash, err := domain.ComputeContentHash(entity)
	if err != nil {
		return ""
	}
	return hash
}
