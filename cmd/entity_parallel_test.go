// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Finding 1: separate processes must not issue one reference twice or lose work.
// This runs the built binary, because the race is between processes.
func TestParallelProcesses_IssueDistinctReferences(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the binary")
	}
	work := t.TempDir()
	bin := filepath.Join(work, "grctool")
	build := exec.Command("go", "build", "-o", bin, "..")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	dataDir := filepath.Join(work, "data")
	cfg := filepath.Join(work, ".grctool.yaml")
	require.NoError(t, os.WriteFile(cfg, []byte(fmt.Sprintf("tugboat:\n  base_url: https://tugboat.invalid\n  org_id: \"test\"\nstorage:\n  data_dir: %q\n", dataDir)), 0o600))

	run := func(args ...string) (string, error) {
		c := exec.Command(bin, append([]string{"--config", cfg, "--no-log-file"}, args...)...)
		c.Dir = work
		c.Env = append(os.Environ(), "HOME="+work)
		out, err := c.Output()
		return string(out), err
	}
	_, err := run("request", "add", "--period", "2026-Q4", "--statement", "x")
	require.NoError(t, err)

	const n = 12
	type outcome struct {
		kind, ref string
		err       error
	}
	results := make(chan outcome, 3*n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		i := i
		wg.Add(3)
		go func() {
			defer wg.Done()
			out, err := run("policy", "add", "--name", fmt.Sprintf("Race policy %d", i))
			var r []entityResult
			if err == nil {
				err = json.Unmarshal([]byte(out), &r)
			}
			ref := ""
			if len(r) > 0 {
				ref = r[0].ReferenceID
			}
			results <- outcome{"policy", ref, err}
		}()
		go func() {
			defer wg.Done()
			out, err := run("control", "add", "--name", fmt.Sprintf("Race control %d", i), "--ref", fmt.Sprintf("CC1.%d", i+1))
			var r []entityResult
			if err == nil {
				err = json.Unmarshal([]byte(out), &r)
			}
			ref := ""
			if len(r) > 0 {
				ref = r[0].ReferenceID
			}
			results <- outcome{"control", ref, err}
		}()
		go func() {
			defer wg.Done()
			out, err := run("request", "task", "add", "--for", "AR-0001", "--name", fmt.Sprintf("Race task %d", i))
			var r struct {
				TaskRef string `json:"task_ref"`
			}
			if err == nil {
				err = json.Unmarshal([]byte(out), &r)
			}
			results <- outcome{"task", r.TaskRef, err}
		}()
	}
	wg.Wait()
	close(results)

	refs := map[string]map[string]bool{"policy": {}, "control": {}, "task": {}}
	for r := range results {
		require.NoError(t, r.err, r.kind)
		assert.False(t, refs[r.kind][r.ref], "%s reference %s issued twice", r.kind, r.ref)
		refs[r.kind][r.ref] = true
	}
	for kind, set := range refs {
		assert.Len(t, set, n, kind)
	}
	for kind, dir := range map[string]string{"policy": "policies", "control": "controls", "task": "evidence_tasks"} {
		files, err := os.ReadDir(filepath.Join(dataDir, "docs", dir, "json"))
		require.NoError(t, err)
		assert.Len(t, files, n, "%s files", kind)
	}
	for file, rows := range map[string]int{"policy_registry.csv": n, "control_registry.csv": n, "evidence_task_registry.csv": n} {
		data, err := os.ReadFile(filepath.Join(dataDir, "docs", file))
		require.NoError(t, err)
		assert.Equal(t, rows+1, len(strings.Split(strings.TrimSpace(string(data)), "\n")), "%s rows plus header", file)
	}
	// Every task is mapped to the request: no catalog update was lost.
	out, err := run("request", "list", "--period", "2026-Q4", "--output", "json")
	require.NoError(t, err)
	var reqs []struct {
		TaskRefs []string `json:"task_refs"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &reqs))
	require.Len(t, reqs, 1)
	assert.Len(t, reqs[0].TaskRefs, n)
}
