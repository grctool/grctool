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
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/lifecycle"
	"github.com/grctool/grctool/internal/scheduler"
	"github.com/grctool/grctool/internal/storage"
	"github.com/spf13/cobra"
)

// taskStateRecorder records evidence-task lifecycle state around a schedule
// run (FEAT-003: the scheduler triggers Scheduled -> Collecting).
//
//   - A task in "scheduled" moves to "collecting" when its collection starts.
//   - On success it moves to "collected"; on failure (or if it was skipped) it
//     returns to "scheduled" (collection_failed_retry).
//   - A task in any other state is collected but its state is left alone. All
//     other transitions are explicit commands, so a scheduled run never pulls
//     a task out of collected, validated, submitted, accepted or rejected.
//   - A task that is not in local storage has no state to record.
type taskStateRecorder struct {
	store *lifecycle.EntityStateStore
	sm    *lifecycle.StateMachine
	tasks map[string]recordedTask // canonical task key -> stored task

	mu      sync.Mutex
	started map[string]bool
	warns   []string
}

type recordedTask struct{ key, legacy string }

// newTaskStateRecorder loads the state file, so a corrupt one stops the run
// before any collection, and indexes the stored evidence tasks.
func newTaskStateRecorder(cfg *config.Config) (*taskStateRecorder, error) {
	store := lifecycle.NewEntityStateStore(scheduleStateDir(cfg))
	if _, err := store.Load(); err != nil {
		return nil, err
	}
	r := &taskStateRecorder{
		store:   store,
		sm:      lifecycle.NewEvidenceTaskStateMachine(),
		tasks:   map[string]recordedTask{},
		started: map[string]bool{},
	}
	st, err := storage.NewStorage(cfg.Storage)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize storage: %w", err)
	}
	tasks, err := st.GetAllEvidenceTasks()
	if err != nil {
		return nil, fmt.Errorf("loading evidence tasks: %w", err)
	}
	for _, t := range tasks {
		rt := recordedTask{key: lifecycle.EntityKey(t.ID, t.ReferenceID), legacy: t.LifecycleState}
		for _, k := range nonEmpty(t.ID, t.ReferenceID) {
			r.tasks[lifecycle.CanonicalTaskKey(k)] = rt
		}
	}
	return r, nil
}

func (r *taskStateRecorder) warn(format string, args ...interface{}) {
	r.mu.Lock()
	r.warns = append(r.warns, fmt.Sprintf(format, args...))
	r.mu.Unlock()
}

// TaskStarted implements scheduler.TaskObserver.
func (r *taskStateRecorder) TaskStarted(ref string) {
	canon := lifecycle.CanonicalTaskKey(ref)
	t, ok := r.tasks[canon]
	if !ok {
		return
	}
	f, err := r.store.Load()
	if err != nil {
		r.warn("%s: %v", ref, err)
		return
	}
	if f.Effective(lifecycle.EntityEvidenceTask, t.key, t.legacy, r.sm) != lifecycle.EvidenceScheduled {
		return
	}
	if _, err := r.store.Transition(r.sm, t.key, t.legacy, lifecycle.EvidenceCollecting, "schedule run started", time.Now()); err != nil {
		r.warn("%s: %v", ref, err)
		return
	}
	r.mu.Lock()
	r.started[canon] = true
	r.mu.Unlock()
}

// TaskFinished implements scheduler.TaskObserver.
func (r *taskStateRecorder) TaskFinished(ref string, status scheduler.TaskStatus) {
	canon := lifecycle.CanonicalTaskKey(ref)
	r.mu.Lock()
	started := r.started[canon]
	delete(r.started, canon)
	r.mu.Unlock()
	if !started {
		return
	}
	to, reason := lifecycle.EvidenceCollected, "collection succeeded"
	if status.Status != scheduler.TaskStatusOK {
		to, reason = lifecycle.EvidenceScheduled, "collection_failed_retry"
		if status.Error != "" {
			reason += ": " + status.Error
		}
	}
	t := r.tasks[canon]
	if _, err := r.store.Transition(r.sm, t.key, t.legacy, to, reason, time.Now()); err != nil {
		r.warn("%s: %v", ref, err)
	}
}

// report prints any state-recording problems collected during the run.
func (r *taskStateRecorder) report(w io.Writer) {
	for _, m := range r.warns {
		fmt.Fprintf(w, "Warning: could not record lifecycle state: %s\n", m)
	}
}

// executeRecordingState runs plan through orch and records evidence-task
// lifecycle state around each task. A corrupt lifecycle state file is an error
// returned before anything runs.
func executeRecordingState(cmd *cobra.Command, orch *scheduler.Orchestrator, plan *scheduler.CollectionPlan, parallel int) (*scheduler.CollectionSummary, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, configError(fmt.Errorf("failed to load config: %w", err))
	}
	rec, err := newTaskStateRecorder(cfg)
	if err != nil {
		return nil, err
	}
	orch.SetObserver(rec)
	defer orch.SetObserver(nil)
	summary := orch.ExecuteParallel(cmd.Context(), plan, collectToolExecutor, parallel)
	rec.report(cmd.ErrOrStderr())
	return summary, nil
}
