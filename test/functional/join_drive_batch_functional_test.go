//go:build functional

// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package functional

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/grctool/grctool/internal/domain"
	"github.com/stretchr/testify/assert"
)

// rowWrites counts the cell writes to Drive sheets.
func rowWrites(writes []string) int {
	count := 0
	for _, write := range writes {
		if strings.Contains(write, "/values:batchUpdate") {
			count++
		}
	}
	return count
}

func writeDriveControl(t *testing.T, dir, ref, name string) {
	t.Helper()
	writeDriveJSON(t, filepath.Join(dir, "data/docs/controls/json", ref+"_"+name+"_"+name+".json"),
		domain.Control{ID: name, ReferenceID: ref, Name: name, Status: "implemented"})
}

func TestDriveBatch_AnAnswerForAnotherSheetLinksNothingAndIsNotSentAgain(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	writeDriveControl(t, dir, "C1", "MFA")
	sent := 0
	f.mu.Lock()
	f.intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasSuffix(r.URL.Path, "/values:batchUpdate") {
			return false
		}
		sent++
		_, _ = w.Write([]byte(`{"spreadsheetId":"some-other-sheet"}`))
		return true
	}
	f.mu.Unlock()

	out := failDrive(t, dir)
	assert.Contains(t, out, "server may have created it")
	var control domain.Control
	driveRowFile(t, dir, "controls", "C1", &control)
	assert.Empty(t, control.ExternalIDs["gdrive"])

	failDrive(t, dir)
	f.mu.Lock()
	defer f.mu.Unlock()
	assert.Equal(t, 1, sent)
}

func TestDriveBatch_ARedirectedRowWriteIsNotFollowedOrSentAgain(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	writeDriveControl(t, dir, "C1", "MFA")
	sent := 0
	f.mu.Lock()
	f.intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasSuffix(r.URL.Path, "/values:batchUpdate") {
			return false
		}
		sent++
		w.Header().Set("Location", r.URL.RequestURI())
		w.WriteHeader(http.StatusTemporaryRedirect)
		return true
	}
	f.mu.Unlock()

	out := failDrive(t, dir)
	assert.Contains(t, out, "server may have created it")
	failDrive(t, dir)
	f.mu.Lock()
	defer f.mu.Unlock()
	assert.Equal(t, 1, sent)
}

func TestDriveBatch_ARecordEditedWhileAnotherBatchIsSentIsReadAgain(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	writeDriveControl(t, dir, "C1", "MFA")
	task := domain.EvidenceTask{ID: "task-1", ReferenceID: "ET-0001", Name: "Before", Status: "open"}
	path := filepath.Join(dir, "data/docs/evidence_tasks/json/ET-0001_task-1_Before.json")
	writeDriveJSON(t, path, task)
	edited := false
	f.mu.Lock()
	f.intercept = func(_ http.ResponseWriter, r *http.Request) bool {
		// The control rows are on their way; the task rows are not yet.
		if !edited && strings.HasSuffix(r.URL.Path, "/values:batchUpdate") {
			edited = true
			task.Name = "After"
			writeDriveJSON(t, path, task)
		}
		return false
	}
	f.mu.Unlock()

	syncDrive(t, dir)
	writes := f.takeWrites()
	assert.Equal(t, 1, rowWrites(writes), "only the control was sent")
	assert.NotContains(t, strings.Join(writes, "\n"), "Before")

	syncDrive(t, dir)
	writes = f.takeWrites()
	assert.Equal(t, 1, rowWrites(writes))
	assert.Contains(t, strings.Join(writes, "\n"), "After")
}

func TestDriveBatch_AnIncompleteSheetHoldsRowsUntilRetryCreate(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	writeDriveControl(t, dir, "C1", "MFA")
	syncDrive(t, dir)
	f.takeWrites()
	// A row without a Reference ID leaves the listing of controls incomplete.
	f.mu.Lock()
	for id, rows := range f.sheetValues {
		f.sheetValues[id] = append(rows, []interface{}{"", "A row someone typed"})
	}
	f.mu.Unlock()
	writeDriveControl(t, dir, "C2", "Logging")
	writeDriveControl(t, dir, "C3", "Backups")

	out := failDrive(t, dir)
	assert.Contains(t, out, "no control is created")
	assert.Contains(t, out, "--retry-create REF")
	assert.Zero(t, rowWrites(f.takeWrites()))

	out = failDrive(t, dir, "--retry-create", "C2")
	writes := f.takeWrites()
	assert.Equal(t, 1, rowWrites(writes), out)
	assert.Contains(t, strings.Join(writes, "\n"), "Logging")
	assert.NotContains(t, strings.Join(writes, "\n"), "Backups")
	var control domain.Control
	driveRowFile(t, dir, "controls", "C2", &control)
	assert.NotEmpty(t, control.ExternalIDs["gdrive"])
}
