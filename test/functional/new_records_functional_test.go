// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

// Many new records at once: runs ended in the middle, and two at a time.

package functional

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const killMoments = 20

func recordPaths(t *testing.T, dir, kind string) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "data", "docs", kind, "json", "*.json"))
	require.NoError(t, err)
	return paths
}

// grctoolProcess prepares this test's own grctool, to be started and ended.
func grctoolProcess(t *testing.T, dir string, out *bytes.Buffer, args ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(ensureBinaryExists(t), append([]string{"--config", filepath.Join(dir, ".grctool.yaml")}, args...)...)
	cmd.Dir, cmd.Env = dir, isolatedHome(dir)
	cmd.Stdout, cmd.Stderr = out, out
	return cmd
}

// endAt starts a run and ends it once it has stored so many records, as kill
// -9 or as Ctrl-C does. It reports whether the run was ended before its end.
func endAt(t *testing.T, dir, kind string, stored int, signal syscall.Signal, args ...string) bool {
	t.Helper()
	var out bytes.Buffer
	cmd := grctoolProcess(t, dir, &out, args...)
	require.NoError(t, cmd.Start())
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	pattern := filepath.Join(dir, "data", "docs", kind, "json", "*.json")
	if stored == 0 { // the references are saved, and maybe no record is
		pattern = filepath.Join(dir, "data", "docs", "*_registry.csv")
	}
	for {
		select {
		case err := <-ended:
			require.NoError(t, err, out.String())
			return false
		default:
		}
		found, err := filepath.Glob(pattern)
		require.NoError(t, err)
		if len(found) > stored {
			require.NoError(t, cmd.Process.Signal(signal))
			return <-ended != nil
		}
		time.Sleep(200 * time.Microsecond)
	}
}

// records returns the stored records by name, and fails if two share a
// reference, an ID or a name, or one has another reference than the ledger.
func records(t *testing.T, dir, kind, ledger string) map[string]map[string]any {
	t.Helper()
	file, err := os.Open(filepath.Join(dir, "data", "docs", ledger))
	require.NoError(t, err)
	defer file.Close()
	rows, err := csv.NewReader(file).ReadAll()
	require.NoError(t, err)
	issued, holders := map[string]string{}, map[string]string{}
	for _, row := range rows[1:] {
		require.Empty(t, holders[row[1]], "reference %s was issued twice", row[1])
		issued[row[0]], holders[row[1]] = row[1], row[0]
	}
	out, refs, ids := map[string]map[string]any{}, map[any]bool{}, map[any]bool{}
	for _, path := range recordPaths(t, dir, kind) {
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		var record map[string]any
		require.NoError(t, json.Unmarshal(data, &record), path)
		name, id, ref := record["name"].(string), record["id"].(string), record["reference_id"].(string)
		require.False(t, refs[ref] || ids[id] || out[name] != nil, "%s is stored twice", path)
		require.Equal(t, issued[id], ref)
		refs[ref], ids[id], out[name] = true, true, record
	}
	return out
}

func contents(t *testing.T, paths []string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		out[path] = string(data)
	}
	return out
}

func importWorkspace(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".grctool.yaml"),
		[]byte("storage:\n  data_dir: \""+filepath.Join(dir, "data")+"\"\n"), 0o600))
	return dir
}

// importFile writes policies without a reference, so each needs a new one.
func importFile(t *testing.T, dir, prefix string, count int) string {
	t.Helper()
	var entries []map[string]string
	for i := range count {
		entries = append(entries, map[string]string{"name": fmt.Sprintf("%s %d", prefix, i), "description": "text"})
	}
	data, err := json.Marshal(entries)
	require.NoError(t, err)
	path := filepath.Join(dir, prefix+".json")
	require.NoError(t, os.WriteFile(path, data, 0o600))
	return path
}

// atEachMoment runs a check for every moment a run is ended at, several at a
// time. check reports whether its run was really ended in the middle.
func atEachMoment(t *testing.T, check func(t *testing.T, moment int) (ended bool)) {
	t.Helper()
	var ended atomic.Int32
	t.Run("moments", func(t *testing.T) {
		for i := range killMoments {
			t.Run(fmt.Sprint(i), func(t *testing.T) {
				t.Parallel()
				if check(t, i) {
					ended.Add(1)
				}
			})
		}
	})
	assert.GreaterOrEqual(t, ended.Load(), int32(killMoments-2), "runs that were really ended in the middle")
}

func signalFor(i int) syscall.Signal {
	return []syscall.Signal{syscall.SIGKILL, syscall.SIGINT}[i%2]
}

func TestNewRecords_AnEndedImportIsFinishedByTheNext(t *testing.T) {
	const count = 100
	atEachMoment(t, func(t *testing.T, i int) bool {
		dir := importWorkspace(t)
		file := importFile(t, dir, "Policy", count)
		ended := endAt(t, dir, "policies", i*count/killMoments, signalFor(i), "policy", "import", file)
		before := records(t, dir, "policies", "policy_registry.csv")

		out, code := grc(t, dir, "policy", "import", file)

		require.Equal(t, 0, code, out)
		after := records(t, dir, "policies", "policy_registry.csv")
		require.Len(t, after, count)
		for name, record := range before {
			require.Equal(t, record["reference_id"], after[name]["reference_id"], name)
		}
		stored := contents(t, recordPaths(t, dir, "policies"))
		out, code = grc(t, dir, "policy", "import", file)
		require.Equal(t, 0, code, out)
		require.NotContains(t, out, "created")
		require.Equal(t, stored, contents(t, recordPaths(t, dir, "policies")))
		return ended
	})
}

func TestNewRecords_AnEndedSyncIsFinishedByTheNext(t *testing.T) {
	const count = 240 // three batches
	atEachMoment(t, func(t *testing.T, i int) bool {
		f := newFakeAHQ(t)
		for n := range count {
			f.putIn(f.controls, fmt.Sprintf("r%04d", n), map[string]any{"name": fmt.Sprintf("Control %d", n), "description": "text", "status": "draft"})
		}
		dir := ahqWorkspace(t, f, "", "")
		ended := endAt(t, dir, "controls", i*count/killMoments, signalFor(i), "sync", "provider", "accountablehq")
		before := records(t, dir, "controls", "control_registry.csv")

		out := mustAHQSync(t, dir)

		require.Contains(t, out, "Conflicts: 0", out)
		after := records(t, dir, "controls", "control_registry.csv")
		require.Len(t, after, count)
		for name, record := range before {
			require.Equal(t, record["reference_id"], after[name]["reference_id"], name)
		}
		var state struct {
			Entities map[string]struct {
				Fields   map[string]string `json:"fields"`
				Imported string            `json:"imported"`
			} `json:"entities"`
		}
		data, err := os.ReadFile(statePath(dir))
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(data, &state))
		require.Len(t, state.Entities, count)
		for key, entry := range state.Entities {
			require.NotEmpty(t, entry.Fields, key)
			require.NotEmpty(t, entry.Imported, key)
		}

		stored := contents(t, append(recordPaths(t, dir, "controls"), statePath(dir)))
		out = mustAHQSync(t, dir)
		require.Contains(t, out, "Pulled: 0  Pushed: 0  Conflicts: 0", out)
		require.Equal(t, stored, contents(t, append(recordPaths(t, dir, "controls"), statePath(dir))))
		require.Empty(t, f.takeWrites())
		return ended
	})
}

func TestNewRecords_TwoProcessesAtOnceLoseNothing(t *testing.T) {
	const count = 200
	f := newFakeAHQ(t)
	for n := range count {
		f.put(fmt.Sprintf("r%04d", n), map[string]any{"title": fmt.Sprintf("Remote %d", n), "content": "text", "status": "draft"})
	}
	dir := ahqWorkspace(t, f, "", "")
	runs := [][]string{
		{"policy", "import", importFile(t, dir, "First", count)},
		{"policy", "import", importFile(t, dir, "Second", count)},
		{"sync", "provider", "accountablehq", "--direction", "inbound"},
	}
	outs := make([]bytes.Buffer, len(runs))
	var started []*exec.Cmd
	for i, args := range runs {
		cmd := grctoolProcess(t, dir, &outs[i], args...)
		require.NoError(t, cmd.Start())
		started = append(started, cmd)
	}
	for i, cmd := range started {
		require.NoError(t, cmd.Wait(), outs[i].String())
	}

	stored := records(t, dir, "policies", "policy_registry.csv")
	require.Len(t, stored, 3*count)
	for _, name := range []string{"First", "Second", "Remote"} {
		for n := range count {
			require.Contains(t, stored, fmt.Sprintf("%s %d", name, n))
		}
	}
}

// Another grctool stores a record with the ID of one that is about to be
// imported, and a person writes one that is already linked.
func TestNewRecords_AnEditDuringTheSyncIsKept(t *testing.T) {
	const count = 150
	f := newFakeAHQ(t)
	for n := range count {
		f.put(fmt.Sprintf("r%04d", n), map[string]any{"title": fmt.Sprintf("Remote %d", n), "content": "text", "status": "draft"})
	}
	dir := ahqWorkspace(t, f, "", "")
	other := filepath.Join(dir, "other.json")
	require.NoError(t, os.WriteFile(other, []byte(`[{"id":"r0020","name":"Theirs"}]`), 0o600))
	edited := false
	f.intercept = func(method, _, id string, _ map[string]any) (int, string) {
		if method != http.MethodGet || id != "r0010" || edited {
			return 0, ""
		}
		edited = true
		out, code := grc(t, dir, "policy", "import", other)
		assert.Equal(t, 0, code, out)
		writeEntity(t, filepath.Join(dir, "data", "docs", "policies", "json", "POL-0900_hand_Hand.json"), map[string]any{
			"id": "hand", "reference_id": "POL-0900", "name": "Hand", "content": "by hand",
			"external_ids": map[string]string{"accountablehq": "r0030"}})
		return 0, ""
	}

	out := mustAHQSync(t, dir, "--direction", "inbound")

	require.True(t, edited)
	assert.Contains(t, out, "r0030 was changed locally during the sync")
	stored := records(t, dir, "policies", "policy_registry.csv")
	require.Len(t, stored, count+1)
	assert.Equal(t, "r0020", stored["Theirs"]["id"])
	assert.Equal(t, "accountablehq-r0020", stored["Remote 20"]["id"])
	assert.Equal(t, "by hand", stored["Hand"]["content"])
	assert.NotContains(t, stored, "Remote 30")
	f.intercept = nil
	assert.Contains(t, mustAHQSync(t, dir, "--direction", "inbound"), "manual 1")
	assert.Equal(t, "by hand", records(t, dir, "policies", "policy_registry.csv")["Hand"]["content"])
}
