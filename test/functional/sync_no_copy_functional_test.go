// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// noCopyWorkspace holds a policy, a control and an evidence task that differ
// from AccountableHQ and have no last synced copy, as after an upgrade. Both
// edit times are known and the remote one is later.
func noCopyWorkspace(t *testing.T, providerSettings, extra string) (*fakeAHQ, string) {
	t.Helper()
	f := newFakeAHQ(t)
	f.put("11", map[string]any{"title": "Access", "content": "one"})
	f.putIn(f.controls, "21", map[string]any{"name": "Shred", "description": "one"})
	f.putIn(f.tasks, "31", map[string]any{"title": "Bins", "description": "one"})
	dir := ahqWorkspace(t, f, providerSettings, extra)
	mustAHQSync(t, dir)
	require.NoError(t, os.RemoveAll(filepath.Join(dir, "data", ".sync")))
	for kind, field := range noCopyFields {
		path, record := entity(t, dir, kind)
		record[field], record["updated_at"] = "LOCAL", "2024-06-01T00:00:00Z"
		record["sync_metadata"] = map[string]any{
			"content_hash":   map[string]any{"accountablehq": "legacy-hash-not-a-real-digest"},
			"last_sync_time": map[string]any{"accountablehq": "2020-01-02T00:00:00Z"},
		}
		writeEntity(t, path, record)
	}
	f.put("11", map[string]any{"content": "REMOTE", "updated_at": "2026-12-01T00:00:00Z"})
	f.putIn(f.controls, "21", map[string]any{"description": "REMOTE", "updated_at": "2026-12-01T00:00:00Z"})
	f.putIn(f.tasks, "31", map[string]any{"description": "REMOTE", "updated_at": "2026-12-01T00:00:00Z"})
	f.takeWrites()
	return f, dir
}

var noCopyFields = map[string]string{"policies": "content", "controls": "description", "evidence_tasks": "description"}

// bothSides says what each side holds of each record.
func bothSides(t *testing.T, f *fakeAHQ, dir string) string {
	t.Helper()
	out := ""
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, kind := range []string{"policies", "controls", "evidence_tasks"} {
		remote := map[string]map[string]any{"policies": f.policies["11"], "controls": f.controls["21"], "evidence_tasks": f.tasks["31"]}[kind]
		_, record := entity(t, dir, kind)
		out += fmt.Sprintf("%v/%v ", record[noCopyFields[kind]], remote[noCopyFields[kind]])
	}
	return out
}

const (
	undecided = "LOCAL/REMOTE LOCAL/REMOTE LOCAL/REMOTE "
	localWon  = "LOCAL/LOCAL LOCAL/LOCAL LOCAL/LOCAL "
	remoteWon = "REMOTE/REMOTE REMOTE/REMOTE REMOTE/REMOTE "
)

// Without a last synced copy nothing proves which side changed: no setting and
// no edit time decides, only the operator's own word does.
func TestReviewNoCopy_OnlyTheCommandLineSettlesIt(t *testing.T) {
	for _, policy := range []string{"newest_wins", "remote_wins", "local_wins"} {
		for name, config := range map[string][2]string{
			"provider": {"        conflict_policy: " + policy + "\n", ""},
			"global":   {"", "sync:\n  conflict_policy: " + policy + "\n"},
			"document": {"", "sync:\n  policy_conflict_policies:\n    \"11\": " + policy + "\n"},
		} {
			t.Run(policy+" from "+name, func(t *testing.T) {
				f, dir := noCopyWorkspace(t, config[0], config[1])
				for range 2 { // waiting does not make it a decision
					out := mustAHQSync(t, dir)
					assert.Contains(t, out, "manual 3")
					assert.Equal(t, undecided, bothSides(t, f, dir))
				}
				assert.Empty(t, f.takeWrites())
			})
		}
	}

	t.Run("schedule", func(t *testing.T) {
		f, dir := noCopyWorkspace(t, "        conflict_policy: remote_wins\n",
			"schedules:\n  schedules:\n    - {name: ahq, trigger: manual, enabled: true, provider: accountablehq}\n")
		out, _ := grc(t, dir, "schedule", "run", "ahq")
		assert.Contains(t, out, "ahq")
		assert.Equal(t, undecided, bothSides(t, f, dir), out)
		assert.Empty(t, f.takeWrites())
	})

	t.Run("newest_wins on the command line", func(t *testing.T) {
		f, dir := noCopyWorkspace(t, "", "")
		out := mustAHQSync(t, dir, "--conflict-policy", "newest_wins")
		assert.Contains(t, out, "manual 3")
		assert.Equal(t, undecided, bothSides(t, f, dir))
		assert.Empty(t, f.takeWrites())
	})

	// The printed advice, followed.
	for policy, want := range map[string]string{"local_wins": localWon, "remote_wins": remoteWon} {
		t.Run("advice "+policy, func(t *testing.T) {
			f, dir := noCopyWorkspace(t, "        conflict_policy: newest_wins\n", "sync:\n  policy_conflict_policies:\n    \"11\": newest_wins\n")
			out := mustAHQSync(t, dir)
			assert.Contains(t, out, "grctool sync provider accountablehq --conflict-policy "+policy)
			assert.NotContains(t, out, "set sync.policy_conflict_policies", "no setting settles it")
			mustAHQSync(t, dir, "--dry-run", "--conflict-policy", policy)
			assert.Equal(t, undecided, bothSides(t, f, dir))

			mustAHQSync(t, dir, "--conflict-policy", policy)

			assert.Equal(t, want, bothSides(t, f, dir))
			assert.Contains(t, mustAHQSync(t, dir), "Conflicts: 0")
		})
	}

	t.Run("advice make both agree", func(t *testing.T) {
		f, dir := noCopyWorkspace(t, "", "")
		for kind, field := range noCopyFields {
			setStored(t, dir, kind, map[string]any{field: "REMOTE"})
		}
		assert.Contains(t, mustAHQSync(t, dir), "Conflicts: 0")
		assert.Equal(t, remoteWon, bothSides(t, f, dir))
		assert.Empty(t, f.takeWrites())
	})
}

// With a last synced copy the configured policy decides, as before.
func TestReviewNoCopy_ASettingDecidesOnceThereIsACopy(t *testing.T) {
	f, dir := noCopyWorkspace(t, "        conflict_policy: remote_wins\n", "")
	mustAHQSync(t, dir, "--conflict-policy", "local_wins")
	assert.Equal(t, localWon, bothSides(t, f, dir))

	editLocal(t, dir, "11", map[string]any{"content": "LOCAL 2"})
	f.put("11", map[string]any{"content": "REMOTE"})
	mustAHQSync(t, dir)

	_, policy := entity(t, dir, "policies")
	assert.Equal(t, "REMOTE", policy["content"])
}
