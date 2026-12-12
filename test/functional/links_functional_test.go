// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mustFail(t *testing.T, dir string, args ...string) string {
	t.Helper()
	stdout, stderr, code := runGrctool(t, dir, args...)
	require.NotEqual(t, 0, code, "%v should fail\nstdout: %s\nstderr: %s", args, stdout, stderr)
	return stdout + stderr
}

// linkWorkspace has policy POL-0001, controls CC6.1 and AC-1, and task ET-0001
// answering AR-0001. Nothing is linked and no provider is configured.
func linkWorkspace(t *testing.T) string {
	t.Helper()
	dir := providerFreeWorkspace(t)
	mustRun(t, dir, "policy", "add", "--name", "Access Control Policy", "--framework", "SOC2")
	mustRun(t, dir, "control", "add", "--ref", "CC6.1", "--name", "Logical access", "--framework", "SOC2")
	mustRun(t, dir, "control", "add", "--ref", "AC-1", "--name", "Access policy", "--framework", "SOC2")
	mustRun(t, dir, "request", "add", "--period", "2026-Q4", "--statement", "Show the access list")
	mustRun(t, dir, "request", "task", "add", "--for", "AR-0001", "--name", "Access list")
	return dir
}

// dataSnapshot is every data file except lock files.
func dataSnapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	require.NoError(t, filepath.WalkDir(filepath.Join(dir, "data"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(path, ".lock") {
			return err
		}
		data, err := os.ReadFile(path)
		files[path] = string(data)
		return err
	}))
	return files
}

func taskRecord(t *testing.T, dir, ref string) map[string]any {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, "data", "docs", "evidence_tasks", "json", ref+"_*.json"))
	require.NoError(t, err)
	require.Len(t, matches, 1, "one record for %s", ref)
	data, err := os.ReadFile(matches[0])
	require.NoError(t, err)
	var record map[string]any
	require.NoError(t, json.Unmarshal(data, &record))
	return record
}

func views(t *testing.T, dir string) (control, policy, task string) {
	t.Helper()
	return mustRun(t, dir, "control", "view", "CC6.1"),
		mustRun(t, dir, "policy", "view", "POL-0001"),
		mustRun(t, dir, "evidence", "view", "ET-0001")
}

func TestLinks_LinkShowUnlink(t *testing.T) {
	dir := linkWorkspace(t)

	out := mustRun(t, dir, "control", "link", "CC-06.1", "--task", "ET0001", "--policy", "POL-0001")
	assert.Contains(t, out, "Linked CC6.1 to evidence task ET-0001")
	assert.Contains(t, out, "Linked CC6.1 to policy POL-0001")

	control, policy, task := views(t, dir)
	assert.Contains(t, control, "ET-0001 Access list")
	assert.Contains(t, control, "POL-0001 Access Control Policy")
	assert.Contains(t, policy, "CC6.1 Logical access")
	assert.Contains(t, task, "Logical access")
	assert.Contains(t, mustRun(t, dir, "tool", "evidence-task-details", "--task-ref", "ET-0001"), "CC6.1")

	before := dataSnapshot(t, dir)
	out = mustRun(t, dir, "control", "link", "CC6.1", "--task", "ET-0001", "--policy", "POL-0001")
	assert.Contains(t, out, "already linked")
	assert.Equal(t, before, dataSnapshot(t, dir), "linking twice changes nothing")

	out = mustRun(t, dir, "control", "unlink", "cc6.1", "--task", "ET-0001", "--policy", "POL-0001")
	assert.Contains(t, out, "Unlinked CC6.1 from evidence task ET-0001")
	assert.Contains(t, out, "Unlinked CC6.1 from policy POL-0001")
	control, policy, task = views(t, dir)
	assert.NotContains(t, control, "ET-0001")
	assert.NotContains(t, control, "POL-0001")
	assert.NotContains(t, policy, "Logical access")
	assert.NotContains(t, task, "Logical access")

	before = dataSnapshot(t, dir)
	assert.Contains(t, mustFail(t, dir, "control", "unlink", "CC6.1", "--task", "ET-0001"), "not linked")
	assert.Equal(t, before, dataSnapshot(t, dir))
}

func TestLinks_BadReferencesChangeNothing(t *testing.T) {
	dir := linkWorkspace(t)
	mustRun(t, dir, "control", "link", "CC6.1", "--task", "ET-0001")

	// Two stored controls that are the same reference under another spelling.
	controls := filepath.Join(dir, "data", "docs", "controls", "json")
	for i, ref := range []string{"SO-19", "SO19"} {
		body := fmt.Sprintf(`{"id":"twin-%d","reference_id":%q,"name":"Twin"}`, i, ref)
		require.NoError(t, os.WriteFile(filepath.Join(controls, fmt.Sprintf("%s_twin-%d_Twin.json", ref, i)), []byte(body), 0o600))
	}
	before := dataSnapshot(t, dir)

	cases := map[string]struct {
		args []string
		want string
	}{
		"unknown control":        {[]string{"link", "CC9.9", "--task", "ET-0001"}, "CC9.9"},
		"unknown task":           {[]string{"link", "AC-1", "--task", "ET-0099"}, "ET-0099"},
		"unknown policy":         {[]string{"link", "AC-1", "--policy", "POL-0099"}, "POL-0099"},
		"policy as control":      {[]string{"link", "POL-0001", "--task", "ET-0001"}, "is a policy"},
		"task as control":        {[]string{"link", "ET-0001", "--policy", "POL-0001"}, "is an evidence task"},
		"control as task":        {[]string{"link", "CC6.1", "--task", "AC-1"}, "is a control"},
		"policy as task":         {[]string{"link", "CC6.1", "--task", "POL-0001"}, "is a policy"},
		"task as policy":         {[]string{"link", "CC6.1", "--policy", "ET-0001"}, "is an evidence task"},
		"ambiguous control":      {[]string{"link", "SO-19", "--task", "ET-0001"}, "more than one control"},
		"no target":              {[]string{"link", "CC6.1"}, "--task"},
		"one good one bad":       {[]string{"link", "AC-1", "--task", "ET-0001", "--policy", "POL-0099"}, "POL-0099"},
		"one linked one missing": {[]string{"unlink", "CC6.1", "--task", "ET-0001", "--policy", "POL-0001"}, "not linked"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Contains(t, mustFail(t, dir, append([]string{"control"}, tc.args...)...), tc.want)
			assert.Equal(t, before, dataSnapshot(t, dir))
		})
	}
}

func TestLinks_SetAtCreation(t *testing.T) {
	dir := linkWorkspace(t)
	before := dataSnapshot(t, dir)
	mustFail(t, dir, "request", "task", "add", "--for", "AR-0001", "--name", "Other", "--control", "CC9.9")
	mustFail(t, dir, "policy", "add", "--name", "Other", "--control", "CC9.9")
	assert.Equal(t, before, dataSnapshot(t, dir), "an unknown control creates nothing")

	mustRun(t, dir, "request", "task", "add", "--for", "AR-0001", "--name", "Keys",
		"--control", "CC-06.1", "--control", "AC1", "--framework", "SOC2")
	task := mustRun(t, dir, "evidence", "view", "ET-0002")
	assert.Contains(t, task, "Logical access")
	assert.Contains(t, task, "Access policy")
	assert.Equal(t, "SOC2", taskRecord(t, dir, "ET-0002")["framework"])

	mustRun(t, dir, "request", "task", "edit", "ET-0001", "--framework", "ISO27001")
	assert.Equal(t, "ISO27001", taskRecord(t, dir, "ET-0001")["framework"])
	mustRun(t, dir, "request", "task", "edit", "ET-0001", "--framework", "SOC2")
	assert.Equal(t, "SOC2", taskRecord(t, dir, "ET-0001")["framework"])

	mustRun(t, dir, "policy", "add", "--name", "Key Policy", "--control", "CC6.1")
	assert.Contains(t, mustRun(t, dir, "policy", "view", "POL-0002"), "CC6.1 Logical access")
}

// Every existing reader of links sees one made by the new command.
func TestLinks_ExistingReadersSeeThem(t *testing.T) {
	dir := linkWorkspace(t)
	t.Run("before", func(t *testing.T) {
		assert.Contains(t, mustRun(t, dir, "lifecycle", "status"), "(none)")
		assert.Contains(t, mustRun(t, dir, "schedule", "run", "--control", "CC6.1", "--dry-run"), "No evidence tasks")
	})
	mustRun(t, dir, "control", "link", "CC6.1", "--task", "ET-0001", "--policy", "POL-0001")

	csv := filepath.Join(dir, "access.csv")
	require.NoError(t, os.WriteFile(csv, []byte("user,role\nana,admin\n"), 0o600))
	mustRun(t, dir, "tool", "evidence-writer", "--task-ref", "ET-0001", "--title", "Access list", "--file", csv, "--format", "csv", "--source-type", "manual")
	now := time.Now()
	window := fmt.Sprintf("%d-Q%d", now.Year(), (int(now.Month())-1)/3+1)

	t.Run("evidence review", func(t *testing.T) {
		out := mustRun(t, dir, "evidence", "review", "ET-0001", "--window", window)
		assert.Contains(t, out, "CC6.1 - Logical access")
	})
	t.Run("evidence evaluate", func(t *testing.T) {
		out := mustRun(t, dir, "evidence", "evaluate", "ET-0001", "--window", window, "--verbose")
		assert.Contains(t, out, "Addresses 1 control(s)")
	})
	t.Run("lifecycle status scope", func(t *testing.T) {
		// The task moves into the control's family.
		assert.Regexp(t, `CC\s+0\.0% \(0 of 2\)`, mustRun(t, dir, "lifecycle", "status"))
	})
	t.Run("schedule by control", func(t *testing.T) {
		assert.Contains(t, mustRun(t, dir, "schedule", "run", "--control", "CC6.1", "--dry-run"), "ET-0001")
	})
	t.Run("validate-data", func(t *testing.T) {
		out := mustRun(t, dir, "validate-data")
		assert.Regexp(t, `1/2 with policy links`, out)
		assert.NotContains(t, out, "references missing control")
	})
	t.Run("relationship tools", func(t *testing.T) {
		assert.Contains(t, mustRun(t, dir, "tool", "evidence-relationships", "--task-ref", "ET-0001"), "Logical access")
		assert.Contains(t, mustRun(t, dir, "evidence", "map"), "task-to-control/policy relationships: 1")
	})
	// generate reads a task's controls when it explains a provider-collected task.
	t.Run("evidence generate", func(t *testing.T) {
		matches, err := filepath.Glob(filepath.Join(dir, "data", "docs", "evidence_tasks", "json", "ET-0001_*.json"))
		require.NoError(t, err)
		record := taskRecord(t, dir, "ET-0001")
		record["aec_status"] = map[string]any{"status": "enabled"}
		record["collection_type"] = "Hybrid"
		data, err := json.Marshal(record)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(matches[0], data, 0o600))
		out := mustRun(t, dir, "evidence", "generate", "ET-0001", "--window", window)
		assert.Contains(t, out, "CC6.1: Logical access")
	})
}

func TestLinks_ParallelProcessesBothSucceed(t *testing.T) {
	dir := linkWorkspace(t)
	for i := range 4 {
		mustRun(t, dir, "request", "task", "add", "--for", "AR-0001", "--name", fmt.Sprintf("Task %d", i))
	}
	var wg sync.WaitGroup
	link := func(args ...string) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			stdout, stderr, code := runGrctool(t, dir, args...)
			assert.Equal(t, 0, code, "%v: %s %s", args, stdout, stderr)
		}()
	}
	// Both ends shared: two controls onto one task, and one policy gets both.
	link("control", "link", "CC6.1", "--task", "ET-0001", "--policy", "POL-0001")
	link("control", "link", "AC-1", "--task", "ET-0001", "--policy", "POL-0001")
	for i := 2; i <= 5; i++ {
		link("control", "link", "CC6.1", "--task", fmt.Sprintf("ET-%04d", i))
	}
	wg.Wait()

	task := mustRun(t, dir, "evidence", "view", "ET-0001")
	assert.Contains(t, task, "Logical access")
	assert.Contains(t, task, "Access policy")
	policy := mustRun(t, dir, "policy", "view", "POL-0001")
	assert.Contains(t, policy, "Logical access")
	assert.Contains(t, policy, "Access policy")
	control := mustRun(t, dir, "control", "view", "CC6.1")
	for i := 1; i <= 5; i++ {
		assert.Contains(t, control, fmt.Sprintf("ET-%04d", i))
	}
}

// For a record a provider knows, a link removed by hand stays removed when a
// later write carries it again. A record that exists only here has nothing
// recorded: what is imported is what it holds.
func TestLinks_RemovedLinkStaysRemovedWhenWrittenBack(t *testing.T) {
	for _, known := range []bool{true, false} {
		t.Run(fmt.Sprintf("known=%t", known), func(t *testing.T) {
			dir := linkWorkspace(t)
			if known {
				setStored(t, dir, "policies", map[string]any{"external_ids": map[string]any{"tugboat": "11"}})
			}
			mustRun(t, dir, "control", "link", "CC6.1", "--policy", "POL-0001")
			policies, err := filepath.Glob(filepath.Join(dir, "data", "docs", "policies", "json", "*.json"))
			require.NoError(t, err)
			require.Len(t, policies, 1)
			linked, err := os.ReadFile(policies[0])
			require.NoError(t, err)

			mustRun(t, dir, "control", "unlink", "CC6.1", "--policy", "POL-0001")
			file := filepath.Join(dir, "policy.json")
			require.NoError(t, os.WriteFile(file, linked, 0o600))
			mustRun(t, dir, "policy", "import", file)
			view := mustRun(t, dir, "policy", "view", "POL-0001")
			if known {
				assert.NotContains(t, view, "Logical access")
			} else {
				assert.Contains(t, view, "Logical access")
			}

			mustRun(t, dir, "control", "link", "CC6.1", "--policy", "POL-0001")
			assert.Contains(t, mustRun(t, dir, "policy", "view", "POL-0001"), "Logical access")
		})
	}
}

// syncedWorkspace is a workspace for a full `sync` from a fake Tugboat with one
// policy, one control (AC7) and one task (ET-0001). The task list answer, like
// the real one, carries no links.
func syncedWorkspace(t *testing.T) (*downloadFixture, string) {
	t.Helper()
	f, dir := newDownloadFixture(t)
	f.setBody("/api/policy/", `{"results":[{"id":"11","name":"Access Policy","framework":"SOC2"}],"num_pages":1}`)
	f.setBody("/api/org_control/", `{"results":[{"id":21,"name":"AC7 - Logical access","framework":"SOC2"}],"num_pages":1}`)
	f.setBody("/api/org_evidence/", `{"results":[{"id":328001,"name":"Access review","collection_interval":"quarter"}],"num_pages":1}`)
	return f, dir
}

func fullSync(t *testing.T, dir string) (string, error) {
	t.Helper()
	cmd := evidenceDownloadCommand(t, dir)
	// The helper builds an `evidence` command; sync takes its place.
	cmd.Args = append(cmd.Args[:len(cmd.Args)-1], "sync")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestLinks_FullSyncKeepsHandMadeChanges(t *testing.T) {
	_, dir := syncedWorkspace(t)
	out, err := fullSync(t, dir)
	require.NoError(t, err, "%s", out)
	mustRun(t, dir, "control", "add", "--ref", "AC-1", "--name", "Access policy", "--framework", "SOC2")
	mustRun(t, dir, "control", "link", "AC-1", "--task", "ET-0001", "--policy", "POL-0001")
	mustRun(t, dir, "control", "link", "AC7", "--task", "ET-0001", "--policy", "POL-0001")
	mustRun(t, dir, "control", "unlink", "AC7", "--task", "ET-0001")

	out, err = fullSync(t, dir)
	require.NoError(t, err, "%s", out)
	ac := mustRun(t, dir, "control", "view", "AC-1")
	assert.Contains(t, ac, "ET-0001")
	assert.Contains(t, ac, "POL-0001")
	synced := mustRun(t, dir, "control", "view", "AC7")
	assert.NotContains(t, synced, "ET-0001")
	assert.Contains(t, synced, "POL-0001")
}
