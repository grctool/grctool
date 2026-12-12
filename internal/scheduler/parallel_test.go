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
	"context"
	"fmt"
	"os"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/testhelpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func parallelMappings(n int) []TaskToolMapping {
	m := make([]TaskToolMapping, n)
	for i := range m {
		m[i] = TaskToolMapping{TaskRef: fmt.Sprintf("ET-%04d", i+1), Tools: []string{fmt.Sprintf("tool-%d", i+1)}}
	}
	return m
}

// US-007: --parallel lets tasks run at once.
func TestExecuteParallel_TasksRunConcurrently(t *testing.T) {
	const n = 4
	o := NewOrchestrator(parallelMappings(n), testhelpers.NewStubLogger())

	var arrived sync.WaitGroup
	arrived.Add(n)
	release := make(chan struct{})
	go func() { arrived.Wait(); close(release) }()

	exec := func(_ context.Context, _ string, _ map[string]interface{}) (string, error) {
		arrived.Done()
		select {
		case <-release:
			return "ok", nil
		case <-time.After(5 * time.Second):
			return "", fmt.Errorf("tasks did not overlap")
		}
	}
	summary := o.ExecuteParallel(context.Background(), o.BuildPlan(nil), exec, n)

	assert.Equal(t, n, summary.Succeeded, "all four tasks must be inside the executor at the same moment")
	assert.Zero(t, summary.Failed)
}

// US-007: parallel is a bound, and the default is sequential.
func TestExecuteParallel_RespectsBound(t *testing.T) {
	tests := map[string]struct {
		parallel int
		wantMax  int32
	}{
		"zero means sequential":     {parallel: 0, wantMax: 1},
		"negative means sequential": {parallel: -3, wantMax: 1},
		"one":                       {parallel: 1, wantMax: 1},
		"two":                       {parallel: 2, wantMax: 2},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			o := NewOrchestrator(parallelMappings(8), testhelpers.NewStubLogger())
			var running, peak int32
			exec := func(_ context.Context, _ string, _ map[string]interface{}) (string, error) {
				cur := atomic.AddInt32(&running, 1)
				for {
					p := atomic.LoadInt32(&peak)
					if cur <= p || atomic.CompareAndSwapInt32(&peak, p, cur) {
						break
					}
				}
				time.Sleep(10 * time.Millisecond)
				atomic.AddInt32(&running, -1)
				return "ok", nil
			}
			o.ExecuteParallel(context.Background(), o.BuildPlan(nil), exec, tt.parallel)
			assert.LessOrEqual(t, atomic.LoadInt32(&peak), tt.wantMax)
			if tt.wantMax > 1 {
				assert.Equal(t, tt.wantMax, atomic.LoadInt32(&peak), "workers should be used")
			}
		})
	}
}

// US-003 and US-007: a failing task does not stop the others, and each task
// reports its own status, in plan order, however they finish.
func TestExecuteParallel_FailureIsolatedAndPerTaskStatus(t *testing.T) {
	mappings := []TaskToolMapping{
		{TaskRef: "ET-0001", Tools: []string{"good"}},
		{TaskRef: "ET-0002", Tools: []string{"bad", "never-runs"}},
		{TaskRef: "ET-0003", Tools: []string{"good"}},
		{TaskRef: "ET-0004", Tools: []string{"good", "good-too"}},
	}
	o := NewOrchestrator(mappings, testhelpers.NewStubLogger())
	exec := func(_ context.Context, tool string, _ map[string]interface{}) (string, error) {
		if tool == "bad" {
			return "", fmt.Errorf("boom")
		}
		if tool == "never-runs" {
			t.Error("tool after a failure in the same task must not run")
		}
		return "ok", nil
	}

	for _, parallel := range []int{1, 4} {
		summary := o.ExecuteParallel(context.Background(), o.BuildPlan(nil), exec, parallel)

		require.Len(t, summary.Tasks, 4)
		assert.Equal(t, []TaskStatus{
			{TaskRef: "ET-0001", Status: TaskStatusOK},
			{TaskRef: "ET-0002", Status: TaskStatusFailed, Error: "bad: boom"},
			{TaskRef: "ET-0003", Status: TaskStatusOK},
			{TaskRef: "ET-0004", Status: TaskStatusOK},
		}, summary.Tasks, "parallel=%d", parallel)
		assert.Equal(t, 4, summary.Succeeded, "parallel=%d", parallel)
		assert.Equal(t, 1, summary.Failed)
		assert.Equal(t, 1, summary.Skipped)

		var order []string
		for _, r := range summary.Results {
			order = append(order, r.TaskRef+"/"+r.ToolName)
		}
		assert.Equal(t, []string{
			"ET-0001/good", "ET-0002/bad", "ET-0002/never-runs", "ET-0003/good", "ET-0004/good", "ET-0004/good-too",
		}, order, "results are in plan order, parallel=%d", parallel)
	}
}

func TestExecuteParallel_CancelledContextSkipsTasks(t *testing.T) {
	o := NewOrchestrator(parallelMappings(3), testhelpers.NewStubLogger())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	summary := o.ExecuteParallel(ctx, o.BuildPlan(nil), successExecutor, 2)
	require.Len(t, summary.Tasks, 3)
	for _, ts := range summary.Tasks {
		assert.Equal(t, TaskStatusSkipped, ts.Status)
	}
	assert.Equal(t, 3, summary.Skipped)
}

// US-007: parallel runs must not lose or corrupt schedule state.
func TestScheduler_ConcurrentStateUpdatesAreNotLost(t *testing.T) {
	dir := t.TempDir()
	const n = 24
	var cfgs []config.ScheduleConfig
	for i := 0; i < n; i++ {
		cfgs = append(cfgs, config.ScheduleConfig{Name: fmt.Sprintf("s%02d", i), Cron: "0 0 * * *", Enabled: true})
	}
	// Separate Scheduler values over one state directory, as parallel
	// schedule runs would use.
	var wg sync.WaitGroup
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			s := NewScheduler(cfgs, dir, testhelpers.NewStubLogger())
			name := cfgs[i].Name
			if i%2 == 0 {
				assert.NoError(t, s.MarkCompleted(name, now))
			} else {
				assert.NoError(t, s.MarkFailed(name, now, "boom"))
			}
			// Two more updates to one shared name.
			assert.NoError(t, s.MarkCompleted("shared", now))
		}(i)
	}
	wg.Wait()

	state, err := NewScheduler(cfgs, dir, testhelpers.NewStubLogger()).GetStatus()
	require.NoError(t, err, "state file must parse after concurrent writes")
	for i := 0; i < n; i++ {
		ss, ok := state.Schedules[cfgs[i].Name]
		require.True(t, ok, "schedule %s lost", cfgs[i].Name)
		assert.Equal(t, 1, ss.RunCount)
		if i%2 == 0 {
			assert.Empty(t, ss.LastError)
		} else {
			assert.Equal(t, "boom", ss.LastError)
		}
	}
	require.Contains(t, state.Schedules, "shared")
	assert.Equal(t, n, state.Schedules["shared"].RunCount, "every update to one schedule is counted")

	entries, err := filepathGlob(dir)
	require.NoError(t, err)
	assert.Equal(t, []string{stateFileName, stateFileName + ".lock"}, entries, "only the state file and its lock file remain, no temp files")
}

func filepathGlob(dir string) ([]string, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	return names, nil
}

// Review finding 1: mappings match task references however they are written.
func TestOrchestrator_TaskRefsAreNormalized(t *testing.T) {
	o := NewOrchestrator([]TaskToolMapping{{TaskRef: "ET-0001", Tools: []string{"x"}}}, testhelpers.NewStubLogger())
	assert.Len(t, o.BuildPlan([]string{"et1"}).Tasks, 1)
	m, ok := o.GetMappingForTask("ET-1")
	require.True(t, ok)
	assert.Equal(t, "ET-0001", m.TaskRef)
}

// Review finding 4: task-scoped tools need task_ref, and each run owns its map.
func TestExecute_PassesTaskRefToEveryTool(t *testing.T) {
	o := NewOrchestrator([]TaskToolMapping{
		{TaskRef: "ET-0001", Tools: []string{"a", "b"}},
		{TaskRef: "ET-0002", Tools: []string{"a"}},
	}, testhelpers.NewStubLogger())
	var mu sync.Mutex
	got := map[string]string{}
	var maps []map[string]interface{}
	exec := func(_ context.Context, tool string, p map[string]interface{}) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		ref, _ := p["task_ref"].(string)
		got[ref+"/"+tool] = ref
		maps = append(maps, p)
		return "", nil
	}
	o.ExecuteParallel(context.Background(), o.BuildPlan(nil), exec, 2)
	assert.Equal(t, map[string]string{"ET-0001/a": "ET-0001", "ET-0001/b": "ET-0001", "ET-0002/a": "ET-0002"}, got)
	require.Len(t, maps, 3)
	seen := map[uintptr]bool{}
	for _, m := range maps {
		ptr := reflect.ValueOf(m).Pointer()
		assert.False(t, seen[ptr], "two runs share one params map")
		seen[ptr] = true
	}
}

// A task named by two mappings (different spellings, different schedules) runs
// only the tools of the schedule being run.
func TestBuildPlanForSchedule_UsesOnlyThatSchedulesMappings(t *testing.T) {
	o := NewOrchestrator([]TaskToolMapping{
		{TaskRef: "ET-1", Tools: []string{"list"}, Schedule: "a"},
		{TaskRef: "ET-0001", Tools: []string{"details"}, Schedule: "b"},
		{TaskRef: "et1", Tools: []string{"dup"}, Schedule: "b"},
	}, testhelpers.NewStubLogger())

	a := o.BuildPlanForSchedule("a")
	require.Len(t, a.Tasks, 1)
	assert.Equal(t, "list", a.Tasks[0].Tools[0].ToolName)

	b := o.BuildPlanForSchedule("b")
	require.Len(t, b.Tasks, 1, "same task twice in one schedule is planned once")
	assert.Equal(t, "details", b.Tasks[0].Tools[0].ToolName)
	assert.Empty(t, o.BuildPlanForSchedule("none").Tasks)
}
