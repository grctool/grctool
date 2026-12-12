// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const confirmContent = "# Access\n\nOwner is [owner] at {{organization.name}}.\n\n- one\n- two\n\nKeep *this* line."

// converted is how a later converter writes the same Doc.
func converted(source string) string {
	return strings.NewReplacer("one", "one ", "Keep", "Kept", "- ", "* ").Replace(source)
}

func driveMode(f *testDrive, mode string) {
	f.echoMarkdown, f.harshMarkdown = mode == "echo", mode == "harsh"
}

// hashDocs hashes every stored document, byte for byte.
func hashDocs(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	root := filepath.Join(dir, "data", "docs")
	require.NoError(t, filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		// The time of the last sync is bookkeeping and moves on every run.
		if err != nil || entry.IsDir() || filepath.Base(filepath.Dir(path)) == "sync_times" {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out[strings.TrimPrefix(path, root)] = fmt.Sprintf("%x", sha256.Sum256(data))
		return nil
	}))
	require.NotEmpty(t, out)
	return out
}

var acceptCommand = regexp.MustCompile(`grctool sync provider gdrive --accept (\S+=[0-9a-f]+)`)

func acceptArg(t *testing.T, out string) string {
	t.Helper()
	match := acceptCommand.FindStringSubmatch(out)
	require.NotNil(t, match, "no accept command in:\n%s", out)
	return match[1]
}

var waitingAccept = regexp.MustCompile(`(?m)^    accept: grctool sync provider gdrive --accept (\S+=[0-9a-f]+)$`)

// acceptDrive syncs, then accepts every change the report lists as waiting and
// returns the accepting run's output. With nothing waiting it is one sync. It
// never accepts the remote side of a conflict.
func acceptDrive(t *testing.T, dir string, extra ...string) string {
	t.Helper()
	out := syncDrive(t, dir, extra...)
	var args []string
	for _, match := range waitingAccept.FindAllStringSubmatch(out, -1) {
		args = append(args, "--accept", match[1])
	}
	if len(args) == 0 {
		return out
	}
	return syncDrive(t, dir, append(args, extra...)...)
}

// published is a workspace whose one policy is linked to a Doc and was synced
// once since.
func published(t *testing.T, f *testDrive, settings string) (dir, path, id string) {
	t.Helper()
	dir = driveWorkspace(t, f, settings)
	path = writeDrivePolicy(t, dir, domain.Policy{ID: "local-1", ReferenceID: "POL-0001", Name: "Access", Content: confirmContent})
	syncDrive(t, dir, "--direction", "outbound")
	id = readDrivePolicy(t, path).ExternalIDs["gdrive"]
	require.NotEmpty(t, id)
	syncDrive(t, dir)
	f.takeWrites()
	return dir, path, id
}

// A converter that changes between two runs, with no edit anywhere, changes
// nothing local whatever is set or passed, short of accepting.
func TestDriveConfirmConversionChangeAltersNothingLocal(t *testing.T) {
	for _, mode := range []string{"default", "echo", "harsh"} {
		for _, settings := range []string{
			"",
			"        conflict_policy: remote_wins",
			"        conflict_policy: newest_wins",
			"sync",
		} {
			t.Run(mode+"/"+strings.TrimSpace(settings), func(t *testing.T) {
				f := newTestDrive(t)
				driveMode(f, mode)
				extra := settings
				if settings == "sync" {
					extra = ""
				}
				dir, _, _ := published(t, f, extra)
				if settings == "sync" {
					appendConfig(t, dir, "sync:\n  conflict_policy: remote_wins\n  policy_conflict_policies:\n    POL-0001: remote_wins\n")
				}
				appendConfig(t, dir, "schedules:\n  schedules:\n    - {name: drive, trigger: manual, provider: gdrive, enabled: true}\n")
				before := hashDocs(t, dir)
				f.drift = converted
				// Nothing is sent over the Doc either.
				out := syncDrive(t, dir, "--direction", "outbound")
				assert.Equal(t, before, hashDocs(t, dir), out)
				assert.Empty(t, f.takeWrites(), out)
				for _, args := range [][]string{
					{"--dry-run"}, {}, {}, {"--direction", "inbound"}, {"--since", "1000h"}, {"--since", "1s", "--conflict-policy", "newest_wins"},
					{"--conflict-policy", "remote_wins"}, {"--conflict-policy", "local_wins"}, {"--conflict-policy", "manual"},
					{"--direction", "inbound", "--conflict-policy", "remote_wins"}, {"--skip-auditor"}, {"--json"},
				} {
					out := syncDrive(t, dir, args...)
					assert.Equal(t, before, hashDocs(t, dir), "%v\n%s", args, out)
					assert.Empty(t, f.takeWrites(), "%v\n%s", args, out)
					shown := "--accept"
					if len(args) > 0 && args[0] == "--json" {
						shown = `"accept": "POL-0001=`
					}
					assert.Contains(t, out, shown, "%v", args)
				}
				out = syncDrive(t, dir, "--all")
				assert.Equal(t, before, hashDocs(t, dir), out)
				out, code := grc(t, dir, "schedule", "run", "drive", "--force")
				assert.Zero(t, code, out)
				assert.Contains(t, out, "waiting")
				assert.Equal(t, before, hashDocs(t, dir), out)
				assert.Empty(t, f.takeWrites(), out)

				// Without the sync state this is the first sync of a linked Doc.
				require.NoError(t, os.RemoveAll(filepath.Join(dir, "data", ".sync", "state")))
				for _, args := range [][]string{{}, {"--conflict-policy", "remote_wins"}, {"--conflict-policy", "newest_wins"}} {
					out := syncDrive(t, dir, args...)
					policy := readDrivePolicy(t, filepath.Join(dir, "data", "docs", "policies", "json", "POL-0001_local-1_Policy.json"))
					assert.Equal(t, confirmContent, policy.Content, out)
					assert.Equal(t, "Access", policy.Name, out)
				}
			})
		}
	}
}

func appendConfig(t *testing.T, dir, text string) {
	t.Helper()
	path := filepath.Join(dir, ".grctool.yaml")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, append(data, []byte("\n"+text)...), 0o600))
}

func TestDriveConfirmAcceptAppliesOnlyWhatWasShown(t *testing.T) {
	for _, mode := range []string{"default", "echo", "harsh"} {
		t.Run(mode, func(t *testing.T) {
			f := newTestDrive(t)
			driveMode(f, mode)
			dir, path, id := published(t, f, "")
			before := hashDocs(t, dir)
			edit := func(text string) {
				now := time.Now().UTC()
				f.setContent(id, now, now, "# Access\n\n"+text)
			}

			edit("First remote text.")
			out := syncDrive(t, dir)
			assert.Contains(t, out, "POL-0001")
			assert.Contains(t, out, "First remote text.")
			assert.Contains(t, out, "Keep")
			shown := acceptArg(t, out)
			assert.True(t, strings.HasPrefix(shown, "POL-0001="), shown)
			assert.Equal(t, before, hashDocs(t, dir))
			assert.Equal(t, shown, acceptArg(t, syncDrive(t, dir)), "a waiting change is listed again")
			assert.Equal(t, shown, acceptArg(t, syncDrive(t, dir, "--dry-run")), "a dry run shows the same report")

			edit("Second remote text.")
			out = failDrive(t, dir, "--accept", shown)
			assert.Contains(t, out, "Second remote text.")
			assert.Equal(t, before, hashDocs(t, dir), out)
			second := acceptArg(t, out)
			assert.NotEqual(t, shown, second)

			out = failDrive(t, dir, "--accept", "POL-0001")
			assert.Contains(t, out, "REFERENCE=CHANGE")
			out = failDrive(t, dir, "--accept", "POL-0009=abcdef")
			assert.Contains(t, out, "POL-0009")
			assert.Equal(t, before, hashDocs(t, dir), out)

			out = syncDrive(t, dir, "--dry-run", "--accept", second)
			assert.Contains(t, out, "Would import policy POL-0001")
			assert.Equal(t, before, hashDocs(t, dir), out)

			out = syncDrive(t, dir, "--accept", second)
			policy := readDrivePolicy(t, path)
			assert.Contains(t, policy.Content, "Second remote text.", out)
			assert.Equal(t, "POL-0001", policy.ReferenceID)
			assert.Empty(t, f.takeWrites(), out)
			assert.NotContains(t, syncDrive(t, dir), "--accept")
		})
	}
}

var keepCommand = regexp.MustCompile(`grctool sync provider gdrive --keep-local (\S+=[0-9a-f]+)`)

// keepArgs are the --keep-local values the report prints, by reference.
func keepArgs(t *testing.T, out string) map[string]string {
	t.Helper()
	args := map[string]string{}
	for _, match := range keepCommand.FindAllStringSubmatch(out, -1) {
		ref, _, _ := strings.Cut(match[1], "=")
		args[ref] = match[1]
	}
	return args
}

func renameDoc(f *testDrive, id, name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	file := f.files[id]
	file.Name, file.Version, file.Modified = name, file.Version+1, time.Now().UTC()
}

func TestDriveConfirmTitleWaits(t *testing.T) {
	f := newTestDrive(t)
	dir, path, id := published(t, f, "")
	renameDoc(f, id, "Renamed in Drive")
	before := hashDocs(t, dir)
	out := syncDrive(t, dir)
	assert.Contains(t, out, "Renamed in Drive")
	assert.Equal(t, before, hashDocs(t, dir))
	syncDrive(t, dir, "--accept", acceptArg(t, out))
	assert.Equal(t, "Renamed in Drive", readDrivePolicy(t, path).Name)
}

// Only naming the policy sends local text over an edited Doc: no direction,
// conflict policy or number of runs does.
func TestDriveConfirmDocEditIsOverwrittenOnlyByName(t *testing.T) {
	for _, mode := range []string{"default", "echo", "harsh"} {
		for _, edited := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/local edited=%t", mode, edited), func(t *testing.T) {
				f := newTestDrive(t)
				driveMode(f, mode)
				dir, path, id := published(t, f, "")
				if edited {
					policy := readDrivePolicy(t, path)
					policy.Content = "# My local edit"
					writeDrivePolicy(t, dir, policy)
				}
				now := time.Now().UTC()
				f.setContent(id, now, now, "# Colleague's edit")
				text := readDrivePolicy(t, path).Content
				if edited {
					// The first run marks the conflict in the stored policy.
					syncDrive(t, dir)
				}
				before := hashDocs(t, dir)
				for _, args := range [][]string{
					{"--direction", "outbound"}, {"--direction", "outbound"}, {"--direction", "outbound"}, {},
					{"--conflict-policy", "local_wins"}, {"--conflict-policy", "newest_wins"},
					{"--conflict-policy", "local_wins", "--direction", "outbound"},
					{"--conflict-policy", "newest_wins", "--direction", "outbound"},
					{"--direction", "inbound", "--conflict-policy", "local_wins"},
				} {
					out := syncDrive(t, dir, args...)
					assert.Empty(t, f.takeWrites(), "%v\n%s", args, out)
					assert.Equal(t, before, hashDocs(t, dir), "%v\n%s", args, out)
					assert.Contains(t, keepArgs(t, out), "POL-0001", "%v\n%s", args, out)
					assert.Contains(t, out, "--accept POL-0001=", "%v", args)
					assert.Equal(t, text, readDrivePolicy(t, path).Content, "%v", args)
				}
			})
		}
	}
}

func TestDriveConfirmOrdinaryLocalEditIsSent(t *testing.T) {
	for _, args := range [][]string{{"--direction", "outbound"}, {"--direction", "outbound", "--conflict-policy", "local_wins"}} {
		f := newTestDrive(t)
		dir, path, id := published(t, f, "")
		policy := readDrivePolicy(t, path)
		policy.Content = "# My local edit"
		writeDrivePolicy(t, dir, policy)
		out := syncDrive(t, dir, args...)
		assert.NotEmpty(t, f.takeWrites(), out)
		assert.NotContains(t, out, "--keep-local")
		f.mu.Lock()
		assert.Contains(t, f.files[id].History[len(f.files[id].History)-1].content, "My local edit")
		f.mu.Unlock()
	}
}

// --keep-local sends the named policy's text over the change that was shown and
// does nothing else: no other policy, no new document, no import.
func TestDriveConfirmKeepLocal(t *testing.T) {
	for _, mode := range []string{"default", "echo", "harsh"} {
		t.Run(mode, func(t *testing.T) {
			f := newTestDrive(t)
			driveMode(f, mode)
			dir, path, id := published(t, f, "        auditor_folder: true")
			second := writeDrivePolicy(t, dir, domain.Policy{ID: "local-2", ReferenceID: "POL-0002", Name: "Second", Content: "second text"})
			syncDrive(t, dir)
			secondID := readDrivePolicy(t, second).ExternalIDs["gdrive"]
			require.NotEmpty(t, secondID)
			now := time.Now().UTC()
			f.setContent(id, now, now, "# First remote text")
			f.setContent(secondID, now, now, "second remote text")
			shown := keepArgs(t, syncDrive(t, dir))
			require.Len(t, shown, 2)

			// Things a sync would send or import.
			writeDrivePolicy(t, dir, domain.Policy{ID: "local-3", ReferenceID: "POL-0003", Name: "Unpublished", Content: "three"})
			f.setContent("fresh", now, now, "a new Doc")
			f.takeWrites()
			before := hashDocs(t, dir)

			f.setContent(id, now, now, "# Second remote text")
			out := failDrive(t, dir, "--keep-local", shown["POL-0001"])
			assert.Empty(t, f.takeWrites(), out)
			assert.Equal(t, before, hashDocs(t, dir), out)
			assert.Contains(t, out, "Second remote text")
			again := keepArgs(t, out)["POL-0001"]
			assert.NotEqual(t, shown["POL-0001"], again)

			out = syncDrive(t, dir, "--dry-run", "--keep-local", again)
			assert.Contains(t, out, "Would send policy POL-0001")
			assert.Empty(t, f.takeWrites(), out)
			assert.Equal(t, before, hashDocs(t, dir), out)

			out = syncDrive(t, dir, "--keep-local", again)
			writes := strings.Join(f.takeWrites(), "\n")
			assert.Contains(t, writes, id, out)
			assert.NotContains(t, writes, secondID, out)
			assert.NotContains(t, writes, "Unpublished", out)
			assert.NotContains(t, writes, "POST /files", out)
			assert.Contains(t, out, "Pushed: 1")
			assert.Equal(t, confirmContent, readDrivePolicy(t, path).Content)
			assert.Equal(t, "second text", readDrivePolicy(t, second).Content)
			files, err := filepath.Glob(filepath.Join(filepath.Dir(path), "*.json"))
			require.NoError(t, err)
			assert.Len(t, files, 3, "nothing was imported")

			out = syncDrive(t, dir)
			assert.NotContains(t, keepArgs(t, out), "POL-0001", out)
			assert.Contains(t, keepArgs(t, out), "POL-0002", out)

			// Repeated, and by the values shown last.
			f.setContent(id, now, now, "# Third remote text")
			last := keepArgs(t, syncDrive(t, dir))
			f.takeWrites()
			out = syncDrive(t, dir, "--keep-local", last["POL-0001"], "--keep-local", last["POL-0002"])
			writes = strings.Join(f.takeWrites(), "\n")
			assert.Contains(t, writes, id, out)
			assert.Contains(t, writes, secondID, out)
			assert.NotContains(t, syncDrive(t, dir), "--keep-local")
		})
	}
}

func TestDriveConfirmKeepLocalRefusals(t *testing.T) {
	f := newTestDrive(t)
	dir, path, id := published(t, f, "")
	policy := readDrivePolicy(t, path)
	policy.Content = "# My local edit"
	writeDrivePolicy(t, dir, policy)
	// The Doc has not changed: there is nothing to keep it from.
	out := failDrive(t, dir, "--keep-local", "POL-0001=0123456789ab")
	assert.Contains(t, out, "no change is waiting")
	assert.Empty(t, f.takeWrites(), out)

	now := time.Now().UTC()
	f.setContent(id, now, now, "# Remote")
	shown := keepArgs(t, syncDrive(t, dir))["POL-0001"]
	for _, args := range [][]string{
		{"--keep-local", "POL-0001"},
		{"--keep-local", "POL-0009=0123456789ab"},
		{"--keep-local", shown, "--direction", "outbound"},
		{"--keep-local", shown, "--accept", shown},
		{"--keep-local", shown, "--all"},
		{"--keep-local", shown, "--conflict-policy", "local_wins"},
	} {
		failDrive(t, dir, args...)
		assert.Empty(t, f.takeWrites(), "%v", args)
		assert.Equal(t, "# My local edit", readDrivePolicy(t, path).Content)
	}
	syncDrive(t, dir, "--keep-local", shown)
	assert.NotEmpty(t, f.takeWrites())
	assert.NotContains(t, syncDrive(t, dir), "--keep-local")
}

// With both sides edited the conflict stays a conflict; a setting that prefers
// the Doc does not apply it, accepting does.
func TestDriveConfirmBothEdited(t *testing.T) {
	f := newTestDrive(t)
	dir, path, id := published(t, f, "")
	policy := readDrivePolicy(t, path)
	policy.Content = "# My local edit"
	writeDrivePolicy(t, dir, policy)
	now := time.Now().UTC()
	f.setContent(id, now, now, "# Their remote edit")

	out := syncDrive(t, dir)
	assert.Contains(t, out, "needs a decision")
	shown := acceptArg(t, out)
	out = syncDrive(t, dir, "--conflict-policy", "remote_wins")
	assert.Contains(t, out, "remote_wins does not apply")
	assert.Equal(t, "# My local edit", readDrivePolicy(t, path).Content, out)
	assert.Equal(t, shown, acceptArg(t, out))
	assert.Empty(t, f.takeWrites())

	out = syncDrive(t, dir, "--accept", shown)
	assert.Equal(t, "# Their remote edit", readDrivePolicy(t, path).Content, out)
	assert.Empty(t, f.takeWrites())
}

func TestDriveConfirmLongDifferenceIsShortened(t *testing.T) {
	f := newTestDrive(t)
	dir, _, id := published(t, f, "")
	lines := make([]string, 200)
	for i := range lines {
		lines[i] = fmt.Sprintf("Added line %d.", i)
	}
	now := time.Now().UTC()
	f.setContent(id, now, now, "# Access\n\n"+strings.Join(lines, "\n\n"))
	out := syncDrive(t, dir)
	assert.Contains(t, out, "Added line 0.")
	assert.NotContains(t, out, "Added line 199.")
	assert.Contains(t, out, "more lines")
}
