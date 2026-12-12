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

package scheduler

import (
	"testing"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// US-001: named intervals work in place of cron.
func TestNamedIntervals(t *testing.T) {
	after := time.Date(2026, 2, 10, 12, 0, 0, 0, time.UTC)
	tests := map[string]time.Time{
		"quarterly": time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC),
		"@monthly":  time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC),
		"Annual":    time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
		"yearly":    time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
		"weekly":    time.Date(2026, 2, 15, 0, 0, 0, 0, time.UTC),
		"daily":     time.Date(2026, 2, 11, 0, 0, 0, 0, time.UTC),
		"hourly":    time.Date(2026, 2, 10, 13, 0, 0, 0, time.UTC),
	}
	for expr, want := range tests {
		t.Run(expr, func(t *testing.T) {
			got, err := NextRun(expr, after)
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}
	_, err := NextRun("fortnightly", after)
	assert.Error(t, err)
}

// Feature criterion 5: schedule configuration is validated.
func TestValidateConfig(t *testing.T) {
	ok := config.SchedulesConfig{
		Schedules: []config.ScheduleConfig{
			{Name: "a", Cron: "quarterly", Enabled: true},
			{Name: "b", Trigger: "event", Event: "post_sync"},
			{Name: "c", Trigger: "manual"},
		},
		TaskMappings: []config.TaskMappingConfig{{TaskRef: "ET-1", Schedule: "a"}, {TaskRef: "ET-2"}},
		Parallel:     2,
	}
	ok.TaskMappings = append(ok.TaskMappings,
		config.TaskMappingConfig{TaskRef: "ET-3", Schedules: []string{"a", "b"}},
		config.TaskMappingConfig{Family: "CC", Framework: "SOC2", Schedule: "a", Schedules: []string{"b"}})
	require.NoError(t, ValidateConfig(ok))
	require.NoError(t, ValidateConfig(config.SchedulesConfig{}))

	tests := map[string]struct {
		cfg  config.SchedulesConfig
		want []string
	}{
		"bad cron":       {config.SchedulesConfig{Schedules: []config.ScheduleConfig{{Name: "a", Cron: "* * *"}}}, []string{`schedule "a"`, "5 fields"}},
		"missing cron":   {config.SchedulesConfig{Schedules: []config.ScheduleConfig{{Name: "a"}}}, []string{"cron is required"}},
		"missing name":   {config.SchedulesConfig{Schedules: []config.ScheduleConfig{{Cron: "daily"}}}, []string{"name is required"}},
		"duplicate":      {config.SchedulesConfig{Schedules: []config.ScheduleConfig{{Name: "a", Cron: "daily"}, {Name: "a", Cron: "daily"}}}, []string{"duplicate name"}},
		"bad trigger":    {config.SchedulesConfig{Schedules: []config.ScheduleConfig{{Name: "a", Trigger: "whenever"}}}, []string{`unknown trigger "whenever"`}},
		"event no name":  {config.SchedulesConfig{Schedules: []config.ScheduleConfig{{Name: "a", Trigger: "event"}}}, []string{"event is required"}},
		"mapping":        {config.SchedulesConfig{TaskMappings: []config.TaskMappingConfig{{TaskRef: "ET-1", Schedule: "gone"}}}, []string{`unknown schedule "gone"`}},
		"mapping empty":  {config.SchedulesConfig{TaskMappings: []config.TaskMappingConfig{{Tools: []string{"x"}}}}, []string{"needs task_ref, or family, framework, or tag"}},
		"mapping both":   {config.SchedulesConfig{Schedules: []config.ScheduleConfig{{Name: "a", Cron: "daily"}}, TaskMappings: []config.TaskMappingConfig{{TaskRef: "ET-1", Tag: "x", Schedule: "a"}}}, []string{"cannot be combined"}},
		"schedules list": {config.SchedulesConfig{Schedules: []config.ScheduleConfig{{Name: "a", Cron: "daily"}}, TaskMappings: []config.TaskMappingConfig{{Family: "CC", Schedules: []string{"a", "gone"}}}}, []string{`unknown schedule "gone"`}},
		"parallel":       {config.SchedulesConfig{Parallel: -1}, []string{"schedules.parallel"}},
		"reports all": {config.SchedulesConfig{Schedules: []config.ScheduleConfig{{Name: "a", Cron: "x"}, {Name: "b", Trigger: "nope"}}},
			[]string{`schedule "a"`, `schedule "b"`}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := ValidateConfig(tt.cfg)
			require.Error(t, err)
			for _, w := range tt.want {
				assert.Contains(t, err.Error(), w)
			}
		})
	}
}

// Review finding 3: Config.Validate, and so config.Load and config validate,
// checks the schedules and audit period sections.
func TestConfigValidate_ChecksSchedulesAndPeriods(t *testing.T) {
	base := func() *config.Config {
		return &config.Config{Tugboat: config.TugboatConfig{BaseURL: "https://x.example.com"}}
	}
	require.NoError(t, base().Validate())

	c := base()
	c.Schedules.Schedules = []config.ScheduleConfig{{Name: "a", Cron: "not-a-cron"}}
	err := c.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), `schedule "a"`)

	c = base()
	c.Schedules.Parallel = -5
	c.Schedules.TaskMappings = []config.TaskMappingConfig{{TaskRef: "ET-1", Schedule: "gone"}}
	err = c.Validate()
	require.Error(t, err, "no schedules configured does not skip validation")
	assert.Contains(t, err.Error(), "schedules.parallel")
	assert.Contains(t, err.Error(), `unknown schedule "gone"`)

	c = base()
	c.Lifecycle.AuditPeriods = []config.AuditPeriodConfig{{Name: "p", Start: "not-a-date", End: "2026-12-31"}}
	err = c.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "audit_periods")
}
