// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDriveMarkdownSyntaxAndVariables(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	content := "[owner](https://example.test) ![owner](picture.png) [owner][r]\n\n[r]: https://example.test\n\n* [ ] [owner] [draft] [^owner] `" + "{{literal}}" + "`"
	path := writeDrivePolicy(t, dir, domain.Policy{ID: "p1", ReferenceID: "POL-0001", Name: "Policy [Draft]", Content: content})
	syncDrive(t, dir)
	writes := strings.Join(f.takeWrites(), "\n")
	assert.Contains(t, writes, "Policy [Draft]")
	assert.Contains(t, writes, "[owner](https://example.test) ![owner](picture.png) [owner][r]")
	assert.Contains(t, writes, "* [ ] Security Team [draft] [^owner] `"+"{{literal}}"+"`")
	assert.Equal(t, content, readDrivePolicy(t, path).Content)
}

func TestDriveInterpolationCanBeDisabled(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	config := filepath.Join(dir, ".grctool.yaml")
	body, err := os.ReadFile(config)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(config, []byte(strings.Replace(string(body), "interpolation:\n", "interpolation:\n  enabled: false\n", 1)), 0o600))
	writeDrivePolicy(t, dir, domain.Policy{ID: "p1", ReferenceID: "POL-0001", Name: "{{unknown}}", Content: "[owner] {{unknown}}"})
	syncDrive(t, dir)
	assert.Contains(t, strings.Join(f.takeWrites(), "\n"), "[owner] {{unknown}}")
}

func TestDriveTemplatePreflightDoesNotLeaveLostCreate(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	policy := domain.Policy{ID: "p1", ReferenceID: "POL-0001", Name: "Policy", Content: "{{unknown}}"}
	path := writeDrivePolicy(t, dir, policy)
	out, err := RunFunctional(t, dir, "sync", "provider", "gdrive", "--direction", "outbound")
	require.Error(t, err, "%s", out)
	assert.Contains(t, out, "nothing was sent")
	assert.Empty(t, f.takeWrites())
	policy.Content = "ready to publish"
	writeDrivePolicy(t, dir, policy)
	syncDrive(t, dir, "--direction", "outbound")
	assert.NotEmpty(t, readDrivePolicy(t, path).ExternalIDs["gdrive"])
}

func TestDriveStatusDoesNotReportAnUnlinkedDeletion(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	writeDrivePolicy(t, dir, domain.Policy{ID: "p1", ReferenceID: "POL-0001", Name: "Policy", Content: "kept locally",
		SyncMetadata: &domain.SyncMetadata{
			RemotePresence: map[string]string{"gdrive": "deleted"},
			LastSyncTime:   map[string]time.Time{"gdrive": time.Now().UTC().Add(-time.Hour)},
		}})
	out, err := RunFunctional(t, dir, "sync", "status")
	require.NoError(t, err, "%s", out)
	assert.NotContains(t, out, "deleted in Drive")
}

func TestDriveMarkdownExportFailureKeepsLocalBytes(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	path := writeDrivePolicy(t, dir, domain.Policy{ID: "p1", ReferenceID: "POL-0001", Name: "Policy", Content: "# Access\n\n* **admins** only"})
	syncDrive(t, dir)
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	f.mu.Lock()
	f.intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasSuffix(r.URL.Path, "/export") {
			return false
		}
		if r.URL.Query().Get("mimeType") == "text/markdown" {
			http.Error(w, "refused", http.StatusForbidden)
		} else {
			fmt.Fprint(w, "Access\n\nadmins only")
		}
		return true
	}
	f.mu.Unlock()
	out, err := RunFunctional(t, dir, "sync", "provider", "gdrive")
	require.Error(t, err, "%s", out)
	assert.Contains(t, out, "export Markdown")
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, before, after)
}

func TestDriveFormattingReadRetriesWithoutResendingRow(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	writeDriveJSON(t, filepath.Join(dir, "data/docs/controls/json/C1_ctl-1_MFA.json"), domain.Control{ID: "ctl-1", ReferenceID: "C1", Name: "MFA"})
	seen := 0
	f.mu.Lock()
	f.intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if strings.Contains(r.URL.Query().Get("fields"), "conditionalFormats") {
			seen++
			if seen == 1 {
				w.Header().Set("Retry-After", "0")
				http.Error(w, "throttled", http.StatusTooManyRequests)
				return true
			}
		}
		return false
	}
	f.mu.Unlock()
	syncDrive(t, dir, "--direction", "outbound")
	assert.Equal(t, 1, strings.Count(strings.Join(f.takeWrites(), "\n"), "/values:batchUpdate"))
}

func TestDriveMovedDocumentKeepsSyncing(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	path := writeDrivePolicy(t, dir, domain.Policy{ID: "p1", ReferenceID: "POL-0001", Name: "Policy", Content: "old"})
	syncDrive(t, dir)
	id := readDrivePolicy(t, path).ExternalIDs["gdrive"]
	now := time.Now().UTC()
	f.setContent(id, now, now, "changed after moving")
	f.mu.Lock()
	f.files[id].Parents = []string{"subfolder"}
	f.mu.Unlock()
	out := syncDrive(t, dir)
	assert.Contains(t, out, "linked document moved outside the Drive sync folder")
	acceptDrive(t, dir)
	assert.NotContains(t, out, "deleted in Drive")
	assert.Equal(t, "changed after moving", readDrivePolicy(t, path).Content)
}

func TestDriveUnchangedPolicyStaysDeletedLocally(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	path := writeDrivePolicy(t, dir, domain.Policy{ID: "p1", ReferenceID: "POL-0001", Name: "Policy", Content: "unchanged"})
	syncDrive(t, dir)
	syncDrive(t, dir)
	require.NoError(t, os.Remove(path))
	syncDrive(t, dir)
	files, err := filepath.Glob(filepath.Join(filepath.Dir(path), "*.json"))
	require.NoError(t, err)
	assert.Empty(t, files)
}

func TestDriveScheduleWithdrawsOnlyOwnedAuditorCopies(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "        auditor_folder: true\n        auditor_exclude_tags: sensitive")
	path := writeDrivePolicy(t, dir, domain.Policy{ID: "p1", ReferenceID: "POL-0001", Name: "Policy", Content: "before"})
	syncDrive(t, dir)
	f.takeWrites()
	config := filepath.Join(dir, ".grctool.yaml")
	body, err := os.ReadFile(config)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(config, append(body, []byte("schedules:\n  schedules:\n    - name: drive\n      cron: '* * * * *'\n      provider: gdrive\n      enabled: true\n")...), 0o600))
	policy := readDrivePolicy(t, path)
	policy.Tags = []domain.Tag{{Name: "sensitive"}}
	writeDrivePolicy(t, dir, policy)
	f.mu.Lock()
	var auditorCopy string
	for id, file := range f.files {
		if file.Type == driveDocMIME && len(file.Parents) == 1 && file.Parents[0] != "root" {
			auditorCopy = id
			f.files["human"] = &testDriveFile{ID: "human", Name: "Request list", Type: driveDocMIME, Parents: file.Parents}
			break
		}
	}
	f.mu.Unlock()
	require.NotEmpty(t, auditorCopy)
	out, err := RunFunctional(t, dir, "schedule", "run", "drive", "--force")
	require.NoError(t, err, "%s", out)
	f.mu.Lock()
	defer f.mu.Unlock()
	assert.True(t, f.files[auditorCopy].Trashed)
	assert.False(t, f.files["human"].Trashed)
}

func TestDriveAuditorLeavesUnmanagedDocumentsInPlace(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "        auditor_folder: true")
	writeDrivePolicy(t, dir, domain.Policy{ID: "p1", ReferenceID: "POL-0001", Name: "Policy", Content: "before"})
	syncDrive(t, dir)
	f.takeWrites()
	f.mu.Lock()
	for _, file := range f.files {
		if file.Type == driveDocMIME && len(file.Parents) == 1 && file.Parents[0] != "root" {
			f.files["human"] = &testDriveFile{ID: "human", Name: "Request list", Type: driveDocMIME, Parents: file.Parents}
			break
		}
	}
	f.mu.Unlock()
	syncDrive(t, dir)
	f.mu.Lock()
	defer f.mu.Unlock()
	require.NotNil(t, f.files["human"])
	assert.False(t, f.files["human"].Trashed)
}

func TestDriveConversionKeepsUnchangedMarkdownBlocks(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	content := "# Policy\n\n- {{organization.name}} staff\n- contractors\n\n\nReview cadence is annual.\n\nAn escaped \\_ marker.\n\n"
	path := writeDrivePolicy(t, dir, domain.Policy{ID: "p1", ReferenceID: "POL-0001", Name: "Policy", Content: content})
	syncDrive(t, dir, "--direction", "outbound")
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	syncDrive(t, dir)
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, before, after)
	id := readDrivePolicy(t, path).ExternalIDs["gdrive"]
	require.NotEmpty(t, id)
	now := time.Now().UTC()
	f.setContent(id, now, now, "# Policy\n\n* Acme staff\n* contractors\n\nReview cadence is quarterly.\n\nAn escaped &#95; marker.")
	acceptDrive(t, dir)
	assert.Equal(t, strings.Replace(content, "annual", "quarterly", 1), readDrivePolicy(t, path).Content)
}

func TestDriveMarkdownPullConversionModes(t *testing.T) {
	const source = "# {{organization.name}} Access Policy\n\nAll staff at {{organization.name}} \"must\" use MFA - always.\n\n## Scope\n\n- item one\n- item two\n  - nested\n\n1. first\n2. second\n\n| A | B |\n|---|---|\n| x | **y** |\n\nSee [NIST](https://nist.gov) and snake_case_name.\n\nContact [owner].\n\nThe end."
	for _, mode := range []struct {
		name  string
		harsh bool
	}{{"standard", false}, {"harsh", true}} {
		t.Run(mode.name, func(t *testing.T) {
			for _, edit := range []struct {
				name, from, to      string
				localEdit, conflict bool
			}{
				{name: "unchanged"},
				{name: "last line", from: "The end.", to: "The very end."},
				{name: "list item", from: "item two", to: "item 2 changed"},
				{name: "nested item", from: "nested", to: "changed nested item"},
				{name: "ordered item", from: "second", to: "changed second item"},
				{name: "table cell", from: "| x |", to: "| x2 |"},
				{name: "insert section", from: "## Scope", to: "## Purpose\n\nNew text.\n\n## Scope"},
				{name: "edit heading", from: "Access Policy", to: "Remote Access Policy"},
				{name: "keep inline style", from: "snake_case_name", to: "snake_case_path"},
				{name: "keep variable in changed paragraph", from: "must", to: "should"},
				{name: "local edit", localEdit: true},
				{name: "both sides edit", from: "The end.", to: "Remote end.", localEdit: true, conflict: true},
			} {
				t.Run(edit.name, func(t *testing.T) {
					f := newTestDrive(t)
					f.harshMarkdown = mode.harsh
					dir := driveWorkspace(t, f, "")
					path := writeDrivePolicy(t, dir, domain.Policy{ID: "p1", ReferenceID: "POL-0001", Name: "Policy", Content: source})
					syncDrive(t, dir, "--direction", "outbound")
					policy := readDrivePolicy(t, path)
					id := policy.ExternalIDs["gdrive"]
					require.NotEmpty(t, id)
					f.takeWrites()
					want := source
					if edit.localEdit {
						want = strings.Replace(source, "item one", "item ONE", 1)
						policy.Content = want
						writeDrivePolicy(t, dir, policy)
					}
					before, err := os.ReadFile(path)
					require.NoError(t, err)
					if edit.from != "" {
						f.mu.Lock()
						history := f.files[id].History
						remote := history[len(history)-1].content
						f.mu.Unlock()
						require.Contains(t, remote, edit.from)
						now := time.Now().UTC()
						f.setContent(id, now, now, strings.Replace(remote, edit.from, edit.to, 1))
						if !edit.conflict {
							want = strings.Replace(want, edit.from, edit.to, 1)
						}
					}
					if edit.localEdit && !edit.conflict {
						assert.Contains(t, syncDrive(t, dir, "--direction", "outbound"), "Pushed: 1")
						f.takeWrites()
					}
					out := acceptDrive(t, dir)
					if edit.conflict {
						assert.Contains(t, out, "needs a decision")
					} else if edit.from != "" {
						assert.Contains(t, out, "Pulled: 1")
					} else {
						assert.Contains(t, out, "Pulled: 0")
					}
					assert.Equal(t, want, readDrivePolicy(t, path).Content)
					assert.Empty(t, f.takeWrites())
					if !edit.localEdit && edit.from == "" {
						after, err := os.ReadFile(path)
						require.NoError(t, err)
						assert.Equal(t, before, after)
					}
					if !edit.conflict {
						assert.Contains(t, syncDrive(t, dir), "Pulled: 0")
						assert.Empty(t, f.takeWrites())
					}
				})
			}
		})
	}
}

func TestDriveMarkdownPullReportsUnplaceableEditWithoutApplyingTheRest(t *testing.T) {
	f := newTestDrive(t)
	f.harshMarkdown = true
	dir := driveWorkspace(t, f, "")
	const source = "# Scope\n\nLocal paragraph.\n\n## End\n\nLast line."
	path := writeDrivePolicy(t, dir, domain.Policy{ID: "p1", ReferenceID: "POL-0001", Name: "Policy", Content: source})
	f.mu.Lock()
	f.intercept = func(w http.ResponseWriter, req *http.Request) bool {
		if !strings.HasSuffix(req.URL.Path, "/export") {
			return false
		}
		file := f.files["file-1"]
		converted := f.exportMarkdown(file.History[len(file.History)-1].content)
		fmt.Fprint(w, strings.Replace(converted, "Local paragraph.", "Converter-only paragraph.", 1))
		return true
	}
	f.mu.Unlock()
	syncDrive(t, dir, "--direction", "outbound")
	policy := readDrivePolicy(t, path)
	f.mu.Lock()
	f.intercept = nil
	f.mu.Unlock()
	now := time.Now().UTC()
	f.setContent(policy.ExternalIDs["gdrive"], now, now, "# Scope\n\nRemote paragraph.\n\n## End\n\nRemote last line.")
	out := syncDrive(t, dir)
	assert.Contains(t, out, "Waiting to be accepted")
	assert.Contains(t, out, "cannot place Drive edit at paragraph at line 3")
	assert.Equal(t, source, readDrivePolicy(t, path).Content)
}

func TestDriveOptInDoesNotWithdrawAuditorCopies(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "        auditor_folder: true")
	writeDrivePolicy(t, dir, domain.Policy{ID: "p1", ReferenceID: "POL-0001", Name: "Policy", Content: "before"})
	syncDrive(t, dir)
	f.takeWrites()
	config := filepath.Join(dir, ".grctool.yaml")
	body, err := os.ReadFile(config)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(config, []byte(strings.ReplaceAll(string(body), "        scope_policies_enabled: true\n", "")), 0o600))
	writeDrivePolicy(t, dir, domain.Policy{ID: "p2", ReferenceID: "POL-0002", Name: "Private", Content: "must stay local"})
	syncDrive(t, dir)
	assert.Empty(t, f.takeWrites())
}

func TestDriveImportsApplyPolicyScope(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "        scope_policies_include: POL-*\n        scope_policies_exclude: POL-0002\n        scope_policies_tags_exclude: internal")
	now := time.Now().UTC()
	for _, id := range []string{"first", "excluded", "internal", "unclassified"} {
		f.setContent(id, now, now, id)
	}
	f.mu.Lock()
	f.files["first"].Properties = map[string]string{"grctool_reference": "POL-0001"}
	f.files["excluded"].Properties = map[string]string{"grctool_reference": "POL-0002"}
	f.files["internal"].Properties = map[string]string{"grctool_reference": "POL-0003", "grctool_tags": `["internal"]`}
	f.mu.Unlock()
	syncDrive(t, dir, "--direction", "inbound")
	paths, err := filepath.Glob(filepath.Join(dir, "data/docs/policies/json/*.json"))
	require.NoError(t, err)
	require.Len(t, paths, 1)
	assert.Equal(t, "first", readDrivePolicy(t, paths[0]).Content)
}

func TestDriveControlMatrixPublishesDescriptionAndMappings(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	control := domain.Control{ID: "ctl-1", ReferenceID: "C1", Name: "MFA", Description: "Required on all accounts", RelatedEvidenceTasks: []domain.EvidenceTask{{ReferenceID: "ET-0001"}}}
	writeDrivePolicy(t, dir, domain.Policy{ID: "p1", ReferenceID: "POL-0001", Name: "Policy", Content: "MFA policy", Controls: []domain.Control{{ID: control.ID}}})
	syncDrive(t, dir, "--direction", "outbound")
	writeDriveJSON(t, filepath.Join(dir, "data/docs/controls/json/C1_ctl-1_MFA.json"), control)
	syncDrive(t, dir, "--direction", "outbound")
	f.mu.Lock()
	defer f.mu.Unlock()
	require.Len(t, f.sheetValues, 1)
	for _, rows := range f.sheetValues {
		cells := make(map[string]any)
		for i, value := range rows[1] {
			cells[fmt.Sprint(rows[0][i])] = value
		}
		assert.Equal(t, control.Description, cells["Description"])
		assert.Equal(t, "POL-0001", cells["Mapped Policies"])
		assert.Equal(t, "ET-0001", cells["Mapped Evidence Tasks"])
	}
}

func TestDrivePublishes100ControlsBelowSheetsQuota(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	for i := 1; i <= 100; i++ {
		ref := fmt.Sprintf("C%03d", i)
		writeDriveJSON(t, filepath.Join(dir, "data/docs/controls/json", ref+"_"+ref+"_Control.json"),
			domain.Control{ID: ref, ReferenceID: ref, Name: "Control"})
	}
	reads, writes := 0, 0
	f.mu.Lock()
	f.intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasPrefix(r.URL.Path, "/v4/spreadsheets/") {
			return false
		}
		if r.Method == "GET" {
			reads++
		} else {
			writes++
		}
		if reads > 60 || writes > 60 {
			w.Header().Set("Retry-After", "300")
			http.Error(w, "Sheets quota exceeded", http.StatusTooManyRequests)
			return true
		}
		return false
	}
	f.mu.Unlock()
	out, err := RunFunctional(t, dir, "sync", "provider", "gdrive", "--direction", "outbound")
	require.NoError(t, err, "%s", out)
	f.mu.Lock()
	assert.Less(t, reads, 60)
	assert.Less(t, writes, 60)
	assert.Len(t, f.sheetValues, 1)
	for _, rows := range f.sheetValues {
		assert.Len(t, rows, 101)
	}
	createReads, createWrites := reads, writes
	f.mu.Unlock()

	for i := 1; i <= 100; i++ {
		ref := fmt.Sprintf("C%03d", i)
		var control domain.Control
		path := driveRowFile(t, dir, "controls", ref, &control)
		control.Status = "implemented"
		writeDriveJSON(t, path, control)
	}
	out = syncDrive(t, dir, "--direction", "outbound")
	assert.Contains(t, out, "Pushed: 100")
	f.mu.Lock()
	defer f.mu.Unlock()
	t.Logf("Sheets requests for 100 creates: %d reads, %d writes; 100 updates: %d reads, %d writes",
		createReads, createWrites, reads-createReads, writes-createWrites)
	assert.Less(t, reads, 60)
	assert.Less(t, writes, 60)
	for _, rows := range f.sheetValues {
		for _, row := range rows[1:] {
			assert.Equal(t, "implemented", row[2])
		}
	}
}

func TestDriveRevisionChangesDuringExportAreRejected(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	path := writeDrivePolicy(t, dir, domain.Policy{ID: "p1", ReferenceID: "POL-0001", Name: "Policy", Content: "sync base"})
	syncDrive(t, dir)
	id := readDrivePolicy(t, path).ExternalIDs["gdrive"]
	now := time.Now().UTC()
	f.setContent(id, now, now, "initial remote edit")
	f.mu.Lock()
	f.intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/drive/v3/files/"+id+"/export" {
			return false
		}
		file := f.files[id]
		file.History = append(file.History, testDriveRevision{ID: "3", Modified: now.Add(time.Second), content: "concurrent edit"})
		file.Modified = now.Add(time.Second)
		f.intercept = nil
		fmt.Fprint(w, "initial remote edit")
		return true
	}
	f.mu.Unlock()
	out, err := RunFunctional(t, dir, "sync", "provider", "gdrive")
	require.Error(t, err, "%s", out)
	assert.Contains(t, out, "changed in Drive while reading it")
	assert.Equal(t, "sync base", readDrivePolicy(t, path).Content)
}

func TestDriveInvalidRowDoesNotStopOtherRecords(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	path := writeDrivePolicy(t, dir, domain.Policy{ID: "p1", ReferenceID: "POL-0001", Name: "Policy", Content: "sync base"})
	controlPath := filepath.Join(dir, "data/docs/controls/json/C1_ctl-1_MFA.json")
	writeDriveJSON(t, controlPath, domain.Control{ID: "ctl-1", ReferenceID: "C1", Name: "MFA"})
	syncDrive(t, dir)
	id := readDrivePolicy(t, path).ExternalIDs["gdrive"]
	now := time.Now().UTC()
	f.setContent(id, now, now, "policy still syncs")
	f.mu.Lock()
	for sheet, rows := range f.sheetValues {
		for len(rows[1]) < len(rows[0]) {
			rows[1] = append(rows[1], "")
		}
		for i, cell := range rows[0] {
			if cell == "Tested Date" {
				rows[1][i] = "bad-date"
			}
		}
		f.sheetValues[sheet] = rows
	}
	f.mu.Unlock()
	out, err := RunFunctional(t, dir, "sync", "provider", "gdrive")
	require.Error(t, err, "%s", out)
	assert.Contains(t, out, "invalid Tested Date")
	shown := acceptArg(t, out)
	out, err = RunFunctional(t, dir, "sync", "provider", "gdrive", "--accept", shown)
	require.Error(t, err, "%s", out)
	assert.Equal(t, "policy still syncs", readDrivePolicy(t, path).Content)
}

func TestDriveRowCreateNeverResendsAnAmbiguousWrite(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	writeDriveJSON(t, filepath.Join(dir, "data/docs/controls/json/C1_ctl-1_MFA.json"), domain.Control{ID: "ctl-1", ReferenceID: "C1", Name: "MFA"})
	attempts := 0
	f.mu.Lock()
	f.intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasSuffix(r.URL.Path, "/values:batchUpdate") {
			return false
		}
		attempts++
		w.Header().Set("Retry-After", "0")
		http.Error(w, "ambiguous failure", http.StatusServiceUnavailable)
		return true
	}
	f.mu.Unlock()
	out, err := RunFunctional(t, dir, "sync", "provider", "gdrive", "--direction", "outbound")
	require.Error(t, err, "%s", out)
	f.mu.Lock()
	defer f.mu.Unlock()
	assert.Equal(t, 1, attempts)
}

func TestDriveSheetBatchDistinguishesRefusedAndLostCreates(t *testing.T) {
	for _, status := range []int{http.StatusTooManyRequests, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			f := newTestDrive(t)
			dir := driveWorkspace(t, f, "")
			for _, ref := range []string{"C1", "C2", "C3"} {
				writeDriveJSON(t, filepath.Join(dir, "data/docs/controls/json", ref+"_"+ref+"_Control.json"),
					domain.Control{ID: ref, ReferenceID: ref, Name: ref})
			}
			attempts := 0
			f.mu.Lock()
			f.intercept = func(w http.ResponseWriter, r *http.Request) bool {
				if !strings.HasSuffix(r.URL.Path, "/values:batchUpdate") {
					return false
				}
				attempts++
				w.Header().Set("Retry-After", "0")
				http.Error(w, "test write failure", status)
				return true
			}
			f.mu.Unlock()
			out := failDrive(t, dir, "--direction", "outbound")
			f.mu.Lock()
			assert.Equal(t, 1, attempts)
			f.intercept = nil
			f.mu.Unlock()
			f.takeWrites()
			if status == http.StatusTooManyRequests {
				assert.NotContains(t, out, "the server may have created it")
				out = syncDrive(t, dir, "--direction", "outbound")
				assert.Contains(t, out, "Pushed: 3")
				return
			}
			assert.Equal(t, 3, strings.Count(out, "the server may have created it"))
			out = failDrive(t, dir, "--direction", "outbound")
			for _, ref := range []string{"C1", "C2", "C3"} {
				assert.Contains(t, out, ref)
			}
			assert.Empty(t, f.takeWrites())
		})
	}
}

func TestDriveRemoteEditAfterCreateKeepsLinkWithoutConfirmingBody(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	path := writeDrivePolicy(t, dir, domain.Policy{ID: "p1", ReferenceID: "POL-0001", Name: "Policy", Content: "- original"})
	f.mu.Lock()
	f.intercept = func(_ http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodGet || r.URL.Path != "/drive/v3/files/file-1" {
			return false
		}
		file := f.files["file-1"]
		file.Version++
		file.Modified = time.Now().UTC()
		file.History = append(file.History, testDriveRevision{ID: "2", Modified: file.Modified, content: "independent edit"})
		f.intercept = nil
		return false
	}
	f.mu.Unlock()
	out := failDrive(t, dir, "--direction", "outbound")
	assert.Contains(t, out, "changed after our write")
	assert.Contains(t, out, "needs a decision")
	got := readDrivePolicy(t, path)
	assert.Equal(t, "file-1", got.ExternalIDs["gdrive"])
	assert.Equal(t, "- original", got.Content)
	assert.NotEqual(t, "2", got.SyncMetadata.RemoteVersion["gdrive"])
}

func TestDriveRowRetryRejectsMovedRow(t *testing.T) {
	for _, count := range []int{1, 2} {
		t.Run(fmt.Sprintf("%d edited rows", count), func(t *testing.T) {
			f := newTestDrive(t)
			dir := driveWorkspace(t, f, "")
			for _, ref := range []string{"C1", "C2"} {
				writeDriveJSON(t, filepath.Join(dir, "data/docs/controls/json", ref+"_"+ref+"_Control.json"),
					domain.Control{ID: ref, ReferenceID: ref, Name: "Control", Status: "original"})
			}
			syncDrive(t, dir, "--direction", "outbound")
			for _, ref := range []string{"C1", "C2"}[:count] {
				var control domain.Control
				path := driveRowFile(t, dir, "controls", ref, &control)
				control.Status = "local edit"
				writeDriveJSON(t, path, control)
			}
			attempts := 0
			f.mu.Lock()
			f.intercept = func(w http.ResponseWriter, r *http.Request) bool {
				if !strings.HasSuffix(r.URL.Path, "/values:batchUpdate") {
					return false
				}
				attempts++
				if attempts != 1 {
					return false
				}
				for _, rows := range f.sheetValues {
					rows[1], rows[2] = rows[2], rows[1]
				}
				w.Header().Set("Retry-After", "0")
				http.Error(w, "failed before write", http.StatusServiceUnavailable)
				return true
			}
			f.mu.Unlock()
			out := syncDrive(t, dir, "--direction", "outbound")
			assert.Contains(t, out, "needs a decision")
			if count == 1 {
				assert.Contains(t, out, "moved before the write could be retried")
			} else {
				assert.Contains(t, out, "remote record changed after it was compared")
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			assert.Equal(t, 1, attempts)
		})
	}
}

func TestDriveRiskFrameworkAndDateEditsPull(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	writeDriveJSON(t, filepath.Join(dir, "data/docs/controls/json/C1_ctl-1_MFA.json"), domain.Control{
		ID: "ctl-1", ReferenceID: "C1", Name: "MFA", RiskLevel: "low", FrameworkCodes: []domain.FrameworkCode{{Framework: "SOC2", Code: "CC6.1"}},
	})
	syncDrive(t, dir)
	f.mu.Lock()
	for sheet, rows := range f.sheetValues {
		for len(rows[1]) < len(rows[0]) {
			rows[1] = append(rows[1], "")
		}
		for i, cell := range rows[0] {
			switch cell {
			case "Risk Level":
				rows[1][i] = "high"
			}
		}
		f.sheetValues[sheet] = rows
	}
	f.mu.Unlock()
	syncDrive(t, dir)
	var control domain.Control
	driveRowFile(t, dir, "controls", "C1", &control)
	assert.Equal(t, "high", control.RiskLevel)

	f.mu.Lock()
	for _, rows := range f.sheetValues {
		for i, cell := range rows[0] {
			switch cell {
			case "Framework: SOC2":
				rows[1][i] = "CC6.2"
			case "Tested Date":
				rows[1][i] = "12/11/2026"
			}
		}
	}
	f.mu.Unlock()
	syncDrive(t, dir)
	driveRowFile(t, dir, "controls", "C1", &control)
	assert.Equal(t, []domain.FrameworkCode{{Framework: "SOC2", Code: "CC6.2"}}, control.FrameworkCodes)
	require.NotNil(t, control.TestedDate)
	assert.Equal(t, "2026-12-11", control.TestedDate.Format(time.DateOnly))
}

func TestDriveRowWriteChecksFieldsAfterLocatingRow(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	writeDriveJSON(t, filepath.Join(dir, "data/docs/controls/json/C1_ctl-1_MFA.json"), domain.Control{ID: "ctl-1", ReferenceID: "C1", Name: "MFA", Status: "before"})
	syncDrive(t, dir)
	f.takeWrites()
	var control domain.Control
	path := driveRowFile(t, dir, "controls", "C1", &control)
	control.Status = "local write"
	writeDriveJSON(t, path, control)
	reads := 0
	f.mu.Lock()
	f.intercept = func(_ http.ResponseWriter, r *http.Request) bool {
		if r.Method == "GET" && strings.Contains(r.URL.Path, "/values/") {
			reads++
			if reads == 3 {
				for _, rows := range f.sheetValues {
					rows[1][2] = "intervening edit"
				}
			}
		}
		return false
	}
	f.mu.Unlock()
	_, _ = RunFunctional(t, dir, "sync", "provider", "gdrive", "--direction", "outbound")
	assert.Empty(t, f.takeWrites())
	f.mu.Lock()
	defer f.mu.Unlock()
	require.GreaterOrEqual(t, reads, 3)
	for _, rows := range f.sheetValues {
		assert.Equal(t, "intervening edit", rows[1][2])
	}
}

func TestDriveExportRejectsCrossOriginRedirect(t *testing.T) {
	var redirected atomic.Int64
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirected.Add(1)
		fmt.Fprint(w, "untrusted text")
	}))
	defer sink.Close()
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	path := writeDrivePolicy(t, dir, domain.Policy{ID: "p1", ReferenceID: "POL-0001", Name: "Policy", Content: "original"})
	syncDrive(t, dir)
	f.mu.Lock()
	f.intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if strings.HasSuffix(r.URL.Path, "/export") {
			http.Redirect(w, r, sink.URL, http.StatusFound)
			return true
		}
		return false
	}
	f.mu.Unlock()
	out, err := RunFunctional(t, dir, "sync", "provider", "gdrive")
	require.Error(t, err, "%s", out)
	assert.Contains(t, out, "refusing Google API redirect")
	assert.Zero(t, redirected.Load())
	assert.Equal(t, "original", readDrivePolicy(t, path).Content)
}

func TestDriveTrashedDocumentIsNeverRead(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	path := writeDrivePolicy(t, dir, domain.Policy{ID: "p1", ReferenceID: "POL-0001", Name: "Policy", Content: "original"})
	syncDrive(t, dir)
	id := readDrivePolicy(t, path).ExternalIDs["gdrive"]
	now := time.Now().UTC()
	f.setContent(id, now, now, "content in trash")
	f.mu.Lock()
	f.files[id].Trashed = true
	f.mu.Unlock()
	out, err := RunFunctional(t, dir, "sync", "provider", "gdrive")
	require.Error(t, err, "%s", out)
	assert.Contains(t, out, "is trashed in Drive")
	assert.Equal(t, "original", readDrivePolicy(t, path).Content)
}

func TestDriveLegacyFormatOnlyEditNeedsDecision(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	const base = "| Rule | Value |\n| --- | --- |\n| MFA | required |"
	old := time.Now().UTC().Add(-time.Hour)
	f.setContent("legacy", old, old, base)
	f.setContent("legacy", old, time.Now().UTC(), strings.Replace(base, "required", "required, remote", 1))
	local := strings.Replace(base, "required", "**required**", 1)
	path := writeDrivePolicy(t, dir, domain.Policy{ID: "p1", ReferenceID: "POL-0001", Name: "Policy", Content: local,
		ExternalIDs: map[string]string{"gdrive": "legacy"}, SyncMetadata: &domain.SyncMetadata{
			LastSyncTime: map[string]time.Time{"gdrive": old.Add(time.Minute)},
			ContentHash:  map[string]string{"gdrive": fmt.Sprintf("%x", sha256.Sum256([]byte("legacy\n"+old.Format(time.RFC3339Nano))))},
		}})
	out := syncDrive(t, dir)
	assert.Contains(t, out, "needs a decision")
	assert.Equal(t, local, readDrivePolicy(t, path).Content)
}

func TestDriveAuditorFormattingChangeAndRetryGuard(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "        auditor_folder: true")
	const original = "| Rule | Value |\n| --- | --- |\n| MFA | **not** required |"
	path := writeDrivePolicy(t, dir, domain.Policy{ID: "p1", ReferenceID: "POL-0001", Name: "Policy", Content: original})
	syncDrive(t, dir)
	f.takeWrites()
	policy := readDrivePolicy(t, path)
	policy.Content = strings.Replace(original, "**not** required", "not **required**", 1)
	writeDrivePolicy(t, dir, policy)
	syncDrive(t, dir)
	assert.Contains(t, strings.Join(f.takeWrites(), "\n"), "not **required**")
	policy.Content = "new auditor copy"
	writeDrivePolicy(t, dir, policy)
	attempts := 0
	f.mu.Lock()
	f.intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != "PATCH" || !strings.HasPrefix(r.URL.Path, "/upload/") {
			return false
		}
		id := filepath.Base(r.URL.Path)
		file := f.files[id]
		if file.Properties["grctool_auditor_folder"] == "" {
			return false
		}
		attempts++
		if attempts != 1 {
			return false
		}
		file.History = append(file.History, testDriveRevision{content: "intervening update"})
		w.Header().Set("Retry-After", "0")
		http.Error(w, "failed before update", http.StatusServiceUnavailable)
		return true
	}
	f.mu.Unlock()
	out, _ := RunFunctional(t, dir, "sync", "provider", "gdrive")
	assert.Contains(t, out, "changed before it could be sent again")
	f.mu.Lock()
	defer f.mu.Unlock()
	assert.Equal(t, 1, attempts)
}
