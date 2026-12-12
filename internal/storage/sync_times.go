// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"maps"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/domain"
)

// A record that a sync found unchanged is not written, so the time in it is
// that of its last change. When each record was last seen is kept for a whole
// collection, with the linked records that the sync did not see.
type seenRecords struct {
	LastSync time.Time            `json:"last_sync"`
	Type     string               `json:"type"`
	NotSeen  map[string]time.Time `json:"not_seen,omitempty"` // by local ID, when each was last seen
}

func seenKey(provider, kind string) string { return provider + "_" + kind }

// NoteSeen records that a sync at this time read every "policy", "control" or
// "evidence_task" record the provider listed, and stored those with these local
// IDs.
func (us *Storage) NoteSeen(provider, kind string, stored map[string]bool, at time.Time) error {
	links, err := us.recordLinks(kind)
	if err != nil {
		return err
	}
	times := us.SyncTimes()
	note := seenRecords{LastSync: at, Type: seenKey(provider, kind), NotSeen: map[string]time.Time{}}
	for _, link := range links {
		if strings.TrimSpace(link.external[provider]) == "" || stored[link.id] {
			continue
		}
		note.NotSeen[link.id] = times.Of(kind, link.id, link.external, link.meta)[provider]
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

func (us *Storage) recordLinks(kind string) ([]recordLink, error) {
	collection := map[string]string{"policy": us.policiesPath(), "control": us.controlsPath(), "evidence_task": us.evidenceTasksPath()}[kind]
	var links []recordLink
	if index := us.held[collection]; index != nil {
		for _, link := range index.links {
			links = append(links, link)
		}
		return links, nil
	}
	records, _, _, err := us.RecordFiles(kind)
	for _, record := range records {
		links = append(links, linkOf(record))
	}
	return links, err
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
		if _, synced := out[provider]; synced && strings.TrimSpace(external[provider]) != "" && at.After(out[provider]) {
			out[provider] = at
		}
	}
	if note, ok := t.seen[seenKey(tugboatProvider, kind)]; ok {
		at := note.LastSync
		if seen, missing := note.NotSeen[id]; missing {
			at = seen
		}
		later(tugboatProvider, at)
	}
	if meta != nil && meta.RemotePresence["accountablehq"] == "" && meta.ConflictStates["accountablehq"] == "" {
		later("accountablehq", t.accountableHQ)
	}
	return out
}
