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
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/lifecycle"
	"github.com/grctool/grctool/internal/storage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func lifecycleStateFilePath(t *testing.T) string {
	t.Helper()
	cfg, err := config.Load()
	require.NoError(t, err)
	return filepath.Join(scheduleStateDir(cfg), "lifecycle_state.yaml")
}

func transitionCLI(t *testing.T, reason string, args ...string) (string, error) {
	t.Helper()
	require.NoError(t, lifecycleTransitionCmd.Flags().Set("reason", reason))
	t.Cleanup(func() { _ = lifecycleTransitionCmd.Flags().Set("reason", "") })
	var out bytes.Buffer
	lifecycleTransitionCmd.SetOut(&out)
	lifecycleTransitionCmd.SetErr(&out)
	err := runLifecycleTransition(lifecycleTransitionCmd, args)
	return out.String(), err
}

func taskState(t *testing.T, ref string) (string, bool) {
	t.Helper()
	r := statusJSON(t, nil, map[string]string{})
	for _, e := range r.Entities {
		if e.Ref == ref {
			return e.State, e.Complete != nil && *e.Complete
		}
	}
	t.Fatalf("entity %s not in status", ref)
	return "", false
}

// Transitions are stored in .state/lifecycle_state.yaml with from, to, a UTC
// time and a reason. The entity's own JSON is left alone.
func TestLifecycleTransition_RecordsInStateFile(t *testing.T) {
	useScheduleConfig(t, statusConfig)
	seedStatusData(t)

	_, err := transitionCLI(t, "auditor sign-off", "policy", "POL-2", "review")
	require.NoError(t, err)

	data, err := os.ReadFile(lifecycleStateFilePath(t))
	require.NoError(t, err)
	var f lifecycle.EntityStateFile
	require.NoError(t, yaml.Unmarshal(data, &f))
	rec := f.Record(lifecycle.EntityPolicy, "p2")
	require.NotNil(t, rec)
	assert.Equal(t, lifecycle.PolicyReview, rec.State)
	require.Len(t, rec.History, 1)
	assert.Equal(t, lifecycle.PolicyDraft, rec.History[0].From)
	assert.Equal(t, lifecycle.PolicyReview, rec.History[0].To)
	assert.Equal(t, "auditor sign-off", rec.History[0].Reason)
	assert.Equal(t, time.UTC, rec.History[0].At.Location())
	assert.WithinDuration(t, time.Now(), rec.History[0].At, time.Minute)

	cfg, _ := config.Load()
	store, err := storage.NewStorage(cfg.Storage)
	require.NoError(t, err)
	p, err := store.GetPolicy("p2")
	require.NoError(t, err)
	assert.Equal(t, "draft", p.LifecycleState, "entity JSON is not rewritten")

	st, _ := taskState(t, "POL-2")
	assert.Equal(t, "review", st)
}

// An old entity file with lifecycle_state in its JSON is still read, can be
// transitioned from, and loses to a newer value in .state/.
func TestLifecycleState_LegacyJSONStillRead(t *testing.T) {
	useScheduleConfig(t, statusConfig)
	seedStatusData(t) // seeds p1 as "published" in the entity JSON

	st, complete := taskState(t, "POL-1")
	assert.Equal(t, "published", st)
	assert.True(t, complete)

	// Transition starts from the legacy value and records it as "from".
	_, err := transitionCLI(t, "revise", "policy", "POL-1", "review")
	require.NoError(t, err)
	st, complete = taskState(t, "POL-1")
	assert.Equal(t, "review", st, ".state wins over the legacy JSON value")
	assert.False(t, complete)

	data, err := os.ReadFile(lifecycleStateFilePath(t))
	require.NoError(t, err)
	var f lifecycle.EntityStateFile
	require.NoError(t, yaml.Unmarshal(data, &f))
	assert.Equal(t, lifecycle.PolicyPublished, f.Record(lifecycle.EntityPolicy, "p1").History[0].From)
}

// A state file that cannot be parsed is an error that names the file. It is
// not treated as empty and is not overwritten.
func TestLifecycleState_CorruptFileIsAnErrorAndUntouched(t *testing.T) {
	useScheduleConfig(t, statusConfig)
	seedStatusData(t)
	path := lifecycleStateFilePath(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	corrupt := []byte("entities: [this is: not valid\n  yaml")
	require.NoError(t, os.WriteFile(path, corrupt, 0o644))

	_, err := runLifecycleStatusCLI(t, nil, map[string]string{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "lifecycle_state.yaml")
	assert.Contains(t, err.Error(), "corrupt")

	_, err = runLifecycleStatusCLI(t, nil, map[string]string{"output": "json"})
	require.Error(t, err)

	_, err = transitionCLI(t, "", "policy", "POL-2", "review")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "corrupt")

	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, corrupt, after, "corrupt file must not be rewritten")
}

// Accepted -> scheduled (next_period) keeps a transition record and the task
// still counts as complete; a later rejection ends that.
func TestLifecycleTransition_AcceptedToScheduledStaysComplete(t *testing.T) {
	useScheduleConfig(t, statusConfig)
	seedStatusData(t) // ET-1 accepted via legacy JSON

	before := statusJSON(t, nil, map[string]string{})

	_, err := transitionCLI(t, "next_period", "evidence_task", "ET-1", "scheduled")
	require.NoError(t, err)
	st, complete := taskState(t, "ET-1")
	assert.Equal(t, "scheduled", st)
	assert.True(t, complete, "an accepted task still counts as complete after moving to the next period")
	after := statusJSON(t, nil, map[string]string{})
	assert.Equal(t, before.Summary.Overall.Complete, after.Summary.Overall.Complete)

	_, err = transitionCLI(t, "", "evidence_task", "ET-1", "collecting")
	require.NoError(t, err)
	_, complete = taskState(t, "ET-1")
	assert.True(t, complete)

	data, err := os.ReadFile(lifecycleStateFilePath(t))
	require.NoError(t, err)
	var f lifecycle.EntityStateFile
	require.NoError(t, yaml.Unmarshal(data, &f))
	h := f.Record(lifecycle.EntityEvidenceTask, "t1").History
	require.Len(t, h, 2)
	assert.Equal(t, lifecycle.EvidenceAccepted, h[0].From)
	assert.Equal(t, lifecycle.EvidenceScheduled, h[0].To)
	assert.Equal(t, "next_period", h[0].Reason)
	assert.False(t, h[0].At.IsZero())

	// Not accepted -> scheduled -> collecting -> collected -> validated ->
	// submitted -> rejected: the earlier acceptance no longer counts.
	for _, to := range []string{"collected", "validated", "submitted", "rejected"} {
		_, err = transitionCLI(t, "", "evidence_task", "ET-1", to)
		require.NoError(t, err, to)
	}
	_, complete = taskState(t, "ET-1")
	assert.False(t, complete, "rejection ends the earlier acceptance")
}

// A sync rewrites the entity JSON without lifecycle_state; the state file is
// what status reads, so nothing is lost.
func TestLifecycleState_SurvivesEntityRewrite(t *testing.T) {
	useScheduleConfig(t, statusConfig)
	seedStatusData(t)
	_, err := transitionCLI(t, "", "evidence_task", "ET-3", "collecting")
	require.NoError(t, err)

	cfg, _ := config.Load()
	store, err := storage.NewStorage(cfg.Storage)
	require.NoError(t, err)
	require.NoError(t, store.SaveEvidenceTask(&domain.EvidenceTask{ID: "t3", ReferenceID: "ET-3", Name: "Account list (resynced)", Framework: "ISO27001", Controls: []string{"c3"}}))

	st, _ := taskState(t, "ET-3")
	assert.Equal(t, "collecting", st)
}
