// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Tugboat has no last synced copy to compare with, so a hand-made link edit
// wins and the sync says so, one line for each record it did that to.
func TestSync_FullSyncSaysWhichLinkEditsItKept(t *testing.T) {
	f, dir := newDownloadFixture(t)
	f.setBody("/api/policy/", sparsePolicyList)
	f.setBody("/api/org_control/", sparseControlList)
	f.taskList(embeddedAC7)
	out, err := fullSync(t, dir)
	require.NoError(t, err, "%s", out)
	assert.NotContains(t, out, "local link edit")

	mustRun(t, dir, "control", "add", "--ref", "AC-1", "--name", "Access policy", "--framework", "SOC2")
	mustRun(t, dir, "control", "link", "AC-1", "--task", "ET-0001")
	mustRun(t, dir, "control", "unlink", "AC7", "--task", "ET-0001")

	for range 2 {
		out, err = fullSync(t, dir)
		require.NoError(t, err, "%s", out)
		assert.Equal(t, 1, strings.Count(out, "local link edit"), out)
		assert.Contains(t, out, "ET-0001: kept your local link edit: AC-1 stays linked, AC7 stays unlinked (Tugboat's answer differs)")
	}
	assert.Len(t, storedRecord(t, dir, "evidence_tasks", "328001")["controls"], 1)

	// An answer without links disagrees with nothing.
	f.setBody("/api/org_evidence/", sparseTaskList)
	out, err = fullSync(t, dir)
	require.NoError(t, err, "%s", out)
	assert.NotContains(t, out, "local link edit")
}

func TestSync_DriveKeepsLinksAndShowsThemInTheControlSheet(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	writeDriveJSON(t, filepath.Join(dir, "data/docs/controls/json/C1_ctl-1_MFA.json"),
		domain.Control{ID: "ctl-1", ReferenceID: "C1", Name: "MFA", Description: "original", Status: "implemented"})
	writeDriveJSON(t, filepath.Join(dir, "data/docs/evidence_tasks/json/ET-0001_task-1_Review.json"),
		domain.EvidenceTask{ID: "task-1", ReferenceID: "ET-0001", Name: "Review MFA", Status: "open"})
	writeDrivePolicy(t, dir, domain.Policy{ID: "p1", ReferenceID: "POL-0001", Name: "Policy", Content: "MFA policy"})
	mustRun(t, dir, "control", "link", "C1", "--task", "ET-0001", "--policy", "POL-0001")
	syncDrive(t, dir, "--direction", "outbound")

	// The control sheet's row by column name, and a change made to it in Drive.
	controlRow := func(set map[string]string) map[string]string {
		f.mu.Lock()
		defer f.mu.Unlock()
		for id, rows := range f.sheetValues {
			if len(rows) < 2 || rows[1][0] != "C1" {
				continue
			}
			cells := map[string]string{}
			for len(rows[1]) < len(rows[0]) {
				rows[1] = append(rows[1], "")
			}
			for i, name := range rows[0] {
				if value, ok := set[fmt.Sprint(name)]; ok {
					rows[1][i] = value
					f.files[id].Modified = time.Now().UTC()
				}
				cells[fmt.Sprint(name)] = fmt.Sprint(rows[1][i])
			}
			return cells
		}
		t.Fatal("no control sheet")
		return nil
	}
	cells := controlRow(nil)
	assert.Equal(t, "ET-0001", cells["Mapped Evidence Tasks"])
	assert.Equal(t, "POL-0001", cells["Mapped Policies"])

	// A pull of a change, and an edit of the link cells themselves: the sheet
	// only shows links, so neither changes one.
	controlRow(map[string]string{"Status": "remote status", "Mapped Evidence Tasks": "ET-0009", "Mapped Policies": ""})
	syncDrive(t, dir)
	syncDrive(t, dir)
	assert.Equal(t, "remote status", storedRecord(t, dir, "controls", "ctl-1")["status"])
	assert.Equal(t, `["ctl-1"]`, fieldJSON(t, storedRecord(t, dir, "evidence_tasks", "task-1"), "controls"))
	assert.Len(t, storedRecord(t, dir, "evidence_tasks", "task-1")["related_controls"], 1)
	assert.Len(t, storedRecord(t, dir, "policies", "p1")["controls"], 1)
	view := mustRun(t, dir, "control", "view", "C1")
	assert.Equal(t, 1, strings.Count(view, "ET-0001"), view)
	assert.Contains(t, view, "POL-0001")
	t.Log(controlRow(nil))
}

func corruptLinkEdits(t *testing.T, dir string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "data", "docs", "link_edits.json"), []byte("{bad"), 0o600))
}

func TestSync_CorruptLinkEditsFileIsNamed(t *testing.T) {
	f, dir := newDownloadFixture(t)
	f.setBody("/api/policy/", sparsePolicyList)
	f.setBody("/api/org_control/", sparseControlList)
	f.taskList(embeddedAC7)
	requireSync(t, dir)
	corruptLinkEdits(t, dir)

	stdout, stderr, _ := runGrctool(t, dir, "sync", "validate")
	out := stdout + stderr
	assert.Contains(t, out, "link_edits.json")
	assert.NotContains(t, out, "Overall Status: valid")

	out = mustFail(t, dir, "validate-data")
	assert.Contains(t, out, "link_edits.json")

	out, err := fullSync(t, dir)
	assert.Error(t, err, "%s", out)
	assert.Contains(t, out, "link_edits.json")
	assert.NotContains(t, out, "Sync completed successfully")

	// Saves of records Tugboat knows need the file.
	for _, args := range [][]string{
		{"control", "link", "AC7", "--task", "ET-0001"},
		{"control", "unlink", "AC7", "--task", "ET-0001"},
		{"control", "link", "AC7", "--policy", "POL-0001"},
	} {
		assert.Contains(t, mustFail(t, dir, args...), "link_edits.json", "%v", args)
	}
}

func TestSync_LinkEditsAreNotRecordedForRecordsNoProviderKnows(t *testing.T) {
	dir := linkWorkspace(t)
	file := filepath.Join(dir, "data", "docs", "link_edits.json")
	mustRun(t, dir, "control", "link", "CC6.1", "--task", "ET-0001", "--policy", "POL-0001")
	assert.NoFileExists(t, file)
	mustRun(t, dir, "control", "unlink", "CC6.1", "--task", "ET-0001", "--policy", "POL-0001")
	assert.NoFileExists(t, file)
	view := mustRun(t, dir, "control", "view", "CC6.1")
	assert.NotContains(t, view, "ET-0001")
	assert.NotContains(t, view, "POL-0001")

	// So a damaged file does not stop work on them.
	corruptLinkEdits(t, dir)
	mustRun(t, dir, "control", "add", "--ref", "AC-2", "--name", "Review", "--framework", "SOC2")
	mustRun(t, dir, "control", "link", "AC-2", "--task", "ET-0001", "--policy", "POL-0001")
	view = mustRun(t, dir, "control", "view", "AC-2")
	assert.Contains(t, view, "ET-0001")
	assert.Contains(t, view, "POL-0001")
	mustRun(t, dir, "control", "unlink", "AC-2", "--task", "ET-0001", "--policy", "POL-0001")
	assert.NotContains(t, mustRun(t, dir, "control", "view", "AC-2"), "ET-0001")
}
