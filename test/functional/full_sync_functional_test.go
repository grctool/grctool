// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

// A full Tugboat sync of many records: ended in the middle, and with edits
// made while it runs.

package functional

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var fullKinds = map[string]string{
	"policies": "policy_registry.csv", "controls": "control_registry.csv", "evidence_tasks": "evidence_task_registry.csv",
}

// serveMany answers with count records of each kind. The first answer carries
// guidance, and a later one only names and a description.
func serveMany(t *testing.T, f *downloadFixture, count int, description string, full bool) {
	t.Helper()
	var policies, controls, tasks []map[string]any
	for i := range count {
		policy := map[string]any{"id": 1000 + i, "name": fmt.Sprintf("Policy %d", i), "summary": description}
		control := map[string]any{"id": 2000 + i, "name": fmt.Sprintf("Control %d", i), "body": description}
		task := map[string]any{"id": 3000 + i, "name": fmt.Sprintf("Task %d", i), "description": description, "collection_interval": "year"}
		if full {
			policy["details"], control["help"], task["guidance"] = "kept", "kept", "kept"
			task["parent_org_controls"] = []any{map[string]any{"id": 2000 + i, "name": fmt.Sprintf("Control %d", i)}}
		}
		policies, controls, tasks = append(policies, policy), append(controls, control), append(tasks, task)
	}
	for path, results := range map[string]any{"/api/policy/": policies, "/api/org_control/": controls, "/api/org_evidence/": tasks} {
		body, err := json.Marshal(map[string]any{"results": results, "num_pages": 1})
		require.NoError(t, err)
		f.setBody(path, string(body))
	}
}

// manyWorkspace is a workspace without any record, whose client does not wait
// between requests.
func manyWorkspace(t *testing.T) (*downloadFixture, string) {
	t.Helper()
	f, dir := newDownloadFixture(t)
	require.NoError(t, os.RemoveAll(filepath.Join(dir, "data", "docs")))
	path := filepath.Join(dir, ".grctool.yaml")
	body, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(body), "{base_url", "{rate_limit: 100000, base_url", 1)), 0o600))
	return f, dir
}

// storedReferences returns the references in the files by kind and ID, and
// fails on one that two files hold or a record that two files hold.
func storedReferences(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for kind := range fullKinds {
		holders := map[string]string{}
		for path, body := range contents(t, recordPaths(t, dir, kind)) {
			var record map[string]any
			require.NoError(t, json.Unmarshal([]byte(body), &record), path)
			id, ref := record["id"].(string), record["reference_id"].(string)
			require.Empty(t, holders[ref], "%s is in two files", ref)
			require.Empty(t, out[kind+"/"+id], "%s is in two files", id)
			holders[ref], out[kind+"/"+id] = id, ref
		}
	}
	return out
}

func TestFullSync_AnEndedRunIsFinishedByTheNext(t *testing.T) {
	const count = 60
	atEachMoment(t, func(t *testing.T, i int) bool {
		f, dir := manyWorkspace(t)
		serveMany(t, f, count, "first", true)
		description := "first"
		if i%4 > 1 { // a repeated sync, which rewrites what is there
			requireSync(t, dir)
			mustRun(t, dir, "control", "link", "C1", "--task", "ET-0002")
			mustRun(t, dir, "control", "unlink", "C1", "--task", "ET-0001")
			description = "second"
			serveMany(t, f, count, description, false)
		}
		earlier := storedReferences(t, dir)
		var out bytes.Buffer
		cmd := grctoolProcess(t, dir, &out, "sync")
		require.NoError(t, cmd.Start())
		ended := make(chan error, 1)
		go func() { ended <- cmd.Wait() }()
		written := func() (n int) {
			for kind := range fullKinds {
				for _, path := range recordPaths(t, dir, kind) {
					if body, err := os.ReadFile(path); err == nil && strings.Contains(string(body), `"`+description+`"`) {
						n++
					}
				}
			}
			return n
		}
		inMiddle := false
		for running := true; running; {
			select {
			case err := <-ended:
				require.NoError(t, err, out.String())
				running = false
			default:
				if written() > i*3*count/killMoments {
					require.NoError(t, cmd.Process.Signal(signalFor(i)))
					inMiddle, running = <-ended != nil, false
				}
				time.Sleep(200 * time.Microsecond)
			}
		}
		stored := storedReferences(t, dir)
		for id, ref := range earlier {
			require.Equal(t, ref, stored[id], id)
		}

		requireSync(t, dir)

		after := storedReferences(t, dir)
		require.Len(t, after, 3*count)
		for id, ref := range stored {
			require.Equal(t, ref, after[id], id)
		}
		for kind, ledger := range fullKinds {
			for name, record := range records(t, dir, kind, ledger) {
				field := map[string]string{"policies": "summary", "controls": "description", "evidence_tasks": "description"}[kind]
				kept := map[string]string{"policies": "content", "controls": "help", "evidence_tasks": "guidance"}[kind]
				require.Equal(t, description, record[field], name)
				require.Equal(t, "kept", record[kept], name)
			}
		}
		if description == "second" {
			require.Equal(t, `["2001","2000"]`, fieldJSON(t, storedRecord(t, dir, "evidence_tasks", "3001"), "controls"))
			require.NotContains(t, fieldJSON(t, storedRecord(t, dir, "evidence_tasks", "3000"), "controls"), "2000")
		}
		return inMiddle
	})
}

func TestFullSync_EditsDuringTheRunAreKept(t *testing.T) {
	const count = 90 // one page; the fixture has no second
	f, dir := manyWorkspace(t)
	serveMany(t, f, count, "first", true)
	requireSync(t, dir)
	serveMany(t, f, count, "second", false)

	path := func(id string) string {
		for _, path := range recordPaths(t, dir, "evidence_tasks") {
			if strings.Contains(filepath.Base(path), "_"+id+"_") {
				return path
			}
		}
		t.Fatal("no file of task " + id)
		return ""
	}
	edit := func(id, field, value string) {
		body, err := os.ReadFile(path(id))
		require.NoError(t, err)
		record := map[string]any{}
		require.NoError(t, json.Unmarshal(body, &record))
		record[field] = value
		writeEntity(t, path(id), record)
	}

	// Another grctool changes links while the tasks are being fetched, between
	// two locked steps of the sync.
	f.mu.Lock()
	tasks := f.paths["/api/org_evidence/"]
	var once sync.Once
	f.paths["/api/org_evidence/"] = func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.RawQuery, "org_controls") {
			once.Do(func() {
				mustRun(t, dir, "control", "link", "C1", "--task", "ET-0002", "--policy", "POL-0003")
				mustRun(t, dir, "control", "unlink", "C1", "--task", "ET-0001")
				edit("3010", "guidance", "edited between")
			})
		}
		tasks(w, r)
	}
	f.mu.Unlock()

	first, last, moved := path("3000"), path("3089"), path("3088")
	var out bytes.Buffer
	cmd := grctoolProcess(t, dir, &out, "sync")
	require.NoError(t, cmd.Start())
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(200 * time.Microsecond) {
		require.True(t, time.Now().Before(deadline), out.String())
		if body, err := os.ReadFile(first); err == nil && strings.Contains(string(body), "second") {
			break
		}
	}
	// The sync holds the lock and is storing the tasks. An editor does not ask
	// for the lock; a grctool waits for it.
	edit("3089", "guidance", "edited by hand")
	require.NoError(t, os.Rename(moved, filepath.Join(filepath.Dir(moved), "mine.json")))
	body, err := os.ReadFile(last)
	require.NoError(t, err)
	require.Contains(t, string(body), "first", "the edit came too late to show anything")
	mustRun(t, dir, "control", "link", "C2", "--task", "ET-0090")
	require.NoError(t, cmd.Wait(), out.String())

	require.Len(t, storedReferences(t, dir), 3*count)
	assert.Equal(t, "edited by hand", storedRecord(t, dir, "evidence_tasks", "3089")["guidance"])
	assert.Equal(t, "edited between", storedRecord(t, dir, "evidence_tasks", "3010")["guidance"])
	assert.Equal(t, "second", storedRecord(t, dir, "evidence_tasks", "3089")["description"])
	assert.Equal(t, "kept", storedRecord(t, dir, "evidence_tasks", "3088")["guidance"])
	assert.NoFileExists(t, filepath.Join(filepath.Dir(moved), "mine.json"))
	for id, want := range map[string]string{"3000": `[]`, "3001": `["2001","2000"]`, "3089": `["2089","2001"]`} {
		got := fieldJSON(t, storedRecord(t, dir, "evidence_tasks", id), "controls")
		if got == "null" {
			got = "[]"
		}
		assert.Equal(t, want, got, id)
	}
	assert.Contains(t, fieldJSON(t, storedRecord(t, dir, "policies", "1002"), "controls"), `"2000"`)
}
