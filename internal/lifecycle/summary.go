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
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var nativeTaskRef = regexp.MustCompile(`^ET[-\s]?(\d+)$`)

// CanonicalTaskKey makes task identifiers comparable. Native references in any
// padding or case ("ET-0001", "ET1", "et 1") become "ET-1". Any other
// identifier, such as a numeric ID, is trimmed and lowercased.
func CanonicalTaskKey(s string) string {
	s = strings.TrimSpace(s)
	if m := nativeTaskRef.FindStringSubmatch(strings.ToUpper(s)); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil {
			return "ET-" + strconv.Itoa(n)
		}
	}
	return strings.ToLower(s)
}

// NoFamily is the family shown for entities with no control family: policies,
// and evidence tasks that link to no control.
const NoFamily = "(none)"

// Entity is one policy, control, or evidence task as the lifecycle summary
// sees it. It carries only what filtering and completion need.
type Entity struct {
	Type       EntityType
	Ref        string
	Name       string
	State      State
	Frameworks []string
	// Families are the control families the entity belongs to. A control has
	// one. An evidence task has one per distinct family among its controls.
	Families []string
	// TaskKeys are the identifiers (reference and ID) of the evidence tasks an
	// audit period can name for this entity. A task lists its own; a control or
	// policy lists the tasks linked to it.
	TaskKeys []string
	// AcceptedBefore is set for an evidence task that was accepted and has
	// since been moved to the next period (accepted -> scheduled) or is being
	// collected again. It still counts as complete: accepting evidence is not
	// undone by scheduling the next period. A later rejection clears it.
	AcceptedBefore bool
}

// Complete reports whether the entity counts as complete.
func (e Entity) Complete() bool {
	if e.Type == EntityEvidenceTask && e.AcceptedBefore {
		return true
	}
	return IsComplete(e.Type, e.State)
}

// completeStates is the state at which each entity type counts as complete.
//
//	policy        published  (approved and in effect)
//	control       effective  (tested and operating)
//	evidence task accepted   (the auditor accepted the evidence)
var completeStates = map[EntityType]State{
	EntityPolicy:       PolicyPublished,
	EntityControl:      ControlEffective,
	EntityEvidenceTask: EvidenceAccepted,
}

// retiredStates take an entity out of scope. A retired policy or deprecated
// control no longer needs to reach its complete state, so it is left out of
// the completion denominator and reported as excluded.
var retiredStates = map[EntityType]State{
	EntityPolicy:  PolicyRetired,
	EntityControl: ControlDeprecated,
}

// CompleteState returns the state that counts as complete for the entity type.
func CompleteState(t EntityType) (State, bool) {
	s, ok := completeStates[t]
	return s, ok
}

// IsComplete reports whether an entity in state s counts as complete.
func IsComplete(t EntityType, s State) bool {
	want, ok := completeStates[t]
	return ok && s == want
}

// IsExcluded reports whether an entity in state s is out of scope for completion.
func IsExcluded(t EntityType, s State) bool {
	r, ok := retiredStates[t]
	return ok && s == r
}

// Filter narrows entities. Zero fields match everything.
type Filter struct {
	// Types limits the entity types. Empty means all.
	Types []EntityType
	// Framework matches an entity's framework, ignoring case.
	Framework string
	// State matches an entity's lifecycle state exactly, ignoring case.
	State string
	// Period, when set, keeps entities in the period's scope. If the period
	// names tasks, scope is those tasks plus the controls and policies linked
	// to them. Otherwise, if it has a framework, scope is that framework.
	// Otherwise everything is in scope.
	Period *AuditPeriod
}

// Match reports whether e passes the filter.
func (f Filter) Match(e Entity) bool {
	if len(f.Types) > 0 {
		found := false
		for _, t := range f.Types {
			if t == e.Type {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if f.Framework != "" && !hasFold(e.Frameworks, f.Framework) {
		return false
	}
	if f.State != "" && !strings.EqualFold(string(e.State), f.State) {
		return false
	}
	if f.Period != nil && !inPeriodScope(f.Period, e) {
		return false
	}
	return true
}

// Apply returns the entities that pass the filter, in their original order.
func (f Filter) Apply(entities []Entity) []Entity {
	out := make([]Entity, 0, len(entities))
	for _, e := range entities {
		if f.Match(e) {
			out = append(out, e)
		}
	}
	return out
}

func inPeriodScope(p *AuditPeriod, e Entity) bool {
	if len(p.Tasks) > 0 {
		for _, key := range e.TaskKeys {
			for _, t := range p.Tasks {
				if CanonicalTaskKey(key) == CanonicalTaskKey(t) {
					return true
				}
			}
		}
		return false
	}
	if p.Framework != "" {
		return hasFold(e.Frameworks, p.Framework)
	}
	return true
}

func hasFold(list []string, want string) bool {
	for _, v := range list {
		if strings.EqualFold(strings.TrimSpace(v), strings.TrimSpace(want)) {
			return true
		}
	}
	return false
}

// Completion counts complete entities against those in scope.
type Completion struct {
	Complete int `json:"complete"`
	Total    int `json:"total"`
	// Excluded entities are retired or deprecated and not in Total.
	Excluded int `json:"excluded"`
	// Percent is Complete/Total*100, rounded to one decimal. It is 0 when
	// Total is 0; check Total to tell "none complete" from "nothing to count".
	Percent float64 `json:"percent"`
}

func (c *Completion) add(complete, excluded bool) {
	switch {
	case excluded:
		c.Excluded++
	default:
		c.Total++
		if complete {
			c.Complete++
		}
	}
}

func (c *Completion) finish() {
	if c.Total > 0 {
		c.Percent = math.Round(float64(c.Complete)/float64(c.Total)*1000) / 10
	}
}

// FamilyCompletion is the completion of one control family.
type FamilyCompletion struct {
	Family string `json:"family"`
	Completion
}

// Summary is the completion of a set of entities, overall and per family.
type Summary struct {
	Overall  Completion                `json:"overall"`
	ByType   map[EntityType]Completion `json:"by_type"`
	Families []FamilyCompletion        `json:"families"`
}

// Summarize computes completion percentages. Each entity counts once in
// Overall and ByType. An entity with several families counts once in each of
// them. Families are sorted by name, with NoFamily last.
func Summarize(entities []Entity) Summary {
	s := Summary{ByType: map[EntityType]Completion{}}
	fam := map[string]*Completion{}

	for _, e := range entities {
		complete := e.Complete()
		excluded := IsExcluded(e.Type, e.State)
		s.Overall.add(complete, excluded)
		bt := s.ByType[e.Type]
		bt.add(complete, excluded)
		s.ByType[e.Type] = bt

		families := e.Families
		if len(families) == 0 {
			families = []string{NoFamily}
		}
		for _, f := range families {
			c := fam[f]
			if c == nil {
				c = &Completion{}
				fam[f] = c
			}
			c.add(complete, excluded)
		}
	}

	s.Overall.finish()
	for t, c := range s.ByType {
		c.finish()
		s.ByType[t] = c
	}
	names := make([]string, 0, len(fam))
	for f := range fam {
		names = append(names, f)
	}
	sort.Slice(names, func(i, j int) bool {
		if (names[i] == NoFamily) != (names[j] == NoFamily) {
			return names[j] == NoFamily
		}
		return names[i] < names[j]
	})
	s.Families = make([]FamilyCompletion, 0, len(names))
	for _, n := range names {
		c := *fam[n]
		c.finish()
		s.Families = append(s.Families, FamilyCompletion{Family: n, Completion: c})
	}
	return s
}

// ControlFamily returns the family of a control reference: its leading letters,
// uppercased, so "CC-01.1" and "CC6.1" are both "CC". A reference with no
// leading letters has no family.
func ControlFamily(ref string) string {
	ref = strings.TrimSpace(ref)
	end := 0
	for end < len(ref) {
		c := ref[end]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') {
			end++
			continue
		}
		break
	}
	if end == 0 {
		return NoFamily
	}
	return strings.ToUpper(ref[:end])
}

// ValidateState reports an error when state is not a state of any of the given
// entity types. An empty state is valid. The error lists the valid states.
func ValidateState(state string, types []EntityType, machine func(EntityType) *StateMachine) error {
	if state == "" {
		return nil
	}
	var valid []string
	seen := map[string]bool{}
	for _, t := range types {
		sm := machine(t)
		if sm == nil {
			continue
		}
		for _, s := range sm.States {
			if strings.EqualFold(string(s), state) {
				return nil
			}
			if !seen[string(s)] {
				seen[string(s)] = true
				valid = append(valid, string(s))
			}
		}
	}
	sort.Strings(valid)
	return fmt.Errorf("unknown state %q (valid states: %s)", state, strings.Join(valid, ", "))
}
