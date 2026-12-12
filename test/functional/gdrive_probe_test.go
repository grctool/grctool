// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDriveReview_TemplateSurvivesPullAndOverlappingEditConflicts(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	policy := domain.Policy{ID: "local-1", ReferenceID: "POL-0001", Name: "Policy", Owner: "Security",
		Description: "local description", Status: "published", Tags: []domain.Tag{{Name: "local tag"}},
		Content: "# {{organization.name}} policy\n\nBody\n\nContact [owner]"}
	path := writeDrivePolicy(t, dir, policy)
	syncDrive(t, dir, "--direction", "outbound")
	saved := readDrivePolicy(t, path)
	id := saved.ExternalIDs["gdrive"]
	now := time.Now().UTC()

	f.setContent(id, now, now, "# Acme policy\n\nChanged remotely\n\nContact Security Team")
	acceptDrive(t, dir)
	saved = readDrivePolicy(t, path)
	assert.Equal(t, "# {{organization.name}} policy\n\nChanged remotely\n\nContact [owner]", saved.Content)
	assert.Equal(t, policy.Description, saved.Description)
	assert.Equal(t, policy.Owner, saved.Owner)
	assert.Equal(t, policy.Status, saved.Status)
	assert.Equal(t, policy.Tags, saved.Tags)

	changed := "# Globex policy\n\nChanged remotely\n\nContact Security Team"
	f.setContent(id, now, now, changed)
	out := syncDrive(t, dir)
	assert.Contains(t, out, "accepting replaces template variables: organization.name")
	assert.Equal(t, saved.Content, readDrivePolicy(t, path).Content)
	shown := acceptArg(t, out)
	out = syncDrive(t, dir, "--conflict-policy", "remote_wins")
	assert.Equal(t, shown, acceptArg(t, out))
	assert.Equal(t, saved.Content, readDrivePolicy(t, path).Content)
	syncDrive(t, dir, "--accept", shown)
	assert.Equal(t, "# Globex policy\n\nChanged remotely\n\nContact [owner]", readDrivePolicy(t, path).Content)
}

func driveRowFile(t *testing.T, dir, kind, ref string, record any) string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "data", "docs", kind, "json", ref+"_*.json"))
	require.NoError(t, err)
	require.Len(t, paths, 1)
	body, err := os.ReadFile(paths[0])
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(body, record))
	return paths[0]
}

func TestDriveReview_SheetsPreserveLocalFieldsAndConflictByRow(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	control := domain.Control{ID: "ctl-1", ReferenceID: "C1", Name: "MFA", Description: "original", Status: "implemented"}
	task := domain.EvidenceTask{ID: "task-1", ReferenceID: "ET-0001", Name: "Review MFA", Guidance: "local guidance", Status: "open"}
	writeDriveJSON(t, filepath.Join(dir, "data/docs/controls/json/C1_ctl-1_MFA.json"), control)
	writeDriveJSON(t, filepath.Join(dir, "data/docs/controls/json/C2_ctl-2_Logging.json"),
		domain.Control{ID: "ctl-2", ReferenceID: "C2", Name: "Logging", Status: "implemented"})
	writeDriveJSON(t, filepath.Join(dir, "data/docs/evidence_tasks/json/ET-0001_task-1_Review.json"), task)
	syncDrive(t, dir, "--direction", "outbound")

	controlPath := driveRowFile(t, dir, "controls", "C1", &control)
	control.Help = "survives the remote pull"
	writeDriveJSON(t, controlPath, control)
	f.mu.Lock()
	for id, rows := range f.sheetValues {
		for _, row := range rows[1:] {
			if row[0] == "C1" || row[0] == "ET-0001" {
				row[2] = "remote status"
			}
		}
		f.files[id].Modified = time.Now().UTC()
	}
	f.mu.Unlock()
	syncDrive(t, dir)
	driveRowFile(t, dir, "controls", "C1", &control)
	driveRowFile(t, dir, "evidence_tasks", "ET-0001", &task)
	assert.Equal(t, "survives the remote pull", control.Help)
	assert.Equal(t, "local guidance", task.Guidance)
	assert.Equal(t, "remote status", control.Status)
	assert.Equal(t, "remote status", task.Status)

	control.Status = "local status"
	writeDriveJSON(t, controlPath, control)
	f.mu.Lock()
	for _, rows := range f.sheetValues {
		for _, row := range rows[1:] {
			switch row[0] {
			case "C1":
				row[2] = "conflicting status"
			case "C2":
				row[2] = "independent change"
			}
		}
	}
	f.mu.Unlock()
	out := syncDrive(t, dir)
	assert.Contains(t, out, "needs a decision")
	driveRowFile(t, dir, "controls", "C1", &control)
	assert.Equal(t, "local status", control.Status)
	other := domain.Control{}
	driveRowFile(t, dir, "controls", "C2", &other)
	assert.Equal(t, "independent change", other.Status)
	syncDrive(t, dir, "--conflict-policy", "remote_wins")
	driveRowFile(t, dir, "controls", "C1", &control)
	assert.Equal(t, "conflicting status", control.Status)
	assert.Equal(t, "survives the remote pull", control.Help)
}

func TestDriveReview_MissingPolicyIsReportedByIDAndStaysLinked(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	path := writeDrivePolicy(t, dir, domain.Policy{ID: "local-1", ReferenceID: "POL-0001", Name: "Access Policy", Content: "private copy"})
	syncDrive(t, dir, "--direction", "outbound")
	policy := readDrivePolicy(t, path)
	id := policy.ExternalIDs["gdrive"]
	now := time.Now().UTC()
	f.setContent("other", now, now, "other document")
	f.mu.Lock()
	delete(f.files, id)
	f.mu.Unlock()
	f.takeWrites()
	out, err := RunFunctional(t, dir, "sync", "provider", "gdrive")
	require.Error(t, err, "%s", out)
	assert.Contains(t, out, "was not found in Drive")
	out, err = RunFunctional(t, dir, "sync", "provider", "gdrive", "--direction", "outbound")
	require.Error(t, err, "%s", out)
	assert.Contains(t, out, "was not found in Drive")
	assert.Empty(t, f.takeWrites())
	assert.Equal(t, "private copy", readDrivePolicy(t, path).Content)
	assert.NotContains(t, out, "deleted in Drive")
	assert.Equal(t, id, readDrivePolicy(t, path).ExternalIDs["gdrive"])
}

func TestAHQReview_DeletedAndEmptyListingsHaveDifferentStatus(t *testing.T) {
	f, dir := reviewWorkspace(t, map[string]any{"title": "Missing policy", "content": "local body"})
	f.mu.Lock()
	delete(f.policies, "pol-1")
	f.mu.Unlock()
	out := ahqFails(t, dir)
	assert.Contains(t, out, "entirely empty listing")
	assert.NotContains(t, out, "deleted in AccountableHQ")
	f.put("other", map[string]any{"title": "Other policy", "content": "other"})
	out = ahqFails(t, dir, "--direction", "outbound")
	assert.Contains(t, out, "Missing policy")
	assert.Contains(t, out, "deleted in AccountableHQ")
	assert.Contains(t, out, "--unlink <reference> --retry-create <reference>")
	status, code := grc(t, dir, "sync", "status")
	require.Zero(t, code, status)
	assert.Contains(t, status, "deleted in AccountableHQ")
	assert.Equal(t, "local body", localContent(t, dir))
	assert.Empty(t, f.takeWrites())
}

func TestDriveReview_PartialListingAndErrorsDoNotMarkDeletion(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	writeDrivePolicy(t, dir, domain.Policy{ID: "local-1", ReferenceID: "POL-0001", Name: "Policy", Content: "body"})
	syncDrive(t, dir)
	f.mu.Lock()
	f.intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodGet && r.URL.Path == "/drive/v3/files" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"incompleteSearch":true,"files":[]}`))
			return true
		}
		return false
	}
	f.mu.Unlock()
	out, err := RunFunctional(t, dir, "sync", "provider", "gdrive")
	require.Error(t, err)
	assert.Contains(t, out, "incomplete listing")
	assert.NotContains(t, out, "deleted in Drive")
	status, err := RunFunctional(t, dir, "sync", "status")
	require.NoError(t, err)
	assert.NotContains(t, status, "deleted in Drive")
}

func TestDriveReview_CompletePagesAndFailedImportRetried(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	now := time.Now().UTC()
	f.setContent("first", now, now, "First")
	f.setContent("second", now, now, "Second")
	f.mu.Lock()
	blocked := true
	f.intercept = func(w http.ResponseWriter, r *http.Request) bool {
		switch r.URL.Path {
		case "/drive/v3/files":
			if r.URL.Query().Get("pageToken") == "next" {
				_ = json.NewEncoder(w).Encode(map[string]any{"files": []*testDriveFile{f.files["second"]}})
			} else {
				_ = json.NewEncoder(w).Encode(map[string]any{"files": []*testDriveFile{f.files["first"]}, "nextPageToken": "next"})
			}
			return true
		case "/drive/v3/files/second/export":
			if blocked {
				http.Error(w, "PRIVATE_PROVIDER_RESPONSE", http.StatusForbidden)
				return true
			}
		}
		return false
	}
	f.mu.Unlock()
	out, err := RunFunctional(t, dir, "sync", "provider", "gdrive")
	require.Error(t, err)
	assert.Contains(t, out, "HTTP 403")
	assert.NotContains(t, out, "PRIVATE_PROVIDER_RESPONSE")
	audit, err := RunFunctional(t, dir, "sync", "audit-log", "--json")
	require.NoError(t, err)
	assert.NotContains(t, audit, "PRIVATE_PROVIDER_RESPONSE")
	f.mu.Lock()
	blocked = false
	f.mu.Unlock()
	syncDrive(t, dir)
	require.Len(t, policyFiles(t, dir), 2)
}

func TestDriveReview_LostCreateAnswerLinksOneDocument(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	path := writeDrivePolicy(t, dir, domain.Policy{ID: "local-1", ReferenceID: "POL-0001", Name: "Policy", Content: "body"})
	f.mu.Lock()
	f.intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodPost || r.URL.Path != "/upload/drive/v3/files" {
			return false
		}
		assert.Empty(t, f.files)
		now := time.Now().UTC()
		f.files["accepted"] = &testDriveFile{ID: "accepted", Name: "Policy", Type: driveDocMIME,
			Parents: []string{"root"}, Modified: now, History: []testDriveRevision{{ID: "1", Modified: now, content: "body"}}}
		http.Error(w, "unsent acknowledgement", http.StatusServiceUnavailable)
		return true
	}
	f.mu.Unlock()
	out, err := RunFunctional(t, dir, "sync", "provider", "gdrive")
	require.Error(t, err)
	assert.Contains(t, out, "server may have created it")
	// Nothing is linked on a guess; the operator says which record it is.
	out, err = RunFunctional(t, dir, "sync", "provider", "gdrive")
	require.Error(t, err)
	assert.Contains(t, out, "candidates: accepted")
	syncDrive(t, dir, "--link", "POL-0001=accepted")
	assert.Equal(t, "accepted", readDrivePolicy(t, path).ExternalIDs["gdrive"])
	f.mu.Lock()
	defer f.mu.Unlock()
	assert.Len(t, f.files, 1)
}

func driveLinkedPolicy(t *testing.T) (*testDrive, string, string, domain.Policy) {
	t.Helper()
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	path := writeDrivePolicy(t, dir, domain.Policy{ID: "local-1", ReferenceID: "POL-0001", Name: "Policy", Content: "original"})
	syncDrive(t, dir, "--direction", "outbound")
	f.takeWrites()
	return f, dir, path, readDrivePolicy(t, path)
}

func TestDriveReview_EditAfterComparingIsNotOverwritten(t *testing.T) {
	f, dir, path, policy := driveLinkedPolicy(t)
	id := policy.ExternalIDs["gdrive"]
	policy.Content = "local edit"
	writeDrivePolicy(t, dir, policy)
	f.mu.Lock()
	reads := 0
	f.intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/drive/v3/files/"+id+"/export" {
			reads++
			if reads == 2 {
				file := f.files[id]
				file.History[len(file.History)-1].content = "remote edit with same revision and timestamp"
			}
		}
		return false
	}
	f.mu.Unlock()
	out := syncDrive(t, dir, "--direction", "outbound")
	assert.Contains(t, out, "remote record changed after it was compared")
	assert.Equal(t, "local edit", readDrivePolicy(t, path).Content)
	assert.Empty(t, f.takeWrites())
}

func TestDriveReview_DocumentRetryDoesNotOverwriteTheInterveningEdit(t *testing.T) {
	f, dir, _, policy := driveLinkedPolicy(t)
	id := policy.ExternalIDs["gdrive"]
	policy.Content = "local edit"
	writeDrivePolicy(t, dir, policy)
	f.mu.Lock()
	attempts := 0
	f.intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodPatch {
			return false
		}
		attempts++
		file := f.files[id]
		file.History[len(file.History)-1].content = "intervening edit"
		w.Header().Set("Retry-After", "0")
		http.Error(w, "PRIVATE_FAILED_WRITE_BODY", http.StatusServiceUnavailable)
		return true
	}
	f.mu.Unlock()
	out := syncDrive(t, dir, "--direction", "outbound")
	assert.Contains(t, out, "needs a decision")
	assert.Contains(t, out, "intervening edit")
	assert.NotContains(t, out, "PRIVATE_FAILED_WRITE_BODY")
	f.mu.Lock()
	defer f.mu.Unlock()
	assert.Equal(t, 1, attempts)
}

func TestDriveReview_ConflictingLinksAreRejected(t *testing.T) {
	f, dir, _, policy := driveLinkedPolicy(t)
	policy.ID, policy.ReferenceID, policy.Content = "local-2", "POL-0002", "second copy"
	writeDrivePolicy(t, dir, policy)
	out, err := RunFunctional(t, dir, "sync", "provider", "gdrive", "--direction", "outbound")
	require.Error(t, err)
	assert.Contains(t, out, "all linked to gdrive record")
	assert.Empty(t, f.takeWrites())
}

func TestDriveReview_LocalEditDuringPullIsKept(t *testing.T) {
	f, dir, path, policy := driveLinkedPolicy(t)
	id := policy.ExternalIDs["gdrive"]
	now := time.Now().UTC()
	f.setContent(id, now, now, "remote edit")
	policy.Content = "local edit while fetching"
	shown := acceptArg(t, syncDrive(t, dir))
	f.mu.Lock()
	f.intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/drive/v3/files/"+id+"/export" {
			body, _ := json.Marshal(policy)
			assert.NoError(t, os.WriteFile(path, body, 0o600))
			f.intercept = nil
		}
		return false
	}
	f.mu.Unlock()
	out := syncDrive(t, dir, "--accept", shown)
	assert.Contains(t, out, "changed locally during the sync")
	assert.Equal(t, policy.Content, readDrivePolicy(t, path).Content)
	assert.Contains(t, syncDrive(t, dir), "needs a decision")
}

func TestDriveReview_PostWriteRemoteEditIsAConflict(t *testing.T) {
	f, dir, path, policy := driveLinkedPolicy(t)
	id := policy.ExternalIDs["gdrive"]
	policy.Content = "outbound edit"
	writeDrivePolicy(t, dir, policy)
	f.mu.Lock()
	patched := false
	f.intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodPatch {
			patched = true
		}
		if patched && r.Method == http.MethodGet && r.URL.Path == "/drive/v3/files/"+id {
			file := f.files[id]
			now := time.Now().UTC()
			file.History = append(file.History, testDriveRevision{ID: "third", Modified: now, content: "edit after acknowledged write"})
			file.Modified = now
			file.Version++
			f.intercept = nil
		}
		return false
	}
	f.mu.Unlock()
	assert.Contains(t, syncDrive(t, dir, "--direction", "outbound"), "needs a decision")
	assert.NotEqual(t, "third", readDrivePolicy(t, path).SyncMetadata.RemoteVersion["gdrive"])
	assert.Contains(t, syncDrive(t, dir), "needs a decision")
	assert.Equal(t, policy.Content, readDrivePolicy(t, path).Content)
}

func TestDriveReview_NewerDetailWinsOverListTime(t *testing.T) {
	f, dir, path, policy := driveLinkedPolicy(t)
	id := policy.ExternalIDs["gdrive"]
	now := time.Now().UTC()
	policy.UpdatedAt = now.Add(time.Minute)
	policy.Content = "local edit"
	writeDrivePolicy(t, dir, policy)
	f.mu.Lock()
	f.intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/drive/v3/files" || r.Method != http.MethodGet {
			return false
		}
		file := f.files[id]
		_ = json.NewEncoder(w).Encode(map[string]any{"files": []*testDriveFile{file}})
		file.Modified = now.Add(time.Hour)
		file.History = append(file.History, testDriveRevision{ID: "later", Modified: file.Modified, content: "newer edit"})
		f.intercept = nil
		return true
	}
	f.mu.Unlock()
	out := syncDrive(t, dir, "--direction", "bidirectional", "--conflict-policy", "newest_wins")
	assert.Contains(t, out, "newest_wins does not apply")
	assert.Equal(t, "local edit", readDrivePolicy(t, path).Content)
	syncDrive(t, dir, "--accept", acceptArg(t, out))
	assert.Equal(t, "newer edit", readDrivePolicy(t, path).Content)
	assert.Empty(t, f.takeWrites())
}

func TestDriveReview_SheetUpdateKeepsUnknownCells(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	control := domain.Control{ID: "ctl-1", ReferenceID: "C1", Name: "MFA", Status: "implemented"}
	writeDriveJSON(t, filepath.Join(dir, "data/docs/controls/json/C1_ctl-1_MFA.json"), control)
	syncDrive(t, dir, "--direction", "outbound")
	f.mu.Lock()
	for id, rows := range f.sheetValues {
		for len(rows[1]) < len(rows[0]) {
			rows[1] = append(rows[1], "")
		}
		rows[0] = append(rows[0], "Remote note")
		rows[1] = append(rows[1], "Keep this value")
		f.sheetValues[id] = rows
	}
	f.mu.Unlock()
	path := driveRowFile(t, dir, "controls", "C1", &control)
	control.Status = "outbound status"
	writeDriveJSON(t, path, control)
	syncDrive(t, dir, "--direction", "outbound")
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, rows := range f.sheetValues {
		assert.Equal(t, "outbound status", rows[1][2])
		assert.Equal(t, "Keep this value", rows[1][len(rows[0])-1])
	}
}
