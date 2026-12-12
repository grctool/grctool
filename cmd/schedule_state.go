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
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/filelock"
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
//   - A task already in "collecting" when the run starts and that no other run
//     holds was left by an interrupted run: this run settles it the same way
//     (collected or scheduled) with a history reason saying so. If another
//     run is really collecting it, this run skips it and changes nothing.
//   - A task in any other state is collected but its state is left alone. All
//     other transitions are explicit commands, so a scheduled run never pulls
//     a task out of collected, validated, submitted, accepted or rejected.
//   - A task that is not in local storage has no state to record.
type taskStateRecorder struct {
	store *lifecycle.EntityStateStore
	sm    *lifecycle.StateMachine
	tasks map[string]recordedTask // canonical task key -> stored task

	mu    sync.Mutex
	runs  map[string]*taskRun // canonical task key -> task in this run
	warns []string
}

// taskRun is one task this run is collecting. owns is set when this run is
// responsible for settling the stored state; resumed when it took over a task
// that an interrupted run left in "collecting".
type taskRun struct {
	lock          *filelock.Lock
	owns, resumed bool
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
		store: store,
		sm:    lifecycle.NewEvidenceTaskStateMachine(),
		tasks: map[string]recordedTask{},
		runs:  map[string]*taskRun{},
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

// collectingSkip is the reason a task is skipped when another run holds it.
const collectingSkip = "skipped: another schedule run is collecting this task"

const resumedNote = "resumed interrupted collection"

// collectLock is the lock held for the whole collection of one task. It is a
// different file from the state file lock, so nothing blocks on a running
// collection tool. The kernel drops it if the process dies, which is how a
// task left in "collecting" by a crashed run is told apart from one that is
// really being collected.
func (r *taskStateRecorder) collectLockPath(key string) string {
	safe := strings.Map(func(c rune) rune {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' {
			return c
		}
		return '_'
	}, key)
	return filepath.Join(r.store.Dir(), "collecting", safe+".lock")
}

// TaskStarted implements scheduler.TaskObserver.
//
// It takes the task's collection lock without waiting. If another run holds
// it, that run is really collecting the task, so this run skips it and changes
// nothing. Otherwise a task in "scheduled" moves to "collecting", and a task
// already in "collecting" is a leftover from an interrupted run (nobody holds
// its lock): this run takes it over and settles it when it finishes.
func (r *taskStateRecorder) TaskStarted(ref string) string {
	canon := lifecycle.CanonicalTaskKey(ref)
	t, ok := r.tasks[canon]
	if !ok {
		return ""
	}
	lock, err := filelock.Acquire(r.collectLockPath(t.key), 0)
	if errors.Is(err, filelock.ErrTimeout) {
		return collectingSkip
	}
	if err != nil {
		r.warn("%s: %v", ref, err)
		return ""
	}
	f, err := r.store.Load()
	if err != nil {
		r.warn("%s: %v", ref, errors.Join(err, lock.Release()))
		return ""
	}
	run := &taskRun{lock: lock}
	switch f.Effective(lifecycle.EntityEvidenceTask, t.key, t.legacy, r.sm) {
	case lifecycle.EvidenceScheduled:
		if _, err := r.store.Transition(r.sm, t.key, t.legacy, lifecycle.EvidenceCollecting, "schedule run started", time.Now()); err != nil {
			r.warn("%s: %v", ref, err)
		} else {
			run.owns = true
		}
	case lifecycle.EvidenceCollecting:
		run.owns, run.resumed = true, true
	}
	r.mu.Lock()
	r.runs[canon] = run
	r.mu.Unlock()
	return ""
}

// TaskFinished implements scheduler.TaskObserver.
func (r *taskStateRecorder) TaskFinished(ref string, status scheduler.TaskStatus) {
	canon := lifecycle.CanonicalTaskKey(ref)
	r.mu.Lock()
	run := r.runs[canon]
	delete(r.runs, canon)
	r.mu.Unlock()
	if run == nil {
		return
	}
	defer func() {
		if err := run.lock.Release(); err != nil {
			r.warn("%s: %v", ref, err)
		}
	}()
	if !run.owns {
		return
	}
	to, reason := lifecycle.EvidenceCollected, "collection succeeded"
	if status.Status != scheduler.TaskStatusOK {
		to, reason = lifecycle.EvidenceScheduled, "collection_failed_retry"
		if status.Error != "" {
			reason += ": " + status.Error
		}
	}
	if run.resumed {
		reason += "; " + resumedNote
	}
	t := r.tasks[canon]
	if _, err := r.store.Transition(r.sm, t.key, t.legacy, to, reason, time.Now()); err != nil {
		r.warn("%s: %v", ref, err)
	}
}

// releaseAll drops any collection lock still held, such as after a panic.
func (r *taskStateRecorder) releaseAll() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, run := range r.runs {
		if err := run.lock.Release(); err != nil {
			r.warns = append(r.warns, fmt.Sprintf("%s: %v", k, err))
		}
		delete(r.runs, k)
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
	defer rec.releaseAll()
	summary := orch.ExecuteParallel(cmd.Context(), plan, collectToolExecutor, parallel)
	rec.report(cmd.ErrOrStderr())
	return summary, nil
}
