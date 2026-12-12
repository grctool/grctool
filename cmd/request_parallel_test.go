// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// builtCLI builds the binary once per test and returns a runner that uses an
// isolated HOME and data directory.
func builtCLI(t *testing.T) (run func(args ...string) (string, error), dataDir string) {
	t.Helper()
	if testing.Short() {
		t.Skip("builds and runs the binary")
	}
	work := t.TempDir()
	bin := filepath.Join(work, "grctool")
	if out, err := exec.Command("go", "build", "-o", bin, "..").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	dataDir = filepath.Join(work, "data")
	cfg := filepath.Join(work, ".grctool.yaml")
	require.NoError(t, os.WriteFile(cfg, []byte(fmt.Sprintf("tugboat:\n  base_url: https://tugboat.invalid\n  org_id: \"test\"\nstorage:\n  data_dir: %q\n", dataDir)), 0o600))
	run = func(args ...string) (string, error) {
		c := exec.Command(bin, append([]string{"--config", cfg, "--no-log-file"}, args...)...)
		c.Dir = work
		c.Env = append(os.Environ(), "HOME="+work)
		out, err := c.Output()
		if ee, ok := err.(*exec.ExitError); ok {
			err = fmt.Errorf("%w: %s", err, ee.Stderr)
		}
		return string(out), err
	}
	return run, dataDir
}

// parallel runs fn(i) for i in [0,n) at once and fails the test on any error.
func parallel(t *testing.T, n int, fn func(i int) error) {
	t.Helper()
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = fn(i)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		require.NoError(t, err, "run %d", i)
	}
}

type catalogFile struct {
	Next     int `json:"next"`
	Requests []struct {
		ID        string   `json:"id"`
		Statement string   `json:"statement"`
		TaskRefs  []string `json:"task_refs"`
	} `json:"requests"`
}

func readCatalogFile(t *testing.T, dataDir string) catalogFile {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dataDir, "docs", "auditor_requests.json"))
	require.NoError(t, err)
	var cat catalogFile
	require.NoError(t, json.Unmarshal(data, &cat))
	return cat
}

// Review 2, high: request add, edit, remove, map and unmap changed the catalog
// without the lock, so parallel processes lost each other's successful edits.
func TestParallelProcesses_RequestCatalogKeepsEveryEdit(t *testing.T) {
	run, dataDir := builtCLI(t)
	const n = 40

	parallel(t, n, func(i int) error {
		_, err := run("request", "add", "--period", "2026-Q4", "--statement", fmt.Sprintf("statement %d", i))
		return err
	})
	cat := readCatalogFile(t, dataDir)
	require.Len(t, cat.Requests, n, "request add lost requests")
	assert.Equal(t, n+1, cat.Next)
	ids := map[string]bool{}
	for _, r := range cat.Requests {
		assert.False(t, ids[r.ID], "%s issued twice", r.ID)
		ids[r.ID] = true
	}

	// One task to map. The first request is added to the map separately so the
	// task add itself is not part of the race below.
	out, err := run("request", "task", "add", "--for", cat.Requests[0].ID, "--name", "Shared task")
	require.NoError(t, err)
	var added struct {
		TaskRef string `json:"task_ref"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &added))

	// Edit all, map the first half, remove the last quarter, at once.
	reqs := cat.Requests
	parallel(t, n, func(i int) error {
		id := reqs[i].ID
		switch {
		case i >= 3*n/4:
			_, err := run("request", "remove", id)
			return err
		case i < n/2 && i != 0:
			if _, err := run("request", "map", id, added.TaskRef); err != nil {
				return err
			}
		}
		_, err := run("request", "edit", id, "--statement", "edited "+id)
		return err
	})
	cat = readCatalogFile(t, dataDir)
	require.Len(t, cat.Requests, 3*n/4, "request remove lost or edits resurrected a removed request")
	mapped := 0
	for _, r := range cat.Requests {
		assert.Equal(t, "edited "+r.ID, r.Statement, "request edit lost for %s", r.ID)
		if len(r.TaskRefs) == 1 && r.TaskRefs[0] == added.TaskRef {
			mapped++
		}
	}
	assert.Equal(t, n/2, mapped, "request map lost mappings")

	// Unmap them all at once.
	var mappedIDs []string
	for _, r := range cat.Requests {
		if len(r.TaskRefs) > 0 {
			mappedIDs = append(mappedIDs, r.ID)
		}
	}
	parallel(t, len(mappedIDs), func(i int) error {
		_, err := run("request", "unmap", mappedIDs[i], added.TaskRef)
		return err
	})
	for _, r := range readCatalogFile(t, dataDir).Requests {
		assert.Empty(t, r.TaskRefs, "request unmap lost for %s", r.ID)
	}
}
