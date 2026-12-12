// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/filelock"
	"github.com/grctool/grctool/internal/registry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// packageStrict runs package --strict over the window, or the default one.
func packageStrict(t *testing.T, dir string, window ...string) (string, int) {
	t.Helper()
	args := []string{"evidence", "package", "--period", "now", "--strict", "--output", filepath.Join(dir, "strict.zip")}
	if len(window) > 0 {
		args = append(args, "--window", window[0])
	}
	return combined(t, dir, args...)
}

// FEAT-009: migrate puts nothing into a folder that is not the task's.
func TestFEAT009_MigrateChecksTheDestination(t *testing.T) {
	for name, destination := range map[string][]string{
		"another task's": {"ET-0001"},
		"unclear":        {"ET-0001", "ET-0002"},
	} {
		t.Run(name, func(t *testing.T) {
			dir, window := layoutWorkspace(t)
			source := "data/evidence/ET-0002_Backup_review/" + window + "/task_two.md"
			writeWorkspaceFile(t, dir, source, "# task two\n")
			for i, ref := range destination {
				old := "data/evidence/ET-0002/202" + string(rune('4'+i)) + "-Q1"
				writeWorkspaceFile(t, dir, old+"/old.md", "# old\n")
				writeGenerationRecord(t, dir, old, ref)
			}

			out, code := combined(t, dir, "evidence", "migrate")
			assert.NotEqual(t, 0, code, out)
			assert.Contains(t, out, "Not moving ET-0002_Backup_review into evidence/ET-0002")
			assert.Contains(t, out, "ET-0001")
			assert.Regexp(t, "(?i)move (its|each) window", out)
			assert.FileExists(t, filepath.Join(dir, source))
			assert.NoDirExists(t, filepath.Join(dir, "data/evidence/ET-0002", window))

			review, _ := combined(t, dir, "evidence", "review", "ET-0002", "--window", window)
			assert.Contains(t, review, "# task two")
			zipPath := filepath.Join(dir, "pkg.zip")
			mustRun(t, dir, "evidence", "package", "--period", "now", "--window", window, "--output", zipPath)
			entries := strings.Join(zipNames(t, zipPath), "\n")
			assert.Contains(t, entries, "raw/ET-0002/"+window+"/task_two.md")
			assert.NotContains(t, entries, "raw/ET-0001/"+window+"/task_two.md")
		})
	}
}

// FEAT-009: migrate decides who owns a folder under the lock it moves under.
func TestFEAT009_MigrateDecidesUnderTheLock(t *testing.T) {
	dir, window := layoutWorkspace(t)
	source := "data/evidence/ET-0002_Backup_review/" + window
	writeWorkspaceFile(t, dir, source+"/notes.md", "# notes\n")

	lock, err := filelock.Acquire(registry.LockPath(filepath.Join(dir, "data")), time.Second)
	require.NoError(t, err)
	var out bytes.Buffer
	cmd := exec.Command(ensureBinaryExists(t), "evidence", "migrate")
	cmd.Dir, cmd.Env = dir, isolatedHome(dir)
	cmd.Stdout, cmd.Stderr = &out, &out
	require.NoError(t, cmd.Start())
	// Long enough for migrate to reach the lock.
	time.Sleep(3 * time.Second)
	writeGenerationRecord(t, dir, source, "ET-0001")
	require.NoError(t, lock.Release())

	assert.Error(t, cmd.Wait(), out.String())
	assert.Contains(t, out.String(), "Cannot tell which task ET-0002_Backup_review")
	assert.FileExists(t, filepath.Join(dir, source, "notes.md"))
	assert.NoDirExists(t, filepath.Join(dir, "data/evidence/ET-0002"))
}

// FEAT-009: a folder named for one task whose files record another is named by
// status scan, package and update, and fails --strict.
func TestFEAT009_NameAndRecordDisagree(t *testing.T) {
	for folder, kind := range map[string]string{
		"ET-0002":                         "generation",
		"Backup_review_ET-0002_328002":    "plan",
		"ET-0002_Alerting_copied_by_hand": "generation",
	} {
		t.Run(folder, func(t *testing.T) {
			dir, window := layoutWorkspace(t)
			writeWorkspaceFile(t, dir, "data/evidence/Access_review_ET-0001_328001/"+window+"/good.md", "# good\n")
			writeWorkspaceFile(t, dir, "data/evidence/Alerting_ET-0002_328002/"+window+"/good.md", "# good\n")
			copied := "data/evidence/" + folder + "/" + window
			writeWorkspaceFile(t, dir, copied+"/copied.md", "# copied\n")
			if kind == "plan" {
				writePlanRecord(t, dir, copied, "ET-0001")
			} else {
				writeGenerationRecord(t, dir, copied, "ET-0001")
			}
			named := func(out, what string) {
				t.Helper()
				assert.Contains(t, out, folder+`"`, what)
				assert.Contains(t, out, "its name says ET-0002 but its files record ET-0001", what)
				assert.Contains(t, out, "move its window folders into evidence/ET-0001/", what)
			}

			named(mustRun(t, dir, "status", "scan"), "status scan")
			zipPath := filepath.Join(dir, "pkg.zip")
			mustRun(t, dir, "evidence", "package", "--period", "now", "--window", window, "--output", zipPath)
			assert.NotContains(t, strings.Join(zipNames(t, zipPath), "\n"), "copied")
			description := zipEntry(t, zipPath, "AR-0001_Show_access_reviews/description.md")
			named(taskSection(description, "ET-0001"), "package ET-0001")
			named(taskSection(description, "ET-0002"), "package ET-0002")
			out, code := packageStrict(t, dir, window)
			assert.NotEqual(t, 0, code, out)
			named(out, "strict")
			out, _ = combined(t, dir, "evidence", "update", "--period", "now", "--window", window, "--dry-run")
			named(out, "update")
		})
	}
}

// FEAT-009: an unclear folder is named even when the task has no window to
// collect or no record.
func TestFEAT009_UnclearFoldersAreNamedBeforeEarlyExits(t *testing.T) {
	const folder = "Backup_review_ET-0002_328002"
	record := "data/docs/evidence_tasks/json/ET-0002_328002.json"
	for name, change := range map[string]func(t *testing.T, dir string){
		"weekly interval": func(t *testing.T, dir string) {
			writeWorkspaceFile(t, dir, record, `{"id":"328002","reference_id":"ET-0002","name":"Alerting","collection_interval":"week"}`)
		},
		"record removed": func(t *testing.T, dir string) {
			require.NoError(t, os.Remove(filepath.Join(dir, record)))
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir, window := layoutWorkspace(t)
			writeWorkspaceFile(t, dir, "data/evidence/ET-0001/"+window+"/good.md", "# good\n")
			for w, ref := range map[string]string{"2024-Q1": "ET-0002", "2024-Q2": "ET-0003"} {
				writeWorkspaceFile(t, dir, "data/evidence/"+folder+"/"+w+"/notes.md", "# notes\n")
				writeGenerationRecord(t, dir, "data/evidence/"+folder+"/"+w, ref)
			}
			change(t, dir)

			out, code := packageStrict(t, dir)
			assert.NotEqual(t, 0, code, out)
			assert.Contains(t, out, folder)
			zipPath := filepath.Join(dir, "pkg.zip")
			mustRun(t, dir, "evidence", "package", "--period", "now", "--output", zipPath)
			assert.Contains(t, taskSection(zipEntry(t, zipPath, "AR-0001_Show_access_reviews/description.md"), "ET-0002"), folder)
			out, _ = combined(t, dir, "evidence", "update", "--period", "now", "--dry-run")
			assert.Contains(t, out, folder, "update")
			out, _ = combined(t, dir, "evidence", "update", "--period", "now", "--task", "ET-0002", "--dry-run")
			assert.Contains(t, out, folder, "update --task")
		})
	}
}

// FEAT-013: only the two plan files at the top of a window are bookkeeping.
func TestFEAT013_PlanNamesElsewhereAreEvidence(t *testing.T) {
	dir, window := layoutWorkspace(t)
	base := "data/evidence/ET-0001/" + window + "/"
	// Alone, a nested file of that name is evidence too.
	writeWorkspaceFile(t, dir, base+"attachments/collection_plan.md", "# signed attachment\n")
	mustRun(t, dir, "evidence", "evaluate", "ET-0001", "--window", window)

	writeWorkspaceFile(t, dir, base+"attachments/collection_plan_metadata.yaml", "signed: true\n")
	writeWorkspaceFile(t, dir, base+"collection_plan.md/signed.txt", "in a folder of that name\n")
	writeWorkspaceFile(t, dir, base+"collection_plan_metadata.yaml", "task_ref: ET-0001\nentries: []\n")
	mustRun(t, dir, "evidence", "evaluate", "ET-0001", "--window", window)
	zipPath := filepath.Join(dir, "pkg.zip")
	mustRun(t, dir, "evidence", "package", "--period", "now", "--window", window, "--output", zipPath)
	raw := "AR-0001_Show_access_reviews/raw/ET-0001/" + window + "/"
	entries := zipNames(t, zipPath)
	for _, want := range []string{"attachments/collection_plan.md", "attachments/collection_plan_metadata.yaml", "collection_plan.md/signed.txt"} {
		assert.Contains(t, entries, raw+want)
	}
	assert.NotContains(t, entries, raw+"collection_plan_metadata.yaml")
	assert.Equal(t, "skipped", updateAction(t, dir, "ET-0001", window, 0)["Action"])

	writeWorkspaceFile(t, dir, base+"attachments/collection_plan.md", "# signed attachment, changed\n")
	section := taskSection(first(packageDescription(t, dir, window)), "ET-0001")
	assert.Contains(t, section, "Evaluation: out of date.")
	assert.Equal(t, "evaluated", updateAction(t, dir, "ET-0001", window, 0)["Action"])
}

// FEAT-013: the package says the full output is in it only for the file the
// tool wrote.
func TestFEAT013_OldSummaryNeedsTheToolsOwnFile(t *testing.T) {
	dir, window := layoutWorkspace(t)
	base := "data/evidence/ET-0001/" + window + "/"
	writeWorkspaceFile(t, dir, base+"archive/evidence-task-details.txt", "the output\n")
	writeWorkspaceFile(t, dir, base+"attachments/evidence-task-details.txt", "something else\n")
	writeWorkspaceFile(t, dir, "data/docs/evidence_collections.json", `{"records":[{"task_ref":"ET-0001","window":"`+window+`",
		"collected_at":"2025-12-01T00:00:00Z","tools":["evidence-task-details"],"summary":"old text","evaluated":false}]}`)
	section := taskSection(first(packageDescription(t, dir, window)), "ET-0001")
	assert.Contains(t, section, "shortened this summary")
	assert.NotContains(t, section, "The full output")

	writeWorkspaceFile(t, dir, base+"evidence-task-details.txt", "the output\n")
	section = taskSection(first(packageDescription(t, dir, window)), "ET-0001")
	assert.Contains(t, section, "The full output is in the raw files.")
}

// FEAT-013: the ZIP holds the bytes the score was compared with. The annotated
// list is a pipe here, which stops the build between that check and the write.
func TestFEAT013_PackageWritesTheBytesItChecked(t *testing.T) {
	dir, window := layoutWorkspace(t)
	file := "data/evidence/ET-0001/" + window + "/access_review.md"
	writeWorkspaceFile(t, dir, file, "# as scored\n")
	writeWorkspaceFile(t, dir, "data/evidence/ET-0002/"+window+"/alerts.md", "# alerts\n")
	mustRun(t, dir, "evidence", "evaluate", "ET-0001", "--window", window)
	zipPath, list := filepath.Join(dir, "pkg.zip"), filepath.Join(dir, "pkg.csv")
	require.NoError(t, syscall.Mkfifo(list, 0o600))

	var out bytes.Buffer
	cmd := exec.Command(ensureBinaryExists(t), "evidence", "package", "--period", "now", "--window", window, "--strict", "--output", zipPath)
	cmd.Dir, cmd.Env = dir, isolatedHome(dir)
	cmd.Stdout, cmd.Stderr = &out, &out
	require.NoError(t, cmd.Start())
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	require.Eventually(t, func() bool { _, err := os.Stat(zipPath); return err == nil }, 20*time.Second, 20*time.Millisecond)
	writeWorkspaceFile(t, dir, file, "# replaced after the check\n")
	// Let the build go on: feed it the list it is waiting to read.
	var err error
	require.Eventually(t, func() bool {
		pipe, openErr := os.OpenFile(list, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		if openErr == nil {
			_, _ = pipe.WriteString("request_id\n")
			_ = pipe.Close()
		}
		select {
		case err = <-done:
			return true
		default:
			return false
		}
	}, 20*time.Second, 100*time.Millisecond)
	require.NoError(t, err, out.String())

	assert.Equal(t, "# as scored\n", zipEntry(t, zipPath, "AR-0001_Show_access_reviews/raw/ET-0001/"+window+"/access_review.md"))
	assert.Contains(t, zipEntry(t, zipPath, "AR-0001_Show_access_reviews/description.md"), "Evaluation: score")
}

// Finder's ._ twins and .DS_Store are neither records nor evidence.
func TestFEAT013_FilesystemMetadataIsIgnored(t *testing.T) {
	dir, window := layoutWorkspace(t)
	writeWorkspaceFile(t, dir, "data/docs/evidence_tasks/json/._ET-0001_328001.json", "\x00\x05\x16\x07 not json")
	writeWorkspaceFile(t, dir, "data/evidence/ET-0001/"+window+"/notes.md", "# notes\n")
	for _, name := range []string{".DS_Store", "._notes.md"} {
		writeWorkspaceFile(t, dir, "data/evidence/ET-0001/"+window+"/"+name, "\x00")
		writeWorkspaceFile(t, dir, "data/evidence/ET-0002_Alerting/"+name, "\x00")
		writeWorkspaceFile(t, dir, "data/evidence/ET-0002/"+name, "\x00")
	}
	writeWorkspaceFile(t, dir, "data/evidence/ET-0002_Alerting/"+window+"/alerts.md", "# alerts\n")

	zipPath := filepath.Join(dir, "pkg.zip")
	out, code := combined(t, dir, "evidence", "package", "--period", "now", "--window", window, "--strict", "--output", zipPath)
	assert.Equal(t, 0, code, out)
	assert.NotContains(t, out, "._ET-0001")
	entries := strings.Join(zipNames(t, zipPath), "\n")
	assert.NotContains(t, entries, "._")
	assert.NotContains(t, entries, ".DS_Store")

	out, code = combined(t, dir, "evidence", "migrate")
	assert.Equal(t, 0, code, out)
	assert.NotContains(t, out, "._ET-0001")
	assert.FileExists(t, filepath.Join(dir, "data/evidence/ET-0002", window, "alerts.md"))
}
