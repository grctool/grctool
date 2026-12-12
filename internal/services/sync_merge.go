// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package services

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/storage"
)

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
	for name, value := range incoming {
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
