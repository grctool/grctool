// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// combined runs the binary and returns everything it printed.
func combined(t *testing.T, dir string, args ...string) (string, int) {
	t.Helper()
	stdout, stderr, code := runGrctool(t, dir, args...)
	return stdout + stderr, code
}

func writeTaskRecord(t *testing.T, dir, ref, id, name string) {
	t.Helper()
	writeWorkspaceFile(t, dir, "data/docs/evidence_tasks/json/"+ref+"_328"+ref[len(ref)-3:]+".json",
		fmt.Sprintf(`{"id":%q,"reference_id":%q,"name":%q,"collection_interval":"quarter"}`, id, ref, name))
}

// writeOwnerRecords writes what the evidence writer of every release leaves in
// a window.
func writeOwnerRecords(t *testing.T, dir, windowDir, ref string) {
	t.Helper()
	writeGenerationRecord(t, dir, windowDir, ref)
	writePlanRecord(t, dir, windowDir, ref)
}

func writeGenerationRecord(t *testing.T, dir, windowDir, ref string) {
	t.Helper()
	writeWorkspaceFile(t, dir, windowDir+"/.generation/metadata.yaml", "task_id: \"x\"\ntask_ref: "+ref+"\nstatus: generated\n")
}

func writePlanRecord(t *testing.T, dir, windowDir, ref string) {
	t.Helper()
	writeWorkspaceFile(t, dir, windowDir+"/collection_plan_metadata.yaml", "task_ref: "+ref+"\nentries: []\n")
}

// Whose folder is it: what grctool wrote there decides, then the name checked
// against the records; otherwise every command names the folder.
func TestFEAT009_FolderOwnership(t *testing.T) {
	cases := []struct {
		name, folder, owner string
		records             func(t *testing.T, dir string)
		// Without metadata the name is confirmed by the records, or not.
		unclearWithoutMetadata bool
	}{
		{
			name: "record removed", folder: "ET-0001_Access_ET-0002_328002", owner: "ET-0002",
			records: func(t *testing.T, dir string) {
				require.NoError(t, os.Remove(filepath.Join(dir, "data/docs/evidence_tasks/json/ET-0002_328002.json")))
			},
			unclearWithoutMetadata: true,
		},
		{
			name: "record with a new ID", folder: "ET-0001_Access_ET-0002_328002", owner: "ET-0002",
			records: func(t *testing.T, dir string) { writeTaskRecord(t, dir, "ET-0002", "328099", "ET-0001 Access") },
		},
		{
			name: "alphanumeric ID replaced", folder: "ET-0001_Access_ET-0002_vendor-abc", owner: "ET-0002",
			records: func(t *testing.T, dir string) { writeTaskRecord(t, dir, "ET-0002", "replacement-id", "ET-0001 Access") },
		},
		{
			name: "both records fit", folder: "ET-0001_Ticket_ET-0002_328002", owner: "ET-0001",
			records: func(t *testing.T, dir string) {
				writeTaskRecord(t, dir, "ET-0001", "328001", "Ticket ET-0002 328002")
			},
			unclearWithoutMetadata: true,
		},
	}
	for _, tc := range cases {
		// Each kind of record decides on its own.
		for _, kind := range []string{"both", "generation", "plan", "none"} {
			t.Run(tc.name+" metadata="+kind, func(t *testing.T) {
				metadata := kind != "none"
				dir, window := layoutWorkspace(t)
				tc.records(t, dir)
				windowDir := "data/evidence/" + tc.folder + "/" + window
				writeWorkspaceFile(t, dir, windowDir+"/01_historic_evidence.md", "# Historic\n")
				switch kind {
				case "both":
					writeOwnerRecords(t, dir, windowDir, tc.owner)
				case "generation":
					writeGenerationRecord(t, dir, windowDir, tc.owner)
				case "plan":
					writePlanRecord(t, dir, windowDir, tc.owner)
				}
				unclear := !metadata && tc.unclearWithoutMetadata
				// Commands take a task by its record; a removed one has none.
				refs := []string{"ET-0001", "ET-0002"}
				if tc.name == "record removed" {
					refs = refs[:1]
				}
				other := map[string]string{"ET-0001": "ET-0002", "ET-0002": "ET-0001"}[tc.owner]
				named := func(out, what string) {
					assert.Contains(t, out, tc.folder, what)
					assert.Contains(t, out, "it could be ET-0001 or ET-0002", what)
					assert.Contains(t, out, "move its window folders into evidence/<ref>/", what)
				}

				status := mustRun(t, dir, "status", "scan")
				zipPath := filepath.Join(dir, "pkg.zip")
				mustRun(t, dir, "evidence", "package", "--period", "now", "--window", window, "--output", zipPath)
				entries := strings.Join(zipNames(t, zipPath), "\n")
				description := zipEntry(t, zipPath, "AR-0001_Show_access_reviews/description.md")
				strict, strictCode := combined(t, dir, "evidence", "package", "--period", "now", "--window", window, "--strict", "--output", zipPath)

				if unclear {
					assert.Contains(t, status, "found 0 tasks")
					named(status, "status")
					assert.NotContains(t, entries, "historic")
					named(taskSection(description, "ET-0002"), "package ET-0002")
					for _, ref := range refs {
						named(taskSection(description, ref), "package "+ref)
						out, _ := combined(t, dir, "evidence", "review", ref, "--window", window)
						assert.NotContains(t, out, "# Historic")
						named(out, "review "+ref)
						out, code := combined(t, dir, "evidence", "evaluate", ref, "--window", window)
						assert.NotEqual(t, 0, code)
						named(out, "evaluate "+ref)
						out, _ = combined(t, dir, "evidence", "update", "--period", "now", "--task", ref, "--window", window, "--dry-run")
						named(out, "update "+ref)
					}
					assert.NotEqual(t, 0, strictCode)
					assert.Contains(t, strict, tc.folder)
					out, code := combined(t, dir, "evidence", "migrate")
					assert.NotEqual(t, 0, code)
					assert.Contains(t, out, "Cannot tell which task "+tc.folder)
					assert.FileExists(t, filepath.Join(dir, windowDir, "01_historic_evidence.md"))
					return
				}

				assert.Contains(t, status, "found 1 tasks")
				assert.Contains(t, entries, "raw/"+tc.owner+"/"+window+"/01_historic_evidence.md")
				assert.NotContains(t, entries, "raw/"+other+"/")
				for _, ref := range refs {
					out := mustRun(t, dir, "evidence", "review", ref, "--window", window)
					assert.Equal(t, ref == tc.owner, strings.Contains(out, "# Historic"), "review %s", ref)
				}
				mustRun(t, dir, "evidence", "migrate")
				// Only a <ref>_<name> folder of its owner moves.
				moved := filepath.Join(dir, "data/evidence", tc.owner, window, "01_historic_evidence.md")
				if strings.HasPrefix(tc.folder, tc.owner+"_") {
					assert.FileExists(t, moved)
				} else {
					assert.FileExists(t, filepath.Join(dir, windowDir, "01_historic_evidence.md"))
				}
				assert.NoDirExists(t, filepath.Join(dir, "data/evidence", other))

				// What migrate left is read and packaged as before.
				for _, ref := range refs {
					out := mustRun(t, dir, "evidence", "review", ref, "--window", window)
					assert.Equal(t, ref == tc.owner, strings.Contains(out, "# Historic"), "review %s after migrate", ref)
				}
				mustRun(t, dir, "evidence", "package", "--period", "now", "--window", window, "--output", zipPath)
				entries = strings.Join(zipNames(t, zipPath), "\n")
				assert.Contains(t, entries, "raw/"+tc.owner+"/"+window+"/01_historic_evidence.md")
				assert.NotContains(t, entries, "raw/"+other+"/")
			})
		}
	}
}

// Windows of one folder that record different tasks make the folder unclear.
func TestFEAT009_WindowsThatDisagree(t *testing.T) {
	dir, window := layoutWorkspace(t)
	for w, ref := range map[string]string{"2024-Q1": "ET-0001", window: "ET-0002"} {
		writeWorkspaceFile(t, dir, "data/evidence/ET-0002/"+w+"/notes.md", "# "+ref+"\n")
		writeOwnerRecords(t, dir, "data/evidence/ET-0002/"+w, ref)
	}
	for _, ref := range []string{"ET-0001", "ET-0002"} {
		out, _ := combined(t, dir, "evidence", "review", ref, "--window", window)
		assert.Contains(t, out, "its files record ET-0001 in 2024-Q1 and ET-0002 in "+window)
		assert.Contains(t, out, "Move each window into evidence/<ref>/")
	}
	// Nothing is written into a folder that would not be read back.
	out, code := combined(t, dir, "tool", "evidence-writer", "--task-ref", "ET-0002", "--title", "More", "--content", "# more")
	assert.NotEqual(t, 0, code, out)
	assert.Contains(t, out, "cannot use evidence/ET-0002")
	written, err := filepath.Glob(filepath.Join(dir, "data/evidence/ET-0002", window, "*more*"))
	require.NoError(t, err)
	assert.Empty(t, written)

	// Following the advice settles it.
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "data/evidence/ET-0001"), 0o755))
	require.NoError(t, os.Rename(filepath.Join(dir, "data/evidence/ET-0002/2024-Q1"), filepath.Join(dir, "data/evidence/ET-0001/2024-Q1")))
	assert.Contains(t, mustRun(t, dir, "status", "scan"), "found 2 tasks")
}

// A folder name with a newline is still found.
func TestFEAT009_NewlineInFolderName(t *testing.T) {
	dir, window := layoutWorkspace(t)
	writeWorkspaceFile(t, dir, "data/evidence/Before\nBreak_ET-0002_328002/"+window+"/original.md", "# original\n")
	assert.Contains(t, mustRun(t, dir, "evidence", "review", "ET-0002", "--window", window), "# original")
	assert.Contains(t, mustRun(t, dir, "status", "scan"), "found 1 tasks")
}

func digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

// Every distinct file has its own name in the package.
func TestFEAT013_PackageKeepsEveryDistinctFile(t *testing.T) {
	dir, window := layoutWorkspace(t)
	old := "data/evidence/Access_review_ET-0001_328001/" + window + "/"
	contents := map[string]string{
		old + "same.md":                                "original\n",
		old + "ET-0001/same.md":                        "nested original, should survive\n",
		old + "SAME.MD.bak":                            "other\n",
		"data/evidence/ET-0001/" + window + "/same.md": "second folder\n",
		"data/evidence/ET-0001/" + window + "/Access_review_ET-0001_328001":                   "a file named like a folder\n",
		"data/evidence/ET-0001/" + window + "/duplicate-2/same.md":                            "third\n",
		"data/evidence/Again_ET-0001_328001/" + window + "/Same.md":                           "upper case\n",
		"data/evidence/Again_ET-0001_328001/" + window + "/Access_review_ET-0001_328001/x.md": "under a folder\n",
	}
	want := map[string]bool{}
	for rel, body := range contents {
		writeWorkspaceFile(t, dir, rel, body)
		want[digest([]byte(body))] = true
	}
	zipPath := filepath.Join(dir, "pkg.zip")
	mustRun(t, dir, "evidence", "package", "--period", "now", "--window", window, "--output", zipPath)

	zr, err := zip.OpenReader(zipPath)
	require.NoError(t, err)
	defer zr.Close()
	got, names := map[string]bool{}, map[string]bool{}
	for _, f := range zr.File {
		key := strings.ToLower(f.Name)
		assert.False(t, names[key], "written twice: %s", f.Name)
		names[key] = true
		if strings.Contains(f.Name, "/raw/ET-0001/") {
			r, err := f.Open()
			require.NoError(t, err)
			data, err := io.ReadAll(r)
			require.NoError(t, err)
			r.Close()
			got[digest(data)] = true
		}
	}
	for name := range names {
		for other := range names {
			assert.False(t, strings.HasPrefix(other, name+"/"), "%s is both a file and a folder", name)
		}
	}
	assert.Equal(t, want, got)
}

// A file the package would not include does not stop it.
func TestFEAT013_UnreadableArchiveFileDoesNotStopThePackage(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	dir, window := layoutWorkspace(t)
	for _, ref := range []string{"ET-0001", "ET-0002"} {
		writeWorkspaceFile(t, dir, "data/evidence/"+ref+"/"+window+"/access_review.md", accessReview)
		mustRun(t, dir, "evidence", "evaluate", ref, "--window", window)
	}
	historical := filepath.Join(dir, "data/evidence/ET-0001", window, "archive", "historical.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(historical), 0o755))
	require.NoError(t, os.WriteFile(historical, []byte("old"), 0o000))

	zipPath := filepath.Join(dir, "pkg.zip")
	mustRun(t, dir, "evidence", "package", "--period", "now", "--window", window, "--output", zipPath)
	description := zipEntry(t, zipPath, "AR-0001_Show_access_reviews/description.md")
	section := taskSection(description, "ET-0001")
	assert.Contains(t, section, "Evaluation: not verified")
	assert.Contains(t, section, "historical.md")
	assert.NotContains(t, section, "pass=")
	assert.Contains(t, taskSection(description, "ET-0002"), "pass=")
	for _, ref := range []string{"ET-0001", "ET-0002"} {
		assert.Contains(t, zipNames(t, zipPath), "AR-0001_Show_access_reviews/raw/"+ref+"/"+window+"/access_review.md")
	}
	out, code := combined(t, dir, "evidence", "package", "--period", "now", "--window", window, "--strict", "--output", zipPath)
	assert.NotEqual(t, 0, code)
	assert.Contains(t, out, "historical.md")
}

// An unreadable collection plan stops nothing.
func TestFEAT010_UnreadableCollectionPlan(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	dir, window := layoutWorkspace(t)
	windowDir := filepath.Join(dir, "data/evidence/ET-0001", window)
	writeWorkspaceFile(t, dir, "data/evidence/ET-0001/"+window+"/access_review.md", accessReview)
	for _, name := range []string{"collection_plan.md", "collection_plan_metadata.yaml"} {
		require.NoError(t, os.WriteFile(filepath.Join(windowDir, name), []byte("x"), 0o000))
	}
	mustRun(t, dir, "evidence", "evaluate", "ET-0001", "--window", window)
	mustRun(t, dir, "evidence", "review", "ET-0001", "--window", window)
	assert.Equal(t, "skipped", updateAction(t, dir, "ET-0001", window, 0)["Action"])
}

// Collection plans are bookkeeping, not evidence.
func TestFEAT013_CollectionPlansAreNotEvidence(t *testing.T) {
	dir, window := layoutWorkspace(t)
	writeOwnerRecords(t, dir, "data/evidence/ET-0001/"+window, "ET-0001")
	writeWorkspaceFile(t, dir, "data/evidence/ET-0001/"+window+"/collection_plan.md", "# plan\n")
	zipPath := filepath.Join(dir, "pkg.zip")
	_, code := combined(t, dir, "evidence", "package", "--period", "now", "--window", window, "--strict", "--output", zipPath)
	assert.NotEqual(t, 0, code, "plan files do not satisfy --strict")
	mustRun(t, dir, "evidence", "package", "--period", "now", "--window", window, "--output", zipPath)
	assert.NotContains(t, strings.Join(zipNames(t, zipPath), "\n"), "collection_plan")

	// An old summary whose tool output is not in the package claims nothing
	// about raw files, whatever else is there.
	writeWorkspaceFile(t, dir, "data/evidence/ET-0001/"+window+"/archive/evidence-task-details.txt", "{}")
	writeWorkspaceFile(t, dir, "data/evidence/ET-0001/"+window+"/notes.md", "# notes\n")
	writeWorkspaceFile(t, dir, "data/docs/evidence_collections.json", `{"records":[{"task_ref":"ET-0001","window":"`+window+`",
		"collected_at":"2025-12-01T00:00:00Z","tools":["evidence-task-details"],"summary":"old text","evaluated":false}]}`)
	section := taskSection(first(packageDescription(t, dir, window)), "ET-0001")
	assert.Contains(t, section, "An earlier version of GRCTool shortened this summary.")
	assert.NotContains(t, section, "The full output")

	// A plan written after an evaluation does not make it out of date, and
	// neither does a score saved when plans were still counted.
	require.NoError(t, os.Remove(filepath.Join(dir, "data/docs/evidence_collections.json")))
	mustRun(t, dir, "evidence", "evaluate", "ET-0001", "--window", window)
	writeWorkspaceFile(t, dir, "data/evidence/ET-0001/"+window+"/collection_plan.md", "# plan, rewritten\n")
	assert.Equal(t, "skipped", updateAction(t, dir, "ET-0001", window, 0)["Action"])

	path := filepath.Join(dir, "data", "docs", "evidence_collections.json")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var cols map[string][]map[string]any
	require.NoError(t, json.Unmarshal(data, &cols))
	evaluation := cols["records"][0]["evaluation"].(map[string]any)
	evaluation["files"] = append(evaluation["files"].([]any), map[string]any{"name": "collection_plan.md", "sha256": "0"})
	data, err = json.Marshal(cols)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0o644))
	assert.Equal(t, "skipped", updateAction(t, dir, "ET-0001", window, 0)["Action"])

	// The plan entry does not hide a change to the evidence it sits beside.
	writeWorkspaceFile(t, dir, "data/evidence/ET-0001/"+window+"/notes.md", "# notes, changed\n")
	section = taskSection(first(packageDescription(t, dir, window)), "ET-0001")
	assert.Contains(t, section, "Evaluation: out of date.")
	assert.Equal(t, "evaluated", updateAction(t, dir, "ET-0001", window, 0)["Action"])
}

// Records, plans and metadata that are not regular files are skipped, not read.
func TestFEAT009_SpecialFilesDoNotStall(t *testing.T) {
	mkfifo := func(t *testing.T, path string) {
		t.Helper()
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		if out, err := exec.Command("mkfifo", path).CombinedOutput(); err != nil {
			t.Skipf("no mkfifo: %v %s", err, out)
		}
	}
	for name, tc := range map[string]struct {
		fifo string
		args []string
	}{
		"task record": {"data/docs/evidence_tasks/json/slow.json",
			[]string{"status", "scan"}},
		"plan metadata": {"data/evidence/ET-0001/WINDOW/collection_plan_metadata.yaml",
			[]string{"tool", "evidence-writer", "--task-ref", "ET-0001", "--title", "T", "--content", "# c"}},
		"generation metadata": {"data/evidence/ET-0001/WINDOW/.generation/metadata.yaml",
			[]string{"status", "scan"}},
	} {
		t.Run(name, func(t *testing.T) {
			dir, window := layoutWorkspace(t)
			writeWorkspaceFile(t, dir, "data/evidence/Notes_ET-0002_vendor-abc/"+window+"/other.md", "# o\n")
			writeWorkspaceFile(t, dir, "data/evidence/ET-0001/"+window+"/access_review.md", accessReview)
			fifo := filepath.Join(dir, filepath.FromSlash(strings.Replace(tc.fifo, "WINDOW", window, 1)))
			mkfifo(t, fifo)
			// The plan is looked for when its markdown exists.
			writeWorkspaceFile(t, dir, "data/evidence/ET-0001/"+window+"/collection_plan.md", "# plan\n")

			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, ensureBinaryExists(t), append([]string{"--config", filepath.Join(dir, ".grctool.yaml")}, tc.args...)...)
			cmd.Dir, cmd.Env = dir, isolatedHome(dir)
			out, err := cmd.CombinedOutput()
			require.NoError(t, ctx.Err(), "stalled: %s", out)
			assert.NoError(t, err, "%s", out)
			assert.Contains(t, string(out), "not a regular file")
		})
	}
}
