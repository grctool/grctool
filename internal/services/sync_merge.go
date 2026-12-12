// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package services

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/interfaces"
	"github.com/grctool/grctool/internal/storage"
)

// layOver makes fetched the record to store: what was fetched, laid over the
// stored record if there is one. The time of the sync alone is no change: a
// record that is otherwise as stored keeps the time it has, and so its file.
// Hand-made link changes are applied first: they are in the stored one too.
// What grctool works out itself comes last, from the record as it then is.
func layOver[T any](store *storage.Storage, existing, fetched *T, answered map[string]bool, provider string) error {
	domain.DropDerived(fetched)
	if existing != nil {
		merged, err := mergeFetched(existing, fetched, answered)
		if err != nil {
			return err
		}
		domain.ForgetDerived(merged, fetched)
		*fetched = *merged
	}
	merged := fetched
	if err := store.ApplyLinkEdits(merged); err != nil {
		return err
	}
	domain.Derive(merged, answered)
	if existing == nil {
		return nil
	}
	stored, now := syncTimes(existing), syncTimes(merged)
	before, known := stored[provider]
	if !known || now == nil {
		return nil
	}
	latest := now[provider]
	now[provider] = before
	was, err := json.Marshal(existing)
	if err != nil {
		return fmt.Errorf("merge fetched record: %w", err)
	}
	if is, err := json.Marshal(merged); err != nil || !bytes.Equal(was, is) {
		now[provider] = latest
	}
	return nil
}

func syncTimes(record any) map[string]time.Time {
	var meta *domain.SyncMetadata
	switch r := record.(type) {
	case *domain.Policy:
		meta = r.SyncMetadata
	case *domain.Control:
		meta = r.SyncMetadata
	case *domain.EvidenceTask:
		meta = r.SyncMetadata
	}
	if meta == nil {
		return nil
	}
	return meta.LastSyncTime
}

// providerID is the ID the provider gave a fetched record. The record names it,
// so that the next sync finds the stored one by it.
func providerID(external *map[string]string, provider, id string) (string, error) {
	if given := domain.ExternalID(*external, provider); given != "" {
		id = given
	}
	if id = strings.TrimSpace(id); id == "" || id == "0" {
		return id, errors.New("the answer has no ID for it")
	}
	if *external == nil {
		*external = map[string]string{}
	}
	(*external)[provider] = id
	return id, nil
}

// The links of a fetched record name the provider's records. Each gets its
// local ID, which is the one it gets later when it is not stored yet, and a
// copy for which only the ID was sent becomes a copy of the stored record.
//
// The links are stored all together or not at all. When the answer cannot be
// read, or when a file that may hold a linked record cannot be, the record is
// stored with the links it has, and the sync is not complete.

func (s *SyncService) localizePolicy(provider interfaces.DataProvider, policy *domain.Policy) error {
	err := errors.Join(policy.Unread, s.editsReadable(policy))
	if err == nil {
		err = s.localizeControls(provider, policy.Controls)
	}
	if err != nil {
		policy.Controls = nil
		policy.Answered = without(policy.Answered, "controls")
	}
	return err
}

func (s *SyncService) localizeControl(provider interfaces.DataProvider, control *domain.Control) error {
	err := control.Unread
	for i := range control.RelatedEvidenceTasks {
		if err == nil {
			err = s.localizeListedTask(provider, &control.RelatedEvidenceTasks[i])
		}
	}
	if err != nil {
		control.RelatedEvidenceTasks = nil
		control.Answered = without(control.Answered, "related_evidence_tasks")
	}
	return err
}

func (s *SyncService) localizeTask(provider interfaces.DataProvider, task *domain.EvidenceTask) error {
	err := errors.Join(task.Unread, s.editsReadable(task))
	if err == nil {
		err = s.localizeTaskControls(provider, task)
	}
	if err != nil {
		task.Controls, task.RelatedControls = nil, nil
		task.Answered = without(task.Answered, "controls", "related_controls")
	}
	return err
}

func (s *SyncService) localizeTaskControls(provider interfaces.DataProvider, task *domain.EvidenceTask) error {
	for i, id := range task.Controls {
		if strings.TrimSpace(id) == "" {
			continue
		}
		_, local, err := s.storage.ProviderControl(provider.Name(), id)
		if err != nil {
			return fmt.Errorf("control %s: %w", id, err)
		}
		task.Controls[i] = local
	}
	return s.localizeControls(provider, task.RelatedControls)
}

func (s *SyncService) localizeControls(provider interfaces.DataProvider, controls []domain.Control) error {
	for i := range controls {
		id := controls[i].ID
		if strings.TrimSpace(id) == "" {
			continue
		}
		stored, local, err := s.storage.ProviderControl(provider.Name(), id)
		if err != nil {
			return fmt.Errorf("control %s: %w", id, err)
		}
		if strings.TrimSpace(controls[i].Name) == "" {
			controls[i].ReferenceID = "" // it was not sent, and is not to be made up
			if stored != nil {
				controls[i] = storage.EmbeddedControl(*stored)
			}
		}
		controls[i].ID = local
	}
	return nil
}

// localizeListedTask gives a task that a control lists its local ID, and its
// links theirs.
func (s *SyncService) localizeListedTask(provider interfaces.DataProvider, task *domain.EvidenceTask) error {
	if strings.TrimSpace(task.ID) == "" {
		return nil
	}
	stored, local, err := s.storage.ProviderEvidenceTask(provider.Name(), task.ID)
	if err != nil {
		return fmt.Errorf("evidence task %s: %w", task.ID, err)
	}
	if stored != nil && strings.TrimSpace(task.Name) == "" {
		task.Name, task.ReferenceID, task.Description = stored.Name, stored.ReferenceID, stored.Description
	}
	task.ID = local
	return s.localizeTaskControls(provider, task)
}

// editsReadable returns an error if a control that was linked or unlinked by
// hand is in a file that cannot be read: what the edit does to the links that
// were sent is then not known.
func (s *SyncService) editsReadable(record any) error {
	edits, err := s.storage.LoadLinkEdits()
	if err != nil {
		return nil // the save that follows fails with this error
	}
	var edit *storage.LinkEdit
	switch r := record.(type) {
	case *domain.Policy:
		edit = edits.Policies[r.ID]
	case *domain.EvidenceTask:
		edit = edits.Tasks[r.ID]
	}
	if edit == nil {
		return nil
	}
	for _, id := range slices.Concat(edit.Added, edit.Removed) {
		if _, err := s.storage.FindControl(id); err != nil {
			return fmt.Errorf("control %s: %w", id, err)
		}
	}
	return nil
}

func without(answered map[string]bool, names ...string) map[string]bool {
	if answered == nil {
		return nil
	}
	answered = maps.Clone(answered)
	for _, name := range names {
		delete(answered, name)
	}
	return answered
}

// storedReference is the reference of a stored record, if there is one.
func storedReference(existing any) string {
	switch r := existing.(type) {
	case *domain.Policy:
		if r != nil {
			return r.ReferenceID
		}
	case *domain.Control:
		if r != nil {
			return r.ReferenceID
		}
	case *domain.EvidenceTask:
		if r != nil {
			return r.ReferenceID
		}
	}
	return ""
}

// unstored collects the records of one kind that were not stored, or not all of
// them, and why. Records with the same reason are reported together.
type unstored struct {
	what    string
	count   *int
	reasons []string
	ids     map[string][]string
}

func newUnstored(kind string, count *int) *unstored {
	return &unstored{what: kind + " record(s) not stored", count: count, ids: map[string][]string{}}
}

// keptLinks collects the records that were stored with the links they had.
func keptLinks(kind string) *unstored {
	return &unstored{what: kind + " record(s) stored without the links that were sent", count: new(int), ids: map[string][]string{}}
}

func (u *unstored) add(id string, err error) {
	*u.count++
	reason := err.Error()
	if u.ids[reason] == nil {
		u.reasons = append(u.reasons, reason)
	}
	u.ids[reason] = append(u.ids[reason], id)
}

func (u *unstored) err() error {
	var errs []error
	for _, reason := range u.reasons {
		ids := u.ids[reason]
		named := strings.Join(ids[:min(len(ids), 10)], ", ")
		if len(ids) > 10 {
			named += ", ..."
		}
		errs = append(errs, fmt.Errorf("%d %s (%s): %s", len(ids), u.what, named, reason))
	}
	return errors.Join(errs...)
}

// mergeFetched lays a fetched record over the stored one. A field the answer
// carried (answered, by its JSON name) takes the fetched value, including an
// empty one. Every other field keeps the stored value, and takes the fetched
// one only when nothing is stored. A nil answered means the provider cannot
// tell, and only its non-empty fields count.
func mergeFetched[T any](existing, fetched *T, answered map[string]bool) (*T, error) {
	stored, err := jsonFields(existing)
	if err != nil {
		return nil, err
	}
	incoming, err := jsonFields(fetched)
	if err != nil {
		return nil, err
	}
	for name := range answered {
		if _, sent := incoming[name]; !sent {
			delete(stored, name) // answered as empty, and omitted when empty
		}
	}
	partly := map[string]bool{} // objects of which the answer names the fields
	for name := range answered {
		if object, _, within := strings.Cut(name, "."); within {
			partly[object] = true
		}
	}
	for name, value := range incoming {
		if answered[name] && partly[name] && !emptyJSON(stored[name]) {
			stored[name] = mergeSaid(stored[name], value, name, answered)
			continue
		}
		switch {
		case name == "external_ids" || name == "sync_metadata":
			stored[name] = mergeObjects(stored[name], value)
		case answered[name],
			(answered == nil || name == "reference_id") && !emptyJSON(value),
			emptyJSON(stored[name]) && !emptyJSON(value):
			stored[name] = value
		}
	}
	body, err := json.Marshal(stored)
	if err != nil {
		return nil, fmt.Errorf("merge fetched record: %w", err)
	}
	merged := new(T)
	if err := json.Unmarshal(body, merged); err != nil {
		return nil, fmt.Errorf("merge fetched record: %w", err)
	}
	return merged, nil
}

// mergeSaid takes from the incoming object only the fields the answer carried.
func mergeSaid(stored, incoming json.RawMessage, object string, answered map[string]bool) json.RawMessage {
	said := map[string]json.RawMessage{}
	if json.Unmarshal(incoming, &said) != nil {
		return stored
	}
	maps.DeleteFunc(said, func(name string, _ json.RawMessage) bool { return !answered[object+"."+name] })
	body, err := json.Marshal(said)
	if err != nil {
		return stored
	}
	return mergeObjects(stored, body)
}

func jsonFields(record any) (map[string]json.RawMessage, error) {
	body, err := json.Marshal(record)
	if err != nil {
		return nil, fmt.Errorf("merge fetched record: %w", err)
	}
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal(body, &fields); err != nil {
		return nil, fmt.Errorf("merge fetched record: %w", err)
	}
	return fields, nil
}

// mergeObjects keeps the stored entries that the incoming object does not name,
// at every depth: another provider's ID and hashes are its own.
func mergeObjects(stored, incoming json.RawMessage) json.RawMessage {
	var old, updated map[string]json.RawMessage
	if json.Unmarshal(stored, &old) != nil || old == nil {
		return incoming
	}
	if json.Unmarshal(incoming, &updated) != nil || updated == nil {
		return stored
	}
	for key, value := range updated {
		old[key] = mergeObjects(old[key], value)
	}
	body, err := json.Marshal(old)
	if err != nil {
		return incoming
	}
	return body
}

func emptyJSON(value json.RawMessage) bool {
	switch string(value) {
	case "", "null", `""`, "0", "false", "[]", "{}", `"0001-01-01T00:00:00Z"`:
		return true
	}
	return false
}

// noteKeptLinkEdits records that a hand-made link change stands against the
// links a full sync was sent. There is no last synced copy to say which side
// changed, so the hand edit wins and is reported.
func (s *SyncService) noteKeptLinkEdits(name, id string, sent []string, task bool) {
	edits, err := s.storage.LoadLinkEdits()
	if err != nil {
		return // the save that follows fails with this error
	}
	edit := edits.Policies[id]
	if task {
		edit = edits.Tasks[id]
	}
	if edit == nil {
		return
	}
	var kept []string
	for _, change := range []struct {
		ids    []string
		linked bool
		state  string
	}{{edit.Added, true, "linked"}, {edit.Removed, false, "unlinked"}} {
		for _, controlID := range change.ids {
			control := domain.Control{ID: controlID}
			if stored, err := s.storage.GetControl(controlID); err == nil && stored != nil {
				control = *stored
			}
			answered := slices.ContainsFunc(sent, func(v string) bool { return storage.ControlMatches(control, v) })
			if answered != change.linked {
				kept = append(kept, refOrID(control.ReferenceID, control.ID)+" stays "+change.state)
			}
		}
	}
	if len(kept) > 0 {
		s.keptEdits = append(s.keptEdits, fmt.Sprintf("%s: kept your local link edit: %s (Tugboat's answer differs)", name, strings.Join(kept, ", ")))
	}
}

func refOrID(ref, id string) string {
	if strings.TrimSpace(ref) != "" {
		return ref
	}
	return id
}
