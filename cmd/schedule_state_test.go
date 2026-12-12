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
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/filelock"
	"github.com/grctool/grctool/internal/lifecycle"
	"github.com/grctool/grctool/internal/storage"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// seedRunTasks stores ET-1..ET-7 (matching runConfig) with the given legacy
// lifecycle_state per task number; unlisted tasks have none (scheduled).
func seedRunTasks(t *testing.T, legacy map[string]string) {
	t.Helper()
	cfg, err := config.Load()
	require.NoError(t, err)
	store, err := storage.NewStorage(cfg.Storage)
	require.NoError(t, err)
	for _, ref := range []string{"ET-1", "ET-2", "ET-3", "ET-4", "ET-5", "ET-6", "ET-7"} {
		require.NoError(t, store.SaveEvidenceTask(&domain.EvidenceTask{
			ID: "id-" + ref, ReferenceID: ref, Name: ref, LifecycleState: legacy[ref],
		}))
	}
}

func readTaskRecord(t *testing.T, dataDir, id string) *lifecycle.EntityRecord {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dataDir, ".state", "lifecycle_state.yaml"))
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(t, err)
	var f lifecycle.EntityStateFile
	require.NoError(t, yaml.Unmarshal(data, &f))
	return f.Record(lifecycle.EntityEvidenceTask, id)
}

func historyOf(r *lifecycle.EntityRecord) []string {
	var out []string
	for _, c := range r.History {
		out = append(out, string(c.From)+">"+string(c.To))
	}
	return out
}

// FEAT-003: the scheduler moves Scheduled -> Collecting when a task starts and
// Collecting -> Collected when it succeeds.
func TestScheduleRun_RecordsCollectingThenCollected(t *testing.T) {
	dataDir := useScheduleConfig(t, runConfig(1))
	seedRunTasks(t, nil)
	useStubExecutor(t)

	_, err := runSchedule(t, []string{"nightly"}, map[string]string{"output": "json"})
	require.NoError(t, err)

	for _, id := range []string{"id-ET-1", "id-ET-2", "id-ET-3"} {
		r := readTaskRecord(t, dataDir, id)
		require.NotNil(t, r, id)
		assert.Equal(t, lifecycle.EvidenceCollected, r.State, id)
		assert.Equal(t, []string{"scheduled>collecting", "collecting>collected"}, historyOf(r), id)
		assert.False(t, r.History[0].At.IsZero())
	}
	assert.Nil(t, readTaskRecord(t, dataDir, "id-ET-4"), "a task outside the schedule is untouched")
}

// A failed collection returns the task to scheduled (collection_failed_retry).
func TestScheduleRun_FailedCollectionReturnsToScheduled(t *testing.T) {
	dataDir := useScheduleConfig(t, runConfig(1))
	seedRunTasks(t, nil)
	useStubExecutor(t)

	_, err := runSchedule(t, []string{"broken"}, map[string]string{"output": "json"})
	require.Error(t, err)

	failed := readTaskRecord(t, dataDir, "id-ET-5")
	require.NotNil(t, failed)
	assert.Equal(t, lifecycle.EvidenceScheduled, failed.State)
	assert.Equal(t, []string{"scheduled>collecting", "collecting>scheduled"}, historyOf(failed))
	assert.Contains(t, failed.History[1].Reason, "collection_failed_retry")

	ok := readTaskRecord(t, dataDir, "id-ET-6")
	require.NotNil(t, ok)
	assert.Equal(t, lifecycle.EvidenceCollected, ok.State, "a failing task does not stop the others")
}

// A scheduled run collects evidence for a task that is already past
// scheduled, but never pulls it back or out of collected, validated,
// submitted, accepted or rejected: those transitions are explicit commands.
func TestScheduleRun_DoesNotMoveTasksPastScheduled(t *testing.T) {
	dataDir := useScheduleConfig(t, runConfig(1))
	seedRunTasks(t, map[string]string{"ET-1": "accepted", "ET-2": "validated", "ET-3": "submitted"})
	exec := useStubExecutor(t)

	_, err := runSchedule(t, []string{"nightly"}, map[string]string{"output": "json"})
	require.NoError(t, err)
	assert.Len(t, exec.ran, 3, "collection still runs for all three")

	for _, id := range []string{"id-ET-1", "id-ET-2", "id-ET-3"} {
		assert.Nil(t, readTaskRecord(t, dataDir, id), "%s state must not change", id)
	}
	r := statusJSON(t, nil, map[string]string{})
	got := map[string]string{}
	for _, e := range r.Entities {
		got[e.Ref] = e.State
	}
	assert.Equal(t, "accepted", got["ET-1"])
	assert.Equal(t, "validated", got["ET-2"])
	assert.Equal(t, "submitted", got["ET-3"])
}

// A rejected or collected task is not re-collected by the scheduler's state
// change either: only scheduled -> collecting is the scheduler's.
func TestScheduleRun_LeavesRejectedAndCollectedAlone(t *testing.T) {
	dataDir := useScheduleConfig(t, runConfig(1))
	seedRunTasks(t, map[string]string{"ET-1": "rejected", "ET-2": "collected"})
	useStubExecutor(t)

	_, err := runSchedule(t, []string{"nightly"}, map[string]string{"output": "json"})
	require.NoError(t, err)
	assert.Nil(t, readTaskRecord(t, dataDir, "id-ET-1"))
	assert.Nil(t, readTaskRecord(t, dataDir, "id-ET-2"))
	assert.NotNil(t, readTaskRecord(t, dataDir, "id-ET-3"), "the scheduled task did move")
}

// --dry-run changes nothing.
func TestScheduleRun_DryRunLeavesLifecycleStateAlone(t *testing.T) {
	dataDir := useScheduleConfig(t, runConfig(1))
	seedRunTasks(t, nil)
	exec := useStubExecutor(t)

	_, err := runSchedule(t, []string{"nightly"}, map[string]string{"dry-run": "true"})
	require.NoError(t, err)
	assert.Empty(t, exec.ran)
	_, statErr := os.Stat(filepath.Join(dataDir, ".state", "lifecycle_state.yaml"))
	assert.True(t, os.IsNotExist(statErr), "dry-run must not create the state file")
}

// A corrupt state file stops the run before any collection and is not rewritten.
func TestScheduleRun_CorruptLifecycleStateStopsBeforeCollecting(t *testing.T) {
	dataDir := useScheduleConfig(t, runConfig(1))
	seedRunTasks(t, nil)
	exec := useStubExecutor(t)
	path := filepath.Join(dataDir, ".state", "lifecycle_state.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	corrupt := []byte("entities: {unterminated")
	require.NoError(t, os.WriteFile(path, corrupt, 0o644))

	_, err := runSchedule(t, []string{"nightly"}, map[string]string{"output": "json"})
	require.Error(t, err)
	assert.Empty(t, exec.ran, "nothing may run against an unreadable state file")
	after, _ := os.ReadFile(path)
	assert.Equal(t, corrupt, after)
}

// The same recording applies to `schedule run --period`.
func TestScheduleRun_PeriodCycleRecordsLifecycleState(t *testing.T) {
	dataDir := useScheduleConfig(t, periodRunConfig("evidence_collection"))
	seedPeriodTasks(t)
	useStubExecutor(t)

	_, err := runSchedule(t, nil, map[string]string{"period": "soc2-2026", "output": "json"})
	require.Error(t, err, "ET-0002 fails")

	ok := readTaskRecord(t, dataDir, "1")
	require.NotNil(t, ok)
	assert.Equal(t, lifecycle.EvidenceCollected, ok.State)
	failed := readTaskRecord(t, dataDir, "2")
	require.NotNil(t, failed)
	assert.Equal(t, lifecycle.EvidenceScheduled, failed.State)
	assert.Equal(t, []string{"scheduled>collecting", "collecting>scheduled"}, historyOf(failed))
}

// A failed run prints its error, not the usage text. Cobra checks SilenceUsage
// on the command that ran, so every subcommand must set it.
func TestScheduleAndLifecycleSubcommands_SilenceUsage(t *testing.T) {
	for _, parent := range []*cobra.Command{scheduleCmd, lifecycleCmd} {
		require.NotEmpty(t, parent.Commands())
		for _, c := range parent.Commands() {
			assert.True(t, c.SilenceUsage, "%s %s", parent.Name(), c.Name())
		}
	}
}

// leaveCollecting puts a stored task in "collecting", as an interrupted run
// would have left it.
func leaveCollecting(t *testing.T, dataDir, id string) {
	t.Helper()
	st := lifecycle.NewEntityStateStore(filepath.Join(dataDir, ".state"))
	_, err := st.Transition(lifecycle.NewEvidenceTaskStateMachine(), id, "", lifecycle.EvidenceCollecting, "schedule run started", time.Now())
	require.NoError(t, err)
}

// A task left in collecting by an interrupted run is settled by the next run:
// collected on success, scheduled on failure, with a reason that says it
// resumed an interrupted collection.
func TestScheduleRun_ResumesInterruptedCollection(t *testing.T) {
	dataDir := useScheduleConfig(t, runConfig(1))
	seedRunTasks(t, nil)
	useStubExecutor(t)
	leaveCollecting(t, dataDir, "id-ET-1") // nightly, good tool
	leaveCollecting(t, dataDir, "id-ET-5") // broken, bad tool

	_, err := runSchedule(t, []string{"nightly"}, map[string]string{"output": "json", "force": "true"})
	require.NoError(t, err)
	ok := readTaskRecord(t, dataDir, "id-ET-1")
	assert.Equal(t, lifecycle.EvidenceCollected, ok.State)
	last := ok.History[len(ok.History)-1]
	assert.Equal(t, lifecycle.EvidenceCollecting, last.From)
	assert.Contains(t, last.Reason, "resumed interrupted collection")

	_, err = runSchedule(t, []string{"broken"}, map[string]string{"output": "json", "force": "true"})
	require.Error(t, err)
	bad := readTaskRecord(t, dataDir, "id-ET-5")
	assert.Equal(t, lifecycle.EvidenceScheduled, bad.State)
	last = bad.History[len(bad.History)-1]
	assert.Contains(t, last.Reason, "collection_failed_retry")
	assert.Contains(t, last.Reason, "resumed interrupted collection")
}

// A second run that starts while the first is really collecting the task does
// not collect it and does not touch its state; its other tasks still run.
func TestScheduleRun_SkipsTaskAnotherRunIsCollecting(t *testing.T) {
	dataDir := useScheduleConfig(t, runConfig(1))
	seedRunTasks(t, nil)
	exec := useStubExecutor(t)
	exec.record = true
	leaveCollecting(t, dataDir, "id-ET-1")

	// The first run is alive: it holds the task's collection lock.
	rec := &taskStateRecorder{store: lifecycle.NewEntityStateStore(filepath.Join(dataDir, ".state"))}
	held, err := filelock.Acquire(rec.collectLockPath("id-ET-1"), time.Second)
	require.NoError(t, err)

	out, err := runSchedule(t, []string{"nightly"}, map[string]string{"output": "json", "force": "true"})
	require.NoError(t, err, out)
	assert.NotContains(t, strings.Join(exec.calls, ","), "ET-1:", "the held task's tools do not run")
	assert.Contains(t, strings.Join(exec.calls, ","), "ET-2:")
	r := readTaskRecord(t, dataDir, "id-ET-1")
	assert.Equal(t, lifecycle.EvidenceCollecting, r.State)
	assert.Len(t, r.History, 1, "state untouched")
	assert.Equal(t, lifecycle.EvidenceCollected, readTaskRecord(t, dataDir, "id-ET-2").State)
	var statuses []string
	for _, rr := range scheduleRecords(t, out) {
		for _, ts := range rr.Tasks {
			statuses = append(statuses, ts.TaskRef+"="+ts.Status)
		}
	}
	assert.Contains(t, statuses, "ET-1=skipped")

	// The first run ends (or dies): the lock is free and the next run resumes.
	require.NoError(t, held.Release())
	_, err = runSchedule(t, []string{"nightly"}, map[string]string{"output": "json", "force": "true"})
	require.NoError(t, err)
	assert.Equal(t, lifecycle.EvidenceCollected, readTaskRecord(t, dataDir, "id-ET-1").State)
}
