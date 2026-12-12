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

package cmd

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/lifecycle"
	"github.com/grctool/grctool/internal/storage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const statusConfig = `
tugboat:
  base_url: "https://api-test.example.com"
  org_id: "test"
  timeout: "30s"
  rate_limit: 10
storage:
  data_dir: "__DATA__"
lifecycle:
  audit_periods:
    - name: soc2-2026
      framework: SOC2
      start: "2026-01-01"
      end: "2026-12-31"
      state: evidence_collection
      tasks: ["ET-1", "ET-2"]
    - name: iso-2026
      framework: ISO27001
      start: "2026-01-01"
      end: "2026-12-31"
      state: planning
`

// seedStatusData stores two frameworks. Completion by the spec's definition:
// POL-1 published, c1 (CC6.1) effective, ET-1 accepted are complete.
func seedStatusData(t *testing.T) {
	t.Helper()
	cfg, err := config.Load()
	require.NoError(t, err)
	store, err := storage.NewStorage(cfg.Storage)
	require.NoError(t, err)

	for _, p := range []*domain.Policy{
		{ID: "p1", ReferenceID: "POL-1", Name: "Access", Framework: "SOC2", LifecycleState: "published"},
		{ID: "p2", ReferenceID: "POL-2", Name: "Retention", Framework: "ISO27001", LifecycleState: "draft"},
		{ID: "p3", ReferenceID: "POL-3", Name: "Old", Framework: "SOC2", LifecycleState: "retired"},
	} {
		require.NoError(t, store.SavePolicy(p))
	}
	for _, c := range []*domain.Control{
		{ID: "c1", ReferenceID: "CC6.1", Name: "Logical access", Framework: "SOC2", LifecycleState: "effective"},
		{ID: "c2", ReferenceID: "CC7.2", Name: "Monitoring", Framework: "SOC2", LifecycleState: "tested"},
		{ID: "c3", ReferenceID: "AC-01", Name: "Account mgmt", Framework: "ISO27001"},
	} {
		require.NoError(t, store.SaveControl(c))
	}
	for _, et := range []*domain.EvidenceTask{
		{ID: "t1", ReferenceID: "ET-1", Name: "Access review", Framework: "SOC2", Controls: []string{"c1"}, Policies: []string{"p1"}, LifecycleState: "accepted"},
		{ID: "t2", ReferenceID: "ET-2", Name: "Alert config", Framework: "SOC2", Controls: []string{"CC7.2"}, LifecycleState: "submitted"},
		{ID: "t3", ReferenceID: "ET-3", Name: "Account list", Framework: "ISO27001", Controls: []string{"c3"}},
	} {
		require.NoError(t, store.SaveEvidenceTask(et))
	}
}

// runStatus runs `lifecycle status` with the given flags and returns stdout.
func runLifecycleStatusCLI(t *testing.T, args []string, flags map[string]string) (string, error) {
	t.Helper()
	resetFlags := func() {
		for _, k := range []string{"period", "framework", "state", "output"} {
			_ = lifecycleStatusCmd.Flags().Set(k, "")
		}
	}
	resetFlags()
	t.Cleanup(resetFlags)
	for k, v := range flags {
		require.NoError(t, lifecycleStatusCmd.Flags().Set(k, v))
	}
	var out bytes.Buffer
	lifecycleStatusCmd.SetOut(&out)
	lifecycleStatusCmd.SetErr(&out)
	err := runLifecycleStatus(lifecycleStatusCmd, args)
	return out.String(), err
}

func statusJSON(t *testing.T, args []string, flags map[string]string) statusReport {
	t.Helper()
	flags["output"] = "json"
	out, err := runLifecycleStatusCLI(t, args, flags)
	require.NoError(t, err)
	var r statusReport
	require.NoError(t, json.Unmarshal([]byte(out), &r), out)
	return r
}

func entityRefs(r statusReport) []string {
	refs := []string{}
	for _, e := range r.Entities {
		refs = append(refs, e.Ref)
	}
	return refs
}

// US-004 AC1: all entities with their current lifecycle phase.
func TestLifecycleStatus_ListsEntitiesWithState(t *testing.T) {
	useScheduleConfig(t, statusConfig)
	seedStatusData(t)

	r := statusJSON(t, nil, map[string]string{})
	states := map[string]string{}
	for _, e := range r.Entities {
		states[e.Ref] = e.State
	}
	assert.Equal(t, map[string]string{
		"POL-1": "published", "POL-2": "draft", "POL-3": "retired",
		"CC6.1": "effective", "CC7.2": "tested", "AC-01": "defined",
		"ET-1": "accepted", "ET-2": "submitted", "ET-3": "scheduled",
	}, states, "an entity with no stored state shows its machine's initial state")
	assert.Len(t, r.AuditPeriods, 2)
}

// US-004 AC2: filtering by audit period, framework, and state, in JSON.
func TestLifecycleStatus_FiltersJSON(t *testing.T) {
	useScheduleConfig(t, statusConfig)
	seedStatusData(t)

	tests := map[string]struct {
		flags map[string]string
		want  []string
	}{
		"framework":           {map[string]string{"framework": "iso27001"}, []string{"POL-2", "AC-01", "ET-3"}},
		"state":               {map[string]string{"state": "effective"}, []string{"CC6.1"}},
		"period":              {map[string]string{"period": "soc2-2026"}, []string{"POL-1", "CC6.1", "CC7.2", "ET-1", "ET-2"}},
		"period and state":    {map[string]string{"period": "soc2-2026", "state": "accepted"}, []string{"ET-1"}},
		"framework and state": {map[string]string{"framework": "SOC2", "state": "retired"}, []string{"POL-3"}},
		"period, framework":   {map[string]string{"period": "iso-2026", "framework": "ISO27001"}, []string{"POL-2", "AC-01", "ET-3"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			r := statusJSON(t, nil, tt.flags)
			assert.ElementsMatch(t, tt.want, entityRefs(r))
			assert.Equal(t, tt.flags["framework"], r.Filters.Framework)
			assert.Equal(t, tt.flags["period"], r.Filters.Period)
		})
	}

	t.Run("entity type argument combines with filters", func(t *testing.T) {
		r := statusJSON(t, []string{"control"}, map[string]string{"framework": "SOC2"})
		assert.ElementsMatch(t, []string{"CC6.1", "CC7.2"}, entityRefs(r))
	})
}

// US-004 AC2 in text output.
func TestLifecycleStatus_FiltersText(t *testing.T) {
	useScheduleConfig(t, statusConfig)
	seedStatusData(t)

	out, err := runLifecycleStatusCLI(t, nil, map[string]string{"framework": "SOC2", "state": "published"})
	require.NoError(t, err)
	assert.Contains(t, out, "POL-1")
	assert.NotContains(t, out, "POL-2")
	assert.NotContains(t, out, "CC6.1")
	assert.Contains(t, out, "Overall: 100.0% (1 of 1)")
}

// US-004 AC2 for audit periods themselves.
func TestLifecycleStatus_FiltersAuditPeriods(t *testing.T) {
	useScheduleConfig(t, statusConfig)
	seedStatusData(t)

	r := statusJSON(t, []string{"audit_period"}, map[string]string{"framework": "ISO27001"})
	require.Len(t, r.AuditPeriods, 1)
	assert.Equal(t, "iso-2026", r.AuditPeriods[0].Name)
	assert.Empty(t, r.Entities)

	r = statusJSON(t, []string{"audit_period"}, map[string]string{"state": "evidence_collection"})
	require.Len(t, r.AuditPeriods, 1)
	assert.Equal(t, "soc2-2026", r.AuditPeriods[0].Name)

	r = statusJSON(t, []string{"audit_period"}, map[string]string{"period": "iso-2026"})
	require.Len(t, r.AuditPeriods, 1)
}

// US-004 AC3: percentage complete per control family and overall.
func TestLifecycleStatus_CompletionSummary(t *testing.T) {
	useScheduleConfig(t, statusConfig)
	seedStatusData(t)

	r := statusJSON(t, nil, map[string]string{})
	// In scope: POL-1, POL-2, CC6.1, CC7.2, AC-01, ET-1, ET-2, ET-3 (POL-3 retired).
	// Complete: POL-1 (published), CC6.1 (effective), ET-1 (accepted).
	assert.Equal(t, 3, r.Summary.Overall.Complete)
	assert.Equal(t, 8, r.Summary.Overall.Total)
	assert.Equal(t, 1, r.Summary.Overall.Excluded)
	assert.InDelta(t, 37.5, r.Summary.Overall.Percent, 0.01)

	fam := map[string]float64{}
	for _, f := range r.Summary.Families {
		fam[f.Family] = f.Percent
	}
	assert.InDelta(t, 50.0, fam["CC"], 0.01, "CC6.1, CC7.2, ET-1, ET-2: two complete of four")
	assert.InDelta(t, 0.0, fam["AC"], 0.01, "AC-01 and ET-3")
	assert.Contains(t, fam, "(none)", "policies sit outside any family")

	scoped := statusJSON(t, nil, map[string]string{"period": "soc2-2026"})
	assert.InDelta(t, 60.0, scoped.Summary.Overall.Percent, 0.01, "3 of 5 in the SOC2 period")

	out, err := runLifecycleStatusCLI(t, nil, map[string]string{})
	require.NoError(t, err)
	assert.Contains(t, out, "Overall: 37.5% (3 of 8), 1 excluded")
	assert.Contains(t, out, "CC")
	assert.Contains(t, out, "50.0% (2 of 4)")
}

// US-004: command help documents what "complete" means.
func TestLifecycleStatus_HelpDefinesComplete(t *testing.T) {
	long := lifecycleStatusCmd.Long
	for _, want := range []string{"published", "effective", "accepted", "control family", "--period", "--framework", "--state", "exit 2"} {
		assert.Contains(t, long, want)
	}
}

// US-004: unknown filter values are config errors that name valid values.
func TestLifecycleStatus_UnknownFilterValues(t *testing.T) {
	useScheduleConfig(t, statusConfig)
	seedStatusData(t)

	tests := map[string]struct {
		args    []string
		flags   map[string]string
		wantMsg []string
	}{
		"period":     {nil, map[string]string{"period": "nope"}, []string{`unknown audit period "nope"`, "soc2-2026", "iso-2026"}},
		"framework":  {nil, map[string]string{"framework": "HIPAA"}, []string{`unknown framework "HIPAA"`, "SOC2", "ISO27001"}},
		"state":      {nil, map[string]string{"state": "bogus"}, []string{`unknown state "bogus"`, "published", "effective"}},
		"wrong type": {[]string{"policy"}, map[string]string{"state": "effective"}, []string{`unknown state "effective"`}},
		"output":     {nil, map[string]string{"output": "xml"}, []string{"unsupported --output"}},
		"entity":     {[]string{"widget"}, map[string]string{}, []string{`unknown entity type "widget"`}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := runLifecycleStatusCLI(t, tt.args, tt.flags)
			require.Error(t, err)
			assert.Equal(t, ExitConfigError, ExitCodeFor(err))
			for _, m := range tt.wantMsg {
				assert.Contains(t, err.Error(), m)
			}
		})
	}
}

// US-004: a valid filter with no matches is an empty result, not an error.
func TestLifecycleStatus_EmptyResult(t *testing.T) {
	useScheduleConfig(t, statusConfig)
	seedStatusData(t)

	flags := map[string]string{"framework": "ISO27001", "state": "effective"}
	out, err := runLifecycleStatusCLI(t, nil, flags)
	require.NoError(t, err)
	assert.Contains(t, out, "No entities match the filters.")

	r := statusJSON(t, nil, flags)
	assert.Equal(t, []string{}, entityRefs(r), "empty list, not null")
	assert.Equal(t, 0, r.Summary.Overall.Total)
	assert.Zero(t, r.Summary.Overall.Percent)
	assert.Empty(t, r.AuditPeriods)
}

func TestLifecycleStatus_NoDataIsEmptyNotError(t *testing.T) {
	useScheduleConfig(t, statusConfig)
	r := statusJSON(t, nil, map[string]string{})
	assert.Empty(t, r.Entities)
	assert.Equal(t, 0, r.Summary.Overall.Total)

	r = statusJSON(t, nil, map[string]string{"framework": "SOC2"})
	assert.Empty(t, r.Entities, "a framework named only by an audit period is known")

	_, err := runLifecycleStatusCLI(t, nil, map[string]string{"framework": "HIPAA"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "known frameworks: ISO27001, SOC2")
}

func TestCompletionFormat(t *testing.T) {
	assert.Equal(t, "n/a (0 in scope)", formatCompletion(completionOf(0, 0, 0)))
	assert.Equal(t, "n/a (0 in scope, 2 excluded)", formatCompletion(completionOf(0, 0, 2)))
	assert.Equal(t, "100.0% (4 of 4)", formatCompletion(completionOf(4, 4, 0)))
}

func completionOf(complete, total, excluded int) lifecycle.Completion {
	c := lifecycle.Completion{Complete: complete, Total: total, Excluded: excluded}
	if total > 0 {
		c.Percent = float64(complete) / float64(total) * 100
	}
	return c
}
