// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

// What an independent review of 0.1.0 found in the syncs, on the built program.

package functional

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// twoProviders is a workspace without records that has both a fake Tugboat and
// a fake AccountableHQ.
func twoProviders(t *testing.T) (*downloadFixture, *fakeAHQ, string) {
	t.Helper()
	tug, dir := manyWorkspace(t)
	ahq := newFakeAHQ(t)
	path := filepath.Join(dir, ".grctool.yaml")
	body, err := os.ReadFile(path)
	require.NoError(t, err)
	body = append(body, fmt.Sprintf("providers:\n  providers:\n    - name: accountablehq\n      type: accountablehq\n      enabled: true\n"+
		"      settings:\n        base_url: %q\n        api_key: %q\n", ahq.URL, ahqKey)...)
	require.NoError(t, os.WriteFile(path, body, 0o600))
	for _, path := range []string{"/api/policy/", "/api/org_control/", "/api/org_evidence/"} {
		tug.setBody(path, `{"results":[],"num_pages":1}`)
	}
	return tug, ahq, dir
}

func syncTime(dir, key string) string {
	return filepath.Join(dir, "data", "docs", "sync_times", key+".json")
}

func readEntity(t *testing.T, path string) map[string]any {
	t.Helper()
	body, err := os.ReadFile(path)
	require.NoError(t, err)
	record := map[string]any{}
	require.NoError(t, json.Unmarshal(body, &record), path)
	return record
}

// linkedTo returns the one stored record of a kind that names the provider's
// record.
func linkedTo(t *testing.T, dir, kind, provider, externalID string) map[string]any {
	t.Helper()
	var found []map[string]any
	for _, path := range recordPaths(t, dir, kind) {
		record := readEntity(t, path)
		if ids, _ := record["external_ids"].(map[string]any); ids[provider] == externalID {
			found = append(found, record)
		}
	}
	require.Len(t, found, 1, "%s of %s %s", kind, provider, externalID)
	return found[0]
}

// A1: two providers that give unrelated records the same ID.
func TestReviewA1_EqualIDsOfTwoProvidersAreTwoRecords(t *testing.T) {
	for _, order := range []string{"accountablehq first", "tugboat first"} {
		t.Run(order, func(t *testing.T) {
			tug, ahq, dir := twoProviders(t)
			ahq.put("11", map[string]any{"title": "Legal", "content": "retain", "status": "draft"})
			ahq.putIn(ahq.controls, "21", map[string]any{"name": "Shredding", "description": "Paper"})
			ahq.putIn(ahq.controls, "22", map[string]any{"name": "Other", "description": "Other"})
			ahq.putIn(ahq.tasks, "328001", map[string]any{"title": "Bins", "description": "Empty them"})
			tug.setBody("/api/policy/", strings.Replace(richPolicyList, `"tags"`, `"controls":[{"id":21,"name":"AC7 - Logical access"}],"tags"`, 1))
			tug.setBody("/api/org_control/", richControlList)
			tug.taskList(embeddedAC7)

			if order == "tugboat first" {
				requireSync(t, dir)
			}
			mustAHQSync(t, dir)
			for range 2 { // the second finds what the first stored
				requireSync(t, dir)
				mustAHQSync(t, dir)
			}
			ahq.takeWrites()
			mustAHQSync(t, dir, "--direction", "outbound")

			legal := linkedTo(t, dir, "policies", "accountablehq", "11")
			access := linkedTo(t, dir, "policies", "tugboat", "11")
			assert.Equal(t, "Legal", legal["name"])
			assert.Equal(t, "retain", legal["content"])
			assert.Equal(t, "Access Policy", access["name"])
			assert.Equal(t, "Every account needs MFA.", access["content"])
			shred := linkedTo(t, dir, "controls", "accountablehq", "21")
			logical := linkedTo(t, dir, "controls", "tugboat", "21")
			assert.Equal(t, "Shredding", shred["name"])
			assert.Equal(t, "Logical access", logical["name"])
			bins := linkedTo(t, dir, "evidence_tasks", "accountablehq", "328001")
			review := linkedTo(t, dir, "evidence_tasks", "tugboat", "328001")
			assert.Equal(t, "Bins", bins["name"])
			assert.Equal(t, "Access review", review["name"])
			for _, pair := range [][2]map[string]any{{legal, access}, {shred, logical}, {bins, review}} {
				assert.NotEqual(t, pair[0]["id"], pair[1]["id"])
				assert.NotEqual(t, pair[0]["reference_id"], pair[1]["reference_id"])
			}

			// The links of Tugboat's records name Tugboat's control.
			assert.Equal(t, fmt.Sprintf(`[%q]`, logical["id"]), fieldJSON(t, review, "controls"))
			assert.Contains(t, fieldJSON(t, review, "related_controls"), fmt.Sprintf(`"id":%q`, logical["id"]))
			assert.Contains(t, fieldJSON(t, access, "controls"), fmt.Sprintf(`"id":%q`, logical["id"]))
			assert.Contains(t, mustRun(t, dir, "control", "view", logical["reference_id"].(string)), review["reference_id"])
			assert.NotContains(t, mustRun(t, dir, "control", "view", shred["reference_id"].(string)), review["reference_id"])
			assert.Empty(t, ahq.writesTo("11", "21", "328001"), "nothing of Tugboat's may reach the records of AccountableHQ")
			out := mustRun(t, dir, "sync", "validate")
			assert.NotContains(t, out, "references missing control")
		})
	}
}

// writesTo returns the writes to the named records.
func (f *fakeAHQ) writesTo(ids ...string) []string {
	var out []string
	for _, write := range f.takeWrites() {
		for _, id := range ids {
			if strings.Contains(write, "/"+id+" ") {
				out = append(out, write)
			}
		}
	}
	return out
}

// A1: a local record whose ID happens to be a number Tugboat also uses, and an
// early Tugboat record that does not name its provider.
func TestReviewA1_OnlyAnOldTugboatRecordIsFoundByItsNumber(t *testing.T) {
	f, dir := newDownloadFixture(t)
	f.setBody("/api/policy/", richPolicyList)
	f.setBody("/api/org_control/", richControlList)
	f.taskList(embeddedAC7)
	requireSync(t, dir)
	for _, kind := range []string{"policies", "controls", "evidence_tasks"} {
		path, record := entity(t, dir, kind)
		delete(record, "external_ids")
		delete(record, "sync_metadata")
		writeEntity(t, path, record)
	}
	requireSync(t, dir)
	for kind, id := range map[string]string{"policies": "11", "controls": "21", "evidence_tasks": "328001"} {
		_, record := entity(t, dir, kind) // still the only one
		assert.Equal(t, id, record["id"])
		assert.JSONEq(t, fmt.Sprintf(`{"tugboat":%q}`, id), fieldJSON(t, record, "external_ids"))
	}
}

// A2: AccountableHQ leaves fields out of an answer.
func TestReviewA2_AFieldAccountableHQLeavesOutIsKept(t *testing.T) {
	f := newFakeAHQ(t)
	f.put("11", map[string]any{"title": "Legal", "content": "retain", "category": "finance", "status": "draft"})
	f.putIn(f.controls, "21", map[string]any{"name": "Shred", "description": "Paper", "category": "waste", "framework": "SOC2", "status": "active"})
	f.putIn(f.tasks, "31", map[string]any{"title": "Bins", "description": "Empty", "category": "waste", "status": "open"})
	dir := ahqWorkspace(t, f, "", "")
	mustAHQSync(t, dir)

	omit := func(records map[string]map[string]any, id string, change map[string]any, names ...string) {
		f.mu.Lock()
		for _, name := range names {
			delete(records[id], name)
		}
		f.mu.Unlock()
		f.putIn(records, id, change)
	}
	omit(f.policies, "11", map[string]any{"title": "Legal2"}, "content", "category", "status")
	omit(f.controls, "21", map[string]any{"name": "Shred2"}, "description", "category", "framework", "status")
	omit(f.tasks, "31", map[string]any{"title": "Bins2"}, "description", "category", "status")
	assert.Contains(t, mustAHQSync(t, dir), "Pulled: 3")
	check := func() {
		t.Helper()
		for kind, want := range map[string]map[string]string{
			"policies":       {"name": "Legal2", "content": "retain", "category": "finance", "status": "draft"},
			"controls":       {"name": "Shred2", "description": "Paper", "category": "waste", "framework": "SOC2", "status": "active"},
			"evidence_tasks": {"name": "Bins2", "description": "Empty", "category": "waste", "status": "open"},
		} {
			_, record := entity(t, dir, kind)
			for field, value := range want {
				assert.Equal(t, value, record[field], "%s %s", kind, field)
			}
		}
	}
	check()
	mustAHQSync(t, dir)
	check()
	mustAHQSync(t, dir, "--direction", "outbound")
	assert.Empty(t, f.takeWrites(), "what is only left out is not sent back")

	// Sent empty, it is cleared.
	f.put("11", map[string]any{"content": "", "category": ""})
	f.putIn(f.controls, "21", map[string]any{"description": ""})
	f.putIn(f.tasks, "31", map[string]any{"description": ""})
	mustAHQSync(t, dir)
	_, policy := entity(t, dir, "policies")
	assert.Empty(t, policy["content"])
	assert.Empty(t, policy["category"])
	assert.Equal(t, "draft", policy["status"])
	_, control := entity(t, dir, "controls")
	assert.Empty(t, control["description"])
	assert.Equal(t, "SOC2", control["framework"])
	_, task := entity(t, dir, "evidence_tasks")
	assert.Empty(t, task["description"])
}

// A3: values derived from other fields.
func TestReviewA3_AGuessDoesNotReplaceAStoredValue(t *testing.T) {
	f, dir := newDownloadFixture(t)
	f.sparseLists()
	f.setBody("/api/policy/", richPolicyList)
	requireSync(t, dir)
	_, task := entity(t, dir, "evidence_tasks")
	assert.Equal(t, "medium", task["priority"], "a new record gets the derived values")
	assert.NotEmpty(t, task["collection_type"])
	_, policy := entity(t, dir, "policies")
	assert.Equal(t, "Who may sign in", policy["description"])

	mine := map[string]any{"priority": "high", "category": "Custom", "collection_type": "Manual", "complexity_level": "Complex",
		"status": "in_review", "framework": "ISO27001", "next_due": "2031-01-01T00:00:00Z"}
	setStored(t, dir, "evidence_tasks", mine)
	setStored(t, dir, "policies", map[string]any{"description": "Important separate detail", "content": "x"})
	f.setBody("/api/org_evidence/", `{"results":[{"id":328001,"name":"Access review","collection_interval":"quarter","completed":false,"last_collected":"2026-01-01T00:00:00Z",
		"parent_org_controls":[{"id":21,"name":"AC7 - Logical access","framework":"SOC2"}]}],"num_pages":1}`)
	f.setBody("/api/policy/", `{"results":[{"id":11,"name":"Access Policy","summary":"Who may sign in","current_version":{"id":"1","version":"4","content":"older"}}],"num_pages":1}`)
	for range 2 {
		requireSync(t, dir)
		_, task = entity(t, dir, "evidence_tasks")
		for field, value := range mine {
			assert.Equal(t, value, task[field], field)
		}
		_, policy = entity(t, dir, "policies")
		assert.Equal(t, "Important separate detail", policy["description"])
		assert.Equal(t, "x", policy["content"])
	}

	// Sent, it is taken, also when it is empty.
	f.setBody("/api/org_evidence/", `{"results":[{"id":328001,"name":"Access review","collection_interval":"quarter","priority":"low","framework":""}],"num_pages":1}`)
	f.setBody("/api/policy/", `{"results":[{"id":11,"name":"Access Policy","summary":"Who","description":""}],"num_pages":1}`)
	requireSync(t, dir)
	_, task = entity(t, dir, "evidence_tasks")
	assert.Equal(t, "low", task["priority"])
	assert.Empty(t, task["framework"])
	assert.Equal(t, "Custom", task["category"])
	_, policy = entity(t, dir, "policies")
	assert.Empty(t, policy["description"])
	assert.Equal(t, "Who", policy["summary"])
}

// A4: a local file that cannot be read.
func TestReviewA4_ADamagedRecordIsNeverSavedOver(t *testing.T) {
	const damaged = `{"local_only":"recoverable",`
	for kind, number := range map[string]int{"policies": 1000, "controls": 2000, "evidence_tasks": 3000} {
		for _, renamed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s renamed=%v", kind, renamed), func(t *testing.T) {
				f, dir := manyWorkspace(t)
				serveMany(t, f, 3, "first", true)
				requireSync(t, dir)
				var path string
				for _, p := range recordPaths(t, dir, kind) {
					if strings.Contains(p, fmt.Sprintf("_%d_", number)) {
						path = p
					}
				}
				if renamed { // neither its name nor its ID says whose it is
					moved := filepath.Join(filepath.Dir(path), "mine.json")
					require.NoError(t, os.Rename(path, moved))
					path = moved
				}
				require.NoError(t, os.WriteFile(path, []byte(damaged), 0o600))
				serveMany(t, f, 3, "second", true)

				out, err := fullSync(t, dir)

				assert.Error(t, err, out)
				assert.Contains(t, out, filepath.Base(path))
				body, readErr := os.ReadFile(path)
				require.NoError(t, readErr)
				assert.Equal(t, damaged, string(body))
				paths := recordPaths(t, dir, kind)
				assert.Len(t, paths, 3, "no second copy beside it")
				for i := range 2 { // the others are stored
					id := fmt.Sprint(number + 1 + i)
					for _, p := range paths {
						if strings.Contains(p, "_"+id+"_") {
							text, _ := os.ReadFile(p)
							assert.Contains(t, string(text), "second", p)
						}
					}
				}
				for other := range fullKinds {
					assert.Len(t, recordPaths(t, dir, other), 3)
				}
				assert.FileExists(t, syncTime(dir, "partial_sync"))
			})
		}
	}
}

// A5: an empty list is empty however it is written.
func TestReviewA5_AnEmptyListWithWhitespaceRemovesTheLinks(t *testing.T) {
	for _, empty := range []string{"[]", "[ ]", "[\n    ]"} {
		f, dir := newDownloadFixture(t)
		f.setBody("/api/policy/", richPolicyList)
		f.setBody("/api/org_control/", richControlList)
		f.taskList(embeddedAC7)
		requireSync(t, dir)
		f.setBody("/api/org_evidence/", `{"results":[{"id":328001,"name":"Access review","parent_org_controls":`+empty+`,"tags": `+empty+`}],"num_pages":1}`)
		requireSync(t, dir)
		_, task := entity(t, dir, "evidence_tasks")
		assert.Empty(t, task["controls"], "%q", empty)
		assert.Empty(t, task["related_controls"], "%q", empty)
		assert.Empty(t, task["tags"], "%q", empty)
	}
}

// A6: an external ID that is blank links nothing.
func TestReviewA6_ABlankExternalIDIsNoLink(t *testing.T) {
	_, dir := newDownloadFixture(t)
	for i, blank := range []string{"", "  "} {
		id := fmt.Sprintf("x%d", i)
		path := filepath.Join(dir, "data", "docs", "policies", "json", fmt.Sprintf("POL-000%d_%s_Blank.json", i+1, id))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		writeEntity(t, path, map[string]any{"id": id, "reference_id": fmt.Sprintf("POL-000%d", i+1), "name": "Blank",
			"external_ids": map[string]any{"tugboat": blank}})
	}
	native := mustRun(t, dir, "index", "list", "--native")
	assert.Equal(t, 2, strings.Count(native, "Blank"), native)
	assert.NotContains(t, native, "tugboat:", native)
	linked := mustRun(t, dir, "index", "list", "--provider", "tugboat")
	assert.NotContains(t, linked, "Blank", linked)
	assert.Contains(t, linked, "ET-0001")
	status := mustRun(t, dir, "sync", "status", "--provider", "tugboat")
	assert.NotContains(t, status, "Blank", status)
	_, _, code := runGrctool(t, dir, "index", "lookup", "--provider", "tugboat", "--external-id", "  ")
	assert.NotEqual(t, 0, code)
}

// A7: a record that did not change keeps its file as it is.
func TestReviewA7_AnUnchangedRecordIsNotRewritten(t *testing.T) {
	f, dir := newDownloadFixture(t)
	f.setBody("/api/policy/", richPolicyList)
	f.setBody("/api/org_control/", richControlList)
	f.taskList(embeddedAC7)
	requireSync(t, dir)
	requireSync(t, dir)
	docs := filepath.Join(dir, "data", "docs")
	files := func() map[string]string {
		out := map[string]string{}
		require.NoError(t, filepath.Walk(docs, func(path string, info os.FileInfo, err error) error {
			if err == nil && !info.IsDir() && !strings.HasSuffix(path, ".lock") && !strings.Contains(path, "sync_times") {
				body, readErr := os.ReadFile(path)
				require.NoError(t, readErr)
				out[path] = info.ModTime().String() + string(body)
			}
			return err
		}))
		return out
	}
	// A hand-made link change differs from every answer, and is no new change.
	mustRun(t, dir, "control", "unlink", "AC7", "--task", "ET-0001")
	requireSync(t, dir)
	before := files()
	require.NotEmpty(t, before)
	for _, args := range [][]string{{"sync"}, {"sync", "--incremental"}, {"sync", "--force"}} {
		out := mustRun(t, dir, args...)
		assert.Contains(t, out, "Policies: 1 total, 1 synced")
		assert.Equal(t, before, files(), "%v", args)
	}

	// Of two records only the one that changed is written.
	f.setBody("/api/policy/", strings.Replace(richPolicyList, "Who may sign in", "Who", 1))
	requireSync(t, dir)
	after := files()
	var changed []string
	for path, text := range after {
		if before[path] != text {
			changed = append(changed, filepath.Base(filepath.Dir(path))+"/"+filepath.Base(path))
		}
	}
	assert.ElementsMatch(t, []string{"json/POL-0001_11_Access_Policy.json", "markdown/POL-0001_11_Access_Policy.md"}, changed)
}

// A7: the same for AccountableHQ.
func TestReviewA7_AnUnchangedAccountableHQRecordIsNotRewritten(t *testing.T) {
	f := newFakeAHQ(t)
	f.put("11", map[string]any{"title": "Legal", "content": "retain"})
	f.putIn(f.controls, "21", map[string]any{"name": "Shred"})
	f.putIn(f.tasks, "31", map[string]any{"title": "Bins"})
	dir := ahqWorkspace(t, f, "", "")
	mustAHQSync(t, dir)
	mustAHQSync(t, dir)
	read := func() map[string]string {
		out := map[string]string{}
		for kind := range fullKinds {
			for path, body := range contents(t, recordPaths(t, dir, kind)) {
				info, err := os.Stat(path)
				require.NoError(t, err)
				out[path] = info.ModTime().String() + body
			}
		}
		return out
	}
	before := read()
	for _, args := range [][]string{nil, {"--direction", "outbound"}, {"--direction", "inbound"}} {
		mustAHQSync(t, dir, args...)
		assert.Equal(t, before, read(), "%v", args)
	}
}

// A8: a listing, or a record, that fails.
func TestReviewA8_AFailedListingExitsNonZero(t *testing.T) {
	for _, broken := range []string{"/api/policy/", "/api/org_control/", "/api/org_evidence/"} {
		for _, answer := range []string{`{"results":[`, ""} {
			t.Run(broken+answer, func(t *testing.T) {
				f, dir := manyWorkspace(t)
				serveMany(t, f, 2, "first", true)
				f.mu.Lock()
				whole := f.paths[broken]
				f.paths[broken] = func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Query().Get("page_size") == "1" { // the connection test
						whole(w, r)
						return
					}
					if answer == "" {
						w.WriteHeader(http.StatusForbidden)
						return
					}
					_, _ = fmt.Fprint(w, answer)
				}
				f.mu.Unlock()
				kinds := map[string]string{"/api/policy/": "policies", "/api/org_control/": "controls", "/api/org_evidence/": "evidence_tasks"}

				out, err := fullSync(t, dir)

				assert.Error(t, err, out)
				assert.Contains(t, out, "recorded as partial")
				assert.NoFileExists(t, syncTime(dir, "full_sync"))
				for path, kind := range kinds {
					want := 2
					if path == broken {
						want = 0
					}
					assert.Len(t, recordPaths(t, dir, kind), want, kind)
				}
			})
		}
	}
}

// A9: procedures cannot be synced.
func TestReviewA9_ProceduresAreRefusedBeforeConnecting(t *testing.T) {
	for _, args := range [][]string{{"--procedures"}, {"--procedures", "--policies"}, {"--procedures", "--dry-run"}} {
		f, dir := newDownloadFixture(t)
		f.setBody("/api/policy/", richPolicyList)
		stdout, stderr, code := runGrctool(t, dir, append([]string{"sync"}, args...)...)
		assert.NotEqual(t, 0, code, "%v", args)
		assert.Contains(t, stderr, "procedures")
		assert.NotContains(t, stdout+stderr, "completed")
		assert.Zero(t, f.requests("/api/policy/"))
		assert.NoFileExists(t, syncTime(dir, "full_sync"))
		assert.NoFileExists(t, syncTime(dir, "partial_sync"))
	}
}

// A document being written when the command is ended.
func TestReview_SyncRemovesTheDocumentsAnEndedRunLeft(t *testing.T) {
	f, dir := newDownloadFixture(t)
	f.setBody("/api/policy/", richPolicyList)
	f.setBody("/api/org_control/", richControlList)
	f.taskList(embeddedAC7)
	requireSync(t, dir)
	old := time.Now().Add(-2 * time.Hour)
	var left []string
	for kind := range fullKinds {
		path := filepath.Join(dir, "data", "docs", kind, "markdown", "X_1_Y.md.123456.tmp")
		require.NoError(t, os.WriteFile(path, []byte("# half"), 0o600))
		require.NoError(t, os.Chtimes(path, old, old))
		left = append(left, path)
	}
	fresh := filepath.Join(filepath.Dir(left[0]), "Z_1_Y.md.99.tmp")
	mine := filepath.Join(filepath.Dir(left[0]), "notes.tmp")
	require.NoError(t, os.WriteFile(fresh, nil, 0o600))
	require.NoError(t, os.WriteFile(mine, nil, 0o600))
	require.NoError(t, os.Chtimes(mine, old, old))

	requireSync(t, dir)

	for _, path := range left {
		assert.NoFileExists(t, path)
	}
	assert.FileExists(t, fresh)
	assert.FileExists(t, mine)
}

// A1: a control that a record is linked to before either provider sent it.
func TestReviewA1_AControlNamedByALinkKeepsItsNumber(t *testing.T) {
	tug, ahq, dir := twoProviders(t)
	ahq.putIn(ahq.controls, "21", map[string]any{"name": "Shredding", "description": "Paper"})
	tug.taskList(embeddedAC7)
	mustRun(t, dir, "sync", "--evidence")
	mustAHQSync(t, dir)
	tug.setBody("/api/org_control/", richControlList)
	requireSync(t, dir)

	review := linkedTo(t, dir, "evidence_tasks", "tugboat", "328001")
	logical := linkedTo(t, dir, "controls", "tugboat", "21")
	assert.Equal(t, "Shredding", linkedTo(t, dir, "controls", "accountablehq", "21")["name"])
	assert.Equal(t, fmt.Sprintf(`[%q]`, logical["id"]), fieldJSON(t, review, "controls"))
}

// A2: a field that is left out and then sent empty, with nothing else changed.
func TestReviewA2_AFieldSentEmptyAfterItWasLeftOutIsCleared(t *testing.T) {
	f := newFakeAHQ(t)
	f.put("11", map[string]any{"title": "Legal", "content": "retain", "category": "finance"})
	dir := ahqWorkspace(t, f, "", "")
	mustAHQSync(t, dir)
	f.mu.Lock()
	delete(f.policies["11"], "category")
	f.mu.Unlock()
	mustAHQSync(t, dir)
	_, policy := entity(t, dir, "policies")
	assert.Equal(t, "finance", policy["category"])

	f.put("11", map[string]any{"category": ""})
	mustAHQSync(t, dir)
	_, policy = entity(t, dir, "policies")
	assert.Empty(t, policy["category"])
	assert.Equal(t, "retain", policy["content"])
	assert.Empty(t, f.takeWrites())
}

// A3: a value grctool worked out follows what it was worked out from, and an
// object that is sent in part keeps the rest.
func TestReviewA3_ADerivedValueFollowsItsSource(t *testing.T) {
	f, dir := newDownloadFixture(t)
	task := func(fields string) {
		f.setBody("/api/org_evidence/", `{"results":[{"id":328001,"name":"Access review",`+fields+`}],"num_pages":1}`)
	}
	task(`"collection_interval":"quarter","completed":false,"last_collected":"2026-01-01T00:00:00Z"`)
	f.setBody("/api/policy/", `{"results":[{"id":11,"name":"Access Policy","summary":"Who","association_counts":{"controls":3,"procedures":2,"evidence":4}}],"num_pages":1}`)
	f.setBody("/api/org_control/", `{"results":[{"id":21,"name":"AC7 - Logical access","associations":{"policies":1,"procedures":2,"evidence":3,"risks":4}}],"num_pages":1}`)
	requireSync(t, dir)
	_, stored := entity(t, dir, "evidence_tasks")
	assert.Equal(t, "pending", stored["status"])
	assert.Equal(t, "2026-04-01T00:00:00Z", stored["next_due"])

	task(`"completed":true,"last_collected":"2026-02-01T00:00:00Z"`)
	f.setBody("/api/policy/", `{"results":[{"id":11,"name":"Access Policy","summary":"Whoever","association_counts":{"controls":5}}],"num_pages":1}`)
	f.setBody("/api/org_control/", `{"results":[{"id":21,"name":"AC7 - Logical access","associations":{"policies":9}}],"num_pages":1}`)
	requireSync(t, dir)
	_, stored = entity(t, dir, "evidence_tasks")
	assert.Equal(t, "completed", stored["status"])
	assert.Equal(t, "2026-05-01T00:00:00Z", stored["next_due"])
	_, policy := entity(t, dir, "policies")
	assert.Equal(t, "Whoever", policy["description"])
	assert.Equal(t, "5 2 4", fmt.Sprint(policy["control_count"], " ", policy["procedure_count"], " ", policy["evidence_count"]))
	_, control := entity(t, dir, "controls")
	assert.JSONEq(t, `{"policies":9,"procedures":2,"evidence":3,"risks":4}`, fieldJSON(t, control, "associations"))
}

// A7: a record whose file stays as it is was still synced, and one the provider
// no longer lists was not.
func TestReviewA7_AnUnchangedRecordIsNotStale(t *testing.T) {
	f, dir := newDownloadFixture(t)
	f.setBody("/api/policy/", richPolicyList)
	f.setBody("/api/org_control/", richControlList)
	f.taskList(embeddedAC7)
	requireSync(t, dir)
	long := map[string]any{"tugboat": "2025-01-01T00:00:00Z"}
	for kind := range fullKinds {
		path, record := entity(t, dir, kind)
		record["sync_metadata"].(map[string]any)["last_sync_time"] = long
		writeEntity(t, path, record)
	}
	requireSync(t, dir)
	for kind := range fullKinds {
		_, record := entity(t, dir, kind)
		assert.Contains(t, fieldJSON(t, record, "sync_metadata"), "2025-01-01", "%s is not rewritten", kind)
	}
	assert.Contains(t, mustRun(t, dir, "sync", "status", "--stale"), "No stale entities found")
	assert.NotContains(t, mustRun(t, dir, "index", "list"), "2025-01-01")

	// Tugboat lists no controls any more: the control was last seen just now.
	f.setBody("/api/org_control/", `{"results":[],"num_pages":1}`)
	path := syncTime(dir, "tugboat_control")
	body, err := os.ReadFile(path)
	require.NoError(t, err)
	seen := map[string]any{}
	require.NoError(t, json.Unmarshal(body, &seen))
	seen["last_sync"] = "2025-06-01T00:00:00Z"
	writeEntity(t, path, seen)
	requireSync(t, dir)
	stale := mustRun(t, dir, "sync", "status", "--stale")
	assert.Contains(t, stale, "tugboat:2025-06-01T00:00:00Z")
	assert.Contains(t, stale, "1 stale")
}
