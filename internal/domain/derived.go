// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"time"
)

// A derivation is a field that grctool works out itself when no provider sends
// it. SyncMetadata.Derived marks each value that came about this way with a
// hash of it, and only a value that still has its mark follows its source.
// Every other value was sent by a provider or written by somebody, and stays.
type derivation[T any] struct {
	field string          // its JSON name
	at    func(*T) any    // where it is: *string or **time.Time
	work  func(record *T) // works it out from the rest of the record
	// source names an answered entry that the value comes from. The value is
	// then worked out only from an answer that carries it, also in place of a
	// value sent empty: what is stored may be old, or never have had the text.
	source string
}

// VersionText is in Answered when a provider sent the text of a policy's
// current version, and not only facts about the version.
const VersionText = "text of current_version"

var policyDerivations = []derivation[Policy]{
	{field: "description", at: func(p *Policy) any { return &p.Description }, work: func(p *Policy) { p.Description = p.Summary }},
	{field: "content", at: func(p *Policy) any { return &p.Content }, source: VersionText, work: func(p *Policy) {
		if p.CurrentVersion != nil {
			p.Content = p.CurrentVersion.Content
		}
	}},
}

// The complexity depends on the category, which comes first.
var taskDerivations = []derivation[EvidenceTask]{
	{field: "status", at: func(t *EvidenceTask) any { return &t.Status }, work: func(t *EvidenceTask) { t.AssignStatus() }},
	{field: "next_due", at: func(t *EvidenceTask) any { return &t.NextDue }, work: func(t *EvidenceTask) { t.NextDue = NextDue(t.LastCollected, t.CollectionInterval) }},
	{field: "priority", at: func(t *EvidenceTask) any { return &t.Priority }, work: func(t *EvidenceTask) { t.AssignPriority() }},
	{field: "framework", at: func(t *EvidenceTask) any { return &t.Framework }, work: func(t *EvidenceTask) { t.AssignFramework() }},
	{field: "category", at: func(t *EvidenceTask) any { return &t.Category }, work: func(t *EvidenceTask) { t.AssignCategory() }},
	{field: "complexity_level", at: func(t *EvidenceTask) any { return &t.ComplexityLevel }, work: func(t *EvidenceTask) { t.AssignComplexityLevel() }},
	{field: "collection_type", at: func(t *EvidenceTask) any { return &t.CollectionType }, work: func(t *EvidenceTask) { t.AssignCollectionType() }},
}

// DropDerived empties the fields of a fetched record that its conversion
// filled in and that the answer did not carry. Derive works them out for the
// record as a whole. It does nothing for a provider that does not tell which
// fields it sent.
func DropDerived(fetched any) {
	switch r := fetched.(type) {
	case *Policy:
		dropDerived(r, policyDerivations, r.Answered)
	case *EvidenceTask:
		dropDerived(r, taskDerivations, r.Answered)
	}
}

// Derive works out the fields of a record that are empty or that grctool worked
// out before, and marks them. The answered fields are those that a provider
// sent just now.
func Derive(record any, answered map[string]bool) {
	if answered == nil {
		return
	}
	switch r := record.(type) {
	case *Policy:
		derive(r, &r.SyncMetadata, policyDerivations, answered)
	case *EvidenceTask:
		derive(r, &r.SyncMetadata, taskDerivations, answered)
	}
}

// ForgetDerived removes from a record the marks of the fields that the fetched
// one carried: those values are given now.
func ForgetDerived(record, fetched any) {
	switch r := record.(type) {
	case *Policy:
		if f, ok := fetched.(*Policy); ok && f != nil && r != nil {
			forgetDerived(r.SyncMetadata, f, policyDerivations, f.Answered)
		}
	case *EvidenceTask:
		if f, ok := fetched.(*EvidenceTask); ok && f != nil && r != nil {
			forgetDerived(r.SyncMetadata, f, taskDerivations, f.Answered)
		}
	}
}

// SetByHand removes the mark of a field whose value somebody chose.
func (s *SyncMetadata) SetByHand(field string) {
	if s != nil {
		s.unmark(field)
	}
}

func (s *SyncMetadata) unmark(field string) {
	delete(s.Derived, field)
	if len(s.Derived) == 0 {
		s.Derived = nil
	}
}

func dropDerived[T any](record *T, rules []derivation[T], answered map[string]bool) {
	if answered == nil {
		return
	}
	for _, rule := range rules {
		if !answered[rule.field] {
			clearField(rule.at(record))
		}
	}
}

func derive[T any](record *T, meta **SyncMetadata, rules []derivation[T], answered map[string]bool) {
	for _, rule := range rules {
		if *meta == nil {
			*meta = &SyncMetadata{}
		}
		at := rule.at(record)
		now := markOf(at)
		if rule.source != "" && !answered[rule.source] {
			if answered[rule.field] {
				(*meta).unmark(rule.field)
			}
			continue
		}
		given := answered[rule.field] && (now != "" || rule.source == "")
		if given || now != "" && now != (*meta).Derived[rule.field] {
			(*meta).unmark(rule.field)
			continue
		}
		clearField(at)
		rule.work(record)
		if now = markOf(at); now == "" {
			(*meta).unmark(rule.field)
			continue
		}
		if (*meta).Derived == nil {
			(*meta).Derived = map[string]string{}
		}
		(*meta).Derived[rule.field] = now
	}
}

func forgetDerived[T any](meta *SyncMetadata, fetched *T, rules []derivation[T], answered map[string]bool) {
	if meta == nil {
		return
	}
	for _, rule := range rules {
		if answered[rule.field] || answered == nil && markOf(rule.at(fetched)) != "" {
			meta.unmark(rule.field)
		}
	}
}

// markOf is the mark of the value at this place, or "" when it is empty.
func markOf(at any) string {
	switch v := at.(type) {
	case *string:
		if *v == "" {
			return ""
		}
	case **time.Time:
		if *v == nil || (*v).IsZero() {
			return ""
		}
		utc := (*v).UTC()
		at = &utc
	}
	body, err := json.Marshal(at)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(body))[:12]
}

func clearField(at any) {
	switch v := at.(type) {
	case *string:
		*v = ""
	case **time.Time:
		*v = nil
	}
}
