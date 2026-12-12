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

package sync

import "time"

// ProviderAuditEntry is the provider-neutral form of an entry from a
// provider's own in-cycle audit log. Providers (AccountableHQ, Google Drive)
// record operations the orchestrator cannot see from the outside — the remote
// identifier a policy was created under, which side won a conflict the
// provider resolved itself, the error text behind a failed push. Harvesting
// them into the run's audit log is what makes the persisted trail complete.
type ProviderAuditEntry struct {
	Timestamp  time.Time
	Provider   string
	Direction  string // "inbound", "outbound", "bidirectional"
	EntityType string // "policy", "control", "evidence_task"; defaults to "policy"
	EntityID   string // local (GRCTool) identifier
	ExternalID string // provider-side identifier
	Action     string // "imported", "exported", "conflict_detected", "conflict_resolved", "unchanged", "error"
	Resolution string
	Winner     string // "local", "remote", or ""
	Error      string
	Details    string
}

// ProviderAuditSource is implemented by SyncProviders that keep an in-cycle
// audit log. The orchestrator clears the log before a cycle and harvests it
// afterwards, so entries survive process exit in the persisted audit trail.
type ProviderAuditSource interface {
	// ProviderAuditEntries returns the entries recorded in the current cycle.
	ProviderAuditEntries() []ProviderAuditEntry
	// ClearAuditLog resets the in-cycle log.
	ClearAuditLog()
}

// operation maps a provider action onto the audit trail's operation vocabulary.
func (e ProviderAuditEntry) operation() string {
	if e.Error != "" {
		return "error"
	}
	switch e.Action {
	case "imported":
		return "pull"
	case "exported":
		return "push"
	case "conflict_resolved":
		return "conflict_resolved"
	case "conflict_detected":
		return "conflict_manual"
	case "error":
		return "error"
	default:
		return e.Action
	}
}

// toAuditEntry converts a provider entry into a trail entry.
func (e ProviderAuditEntry) toAuditEntry(actor string) AuditEntry {
	op := e.operation()

	direction := e.Direction
	if direction == "" || direction == "unknown" {
		direction = DirectionForOperation(op)
	}

	entityType := e.EntityType
	if entityType == "" {
		entityType = "policy"
	}

	details := e.Error
	if details == "" {
		details = e.Details
	}
	if details == "" && e.Winner != "" {
		details = "winner=" + e.Winner
	}

	ts := e.Timestamp
	if ts.IsZero() {
		ts = time.Now()
	}

	return AuditEntry{
		Timestamp:  ts,
		Provider:   e.Provider,
		Operation:  op,
		Direction:  direction,
		EntityType: entityType,
		EntityID:   e.EntityID,
		ExternalID: e.ExternalID,
		Resolution: e.Resolution,
		Actor:      actor,
		Details:    details,
	}
}

// RecordProviderEntries appends a provider's in-cycle audit entries to the run
// log. The provider name is filled in for entries that did not set one.
func (l *AuditLog) RecordProviderEntries(provider string, entries []ProviderAuditEntry) {
	for _, e := range entries {
		if e.Provider == "" {
			e.Provider = provider
		}
		l.Entries = append(l.Entries, e.toAuditEntry(l.Actor))
	}
}
