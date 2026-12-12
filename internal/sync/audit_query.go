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

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// AuditFilter narrows an audit trail query. Zero-valued fields do not filter,
// so the zero AuditFilter matches every entry.
type AuditFilter struct {
	RunID         string    // exact run ID
	Provider      string    // exact provider name
	Operation     string    // "pull", "push", "conflict_resolved", "conflict_manual", "error"
	Direction     string    // "inbound", "outbound", "bidirectional", "none"
	EntityType    string    // "policy", "control", "evidence_task"
	EntityID      string    // exact entity ID (e.g., a policy ID)
	Actor         string    // exact actor
	Since         time.Time // inclusive lower bound on entry timestamp
	Until         time.Time // inclusive upper bound on entry timestamp
	ConflictsOnly bool      // only conflict operations (resolved or manual)
	ErrorsOnly    bool      // only failed operations
}

// AuditRecord is one audit entry together with the run it belongs to.
type AuditRecord struct {
	RunID string `json:"run_id" yaml:"run_id"`
	AuditEntry
}

// AuditRunSummary describes a persisted sync run without its entries.
type AuditRunSummary struct {
	RunID     string       `json:"run_id" yaml:"run_id"`
	StartTime time.Time    `json:"start_time" yaml:"start_time"`
	EndTime   time.Time    `json:"end_time" yaml:"end_time"`
	Actor     string       `json:"actor" yaml:"actor"`
	Providers []string     `json:"providers" yaml:"providers"`
	Summary   AuditSummary `json:"summary" yaml:"summary"`
}

// Matches reports whether an entry satisfies every populated filter field.
func (f AuditFilter) Matches(runID string, e AuditEntry) bool {
	if f.RunID != "" && !strings.EqualFold(f.RunID, runID) {
		return false
	}
	if f.Provider != "" && !strings.EqualFold(f.Provider, e.Provider) {
		return false
	}
	if f.Operation != "" && !strings.EqualFold(f.Operation, e.Operation) {
		return false
	}
	if f.Direction != "" && !strings.EqualFold(f.Direction, directionOf(e)) {
		return false
	}
	if f.EntityType != "" && !strings.EqualFold(f.EntityType, e.EntityType) {
		return false
	}
	if f.EntityID != "" && !strings.EqualFold(f.EntityID, e.EntityID) && !strings.EqualFold(f.EntityID, e.ExternalID) {
		return false
	}
	if f.Actor != "" && !strings.EqualFold(f.Actor, e.Actor) && !strings.EqualFold(f.Actor, e.Operator) {
		return false
	}
	if !f.Since.IsZero() && e.Timestamp.Before(f.Since) {
		return false
	}
	if !f.Until.IsZero() && e.Timestamp.After(f.Until) {
		return false
	}
	if f.ConflictsOnly && e.Operation != "conflict_resolved" && e.Operation != "conflict_manual" {
		return false
	}
	if f.ErrorsOnly && e.Operation != "error" {
		return false
	}
	return true
}

// directionOf returns an entry's recorded direction, deriving it from the
// operation for logs written before Direction was persisted.
func directionOf(e AuditEntry) string {
	if e.Direction != "" {
		return e.Direction
	}
	return DirectionForOperation(e.Operation)
}

// runIDFromFilename extracts the run ID from an audit log filename.
func runIDFromFilename(name string) string {
	trimmed := strings.TrimSuffix(strings.TrimPrefix(name, "sync-"), ".yaml")
	return trimmed
}

// RunIDs returns the run IDs of all persisted audit logs, newest first.
func (a *AuditTrail) RunIDs() ([]string, error) {
	names, err := a.List()
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(names))
	for _, n := range names {
		ids = append(ids, runIDFromFilename(n))
	}
	return ids, nil
}

// LoadAll reads every persisted audit log, newest run first. A log that cannot
// be parsed is skipped rather than failing the whole query: a single corrupt
// file must not hide the rest of the trail from an auditor.
func (a *AuditTrail) LoadAll() ([]*AuditLog, error) {
	ids, err := a.RunIDs()
	if err != nil {
		return nil, err
	}

	logs := make([]*AuditLog, 0, len(ids))
	for _, id := range ids {
		l, loadErr := a.Load(id)
		if loadErr != nil {
			a.warn("skipping unreadable audit log: " + loadErr.Error())
			continue
		}
		if l.RunID == "" {
			l.RunID = id
		}
		logs = append(logs, l)
	}
	return logs, nil
}

// Runs returns a summary of every persisted sync run, newest first.
func (a *AuditTrail) Runs(f AuditFilter) ([]AuditRunSummary, error) {
	logs, err := a.LoadAll()
	if err != nil {
		return nil, err
	}

	summaries := make([]AuditRunSummary, 0, len(logs))
	for _, l := range logs {
		if !runMatches(f, l) {
			continue
		}
		summaries = append(summaries, AuditRunSummary{
			RunID:     l.RunID,
			StartTime: l.StartTime,
			EndTime:   l.EndTime,
			Actor:     l.Actor,
			Providers: l.Providers,
			Summary:   l.Summary,
		})
	}
	return summaries, nil
}

// runMatches applies the run-level parts of a filter (run ID, actor, provider,
// time window) to a whole log, so runs with no matching entries are dropped
// before their entries are scanned.
func runMatches(f AuditFilter, l *AuditLog) bool {
	if f.RunID != "" && !strings.EqualFold(f.RunID, l.RunID) {
		return false
	}
	if f.Actor != "" && !strings.EqualFold(f.Actor, l.Actor) && !strings.EqualFold(f.Actor, l.Operator) {
		return false
	}
	if f.Provider != "" {
		found := false
		for _, p := range l.Providers {
			if strings.EqualFold(p, f.Provider) {
				found = true
				break
			}
		}
		// A run may carry entries for a provider it did not declare; fall back
		// to scanning entries rather than dropping the run outright.
		if !found {
			for _, e := range l.Entries {
				if strings.EqualFold(e.Provider, f.Provider) {
					found = true
					break
				}
			}
		}
		if !found {
			return false
		}
	}
	if !f.Since.IsZero() && !l.EndTime.IsZero() && l.EndTime.Before(f.Since) {
		return false
	}
	if !f.Until.IsZero() && !l.StartTime.IsZero() && l.StartTime.After(f.Until) {
		return false
	}
	return true
}

// Query returns audit entries matching the filter, newest first. A limit of
// zero or less returns every match.
func (a *AuditTrail) Query(f AuditFilter, limit int) ([]AuditRecord, error) {
	logs, err := a.LoadAll()
	if err != nil {
		return nil, err
	}

	var records []AuditRecord
	for _, l := range logs {
		if !runMatches(f, l) {
			continue
		}
		for _, e := range l.Entries {
			if !f.Matches(l.RunID, e) {
				continue
			}
			records = append(records, AuditRecord{RunID: l.RunID, AuditEntry: e})
		}
	}

	sort.SliceStable(records, func(i, j int) bool {
		return records[i].Timestamp.After(records[j].Timestamp)
	})

	if limit > 0 && len(records) > limit {
		records = records[:limit]
	}
	return records, nil
}

// SummarizeRecords counts records by operation, giving a query result the same
// shape of summary a single run carries.
func SummarizeRecords(records []AuditRecord) AuditSummary {
	var s AuditSummary
	for _, r := range records {
		s.TotalOperations++
		switch r.Operation {
		case "pull":
			s.Pulls++
		case "push":
			s.Pushes++
		case "conflict_resolved":
			s.ConflictsResolved++
		case "conflict_manual":
			s.ConflictsManual++
		case "error":
			s.Errors++
		}
	}
	return s
}

// ParseAuditTime parses a `--since`/`--until` value. It accepts a date
// (YYYY-MM-DD), an RFC3339 timestamp, or a relative Go duration such as "72h"
// interpreted as "that long before now".
func ParseAuditTime(value string, now time.Time) (time.Time, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, nil
	}

	if d, err := time.ParseDuration(value); err == nil {
		if d < 0 {
			d = -d
		}
		return now.Add(-d), nil
	}

	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, value); err == nil {
			return t, nil
		}
	}

	return time.Time{}, fmt.Errorf("invalid time %q (want YYYY-MM-DD, RFC3339, or a duration such as 72h)", value)
}
