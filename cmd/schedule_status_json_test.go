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
	"strings"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/storage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func seedDueTasks(t *testing.T) {
	t.Helper()
	cfg, err := config.Load()
	require.NoError(t, err)
	store, err := storage.NewStorage(cfg.Storage)
	require.NoError(t, err)
	now := time.Now().UTC()
	last := now.AddDate(0, -3, 0)
	past, soon := now.AddDate(0, 0, -5), now.AddDate(0, 0, 3)
	require.NoError(t, store.SaveEvidenceTask(&domain.EvidenceTask{ID: "1", ReferenceID: "ET-1", Name: "Overdue one", NextDue: &past, LastCollected: &last}))
	require.NoError(t, store.SaveEvidenceTask(&domain.EvidenceTask{ID: "2", ReferenceID: "ET-4", Name: "Soon one", NextDue: &soon}))
}

func runStatusCmd(t *testing.T, format string) string {
	t.Helper()
	require.NoError(t, scheduleStatusCmd.Flags().Set("output", format))
	t.Cleanup(func() { _ = scheduleStatusCmd.Flags().Set("output", "") })
	var out bytes.Buffer
	scheduleStatusCmd.SetOut(&out)
	require.NoError(t, runScheduleStatus(scheduleStatusCmd, nil))
	return out.String()
}

// US-002: tasks grouped by due date, with schedule, last collected, and next due.
func TestScheduleStatus_TasksShowScheduleAndLastCollected(t *testing.T) {
	useScheduleConfig(t, runConfig(0))
	seedDueTasks(t)

	out := runStatusCmd(t, "")
	assert.Contains(t, out, "=== Evidence Tasks: Overdue ===")
	assert.Contains(t, out, "ET-1  Overdue one  (overdue 5 days, due: ")
	assert.Contains(t, out, "schedule: nightly, last collected: 20")
	assert.Contains(t, out, "ET-4  Soon one  (due in ")
	assert.Contains(t, out, "schedule: weekly, last collected: never")
}

// US-002: JSON output for external dashboards.
func TestScheduleStatus_JSON(t *testing.T) {
	useScheduleConfig(t, runConfig(0))
	seedDueTasks(t)

	var report struct {
		DueNow []struct {
			Name string `json:"name"`
		} `json:"due_now"`
		Upcoming          []any `json:"upcoming"`
		RecentlyCompleted []any `json:"recently_completed"`
		Tasks             struct {
			Overdue []struct {
				TaskRef       string `json:"task_ref"`
				TaskName      string `json:"task_name"`
				Schedule      string `json:"schedule"`
				LastCollected string `json:"last_collected"`
				DueDate       string `json:"due_date"`
			} `json:"overdue"`
			DueThisWeek []struct {
				TaskRef  string `json:"task_ref"`
				Schedule string `json:"schedule"`
			} `json:"due_this_week"`
		} `json:"tasks"`
		PoliciesDue     []any `json:"policies_due_for_review"`
		ControlsOverdue []any `json:"controls_overdue_for_testing"`
	}
	require.NoError(t, json.Unmarshal([]byte(runStatusCmd(t, "json")), &report))

	names := []string{}
	for _, d := range report.DueNow {
		names = append(names, d.Name)
	}
	assert.Contains(t, names, "nightly", "a never-run periodic schedule is due")
	assert.NotNil(t, report.Upcoming)
	require.Len(t, report.Tasks.Overdue, 1)
	assert.Equal(t, "ET-1", report.Tasks.Overdue[0].TaskRef)
	assert.NotEmpty(t, report.Tasks.Overdue[0].LastCollected)
	assert.NotEmpty(t, report.Tasks.Overdue[0].DueDate)
	require.Len(t, report.Tasks.DueThisWeek, 1)
	assert.Equal(t, "weekly", report.Tasks.DueThisWeek[0].Schedule)
	assert.NotNil(t, report.PoliciesDue)
	assert.NotNil(t, report.ControlsOverdue)
}

func TestScheduleStatus_RejectsUnknownFormat(t *testing.T) {
	useScheduleConfig(t, runConfig(0))
	require.NoError(t, scheduleStatusCmd.Flags().Set("output", "xml"))
	t.Cleanup(func() { _ = scheduleStatusCmd.Flags().Set("output", "") })
	err := runScheduleStatus(scheduleStatusCmd, nil)
	require.Error(t, err)
	assert.Equal(t, ExitConfigError, ExitCodeFor(err))
}

// Review finding 5: clean JSON for dashboards.
func TestScheduleStatus_JSONShape(t *testing.T) {
	useScheduleConfig(t, runConfig(0)+`
lifecycle:
  policy_review_cadence: "12m"
`)
	cfg, err := config.Load()
	require.NoError(t, err)
	store, err := storage.NewStorage(cfg.Storage)
	require.NoError(t, err)
	require.NoError(t, store.SavePolicy(&domain.Policy{ID: "p1", ReferenceID: "POL-1", Name: "Never approved"}))
	require.NoError(t, store.SaveControl(&domain.Control{ID: "c1", ReferenceID: "CC1.1", Name: "Never tested"}))
	past := time.Now().UTC().AddDate(0, 0, -5)
	require.NoError(t, store.SaveEvidenceTask(&domain.EvidenceTask{ID: "1", ReferenceID: "ET-1", Name: "Late", NextDue: &past}))

	raw := runStatusCmd(t, "json")
	assert.NotContains(t, raw, "0001-01-01", "unset times are omitted, not zero dates")
	assert.NotContains(t, raw, "null", "empty groups are [] not null")

	var doc struct {
		Upcoming []struct{ Name string } `json:"upcoming"`
		OnDemand []struct{ Name string } `json:"on_demand"`
		DueNow   []struct{ Name string } `json:"due_now"`
		Policies []map[string]any        `json:"policies_due_for_review"`
		Controls []map[string]any        `json:"controls_overdue_for_testing"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &doc))
	require.Len(t, doc.Policies, 1)
	assert.NotContains(t, doc.Policies[0], "due")
	require.Len(t, doc.Controls, 1)
	assert.NotContains(t, doc.Controls[0], "last_tested")

	for _, e := range doc.Upcoming {
		assert.NotEqual(t, "manual-only", e.Name, "a manual schedule is never upcoming")
	}
	require.Len(t, doc.OnDemand, 1)
	assert.Equal(t, "manual-only", doc.OnDemand[0].Name)

	text := runStatusCmd(t, "")
	assert.Contains(t, text, "=== On Demand (manual and event) ===")
	assert.Contains(t, text, "manual-only  trigger: manual")
	upcoming := text[strings.Index(text, "=== Upcoming ==="):strings.Index(text, "=== On Demand")]
	assert.NotContains(t, upcoming, "manual-only")
}
