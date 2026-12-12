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
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/scheduler"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func runConfig(parallelYAML int) string {
	return `
tugboat:
  base_url: "https://api-test.example.com"
  org_id: "test"
  timeout: "30s"
  rate_limit: 10
storage:
  data_dir: "__DATA__"
schedules:
  parallel: ` + strconv.Itoa(parallelYAML) + `
  schedules:
    - name: nightly
      cron: "0 0 1 1 *"
      enabled: true
    - name: weekly
      cron: "0 0 1 1 *"
      enabled: true
    - name: broken
      cron: "0 0 1 1 *"
      enabled: true
    - name: manual-only
      cron: "0 0 1 1 *"
      enabled: true
      trigger: manual
  task_mappings:
    - {task_ref: ET-1, tools: ["good"], schedule: nightly}
    - {task_ref: ET-2, tools: ["good"], schedule: nightly}
    - {task_ref: ET-3, tools: ["good"], schedule: nightly}
    - {task_ref: ET-4, tools: ["good"], schedule: weekly}
    - {task_ref: ET-5, tools: ["bad", "good"], schedule: broken}
    - {task_ref: ET-6, tools: ["good"], schedule: broken}
    - {task_ref: ET-7, tools: ["good"], schedule: manual-only}
`
}

// stubExecutor replaces tool execution for one test. A tool named "bad"
// fails. ran records every call.
type stubExecutor struct {
	mu   sync.Mutex
	ran  []string
	hook func()
	// record keeps "task_ref:tool" for each call in calls, sorted by arrival.
	record bool
	calls  []string
}

func (s *stubExecutor) exec(_ context.Context, tool string, params map[string]interface{}) (string, error) {
	s.mu.Lock()
	s.ran = append(s.ran, tool)
	if s.record {
		ref, _ := params["task_ref"].(string)
		s.calls = append(s.calls, ref+":"+tool)
	}
	s.mu.Unlock()
	if s.hook != nil {
		s.hook()
	}
	if tool == "bad" {
		return "", fmt.Errorf("bad tool")
	}
	return "ok", nil
}

func useStubExecutor(t *testing.T) *stubExecutor {
	t.Helper()
	s := &stubExecutor{}
	prev := collectToolExecutor
	collectToolExecutor = s.exec
	t.Cleanup(func() { collectToolExecutor = prev })
	return s
}

// runSchedule runs `schedule run` with flags and returns stdout and the error.
func runSchedule(t *testing.T, args []string, flags map[string]string) (string, error) {
	t.Helper()
	reset := func() {
		for _, k := range []string{"dry-run", "force", "output", "event", "control", "parallel", "period"} {
			f := scheduleRunCmd.Flags().Lookup(k)
			_ = scheduleRunCmd.Flags().Set(k, f.DefValue)
			f.Changed = false
		}
		if sv, ok := scheduleRunCmd.Flags().Lookup("schedule").Value.(pflag.SliceValue); ok {
			_ = sv.Replace(nil)
		}
	}
	reset()
	t.Cleanup(reset)
	for k, v := range flags {
		if k == "schedule" {
			for _, name := range strings.Split(v, ",") {
				require.NoError(t, scheduleRunCmd.Flags().Set(k, name))
			}
			continue
		}
		require.NoError(t, scheduleRunCmd.Flags().Set(k, v))
	}
	var out bytes.Buffer
	scheduleRunCmd.SetOut(&out)
	scheduleRunCmd.SetErr(&out)
	scheduleRunCmd.SetContext(context.Background())
	err := runScheduleRun(scheduleRunCmd, args)
	return out.String(), err
}

func scheduleRecords(t *testing.T, out string) []scheduleRunRecord {
	t.Helper()
	var recs []scheduleRunRecord
	require.NoError(t, json.Unmarshal([]byte(out), &recs), out)
	return recs
}

func scheduleStateOf(t *testing.T, dataDir string) scheduler.SchedulerState {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dataDir, ".state", "schedule_state.yaml"))
	require.NoError(t, err)
	var st scheduler.SchedulerState
	require.NoError(t, yaml.Unmarshal(raw, &st), "state file must be valid YAML")
	return st
}

// US-007 AC4: exit 0 when everything succeeds.
func TestScheduleRun_ExitZeroOnSuccess(t *testing.T) {
	useScheduleConfig(t, runConfig(0))
	useStubExecutor(t)

	out, err := runSchedule(t, []string{"nightly"}, map[string]string{"force": "true", "output": "json"})
	require.NoError(t, err)
	assert.Equal(t, ExitOK, ExitCodeFor(err))
	recs := scheduleRecords(t, out)
	require.Len(t, recs, 1)
	assert.Equal(t, "executed", recs[0].Result)
	assert.Len(t, recs[0].Tasks, 3)
}

// US-003 and US-007 AC4: one failing task does not stop the rest, each task
// reports its own status, and the exit code is 1.
func TestScheduleRun_PartialFailureExitsOneAndReportsEachTask(t *testing.T) {
	dataDir := useScheduleConfig(t, runConfig(0))
	exec := useStubExecutor(t)

	out, err := runSchedule(t, []string{"broken"}, map[string]string{"force": "true", "output": "json"})
	require.Error(t, err)
	assert.Equal(t, ExitPartialFailure, ExitCodeFor(err))
	assert.Contains(t, err.Error(), "broken")

	recs := scheduleRecords(t, out)
	require.Len(t, recs, 1, "JSON is still written before the non-zero exit")
	assert.Equal(t, "failed", recs[0].Result)
	assert.Equal(t, []scheduler.TaskStatus{
		{TaskRef: "ET-5", Status: "failed", Error: "bad: bad tool"},
		{TaskRef: "ET-6", Status: "ok"},
	}, recs[0].Tasks)
	assert.Equal(t, []string{"bad", "good"}, exec.ran, "ET-6 ran after ET-5 failed; ET-5's second tool did not")

	assert.Equal(t, "1 tools failed", scheduleStateOf(t, dataDir).Schedules["broken"].LastError)
}

func TestScheduleRun_PartialFailureTextOutput(t *testing.T) {
	useScheduleConfig(t, runConfig(0))
	useStubExecutor(t)

	out, err := runSchedule(t, []string{"broken"}, map[string]string{"force": "true"})
	assert.Equal(t, ExitPartialFailure, ExitCodeFor(err))
	assert.Contains(t, out, "Task status ET-5: failed (bad: bad tool)")
	assert.Contains(t, out, "Task status ET-6: ok")
}

// US-007 AC2: --schedule selects schedules; a failing schedule does not stop
// the others.
func TestScheduleRun_ScheduleFlagRunsNamedSchedulesDespiteFailure(t *testing.T) {
	dataDir := useScheduleConfig(t, runConfig(0))
	useStubExecutor(t)

	out, err := runSchedule(t, nil, map[string]string{"schedule": "broken,weekly", "force": "true", "output": "json"})
	assert.Equal(t, ExitPartialFailure, ExitCodeFor(err))
	recs := scheduleRecords(t, out)
	require.Len(t, recs, 2)
	assert.Equal(t, "broken", recs[0].Schedule)
	assert.Equal(t, "failed", recs[0].Result)
	assert.Equal(t, "weekly", recs[1].Schedule)
	assert.Equal(t, "executed", recs[1].Result, "the schedule after the failure still ran")

	st := scheduleStateOf(t, dataDir)
	assert.Equal(t, 1, st.Schedules["weekly"].RunCount)
	assert.Empty(t, st.Schedules["weekly"].LastError)
	assert.Equal(t, 1, st.Schedules["broken"].RunCount)
}

// --schedule and the positional name together run the union, once each.
func TestScheduleRun_ScheduleFlagAndPositionalUnion(t *testing.T) {
	useScheduleConfig(t, runConfig(0))
	useStubExecutor(t)

	out, err := runSchedule(t, []string{"nightly"}, map[string]string{"schedule": "weekly,nightly", "force": "true", "output": "json"})
	require.NoError(t, err)
	recs := scheduleRecords(t, out)
	require.Len(t, recs, 2)
	assert.Equal(t, []string{"nightly", "weekly"}, []string{recs[0].Schedule, recs[1].Schedule})
}

// A manual schedule named through --schedule is the trigger, as with the positional name.
func TestScheduleRun_ScheduleFlagRunsManualSchedule(t *testing.T) {
	useScheduleConfig(t, runConfig(0))
	exec := useStubExecutor(t)
	out, err := runSchedule(t, nil, map[string]string{"schedule": "manual-only", "output": "json"})
	require.NoError(t, err)
	assert.Equal(t, "executed", scheduleRecords(t, out)[0].Result)
	assert.Len(t, exec.ran, 1)
}

// US-007 AC2: --parallel overrides the YAML default, in both directions.
func TestScheduleRun_ParallelOverridesYAML(t *testing.T) {
	tests := map[string]struct {
		yaml, flag int
		wantPeak   int32
	}{
		"yaml default is sequential":         {yaml: 0, flag: 0, wantPeak: 1},
		"yaml parallel is used":              {yaml: 3, flag: 0, wantPeak: 3},
		"flag raises the yaml default":       {yaml: 1, flag: 3, wantPeak: 3},
		"flag lowers the yaml default":       {yaml: 3, flag: 1, wantPeak: 1},
		"flag below task count is the bound": {yaml: 0, flag: 2, wantPeak: 2},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			useScheduleConfig(t, runConfig(tt.yaml))
			exec := useStubExecutor(t)

			var running, peak int32
			exec.hook = func() {
				cur := atomic.AddInt32(&running, 1)
				for {
					p := atomic.LoadInt32(&peak)
					if cur <= p || atomic.CompareAndSwapInt32(&peak, p, cur) {
						break
					}
				}
				time.Sleep(60 * time.Millisecond)
				atomic.AddInt32(&running, -1)
			}
			flags := map[string]string{"force": "true", "output": "json"}
			if tt.flag > 0 {
				flags["parallel"] = strconv.Itoa(tt.flag)
			}
			_, err := runSchedule(t, []string{"nightly"}, flags)
			require.NoError(t, err)
			assert.Equal(t, tt.wantPeak, atomic.LoadInt32(&peak))
		})
	}
}

// US-007 AC3 with --parallel and --schedule: nothing runs, nothing is saved.
func TestScheduleRun_DryRunWithOverrides(t *testing.T) {
	dataDir := useScheduleConfig(t, runConfig(0))
	exec := useStubExecutor(t)

	out, err := runSchedule(t, nil, map[string]string{
		"schedule": "nightly,weekly", "parallel": "4", "dry-run": "true", "force": "true",
	})
	require.NoError(t, err)
	assert.Contains(t, out, "[dry-run] Would execute schedule: nightly")
	assert.Contains(t, out, "[dry-run] Would execute schedule: weekly")
	assert.Empty(t, exec.ran, "dry run runs no tools")
	_, statErr := os.Stat(filepath.Join(dataDir, ".state", "schedule_state.yaml"))
	assert.True(t, os.IsNotExist(statErr), "dry run saves no schedule state")
}

// The existing positional name and plain dry run keep working.
func TestScheduleRun_PositionalAndDryRunUnchanged(t *testing.T) {
	useScheduleConfig(t, runConfig(0))
	exec := useStubExecutor(t)

	out, err := runSchedule(t, []string{"nightly"}, map[string]string{"dry-run": "true", "force": "true"})
	require.NoError(t, err)
	assert.Contains(t, out, "[dry-run] Would execute schedule: nightly")

	out, err = runSchedule(t, []string{"nightly"}, map[string]string{"force": "true"})
	require.NoError(t, err)
	assert.Contains(t, out, "Executing schedule: nightly")
	assert.Len(t, exec.ran, 3)
}

// US-007 AC4 / SD: parallel runs keep schedule state intact.
func TestScheduleRun_ParallelRunKeepsStateIntact(t *testing.T) {
	dataDir := useScheduleConfig(t, runConfig(0))
	useStubExecutor(t)

	_, err := runSchedule(t, nil, map[string]string{"schedule": "nightly,weekly", "parallel": "3", "force": "true"})
	require.NoError(t, err)
	st := scheduleStateOf(t, dataDir)
	assert.Equal(t, 1, st.Schedules["nightly"].RunCount)
	assert.Equal(t, 1, st.Schedules["weekly"].RunCount)
	ents, err := os.ReadDir(filepath.Join(dataDir, ".state"))
	require.NoError(t, err)
	for _, e := range ents {
		assert.False(t, strings.HasSuffix(e.Name(), ".tmp"), "stray temp file %s", e.Name())
	}
}

// US-007 AC4: exit 2 for config errors, before anything runs.
func TestScheduleRun_ConfigErrorsExitTwo(t *testing.T) {
	tests := map[string]struct {
		args  []string
		flags map[string]string
		want  string
	}{
		"unknown positional":  {[]string{"nope"}, nil, `schedule "nope" not found`},
		"unknown --schedule":  {nil, map[string]string{"schedule": "nightly,nope"}, `schedule "nope" not found`},
		"negative --parallel": {[]string{"nightly"}, map[string]string{"parallel": "-1"}, "--parallel must be 1 or more"},
		"zero --parallel":     {[]string{"nightly"}, map[string]string{"parallel": "0"}, "--parallel must be 1 or more"},
		"bad output":          {nil, map[string]string{"output": "xml"}, "unsupported --output"},
		"event and control":   {nil, map[string]string{"event": "x", "control": "y"}, "cannot be combined"},
		"schedule with event": {nil, map[string]string{"schedule": "nightly", "event": "post_sync"}, "cannot be combined"},
		"name with control":   {[]string{"nightly"}, map[string]string{"control": "C1"}, "cannot be combined"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			useScheduleConfig(t, runConfig(0))
			exec := useStubExecutor(t)
			_, err := runSchedule(t, tt.args, tt.flags)
			require.Error(t, err)
			assert.Equal(t, ExitConfigError, ExitCodeFor(err))
			assert.Contains(t, err.Error(), tt.want)
			assert.Empty(t, exec.ran)
		})
	}

	t.Run("unknown schedule stops before any named schedule runs", func(t *testing.T) {
		useScheduleConfig(t, runConfig(0))
		exec := useStubExecutor(t)
		_, err := runSchedule(t, nil, map[string]string{"schedule": "nightly,nope", "force": "true"})
		assert.Equal(t, ExitConfigError, ExitCodeFor(err))
		assert.Empty(t, exec.ran, "validate every name before running the first")
	})

	t.Run("negative schedules.parallel in YAML", func(t *testing.T) {
		useScheduleConfig(t, runConfig(-2))
		_, err := runSchedule(t, []string{"nightly"}, map[string]string{"force": "true"})
		assert.Equal(t, ExitConfigError, ExitCodeFor(err))
		assert.Contains(t, err.Error(), "schedules.parallel")
	})

	t.Run("invalid audit period config", func(t *testing.T) {
		useScheduleConfig(t, runConfig(0)+`
lifecycle:
  audit_periods:
    - name: bad
      start: "not-a-date"
      end: "2026-12-31"
`)
		_, err := runSchedule(t, []string{"nightly"}, nil)
		assert.Equal(t, ExitConfigError, ExitCodeFor(err))
	})
}

func TestExitCodeFor(t *testing.T) {
	assert.Equal(t, 0, ExitCodeFor(nil))
	assert.Equal(t, 1, ExitCodeFor(fmt.Errorf("plain")))
	assert.Equal(t, 2, ExitCodeFor(configError(fmt.Errorf("bad"))))
	assert.Equal(t, 2, ExitCodeFor(fmt.Errorf("wrapped: %w", configError(fmt.Errorf("bad")))))
	assert.NoError(t, configError(nil))
}

func TestScheduleRun_HelpDocumentsFlagsAndExitCodes(t *testing.T) {
	for _, want := range []string{"--parallel", "--schedule", "0  every schedule", "1  partial failure", "2  config error"} {
		assert.Contains(t, scheduleRunCmd.Long, want)
	}
	assert.NotNil(t, scheduleRunCmd.Flags().Lookup("parallel"))
	assert.NotNil(t, scheduleRunCmd.Flags().Lookup("schedule"))
}

// US-001: schedule list shows every schedule's next run time.
func TestScheduleList_ShowsNextRun(t *testing.T) {
	dataDir := useScheduleConfig(t, runConfig(0))
	require.NoError(t, os.MkdirAll(filepath.Join(dataDir, ".state"), 0o755))
	last := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, ".state", "schedule_state.yaml"),
		[]byte("schedules:\n  weekly:\n    name: weekly\n    last_run: "+last+"\n    run_count: 1\n"), 0o644))

	var out bytes.Buffer
	scheduleListCmd.SetOut(&out)
	require.NoError(t, runScheduleList(scheduleListCmd, nil))
	rows := map[string]string{}
	for _, line := range strings.Split(out.String(), "\n") {
		if f := strings.Fields(line); len(f) > 0 {
			rows[f[0]] = line
		}
	}
	assert.Contains(t, rows["nightly"], "due now", "never run")
	assert.Contains(t, rows["weekly"], "2027-01-01T00:00:00Z", "next occurrence of the cron after the last run")
	assert.NotContains(t, rows["manual-only"], "due now", "manual schedules have no clock")
}
