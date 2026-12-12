// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const syncedTask = `{"id":"327992","reference_id":"ET-0047","name":"Access review","collection_interval":"quarter","external_ids":{"tugboat":"327992"}}`

// requestWorkspace has one synced task and a configured provider that counts
// every call it receives.
func requestWorkspace(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	calls := &atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	writeWorkspaceFile(t, dir, ".grctool.yaml",
		"tugboat:\n  base_url: "+srv.URL+"\n  org_id: \"1\"\nstorage:\n  data_dir: \""+filepath.Join(dir, "data")+"\"\n")
	writeWorkspaceFile(t, dir, "data/docs/evidence_tasks/json/ET-0047_327992_Access_review.json", syncedTask)
	return dir, calls
}

type storedTask struct {
	ID          string            `json:"id"`
	Ref         string            `json:"reference_id"`
	Name        string            `json:"name"`
	Interval    string            `json:"collection_interval"`
	ExternalIDs map[string]string `json:"external_ids"`
}

// storedTasks reads the master-index evidence-task records.
func storedTasks(t *testing.T, dir string) []storedTask {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "data", "docs", "evidence_tasks", "json", "*.json"))
	require.NoError(t, err)
	var tasks []storedTask
	for _, file := range files {
		data, err := os.ReadFile(file)
		require.NoError(t, err)
		var task storedTask
		require.NoError(t, json.Unmarshal(data, &task))
		tasks = append(tasks, task)
	}
	return tasks
}

// US-129.1: recording requests does not create evidence tasks.
func TestFEAT013_RequestsAreNotTasks(t *testing.T) {
	dir, _ := requestWorkspace(t)
	for _, statement := range []string{"Access", "Backups", "Encryption"} {
		mustRun(t, dir, "request", "add", "--period", "2026-Q4", "--statement", statement)
	}
	list := mustRun(t, dir, "request", "list", "--period", "2026-Q4")
	for _, id := range []string{"AR-0001", "AR-0002", "AR-0003"} {
		assert.Contains(t, list, id)
	}
	tasks := storedTasks(t, dir)
	require.Len(t, tasks, 1)
	assert.Equal(t, "ET-0047", tasks[0].Ref)
}

// US-130.1: mapping stores the link and leaves the task's ids alone.
func TestFEAT013_MapKeepsTaskRecord(t *testing.T) {
	dir, calls := requestWorkspace(t)
	mustRun(t, dir, "request", "add", "--period", "2026-Q4", "--statement", "Access")
	mustRun(t, dir, "request", "map", "AR-0001", "ET-0047")

	assert.Contains(t, mustRun(t, dir, "request", "list", "--period", "2026-Q4"), "ET-0047")
	tasks := storedTasks(t, dir)
	require.Len(t, tasks, 1)
	assert.Equal(t, "327992", tasks[0].ID)
	assert.Equal(t, map[string]string{"tugboat": "327992"}, tasks[0].ExternalIDs)
	data, err := os.ReadFile(filepath.Join(dir, "data", "docs", "evidence_tasks", "json", "ET-0047_327992_Access_review.json"))
	require.NoError(t, err)
	assert.Equal(t, syncedTask, string(data), "the task file is untouched")
	assert.Zero(t, calls.Load())
}

// US-131.1 and US-133.3: a task added for a request takes the next ledger
// reference, is mapped to the request, and has no provider external id.
func TestFEAT013_TaskAddTakesLedgerReference(t *testing.T) {
	dir, calls := requestWorkspace(t)
	mustRun(t, dir, "request", "add", "--period", "2026-Q4", "--statement", "Backups")
	out := mustRun(t, dir, "request", "task", "add", "--for", "AR-0001", "--name", "Backup restores")
	assert.Contains(t, out, `"task_ref": "ET-0048"`)

	coverage := mustRun(t, dir, "request", "coverage", "--period", "2026-Q4")
	assert.Regexp(t, `mapped, no evidence\s+AR-0001\s+\[ET-0048\]`, coverage)
	ledger, err := os.ReadFile(filepath.Join(dir, "data", "docs", "evidence_task_registry.csv"))
	require.NoError(t, err)
	assert.Contains(t, string(ledger), "ET-0048")
	for _, task := range storedTasks(t, dir) {
		if task.Ref == "ET-0048" {
			assert.Empty(t, task.ExternalIDs)
			assert.True(t, strings.HasPrefix(task.ID, "local-"), task.ID)
		}
	}
	assert.Len(t, storedTasks(t, dir), 2)
	assert.Zero(t, calls.Load())
}

// US-131.3: a local edit changes the one record and writes nothing to a provider.
func TestFEAT013_TaskEditChangesOneRecord(t *testing.T) {
	dir, calls := requestWorkspace(t)
	mustRun(t, dir, "request", "add", "--period", "2026-Q4", "--statement", "Access")
	mustRun(t, dir, "request", "map", "AR-0001", "ET-0047")
	mustRun(t, dir, "request", "task", "edit", "ET-0047", "--name", "Quarterly access review", "--interval", "monthly")

	tasks := storedTasks(t, dir)
	require.Len(t, tasks, 1, "a rename leaves one file")
	assert.Equal(t, "Quarterly access review", tasks[0].Name)
	assert.Equal(t, "monthly", tasks[0].Interval)
	assert.Equal(t, "327992", tasks[0].ID)
	assert.Equal(t, map[string]string{"tugboat": "327992"}, tasks[0].ExternalIDs)
	assert.Zero(t, calls.Load())
}
