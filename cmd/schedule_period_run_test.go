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
	"encoding/json"
	"testing"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/storage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func periodRunConfig(state string) string {
	return `
tugboat:
  base_url: "https://api-test.example.com"
  org_id: "test"
  timeout: "30s"
  rate_limit: 10
storage:
  data_dir: "__DATA__"
lifecycle:
  audit_periods:
    - {name: SOC2-2026, framework: SOC2, start: "2020-01-01", end: "2099-12-31", state: ` + state + `, tasks: ["ET-1", "ET-2", "ET-3", "ET-9"]}
    - {name: ISO-2026, framework: ISO27001, start: "2020-01-01", end: "2099-12-31", state: evidence_collection}
schedules:
  schedules:
    - {name: soc2-daily, cron: "0 0 1 1 *", enabled: true, audit_period: SOC2-2026}
    - {name: other, cron: "0 0 1 1 *", enabled: true}
  task_mappings:
    - {task_ref: ET-0001, tools: ["list"], schedule: soc2-daily}
    - {task_ref: ET-0002, tools: ["bad"]}
    - {task_ref: ET-0004, tools: ["unrelated"], schedule: other}
`
}

func seedPeriodTasks(t *testing.T) {
	t.Helper()
	cfg, err := config.Load()
	require.NoError(t, err)
	store, err := storage.NewStorage(cfg.Storage)
	require.NoError(t, err)
	for _, et := range []*domain.EvidenceTask{
		{ID: "1", ReferenceID: "ET-0001", Name: "bound", Framework: "SOC2"},
		{ID: "2", ReferenceID: "ET-0002", Name: "in scope, failing", Framework: "SOC2"},
		{ID: "3", ReferenceID: "ET-0003", Name: "in scope, no mapping", Framework: "SOC2"},
		{ID: "4", ReferenceID: "ET-0004", Name: "outside the period", Framework: "SOC2"},
	} {
		require.NoError(t, store.SaveEvidenceTask(et))
	}
}

// FEAT-003 criterion 4: schedule run executes a full collection cycle for an audit period.
func TestScheduleRun_PeriodCycle(t *testing.T) {
	dataDir := useScheduleConfig(t, periodRunConfig("evidence_collection"))
	seedPeriodTasks(t)
	exec := useStubExecutor(t)
	exec.record = true

	out, err := runSchedule(t, nil, map[string]string{"period": "soc2-2026", "output": "json"})
	require.Error(t, err, "ET-0002 fails, so the cycle is a partial failure")
	assert.Equal(t, ExitPartialFailure, ExitCodeFor(err))

	var recs []scheduleRunRecord
	require.NoError(t, json.Unmarshal([]byte(out), &recs), out)
	require.Len(t, recs, 1)
	assert.Equal(t, "period:SOC2-2026", recs[0].Schedule)
	assert.Equal(t, "failed", recs[0].Result)
	statuses := map[string]string{}
	for _, ts := range recs[0].Tasks {
		statuses[ts.TaskRef] = ts.Status
	}
	assert.Equal(t, map[string]string{"ET-0001": "ok", "ET-0002": "failed"}, statuses,
		"the bound schedule's task and the in-scope mapped task run; ET-0003 has no mapping; ET-0004 is outside the period")
	assert.Equal(t, []string{"ET-0001:list", "ET-0002:bad"}, exec.calls, "bound schedule first")

	st := scheduleStateOf(t, dataDir)
	assert.Equal(t, 1, st.Schedules["soc2-daily"].RunCount, "the schedule bound to the period is recorded")
	assert.Empty(t, st.Schedules["soc2-daily"].LastError, "its own task succeeded")
	assert.NotContains(t, st.Schedules, "other")
}

func TestScheduleRun_PeriodCycleReportsUnmappedAndDryRun(t *testing.T) {
	useScheduleConfig(t, periodRunConfig("fieldwork"))
	seedPeriodTasks(t)
	exec := useStubExecutor(t)

	out, err := runSchedule(t, nil, map[string]string{"period": "SOC2-2026", "dry-run": "true"})
	require.NoError(t, err)
	assert.Contains(t, out, "[dry-run] Would collect audit period SOC2-2026 via tasks: ET-0001, ET-0002")
	assert.Contains(t, out, "no tool mapping: ET-3, ET-9", "unmapped tasks, listed or stored, are reported")
	assert.Empty(t, exec.ran)
}

// A dormant period does not collect unless forced, as for period-bound schedules.
func TestScheduleRun_PeriodCycleGatedByPeriodState(t *testing.T) {
	useScheduleConfig(t, periodRunConfig("planning"))
	seedPeriodTasks(t)
	exec := useStubExecutor(t)

	out, err := runSchedule(t, nil, map[string]string{"period": "SOC2-2026", "output": "json"})
	require.NoError(t, err)
	var recs []scheduleRunRecord
	require.NoError(t, json.Unmarshal([]byte(out), &recs))
	assert.Equal(t, "skipped", recs[0].Result)
	assert.Contains(t, recs[0].Reason, "planning")
	assert.Empty(t, exec.ran)

	_, err = runSchedule(t, nil, map[string]string{"period": "SOC2-2026", "force": "true"})
	assert.Equal(t, ExitPartialFailure, ExitCodeFor(err), "--force collects; ET-0002 still fails")
	assert.NotEmpty(t, exec.ran)
}

func TestScheduleRun_PeriodCycleFrameworkScopeAndErrors(t *testing.T) {
	useScheduleConfig(t, periodRunConfig("evidence_collection"))
	seedPeriodTasks(t)
	exec := useStubExecutor(t)

	// ISO-2026 names no tasks and covers a framework with no stored tasks.
	out, err := runSchedule(t, nil, map[string]string{"period": "iso-2026"})
	require.NoError(t, err)
	assert.Contains(t, out, "No evidence tasks with a tool mapping are in scope for audit period ISO-2026")
	assert.Empty(t, exec.ran)

	_, err = runSchedule(t, nil, map[string]string{"period": "nope"})
	require.Error(t, err)
	assert.Equal(t, ExitConfigError, ExitCodeFor(err))
	assert.Contains(t, err.Error(), "known periods: ISO-2026, SOC2-2026")

	for name, args := range map[string][]string{
		"positional": {"other"},
	} {
		_, err = runSchedule(t, args, map[string]string{"period": "SOC2-2026"})
		require.Error(t, err, name)
		assert.Equal(t, ExitConfigError, ExitCodeFor(err), name)
	}
	for _, other := range []map[string]string{{"schedule": "other"}, {"event": "post_sync"}, {"control": "C1"}} {
		other["period"] = "SOC2-2026"
		_, err = runSchedule(t, nil, other)
		assert.Equal(t, ExitConfigError, ExitCodeFor(err), "%v", other)
	}
}
