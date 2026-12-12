// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"maps"
	"slices"
	"time"

	"github.com/grctool/grctool/internal/domain"
)

// A record that a sync found unchanged is not written, so the time in it is
// that of its last change. When each record was last seen is kept for a whole
// collection: the local IDs of those that the last sync saw, and the time of
// each that only an earlier one saw. A record that is in neither, such as one
// whose file could not be read, was not seen as far as is known.
type seenRecords struct {
	LastSync time.Time            `json:"last_sync"`
	Type     string               `json:"type"`
	Seen     []string             `json:"seen"`
	NotSeen  map[string]time.Time `json:"not_seen,omitempty"`
}

// of returns when the record was last seen, or the zero time.
func (n seenRecords) of(id string) time.Time {
	if slices.Contains(n.Seen, id) {
		return n.LastSync
	}
	return n.NotSeen[id]
}

func seenKey(provider, kind string) string { return provider + "_" + kind }

// NoteSeen records that a sync at this time read every "policy", "control" or
// "evidence_task" record the provider listed, and stored those with these local
// IDs.
func (us *Storage) NoteSeen(provider, kind string, stored map[string]bool, at time.Time) error {
	links, unreadable, err := us.recordLinks(kind)
	if err != nil {
		return err
	}
	times := us.SyncTimes()
	before := times.seen[seenKey(provider, kind)]
	note := seenRecords{LastSync: at, Type: seenKey(provider, kind), Seen: slices.Sorted(maps.Keys(stored)), NotSeen: map[string]time.Time{}}
	if unreadable {
		// Any of the earlier ones may be in a file that did not load.
		maps.Copy(note.NotSeen, before.NotSeen)
		for _, id := range before.Seen {
			note.NotSeen[id] = before.LastSync
		}
	}
	for _, link := range links {
		if domain.ExternalID(link.external, provider) != "" {
			if at := times.Of(kind, link.id, link.external, link.meta)[provider]; !at.IsZero() {
				note.NotSeen[link.id] = at
			}
		}
	}
	for id := range stored {
		delete(note.NotSeen, id)
	}
	return us.fileStorage.Save("sync_times", note.Type, note)
}

// recordLink is what a record says about its providers.
type recordLink struct {
	id       string
	external map[string]string
	meta     *domain.SyncMetadata
}

func linkOf(record any) recordLink {
	id, _, external, meta := identityOf(record)
	return recordLink{id: id, external: external, meta: meta}
}

func (us *Storage) recordLinks(kind string) (links []recordLink, unreadable bool, err error) {
	collection := map[string]string{"policy": us.policiesPath(), "control": us.controlsPath(), "evidence_task": us.evidenceTasksPath()}[kind]
	if index := us.held[collection]; index != nil {
		for _, link := range index.links {
			links = append(links, link)
		}
		return links, len(index.unreadable) > 0, nil
	}
	records, _, files, err := us.RecordFiles(kind)
	for _, record := range records {
		links = append(links, linkOf(record))
	}
	return links, len(files) > 0, err
}

// SyncTimes is what the syncs recorded about when they ran.
type SyncTimes struct {
	seen          map[string]seenRecords
	accountableHQ time.Time
}

// SyncTimes reads it once, for use with many records.
func (us *Storage) SyncTimes() SyncTimes {
	times := SyncTimes{seen: map[string]seenRecords{}}
	for _, kind := range []string{"policy", "control", "evidence_task"} {
		key := seenKey(tugboatProvider, kind)
		var note seenRecords
		if us.fileStorage.Exists("sync_times", key) && us.fileStorage.Load("sync_times", key, &note) == nil {
			times.seen[key] = note
		}
	}
	// This provider's sync reads every linked record. The time is recorded when
	// nothing failed.
	times.accountableHQ, _ = us.GetSyncTime("provider_accountablehq")
	return times
}

// Of returns when each provider's sync last saw a record.
func (t SyncTimes) Of(kind, id string, external map[string]string, meta *domain.SyncMetadata) map[string]time.Time {
	out := map[string]time.Time{}
	if meta != nil {
		maps.Copy(out, meta.LastSyncTime)
	}
	later := func(provider string, at time.Time) {
		if _, synced := out[provider]; synced && domain.ExternalID(external, provider) != "" && at.After(out[provider]) {
			out[provider] = at
		}
	}
	if note, ok := t.seen[seenKey(tugboatProvider, kind)]; ok {
		later(tugboatProvider, note.of(id))
	}
	if meta != nil && meta.RemotePresence["accountablehq"] == "" && meta.ConflictStates["accountablehq"] == "" {
		later("accountablehq", t.accountableHQ)
	}
	return out
}
