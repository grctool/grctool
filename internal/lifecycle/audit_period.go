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

package lifecycle

import (
	"fmt"
	"time"
)

// EntityAuditPeriod identifies the audit-period lifecycle. An audit period is
// the top-level container that groups evidence collection into a coherent
// review cycle (e.g., "SOC2-2026", "Q1-2026") and defines the observation
// window whose boundaries drive collection cadence.
const EntityAuditPeriod EntityType = "audit_period"

// Audit period lifecycle states (FEAT-003 "Audit Lifecycle").
const (
	AuditPlanning           State = "planning"
	AuditFieldwork          State = "fieldwork"
	AuditEvidenceCollection State = "evidence_collection"
	AuditReview             State = "review"
	AuditReport             State = "report"
	AuditRemediation        State = "remediation"
	AuditClose              State = "close"
)

// NewAuditPeriodStateMachine returns the audit period lifecycle state machine.
func NewAuditPeriodStateMachine() *StateMachine {
	return &StateMachine{
		EntityType: EntityAuditPeriod,
		States: []State{
			AuditPlanning,
			AuditFieldwork,
			AuditEvidenceCollection,
			AuditReview,
			AuditReport,
			AuditRemediation,
			AuditClose,
		},
		Transitions: []Transition{
			{From: AuditPlanning, To: AuditFieldwork},
			{From: AuditFieldwork, To: AuditEvidenceCollection},
			{From: AuditEvidenceCollection, To: AuditReview},
			{From: AuditReview, To: AuditReport},
			{From: AuditReview, To: AuditEvidenceCollection},
			{From: AuditReport, To: AuditRemediation},
			{From: AuditReport, To: AuditClose},
			{From: AuditRemediation, To: AuditClose},
		},
		Initial:  AuditPlanning,
		Terminal: []State{AuditClose},
	}
}

// collectionStates are the audit period states during which scheduled evidence
// collection is active. Outside these states the period's schedules are dormant:
// Planning has not opened the window yet, and Review onward means the
// organization has stopped gathering for this cycle.
var collectionStates = map[State]bool{
	AuditFieldwork:          true,
	AuditEvidenceCollection: true,
}

// IsCollectionState reports whether scheduled evidence collection runs while an
// audit period is in the given state.
func IsCollectionState(s State) bool {
	return collectionStates[s]
}

// TransitionRecord is a single audit-period state change, retained so the
// lifecycle timeline can be reconstructed from persisted state.
type TransitionRecord struct {
	From   State     `json:"from" yaml:"from"`
	To     State     `json:"to" yaml:"to"`
	At     time.Time `json:"at" yaml:"at"`
	Reason string    `json:"reason,omitempty" yaml:"reason,omitempty"`
}

// AuditPeriod is an observation window (e.g., a SOC 2 Type II period) together
// with its lifecycle state and the evidence tasks in scope for the period.
type AuditPeriod struct {
	Name      string             `json:"name" yaml:"name"`
	Framework string             `json:"framework,omitempty" yaml:"framework,omitempty"`
	Start     time.Time          `json:"start" yaml:"start"`
	End       time.Time          `json:"end" yaml:"end"`
	State     State              `json:"state" yaml:"state"`
	Tasks     []string           `json:"tasks,omitempty" yaml:"tasks,omitempty"`
	History   []TransitionRecord `json:"history,omitempty" yaml:"history,omitempty"`
	UpdatedAt time.Time          `json:"updated_at" yaml:"updated_at"`
}

// NewAuditPeriod creates an audit period in the initial (planning) state.
func NewAuditPeriod(name string, start, end time.Time) *AuditPeriod {
	return &AuditPeriod{
		Name:  name,
		Start: start,
		End:   end,
		State: NewAuditPeriodStateMachine().Initial,
	}
}

// Validate checks that the period is well formed: it must be named, must have a
// window whose end is after its start, and must carry a state defined by the
// audit period state machine.
func (p *AuditPeriod) Validate() error {
	if p == nil {
		return fmt.Errorf("audit period is nil")
	}
	if p.Name == "" {
		return fmt.Errorf("audit period name is required")
	}
	if p.Start.IsZero() {
		return fmt.Errorf("audit period %q: start is required", p.Name)
	}
	if p.End.IsZero() {
		return fmt.Errorf("audit period %q: end is required", p.Name)
	}
	if !p.End.After(p.Start) {
		return fmt.Errorf("audit period %q: end %s must be after start %s",
			p.Name, p.End.Format(time.RFC3339), p.Start.Format(time.RFC3339))
	}
	sm := NewAuditPeriodStateMachine()
	if !sm.IsValidState(p.State) {
		return fmt.Errorf("audit period %q: unknown state %q", p.Name, p.State)
	}
	return nil
}

// Contains reports whether t falls inside the period window. The window is
// inclusive of its start and end boundaries.
func (p *AuditPeriod) Contains(t time.Time) bool {
	if p == nil {
		return false
	}
	return !t.Before(p.Start) && !t.After(p.End)
}

// IsCollecting reports whether the period is accepting scheduled collection at
// time t: the period must be in a collection state AND t must fall inside the
// period boundaries.
func (p *AuditPeriod) IsCollecting(t time.Time) bool {
	if p == nil {
		return false
	}
	return IsCollectionState(p.State) && p.Contains(t)
}

// DaysRemaining returns whole days between t and the period end. The result is
// negative once the period has closed.
func (p *AuditPeriod) DaysRemaining(t time.Time) int {
	if p == nil {
		return 0
	}
	return int(p.End.Sub(t).Hours() / 24)
}

// Transition moves the period to the target state, validating the change
// against the audit period state machine and recording it in History.
func (p *AuditPeriod) Transition(to State, at time.Time, reason string) error {
	if p == nil {
		return fmt.Errorf("audit period is nil")
	}
	sm := NewAuditPeriodStateMachine()

	if !sm.IsValidState(to) {
		return fmt.Errorf("audit period %q: unknown target state %q", p.Name, to)
	}
	if !sm.IsValidState(p.State) {
		return fmt.Errorf("audit period %q: unknown current state %q", p.Name, p.State)
	}
	if sm.IsTerminal(p.State) {
		return fmt.Errorf("audit period %q: state %q is terminal, cannot transition to %q",
			p.Name, p.State, to)
	}
	if !sm.CanTransition(p.State, to) {
		return fmt.Errorf("audit period %q: invalid transition %s -> %s (valid: %v)",
			p.Name, p.State, to, sm.ValidTransitionsFrom(p.State))
	}

	p.History = append(p.History, TransitionRecord{
		From:   p.State,
		To:     to,
		At:     at,
		Reason: reason,
	})
	p.State = to
	p.UpdatedAt = at
	return nil
}
