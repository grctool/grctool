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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func sampleEntities() []Entity {
	return []Entity{
		{Type: EntityPolicy, Ref: "POL-1", State: PolicyPublished, Frameworks: []string{"SOC2"}, TaskKeys: []string{"ET-1"}},
		{Type: EntityPolicy, Ref: "POL-2", State: PolicyDraft, Frameworks: []string{"ISO27001"}},
		{Type: EntityPolicy, Ref: "POL-3", State: PolicyRetired, Frameworks: []string{"SOC2"}},
		{Type: EntityControl, Ref: "CC-01", State: ControlEffective, Frameworks: []string{"SOC2"}, Families: []string{"CC"}, TaskKeys: []string{"ET-1"}},
		{Type: EntityControl, Ref: "CC-02", State: ControlTested, Frameworks: []string{"SOC2"}, Families: []string{"CC"}, TaskKeys: []string{"ET-2"}},
		{Type: EntityControl, Ref: "AC-01", State: ControlImplemented, Frameworks: []string{"ISO27001"}, Families: []string{"AC"}},
		{Type: EntityControl, Ref: "AC-02", State: ControlDeprecated, Frameworks: []string{"ISO27001"}, Families: []string{"AC"}},
		{Type: EntityEvidenceTask, Ref: "ET-1", State: EvidenceAccepted, Frameworks: []string{"SOC2"}, Families: []string{"CC"}, TaskKeys: []string{"ET-1", "101"}},
		{Type: EntityEvidenceTask, Ref: "ET-2", State: EvidenceSubmitted, Frameworks: []string{"SOC2"}, Families: []string{"CC", "AC"}, TaskKeys: []string{"ET-2"}},
		{Type: EntityEvidenceTask, Ref: "ET-3", State: EvidenceRejected, Frameworks: []string{"ISO27001"}},
	}
}

func refs(es []Entity) []string {
	out := make([]string, len(es))
	for i, e := range es {
		out[i] = e.Ref
	}
	return out
}

// US-004: complete is defined per entity type.
func TestIsComplete(t *testing.T) {
	tests := map[string]struct {
		typ  EntityType
		s    State
		want bool
	}{
		"published policy":     {EntityPolicy, PolicyPublished, true},
		"approved policy":      {EntityPolicy, PolicyApproved, false},
		"effective control":    {EntityControl, ControlEffective, true},
		"tested control":       {EntityControl, ControlTested, false},
		"accepted task":        {EntityEvidenceTask, EvidenceAccepted, true},
		"submitted task":       {EntityEvidenceTask, EvidenceSubmitted, false},
		"rejected task":        {EntityEvidenceTask, EvidenceRejected, false},
		"audit period is none": {EntityAuditPeriod, AuditClose, false},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, IsComplete(tt.typ, tt.s))
		})
	}
	assert.True(t, IsExcluded(EntityPolicy, PolicyRetired))
	assert.True(t, IsExcluded(EntityControl, ControlDeprecated))
	assert.False(t, IsExcluded(EntityEvidenceTask, EvidenceRejected))
}

// US-004: filtering by audit period, framework, and state.
func TestFilter(t *testing.T) {
	taskPeriod := &AuditPeriod{Name: "p", Tasks: []string{"ET-1", "ET-2"}}
	fwPeriod := &AuditPeriod{Name: "p2", Framework: "iso27001"}
	openPeriod := &AuditPeriod{Name: "p3"}

	tests := map[string]struct {
		filter Filter
		want   []string
	}{
		"no filter":              {Filter{}, []string{"POL-1", "POL-2", "POL-3", "CC-01", "CC-02", "AC-01", "AC-02", "ET-1", "ET-2", "ET-3"}},
		"framework ignores case": {Filter{Framework: "soc2"}, []string{"POL-1", "POL-3", "CC-01", "CC-02", "ET-1", "ET-2"}},
		"state across types":     {Filter{State: "Effective"}, []string{"CC-01"}},
		"type":                   {Filter{Types: []EntityType{EntityPolicy}}, []string{"POL-1", "POL-2", "POL-3"}},
		"framework and state":    {Filter{Framework: "SOC2", State: "tested"}, []string{"CC-02"}},
		"period naming tasks":    {Filter{Period: taskPeriod}, []string{"POL-1", "CC-01", "CC-02", "ET-1", "ET-2"}},
		"period by task ID key":  {Filter{Period: &AuditPeriod{Tasks: []string{"101"}}}, []string{"ET-1"}},
		"period with framework":  {Filter{Period: fwPeriod}, []string{"POL-2", "AC-01", "AC-02", "ET-3"}},
		"period with neither":    {Filter{Period: openPeriod, State: "draft"}, []string{"POL-2"}},
		"period and framework":   {Filter{Period: taskPeriod, Framework: "ISO27001"}, []string{}},
		"nothing matches":        {Filter{State: "close"}, []string{}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, refs(tt.filter.Apply(sampleEntities())))
		})
	}
}

// US-004: completion percentages overall and per control family.
func TestSummarize(t *testing.T) {
	s := Summarize(sampleEntities())

	// In scope: POL-1, POL-2, CC-01, CC-02, AC-01, ET-1, ET-2, ET-3 = 8.
	// Excluded: POL-3 (retired), AC-02 (deprecated). Complete: POL-1, CC-01, ET-1.
	assert.Equal(t, Completion{Complete: 3, Total: 8, Excluded: 2, Percent: 37.5}, s.Overall)

	assert.Equal(t, Completion{Complete: 1, Total: 2, Excluded: 1, Percent: 50}, s.ByType[EntityPolicy])
	assert.Equal(t, Completion{Complete: 1, Total: 3, Excluded: 1, Percent: 33.3}, s.ByType[EntityControl])
	assert.Equal(t, Completion{Complete: 1, Total: 3, Percent: 33.3}, s.ByType[EntityEvidenceTask])

	got := map[string]Completion{}
	var order []string
	for _, f := range s.Families {
		got[f.Family] = f.Completion
		order = append(order, f.Family)
	}
	assert.Equal(t, []string{"AC", "CC", NoFamily}, order, "sorted, no-family last")
	assert.Equal(t, Completion{Complete: 0, Total: 2, Excluded: 1, Percent: 0}, got["AC"], "AC-01 and ET-2 in scope; AC-02 excluded")
	assert.Equal(t, Completion{Complete: 2, Total: 4, Percent: 50}, got["CC"], "CC-01, CC-02, ET-1, ET-2")
	assert.Equal(t, Completion{Complete: 1, Total: 3, Excluded: 1, Percent: 33.3}, got[NoFamily], "POL-1, POL-2, ET-3; POL-3 excluded")
}

func TestSummarize_EmptyScope(t *testing.T) {
	s := Summarize(nil)
	assert.Equal(t, Completion{}, s.Overall, "no entities is 0 of 0, which callers present as n/a")
	assert.Empty(t, s.Families)

	only := Summarize([]Entity{{Type: EntityPolicy, State: PolicyRetired}})
	assert.Equal(t, 0, only.Overall.Total)
	assert.Equal(t, 1, only.Overall.Excluded)
}

func TestControlFamily(t *testing.T) {
	tests := map[string]string{
		"CC-01.1": "CC", "CC6.1": "CC", "SO-19": "SO", "ac-3": "AC", "A1": "A", "": NoFamily, "12": NoFamily,
	}
	for in, want := range tests {
		assert.Equal(t, want, ControlFamily(in), in)
	}
}

func TestValidateState(t *testing.T) {
	machine := func(typ EntityType) *StateMachine {
		switch typ {
		case EntityPolicy:
			return NewPolicyStateMachine()
		case EntityControl:
			return NewControlStateMachine()
		}
		return nil
	}
	both := []EntityType{EntityPolicy, EntityControl}

	require.NoError(t, ValidateState("", both, machine))
	require.NoError(t, ValidateState("EFFECTIVE", both, machine))
	require.NoError(t, ValidateState("draft", both, machine))

	err := ValidateState("accepted", both, machine)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `unknown state "accepted"`)
	assert.Contains(t, err.Error(), "published", "lists valid states")
	assert.NotContains(t, err.Error(), "accepted,", "task states are not valid for these types")

	require.Error(t, ValidateState("effective", []EntityType{EntityPolicy}, machine), "valid for control, not for policy")
}

func TestCanonicalTaskKey(t *testing.T) {
	for in, want := range map[string]string{
		"ET-0001": "ET-1", "et1": "ET-1", "ET 12": "ET-12", " ET-007 ": "ET-7",
		"328001": "328001", "Ext-ABC": "ext-abc", "": "",
	} {
		assert.Equal(t, want, CanonicalTaskKey(in), in)
	}
}
