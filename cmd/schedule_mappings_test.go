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
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/scheduler"
	"github.com/grctool/grctool/internal/storage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mappingFixtures() ([]domain.EvidenceTask, []domain.Control) {
	controls := []domain.Control{
		{ID: "c1", ReferenceID: "CC6.1", Framework: "SOC2"},
		{ID: "c2", ReferenceID: "A1.2", Framework: "SOC2"},
	}
	tasks := []domain.EvidenceTask{
		{ID: "t1", ReferenceID: "ET-0001", Framework: "SOC2", Controls: []string{"c1"}, Tags: []domain.Tag{{Name: "Quarterly"}}},
		{ID: "t2", ReferenceID: "ET-0002", Framework: "SOC2", Controls: []string{"c2"}},
		{ID: "t3", ReferenceID: "ET-0003", Framework: "ISO27001", Tags: []domain.Tag{{Name: "quarterly"}}},
	}
	return tasks, controls
}

func schedulesOf(ms []scheduler.TaskToolMapping) map[string][]string {
	out := map[string][]string{}
	for _, m := range ms {
		out[m.TaskRef] = append(out[m.TaskRef], m.Schedule)
	}
	return out
}

// US-001: a task can belong to more than one schedule.
func TestResolveTaskMappings_TaskInSeveralSchedules(t *testing.T) {
	got := resolveTaskMappings([]config.TaskMappingConfig{
		{TaskRef: "ET-0001", Tools: []string{"a"}, Schedule: "daily", Schedules: []string{"weekly", "daily", " "}},
		{TaskRef: "ET-0002", Tools: []string{"b"}, Schedules: []string{"weekly"}},
	}, nil, nil)
	assert.Equal(t, map[string][]string{"ET-0001": {"daily", "weekly"}, "ET-0002": {"weekly"}}, schedulesOf(got))
	for _, m := range got {
		if m.TaskRef == "ET-0001" {
			assert.Equal(t, []string{"a"}, m.Tools, "each schedule runs the entry's tools")
		}
	}
}

// Existing configs keep their meaning: one schedule, or none.
func TestResolveTaskMappings_ExistingConfigsUnchanged(t *testing.T) {
	got := resolveTaskMappings([]config.TaskMappingConfig{
		{TaskRef: "ET-0001", Tools: []string{"a"}, Schedule: "nightly"},
		{TaskRef: "ET-0002", Tools: []string{"b"}},
	}, nil, nil)
	assert.Equal(t, []scheduler.TaskToolMapping{
		{TaskRef: "ET-0001", Tools: []string{"a"}, Schedule: "nightly"},
		{TaskRef: "ET-0002", Tools: []string{"b"}},
	}, got)
}

// US-001: schedules select tasks by control family, framework, or tag.
func TestResolveTaskMappings_Groups(t *testing.T) {
	tasks, controls := mappingFixtures()
	tests := map[string]struct {
		entry config.TaskMappingConfig
		want  []string
	}{
		"framework, ignoring case": {config.TaskMappingConfig{Framework: "soc2"}, []string{"ET-0001", "ET-0002"}},
		"control family":           {config.TaskMappingConfig{Family: "cc"}, []string{"ET-0001"}},
		"tag, ignoring case":       {config.TaskMappingConfig{Tag: "QUARTERLY"}, []string{"ET-0001", "ET-0003"}},
		"selectors combine (and)":  {config.TaskMappingConfig{Framework: "SOC2", Tag: "quarterly"}, []string{"ET-0001"}},
		"nothing matches":          {config.TaskMappingConfig{Family: "ZZ"}, nil},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			tt.entry.Tools, tt.entry.Schedule = []string{"x"}, "s"
			got := resolveTaskMappings([]config.TaskMappingConfig{tt.entry}, tasks, controls)
			var refs []string
			for _, m := range got {
				refs = append(refs, m.TaskRef)
				assert.Equal(t, "s", m.Schedule)
			}
			assert.Equal(t, tt.want, refs)
		})
	}
}

// An explicit task_ref entry beats a group entry for the same task and
// schedule, and a task can still be in other schedules through the group.
func TestResolveTaskMappings_ExplicitBeatsGroup(t *testing.T) {
	tasks, controls := mappingFixtures()
	got := resolveTaskMappings([]config.TaskMappingConfig{
		{Framework: "SOC2", Tools: []string{"group"}, Schedules: []string{"daily", "weekly"}},
		{TaskRef: "et1", Tools: []string{"explicit"}, Schedule: "daily"},
	}, tasks, controls)

	byKey := map[string][]string{}
	for _, m := range got {
		byKey[m.TaskRef+"@"+m.Schedule] = m.Tools
	}
	assert.Equal(t, []string{"explicit"}, byKey["et1@daily"])
	assert.NotContains(t, byKey, "ET-0001@daily", "the group does not add a second mapping")
	assert.Equal(t, []string{"group"}, byKey["ET-0001@weekly"])
	assert.Equal(t, []string{"group"}, byKey["ET-0002@daily"])
	assert.Len(t, got, 4)
}

func TestScheduleNamesFor(t *testing.T) {
	ms := resolveTaskMappings([]config.TaskMappingConfig{{TaskRef: "ET-0001", Schedules: []string{"b", "a"}}}, nil, nil)
	assert.Equal(t, "b, a", scheduleNamesFor(ms, "ET-1"))
	assert.Equal(t, "", scheduleNamesFor(ms, "ET-9"))
}

const groupRunConfig = `
tugboat:
  base_url: "https://api-test.example.com"
  org_id: "test"
  timeout: "30s"
  rate_limit: 10
storage:
  data_dir: "__DATA__"
schedules:
  schedules:
    - {name: daily, cron: "0 0 1 1 *", enabled: true}
    - {name: weekly, cron: "0 0 1 1 *", enabled: true}
  task_mappings:
    - {task_ref: ET-0001, tools: ["explicit"], schedules: [daily, weekly]}
    - {framework: SOC2, tools: ["group"], schedule: weekly}
    - {family: A, tools: ["family"], schedule: daily}
`

func seedMappingData(t *testing.T) {
	t.Helper()
	cfg, err := config.Load()
	require.NoError(t, err)
	store, err := storage.NewStorage(cfg.Storage)
	require.NoError(t, err)
	tasks, controls := mappingFixtures()
	for i := range controls {
		require.NoError(t, store.SaveControl(&controls[i]))
	}
	for i := range tasks {
		require.NoError(t, store.SaveEvidenceTask(&tasks[i]))
	}
}

// US-001: schedule run executes the tasks each schedule selects.
func TestScheduleRun_MultiScheduleAndGroupMappings(t *testing.T) {
	useScheduleConfig(t, groupRunConfig)
	seedMappingData(t)
	exec := useStubExecutor(t)
	exec.record = true

	out, err := runSchedule(t, []string{"weekly"}, map[string]string{"force": "true", "output": "json"})
	require.NoError(t, err)
	var recs []scheduleRunRecord
	require.NoError(t, json.Unmarshal([]byte(out), &recs))
	var tasks []string
	for _, ts := range recs[0].Tasks {
		tasks = append(tasks, ts.TaskRef)
	}
	assert.Equal(t, []string{"ET-0001", "ET-0002"}, tasks, "ET-0001 explicitly, ET-0002 through the SOC2 group; ET-0001 runs once")
	assert.Equal(t, []string{"ET-0001:explicit", "ET-0002:group"}, exec.calls)

	exec.calls = nil
	_, err = runSchedule(t, []string{"daily"}, map[string]string{"force": "true", "output": "json"})
	require.NoError(t, err)
	assert.Equal(t, []string{"ET-0001:explicit", "ET-0002:family"}, exec.calls, "the A family selects ET-0002 only")
}

func TestScheduleStatus_ShowsEverySchedulePerTask(t *testing.T) {
	useScheduleConfig(t, groupRunConfig)
	seedMappingData(t)
	cfg, err := config.Load()
	require.NoError(t, err)
	store, err := storage.NewStorage(cfg.Storage)
	require.NoError(t, err)
	past := time.Now().UTC().AddDate(0, 0, -3)
	require.NoError(t, store.SaveEvidenceTask(&domain.EvidenceTask{ID: "t1", ReferenceID: "ET-0001", Name: "Late", Framework: "SOC2", NextDue: &past}))

	out := runStatusCmd(t, "")
	assert.Contains(t, out, "schedule: daily, weekly")
}
