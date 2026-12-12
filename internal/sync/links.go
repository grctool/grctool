// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package sync

// Which local record belongs to which remote one is never guessed. It is read
// from the local files, and changed by a create the provider answered, by an
// import, or by the operator.

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/interfaces"
)

// locals returns every stored entity of the kinds the provider carries. A
// listing that fails here fails again where it is used, and is reported there.
func (c *cycle) locals() []any {
	caps := c.sp.Capabilities()
	var all []any
	for kind, supported := range map[string]bool{"policy": caps.SupportsPolicies,
		"control": caps.SupportsControls, "evidence_task": caps.SupportsEvidenceTasks} {
		if !supported {
			continue
		}
		if held, err := c.collection(kind); err == nil {
			all = append(all, held.records...)
		}
	}
	return all
}

// indexLinks records which local entities name each remote record, and which
// native IDs are in use. Two files with one native ID, and a remote record named
// by two entities, are reported and left alone.
func (c *cycle) indexLinks() {
	c.useUnseen()
	files := map[string][]any{}
	for _, entity := range c.locals() {
		parts := partsOf(entity)
		c.used[parts.kind+"/"+parts.id], c.used[parts.kind+"/"+parts.ref] = true, true
		key := parts.kind + "/" + parts.id
		files[key] = append(files[key], entity)
	}
	for _, key := range slices.Sorted(maps.Keys(files)) {
		entities := files[key]
		if len(entities) > 1 {
			var names []string
			for _, entity := range entities {
				parts := partsOf(entity)
				names = append(names, fmt.Sprintf("%s %q", parts.name(), parts.title))
				if externalID := c.externalID(entity); externalID != "" {
					c.skip[stateKey(parts.kind, externalID)] = true
				}
			}
			c.doubled[key] = true
			kind, id, _ := strings.Cut(key, "/")
			c.fail(kind, id, fmt.Errorf("%s: %d files hold the ID %s (%s); none was synced: keep one of them",
				kind, len(entities), id, strings.Join(names, ", ")))
			continue
		}
		parts := partsOf(entities[0])
		if externalID := c.externalID(entities[0]); externalID != "" {
			remote := stateKey(parts.kind, externalID)
			c.linked[remote] = append(c.linked[remote], parts.name())
			c.localIDs[remote] = parts.id
		}
	}
	for _, key := range slices.Sorted(maps.Keys(c.linked)) {
		names := c.linked[key]
		if len(names) < 2 {
			continue
		}
		slices.Sort(names)
		c.skip[key] = true
		kind, externalID, _ := strings.Cut(key, "/")
		c.fail(kind, externalID, fmt.Errorf(
			"%s: %s are all linked to %s record %s; none was synced: run with --unlink for all but one",
			kind, strings.Join(names, ", "), c.name, externalID))
	}
}

// reportUnreadable makes a run that could not read a local file a failed one:
// what the file holds took no part in it.
func (c *cycle) reportUnreadable() {
	caps := c.sp.Capabilities()
	for _, kind := range []struct {
		name      string
		supported bool
	}{{"policy", caps.SupportsPolicies}, {"control", caps.SupportsControls}, {"evidence_task", caps.SupportsEvidenceTasks}} {
		if files := c.unreadable(kind.name); kind.supported && len(files) > 0 {
			c.fail(kind.name, "", fmt.Errorf("a local %s file cannot be read, so what it holds was not synced; repair or move it: %s",
				kind.name, strings.Join(files, ", ")))
		}
	}
}

// useLinked keeps the IDs of the records that an entity names by a link, which
// another provider may not have sent yet, from being given to others.
func (c *cycle) useLinked(entity any) {
	controls := func(linked []domain.Control) {
		for _, control := range linked {
			c.used["control/"+control.ID] = true
		}
	}
	switch e := entity.(type) {
	case *domain.Policy:
		controls(e.Controls)
	case *domain.Control:
		for i := range e.RelatedEvidenceTasks {
			c.used["evidence_task/"+e.RelatedEvidenceTasks[i].ID] = true
			c.useLinked(&e.RelatedEvidenceTasks[i])
		}
	case *domain.EvidenceTask:
		for _, id := range e.Controls {
			c.used["control/"+id] = true
		}
		controls(e.RelatedControls)
		for _, id := range e.Policies {
			c.used["policy/"+id] = true
		}
		for i := range e.RelatedPolicies {
			c.used["policy/"+e.RelatedPolicies[i].ID] = true
			c.useLinked(&e.RelatedPolicies[i])
		}
	}
}

// useUnseen keeps the IDs that a link may name which is not in the records of
// this provider's kinds: in those of another kind, in the hand-made link
// changes, or in a file that cannot be read.
func (c *cycle) useUnseen() {
	for _, kind := range []string{"policy", "control", "evidence_task"} {
		held, err := c.collection(kind)
		if err != nil || len(held.unreadable) > 0 {
			c.unseenLinks = true
		}
		if err == nil {
			for _, entity := range held.records {
				c.useLinked(entity)
			}
		}
	}
	store, ok := c.o.storage.(interface {
		LinkedIDs() (map[string][]string, error)
	})
	if !ok {
		return
	}
	linked, err := store.LinkedIDs()
	if err != nil {
		c.unseenLinks = true
	}
	for kind, ids := range linked {
		for _, id := range ids {
			c.used[kind+"/"+id] = true
		}
	}
}

// newNativeID is the native ID of a record imported for the first time: the
// provider's ID unless a local record already has it or a link names it. While
// some links cannot be seen, a number, which may be Tugboat's, is not used.
func (c *cycle) newNativeID(kind, id string) string {
	if !c.used[kind+"/"+id] && (!c.unseenLinks || strings.Trim(id, "0123456789") != "") {
		return id
	}
	candidate := c.name + "-" + id
	for n := 2; c.used[kind+"/"+candidate]; n++ {
		candidate = fmt.Sprintf("%s-%s-%d", c.name, id, n)
	}
	return candidate
}

// mayCreate reports whether the operator allowed one new create of an entity.
func (c *cycle) mayCreate(parts entityParts) bool {
	return slices.ContainsFunc(c.o.retryCreate, func(name string) bool {
		return strings.EqualFold(name, parts.ref) || name == parts.id
	})
}

// lostCreate is a create that was sent and from whose answer no record ID was
// stored.
type lostCreate struct {
	local  any
	intent *CreateIntent
	// found lists the unlinked records with its title.
	found []string
}

// holdCreates holds back every entity whose create must not be sent. A lost
// create is never linked here: only the operator knows which record, if any, is
// the one that was sent. Unlinked records with its title are not imported while
// that question is open.
func (c *cycle) holdCreates(ctx context.Context, changes []interfaces.ChangeEntry) []lostCreate {
	if !c.tracking() {
		return nil
	}
	var lost []lostCreate
	for _, key := range slices.Sorted(maps.Keys(c.states)) {
		intent := c.states[key].Creating
		rest, ok := strings.CutPrefix(key, createPrefix)
		if !ok || intent == nil {
			continue
		}
		kind, localID, _ := strings.Cut(rest, "/")
		local, err := c.loadByID(kind, localID)
		if local == nil {
			// Deleted here: nothing is left to create.
			if errors.Is(err, errNotStored) && len(c.unreadable(kind)) == 0 {
				c.dropIntent(key)
			}
			continue
		}
		parts := partsOf(local)
		switch {
		case c.externalID(local) != "":
			c.dropIntent(key) // the ID was saved from the answer
		case c.doubled[kind+"/"+localID]:
		case c.mayCreate(parts) && c.o.direction.AllowsPush():
		case intent.CopyOf != "":
			// Publishing the copy would make a second record, so that is not
			// offered.
			c.blocked[key] = true
			c.result.Notes = append(c.result.Notes, fmt.Sprintf(
				"%s %s is a copy of %s record %s, which is linked to another %s; the copy is kept and not published",
				kind, parts.name(), c.name, intent.CopyOf, kind))
		case intent.Unlinked:
			c.blocked[key] = true
			c.result.Notes = append(c.result.Notes, fmt.Sprintf(
				"%s %s is unlinked and not published; --retry-create %s publishes it as a new record, --link %s=ID links it",
				kind, parts.name(), parts.name(), parts.name()))
		default:
			c.blocked[key] = true
			lost = append(lost, lostCreate{local: local, intent: intent, found: c.titled(ctx, kind, intent, changes)})
		}
	}
	return lost
}

func recordTitle(fields map[string]string) string { return fields["title"] + fields["name"] }

// titled returns the unlinked records with the title of a lost create, and
// holds them back.
func (c *cycle) titled(ctx context.Context, kind string, intent *CreateIntent, changes []interfaces.ChangeEntry) []string {
	var found []string
	for _, change := range changes {
		key := stateKey(change.EntityType, change.EntityID)
		if change.EntityType != kind || len(c.linked[key]) > 0 {
			continue
		}
		record, err := c.inventoryRecord(ctx, kind, change.EntityID)
		if err != nil {
			c.skip[key] = true
			c.fail(kind, change.EntityID, fmt.Errorf("read %s %s while looking for a lost create: %w", kind, change.EntityID, err))
			continue
		}
		if recordTitle(record.Fields) == recordTitle(intent.Fields) {
			c.skip[key] = true
			found = append(found, change.EntityID)
		}
	}
	return found
}

// reportCreates says which creates are lost and what may be their records:
// those with the title, and those imported since it was sent.
func (c *cycle) reportCreates(lost []lostCreate, changes []interfaces.ChangeEntry) {
	for _, create := range lost {
		parts := partsOf(create.local)
		candidates := create.found
		for _, change := range changes {
			local := c.load(change.EntityType, change.EntityID)
			if change.EntityType != parts.kind || local == nil {
				continue
			}
			held := partsOf(local)
			state := c.states[stateKey(change.EntityType, change.EntityID)]
			if held.title == recordTitle(create.intent.Fields) ||
				state != nil && state.Imported == held.id && !state.ImportedAt.Before(create.intent.At) {
				candidates = append(candidates, fmt.Sprintf("%s (imported as %s)", change.EntityID, held.name()))
			}
		}
		found := "no candidate was found"
		if len(candidates) > 0 {
			found = "candidates: " + strings.Join(candidates, ", ")
		}
		c.fail(parts.kind, parts.id, fmt.Errorf(
			"%s %s: a create was sent to %s at %s and no record ID was stored from an answer; nothing is linked or created again (%s). "+
				"Run with --link %s=ID to link it, or --retry-create %s to send it again",
			parts.kind, parts.name(), c.name, create.intent.At.Format(time.RFC3339), found, parts.name(), parts.name()))
	}
}

// Links are the operator's changes to which record belongs to which. Entities
// are named by reference ID or ID.
type Links struct {
	Unlink []string
	Link   map[string]string // entity to remote record ID
	// Create names entities given to SetRetryCreate; it is only checked here.
	Create []string
}

// Relink applies the operator's link changes to local records and returns what
// it did. Nothing is sent to the provider. Unlinks are applied first. Every
// change is checked before the first is saved; if saving one fails, the error
// says which were saved. What already holds is said to be done, so that a
// command can be repeated.
func (o *SyncOrchestrator) Relink(ctx context.Context, providerName string, links Links) ([]string, error) {
	sp, err := o.registry.GetSyncProvider(providerName)
	if err != nil {
		return nil, err
	}
	c := o.newCycle(sp, providerName, nil)
	if !c.tracking() {
		return nil, fmt.Errorf("provider %s does not keep links that can be changed", providerName)
	}
	if c.states, err = o.state.Load(providerName); err != nil {
		return nil, err
	}
	locals := c.locals()
	find := func(name string) (any, error) {
		var found []any
		for _, entity := range locals {
			if parts := partsOf(entity); strings.EqualFold(parts.ref, name) || parts.id == name {
				found = append(found, entity)
			}
		}
		if len(found) != 1 {
			return nil, fmt.Errorf("%d local records are named %s; exactly one is needed", len(found), name)
		}
		return found[0], nil
	}

	var notes []string
	// Publishing a record again is --unlink with --retry-create. Repeated after
	// it worked, that would make a second record, so it is done only while the
	// provider does not have the linked one.
	again := map[string]bool{}
	for _, name := range links.Create {
		entity, err := find(name)
		if err != nil {
			return nil, err
		}
		parts, externalID := partsOf(entity), c.externalID(entity)
		if externalID == "" {
			continue
		}
		unlinking := slices.ContainsFunc(links.Unlink, func(other string) bool {
			found, err := find(other)
			return err == nil && partsOf(found).kind+"/"+partsOf(found).id == parts.kind+"/"+parts.id
		})
		if unlinking {
			_, err := c.fields.RemoteRecord(ctx, parts.kind, externalID)
			if notFound(err) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("cannot tell whether %s record %s still exists, so nothing was changed: %w", providerName, externalID, err)
			}
		}
		again[parts.kind+"/"+parts.id] = true
		notes = append(notes, fmt.Sprintf("%s %s is already linked to record %s; nothing is unlinked or created",
			parts.kind, parts.name(), externalID))
	}

	unlinked := map[string]any{} // by kind/id
	for _, name := range links.Unlink {
		entity, err := find(name)
		if err != nil {
			return nil, err
		}
		key := partsOf(entity).kind + "/" + partsOf(entity).id
		switch {
		case again[key]:
		case c.externalID(entity) == "":
			notes = append(notes, fmt.Sprintf("%s %s is already unlinked", partsOf(entity).kind, partsOf(entity).name()))
		default:
			unlinked[key] = entity
		}
	}
	holders := func(kind, externalID string) []any {
		var out []any
		for _, entity := range locals {
			parts := partsOf(entity)
			if parts.kind == kind && domain.SameExternalID(c.externalID(entity), externalID) && unlinked[kind+"/"+parts.id] == nil {
				out = append(out, entity)
			}
		}
		return out
	}

	type link struct {
		entity     any
		externalID string
	}
	var apply []link
	copies := map[string]string{} // by kind/id, the record each was imported from
	taken, named := map[string]string{}, map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(links.Link)) {
		entity, err := find(name)
		if err != nil {
			return nil, err
		}
		parts, externalID := partsOf(entity), strings.TrimSpace(links.Link[name])
		// The record could be linked to one in a file that cannot be read.
		if err := c.lookupError(parts.kind); err != nil {
			return nil, fmt.Errorf("cannot tell whether %s record %s is already linked, so nothing was changed: %w", providerName, externalID, err)
		}
		if other := named[parts.kind+"/"+parts.id]; other != "" {
			return nil, fmt.Errorf("--link names one local record twice, as %s and %s", other, name)
		}
		named[parts.kind+"/"+parts.id] = name
		key := stateKey(parts.kind, externalID)
		if other := taken[key]; other != "" {
			return nil, fmt.Errorf("%s and %s cannot both be linked to %s", other, name, externalID)
		}
		taken[key] = name
		if _, err := c.fields.RemoteRecord(ctx, parts.kind, externalID); err != nil {
			return nil, fmt.Errorf("cannot link %s to %s record %s: %w", name, providerName, externalID, err)
		}
		for _, holder := range holders(parts.kind, externalID) {
			held := partsOf(holder)
			if held.id == parts.id {
				continue
			}
			// The copy an import made of the record is unlinked and kept; it is
			// not published. Any other holder has to be unlinked by name.
			if state := c.states[key]; state == nil || state.Imported != held.id {
				return nil, fmt.Errorf("%s is linked to %s record %s; add --unlink %s if %s should take its place",
					held.name(), providerName, externalID, held.name(), name)
			}
			unlinked[held.kind+"/"+held.id] = holder
			copies[held.kind+"/"+held.id] = externalID
			notes = append(notes, fmt.Sprintf("%s %s was imported from record %s; it is kept, unlinked and not published",
				held.kind, held.name(), externalID))
		}
		if domain.SameExternalID(c.externalID(entity), externalID) && unlinked[parts.kind+"/"+parts.id] == nil {
			notes = append(notes, fmt.Sprintf("%s %s is already linked to record %s", parts.kind, parts.name(), externalID))
			continue
		}
		apply = append(apply, link{entity, externalID})
	}
	for _, name := range links.Create {
		entity, err := find(name)
		if err != nil {
			return nil, err
		}
		if parts := partsOf(entity); named[parts.kind+"/"+parts.id] != "" {
			return nil, fmt.Errorf("--link and --retry-create both name %s; give one of them", name)
		}
	}
	if o.preview && len(unlinked)+len(apply) > 0 {
		return nil, errors.New("links cannot be changed in a dry run")
	}

	// failed reports an error together with what was saved before it.
	var saved []string
	failed := func(err error) ([]string, error) {
		if len(saved) > 0 {
			err = fmt.Errorf("already done and saved: %s; then: %w", strings.Join(saved, ", "), err)
		}
		return nil, err
	}
	done := func(format string, args ...any) {
		saved = append(saved, fmt.Sprintf(format, args...))
		notes = append(notes, saved[len(saved)-1])
	}
	for _, key := range slices.Sorted(maps.Keys(unlinked)) {
		entity := unlinked[key]
		parts := partsOf(entity)
		// The intent comes first: a record left without a link and without it
		// would be published as a new one.
		err := c.updateState(createKey(parts.kind, parts.id), func(s *EntityState) {
			s.Creating = &CreateIntent{At: time.Now(), Fields: c.fields.SyncFields(entity), Unlinked: true, CopyOf: copies[key]}
		})
		if err != nil {
			return failed(err)
		}
		if err := c.rewrite(parts.kind, parts.id, entity, func(stored any) { c.relinkStored(stored, "") }); err != nil {
			return failed(err)
		}
		done("%s %s unlinked", parts.kind, parts.name())
	}
	for _, l := range apply {
		parts := partsOf(l.entity)
		// Nothing learned about the record under another link holds for this one.
		if err := c.updateState(stateKey(parts.kind, l.externalID), func(s *EntityState) { *s = EntityState{} }); err != nil {
			return failed(err)
		}
		if err := c.rewrite(parts.kind, parts.id, l.entity, func(stored any) { c.relinkStored(stored, l.externalID) }); err != nil {
			return failed(err)
		}
		c.dropIntent(createKey(parts.kind, parts.id))
		done("%s %s linked to record %s", parts.kind, parts.name(), l.externalID)
	}
	if len(c.result.Failures) > 0 {
		return failed(errors.Join(c.result.Failures...))
	}
	return notes, nil
}

// relinkStored sets or removes a stored entity's link and forgets what was
// recorded about the record it had.
func (c *cycle) relinkStored(entity any, externalID string) {
	var ids *map[string]string
	switch e := entity.(type) {
	case *domain.Policy:
		ids = &e.ExternalIDs
	case *domain.Control:
		ids = &e.ExternalIDs
	case *domain.EvidenceTask:
		ids = &e.ExternalIDs
	default:
		return
	}
	if externalID == "" {
		delete(*ids, c.name)
	} else {
		*ids = mergeExternalIDs(*ids, nil, c.name, externalID)
	}
	meta := partsOf(entity).meta
	if *meta == nil {
		*meta = &domain.SyncMetadata{} // the sign that the record had a link
	}
	if meta := *meta; meta != nil {
		delete(meta.ContentHash, c.name)
		delete(meta.LastSyncTime, c.name)
		delete(meta.RemoteVersion, c.name)
		delete(meta.RemoteModified, c.name)
		delete(meta.RemotePresence, c.name)
		delete(meta.ConflictStates, c.name)
		meta.ConflictState = ""
	}
}

// takeOver copies the values grctool only reads from the record to a local
// entity, and reports whether any differed.
func takeOver(entity any, record *RemoteRecord) bool {
	local, ok := entity.(*domain.Policy)
	remote, ok2 := record.Entity.(*domain.Policy)
	if !ok || !ok2 {
		return false
	}
	changed := false
	if !slices.Contains(record.Unreported, "approval_status") {
		if local.ApprovalStatus != remote.ApprovalStatus {
			local.ApprovalStatus, changed = remote.ApprovalStatus, true
		}
		// A date the answer left out says nothing, unless there is no approval.
		at := remote.LastApprovedAt
		said := at != nil || remote.ApprovalStatus == "" || !slices.Contains(record.Absent, "approved_at")
		differs := (at == nil) != (local.LastApprovedAt == nil) ||
			at != nil && local.LastApprovedAt != nil && !at.Equal(*local.LastApprovedAt)
		if said && differs {
			local.LastApprovedAt, changed = at, true
		}
	}
	if remote.Version != "" && (local.Version != remote.Version || local.VersionNum != remote.VersionNum) {
		local.Version, local.VersionNum, changed = remote.Version, remote.VersionNum, true
	}
	return changed
}
