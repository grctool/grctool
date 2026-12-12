// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var syncStamp = regexp.MustCompile(`(?m)^.*"tugboat": "20[^\n]*\n`)

// testdata/v005/data is what the released v0.0.5 binary wrote (see its README).
// A data directory from that release must survive the current version: every
// file and reference stays, two syncs change nothing but the sync time stamp,
// and new native entities are issued around what is there.
func TestUpgradeFromV005_ExistingFilesAndReferencesUnchanged(t *testing.T) {
	run, dataDir := builtCLI(t)
	copyTree(t, filepath.Join("testdata", "v005", "data"), dataDir)
	before := readTree(t, dataDir)
	require.NotEmpty(t, before)

	// A local stand-in for the provider API, serving what v0.0.5 was given.
	lists := map[string][]map[string]any{}
	for _, name := range []string{"policy", "org_control", "org_evidence"} {
		data, err := os.ReadFile(filepath.Join("testdata", "v005", "api", name+".json"))
		require.NoError(t, err)
		var page struct {
			Results []map[string]any `json:"results"`
		}
		require.NoError(t, json.Unmarshal(data, &page))
		lists["/api/"+name+"/"] = page.Results
	}
	// No task has a submission.
	lists["/api/org_evidence_attachment/"] = []map[string]any{}
	var hits sync.Map // path -> struct{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Store(r.URL.Path, struct{}{})
		w.Header().Set("Content-Type", "application/json")
		if items, ok := lists[r.URL.Path]; ok {
			results := items
			if r.URL.Query().Get("page") != "" && r.URL.Query().Get("page") != "1" {
				results = nil
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"count": len(items), "num_pages": 1, "page_number": 1, "next": nil, "previous": nil, "results": results})
			return
		}
		for prefix, items := range lists {
			if rest, ok := strings.CutPrefix(r.URL.Path, prefix); ok {
				id, err := strconv.Atoi(strings.Trim(rest, "/"))
				if err == nil {
					for _, it := range items {
						if int(it["id"].(float64)) == id {
							_ = json.NewEncoder(w).Encode(it)
							return
						}
					}
				}
			}
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	cfgPath := filepath.Join(filepath.Dir(dataDir), ".grctool.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte(fmt.Sprintf("tugboat:\n  base_url: %s\n  org_id: \"13888\"\nstorage:\n  data_dir: %q\n", srv.URL, dataDir)), 0o600))

	for i := 1; i <= 2; i++ {
		out, err := run("sync")
		require.NoError(t, err, "sync %d: %s", i, out)
		assertV005Intact(t, before, readTree(t, dataDir), fmt.Sprintf("after sync %d", i))
	}

	// The sync really reached the provider stand-in for every kind.
	for path := range lists {
		_, hit := hits.Load(path)
		assert.True(t, hit, "sync never asked for %s", path)
	}

	// New native entities are issued around the synced ones.
	out, err := run("policy", "add", "--name", "Native policy")
	require.NoError(t, err)
	assert.Contains(t, out, `"POL-0001"`)
	out, err = run("control", "add", "--name", "Native control", "--ref", "CC6.1")
	require.NoError(t, err)
	assert.Contains(t, out, `"CC6.1"`)
	_, err = run("request", "add", "--period", "2026-Q4", "--statement", "Show access reviews")
	require.NoError(t, err)
	out, err = run("request", "task", "add", "--for", "AR-0001", "--name", "Native task")
	require.NoError(t, err)
	assert.Contains(t, out, `"ET-0003"`)

	// And a later sync leaves everything, old and new, as it was.
	_, err = run("sync")
	require.NoError(t, err)
	after := readTree(t, dataDir)
	assertV005Intact(t, before, after, "after the native additions and a third sync")
	for _, native := range []string{"POL-0001_", "CC6.1_", "ET-0003_"} {
		found := false
		for name := range after {
			if strings.Contains(filepath.Base(name), native) {
				found = true
			}
		}
		assert.True(t, found, "native file %s was removed by sync", native)
	}
}

// assertV005Intact: every file v0.0.5 wrote is still there under the same name,
// with the same content apart from the sync time stamp. A ledger gains the
// retired column; its rows keep their references.
func assertV005Intact(t *testing.T, before, after map[string]string, when string) {
	t.Helper()
	for name, old := range before {
		now, ok := after[name]
		if !assert.True(t, ok, "%s: %s is gone", when, name) {
			continue
		}
		if strings.HasSuffix(name, "evidence_task_registry.csv") {
			oldRows := strings.Split(strings.TrimSpace(old), "\n")
			nowRows := strings.Split(strings.TrimSpace(now), "\n")
			require.GreaterOrEqual(t, len(nowRows), len(oldRows), when)
			for i := 1; i < len(oldRows); i++ {
				assert.True(t, strings.HasPrefix(nowRows[i], oldRows[i]), "%s: ledger row %q became %q", when, oldRows[i], nowRows[i])
			}
			continue
		}
		assert.Equal(t, syncStamp.ReplaceAllString(old, ""), syncStamp.ReplaceAllString(now, ""), "%s: %s changed", when, name)
	}
}

func copyTree(t *testing.T, from, to string) {
	t.Helper()
	require.NoError(t, filepath.Walk(from, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, path)
		dst := filepath.Join(to, rel)
		if info.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, data, 0o644)
	}))
}

func readTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if strings.HasPrefix(rel, filepath.Join("docs", "sync_times")) || filepath.Base(rel) == ".allocator.lock" {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out[rel] = string(data)
		return nil
	}))
	return out
}
