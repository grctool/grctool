// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

// What the recheck of the sync fixes for 0.1.0 found, on the built program.

package functional

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recordNamed returns the one stored record of a kind with this name.
func recordNamed(t *testing.T, dir, kind, name string) (string, map[string]any) {
	t.Helper()
	var path string
	var found map[string]any
	for _, p := range recordPaths(t, dir, kind) {
		body, err := os.ReadFile(p)
		require.NoError(t, err)
		record := map[string]any{}
		if json.Unmarshal(body, &record) == nil && record["name"] == name {
			require.Nil(t, found, "two records named %s", name)
			path, found = p, record
		}
	}
	require.NotNil(t, found, "%s %s", kind, name)
	return path, found
}

// oneTask serves a task list with one task that carries these fields.
func (f *downloadFixture) oneTask(fields string) {
	f.setBody("/api/org_evidence/", `{"results":[{"id":328001,"name":"Access review"`+fields+`}],"num_pages":1}`)
}

func (f *downloadFixture) onePolicy(fields string) {
	f.setBody("/api/policy/", `{"results":[{"id":11,"name":"Access Policy"`+fields+`}],"num_pages":1}`)
}

// failingSync runs a sync that must say that it is not complete.
func failingSync(t *testing.T, dir string, args ...string) string {
	t.Helper()
	stdout, stderr, code := runGrctool(t, dir, append([]string{"sync"}, args...)...)
	require.NotEqual(t, 0, code, "%s%s", stdout, stderr)
	assert.Contains(t, stderr, "recorded as partial")
	return stdout + stderr
}

// M1: a number says nothing about a record that another provider has had.
func TestRecheckM1_ANumberAloneDoesNotMakeARecordTugboats(t *testing.T) {
	for _, change := range []string{"linked to another", "unlinked", "link removed by hand", "link and history removed by hand"} {
		t.Run(change, func(t *testing.T) {
			tug, ahq, dir := twoProviders(t)
			ahq.put("11", map[string]any{"title": "Legal", "content": "retain"})
			mustAHQSync(t, dir)
			path, record := entity(t, dir, "policies")
			switch change {
			case "linked to another":
				mustRun(t, dir, "sync", "provider", "accountablehq", "--unlink", "POL-0001")
				ahq.put("99", map[string]any{"title": "Legal", "content": "retain"})
				mustRun(t, dir, "sync", "provider", "accountablehq", "--link", "POL-0001=99")
			case "unlinked":
				mustRun(t, dir, "sync", "provider", "accountablehq", "--unlink", "POL-0001")
			case "link removed by hand":
				record["external_ids"] = map[string]any{}
				writeEntity(t, path, record)
			case "link and history removed by hand":
				record["external_ids"] = map[string]any{"accountablehq": ""}
				delete(record, "sync_metadata")
				writeEntity(t, path, record)
			}
			tug.setBody("/api/policy/", richPolicyList)
			for range 2 {
				mustRun(t, dir, "sync", "--policies")
			}
			_, legal := recordNamed(t, dir, "policies", "Legal")
			assert.Equal(t, "retain", legal["content"])
			assert.Equal(t, "11", legal["id"])
			_, access := recordNamed(t, dir, "policies", "Access Policy")
			assert.Equal(t, "tugboat-11", access["id"])
			ahq.takeWrites()
			mustRun(t, dir, "sync", "provider", "accountablehq", "--direction", "outbound")
			assert.Empty(t, ahq.writesTo("11", "99"))
		})
	}
}

// M1: unlinking leaves its sign also on a record without sync history.
func TestRecheckM1_UnlinkingIsRemembered(t *testing.T) {
	tug, ahq, dir := twoProviders(t)
	ahq.put("99", map[string]any{"title": "Legal", "content": "retain"})
	path := filepath.Join(dir, "data", "docs", "policies", "json", "POL-0001_11_Legal.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	writeEntity(t, path, map[string]any{"id": "11", "reference_id": "POL-0001", "name": "Legal", "content": "retain",
		"external_ids": map[string]any{"accountablehq": "99"}})
	mustRun(t, dir, "sync", "provider", "accountablehq", "--unlink", "POL-0001")
	tug.setBody("/api/policy/", richPolicyList)
	mustRun(t, dir, "sync", "--policies")
	legal := readEntity(t, path)
	assert.Equal(t, "Legal", legal["name"])
	assert.Equal(t, "retain", legal["content"])
	_, access := recordNamed(t, dir, "policies", "Access Policy")
	assert.NotEqual(t, "11", access["id"])
}

// M1: the files another provider's task gets are not looked up by its number.
func TestRecheckM1_DownloadDoesNotTakeTheNumberOfAnotherProvidersTask(t *testing.T) {
	tug, dir := newDownloadFixture(t)
	setStored(t, dir, "evidence_tasks", map[string]any{"external_ids": map[string]any{"accountablehq": "328001"}})
	tug.addFile(1, "users.csv", "not about bins")
	assert.Contains(t, mustRun(t, dir, "evidence", "download", "ET-0001"), "No tugboat task ID is linked for ET-0001")
	assert.Zero(t, tug.requests("/api/org_evidence_attachment/"))
	assert.Empty(t, evidenceFiles(t, dir))
}

// M2: an ID with spaces around it is the same ID everywhere.
func TestRecheckM2_AnIDWithSpacesIsTheSameID(t *testing.T) {
	tug, ahq, dir := twoProviders(t)
	ahq.put("11", map[string]any{"title": "Legal", "content": "retain"})
	ahq.putIn(ahq.controls, "21", map[string]any{"name": "Shred"})
	ahq.putIn(ahq.tasks, "328001", map[string]any{"title": "Bins"})
	mustAHQSync(t, dir)
	tug.setBody("/api/policy/", richPolicyList)
	tug.setBody("/api/org_control/", richControlList)
	tug.taskList(embeddedAC7)
	requireSync(t, dir)
	pad := func(kind string) {
		for _, path := range recordPaths(t, dir, kind) {
			record := readEntity(t, path)
			for provider, id := range record["external_ids"].(map[string]any) {
				record["external_ids"].(map[string]any)[provider] = " " + id.(string) + " "
			}
			writeEntity(t, path, record)
		}
	}
	for kind := range fullKinds {
		pad(kind)
	}
	assert.Contains(t, mustRun(t, dir, "index", "lookup", "--provider", "accountablehq", "--external-id", "11"), "Legal")
	assert.Contains(t, mustRun(t, dir, "index", "lookup", "--provider", "tugboat", "--external-id", " 11"), "Access Policy")
	ahq.takeWrites()
	ahq.put("11", map[string]any{"content": "remote"})
	mustAHQSync(t, dir)
	requireSync(t, dir)
	for kind := range fullKinds {
		assert.Len(t, recordPaths(t, dir, kind), 2, kind)
	}
	for _, write := range ahq.takeWrites() { // Tugboat's records are published, once each
		assert.True(t, strings.HasPrefix(write, "POST "), write)
	}
	_, legal := recordNamed(t, dir, "policies", "Legal")
	assert.Equal(t, "remote", legal["content"])
	ahq.mu.Lock()
	assert.Len(t, ahq.policies, 2)
	ahq.mu.Unlock()
}

// M3: a control that cannot be looked up. The links stay as they were.
func TestRecheckM3_AFailedLookupKeepsTheLinks(t *testing.T) {
	for _, linked := range []bool{false, true} {
		t.Run(fmt.Sprintf("linked before=%v", linked), func(t *testing.T) {
			tug, ahq, dir := twoProviders(t)
			ahq.putIn(ahq.controls, "21", map[string]any{"name": "Shred"})
			mustAHQSync(t, dir)
			tug.setBody("/api/org_control/", richControlList)
			policy := `,"controls":[{"id":21,"name":"AC7 - Logical access"}]`
			wantTask, wantPolicy := "null", "null"
			if linked {
				tug.setBody("/api/org_control/", strings.Replace(richControlList, `"results":[`, `"results":[{"id":22,"name":"AC8 - Other"},`, 1))
				tug.oneTask(`,"parent_org_controls":[{"id":22,"name":"AC8 - Other"}]`)
				tug.onePolicy(`,"controls":[{"id":22,"name":"AC8 - Other"}]`)
				requireSync(t, dir)
				_, task := entity(t, dir, "evidence_tasks")
				_, stored := entity(t, dir, "policies")
				wantTask, wantPolicy = fieldJSON(t, task, "controls"), fieldJSON(t, stored, "controls")
				require.Equal(t, `["22"]`, wantTask)
			}
			damaged := []string{}
			bodies := map[string]string{}
			for _, path := range recordPaths(t, dir, "controls") {
				if strings.Contains(path, "21_") {
					body, err := os.ReadFile(path)
					require.NoError(t, err)
					bodies[path] = string(body)
					damaged = append(damaged, path)
					require.NoError(t, os.WriteFile(path, []byte("{"), 0o600))
				}
			}
			require.NotEmpty(t, damaged)
			tug.oneTask(`,"description":"new text"` + embeddedAC7)
			tug.onePolicy(`,"summary":"new text"` + policy)

			out := failingSync(t, dir)

			_, task := entity(t, dir, "evidence_tasks")
			assert.Equal(t, wantTask, fieldJSON(t, task, "controls"))
			assert.Equal(t, "new text", task["description"], "the rest is stored")
			_, stored := entity(t, dir, "policies")
			assert.Equal(t, wantPolicy, fieldJSON(t, stored, "controls"))
			assert.Equal(t, "new text", stored["summary"])
			assert.Contains(t, out, "328001")
			assert.Contains(t, out, filepath.Base(damaged[0]))

			for path, body := range bodies {
				require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
			}
			requireSync(t, dir)
			logical := linkedTo(t, dir, "controls", "tugboat", "21")
			_, task = entity(t, dir, "evidence_tasks")
			assert.Equal(t, fmt.Sprintf(`[%q]`, logical["id"]), fieldJSON(t, task, "controls"))
			shred := linkedTo(t, dir, "controls", "accountablehq", "21")
			assert.NotContains(t, mustRun(t, dir, "control", "view", shred["reference_id"].(string)), "ET-0001")
			assert.Contains(t, mustRun(t, dir, "control", "view", logical["reference_id"].(string)), "ET-0001")
		})
	}
}

// M3: the same for the tasks that a control lists.
func TestRecheckM3_AFailedLookupOfATaskKeepsTheControlsList(t *testing.T) {
	tug, ahq, dir := twoProviders(t)
	ahq.putIn(ahq.tasks, "328001", map[string]any{"title": "Bins"})
	mustAHQSync(t, dir)
	path, record := entity(t, dir, "evidence_tasks")
	require.NoError(t, os.WriteFile(path, []byte("{"), 0o600))
	tug.setBody("/api/org_control/", `{"results":[{"id":21,"name":"AC7 - Logical access","body":"text","evidence_tasks":[{"id":328001,"name":"Review"}]}],"num_pages":1}`)
	failingSync(t, dir, "--controls")
	_, control := entity(t, dir, "controls")
	assert.Equal(t, "text", control["description"])
	assert.Equal(t, "null", fieldJSON(t, control, "related_evidence_tasks"))
	writeEntity(t, path, record)
	mustRun(t, dir, "sync", "--controls")
	_, control = entity(t, dir, "controls")
	assert.Contains(t, fieldJSON(t, control, "related_evidence_tasks"), `"id":"tugboat-328001"`)
}

// M3: looking an ID up says when a file that cannot be read may hold it.
func TestRecheckM3_IndexLookupSaysWhatItCouldNotRead(t *testing.T) {
	tug, _, dir := twoProviders(t)
	tug.setBody("/api/policy/", richPolicyList)
	mustRun(t, dir, "sync", "--policies")
	path, _ := entity(t, dir, "policies")
	require.NoError(t, os.WriteFile(path, []byte("{"), 0o600))
	stdout, stderr, code := runGrctool(t, dir, "index", "lookup", "--provider", "tugboat", "--external-id", "11")
	assert.NotEqual(t, 0, code)
	assert.NotContains(t, stdout+stderr, "no entity found")
	assert.Contains(t, stderr, filepath.Base(path))
	stdout, _, code = runGrctool(t, dir, "index", "lookup", "--provider", "tugboat", "--external-id", "11", "--json")
	assert.NotEqual(t, 0, code)
	assert.NotContains(t, stdout, `"found"`)
}

// M3: a provider sync that cannot read a local file is not complete, and takes
// nothing in it for deleted.
func TestRecheckM3_AProviderSyncWithAnUnreadableFileIsNotComplete(t *testing.T) {
	for _, remote := range []string{"unchanged", "changed", "gone"} {
		t.Run(remote, func(t *testing.T) {
			f := newFakeAHQ(t)
			f.put("11", map[string]any{"title": "Legal", "content": "retain"})
			f.put("12", map[string]any{"title": "Other", "content": "other"})
			dir := ahqWorkspace(t, f, "", "")
			mustAHQSync(t, dir)
			path, record := recordNamed(t, dir, "policies", "Legal")
			require.NoError(t, os.WriteFile(path, []byte("{"), 0o600))
			switch remote {
			case "changed":
				f.put("11", map[string]any{"content": "remote"})
			case "gone":
				f.mu.Lock()
				delete(f.policies, "11")
				f.mu.Unlock()
			}
			f.put("12", map[string]any{"content": "new"})
			stamp := syncTime(dir, "provider_accountablehq")
			before, err := os.ReadFile(stamp)
			require.NoError(t, err)

			stdout, stderr, code := runGrctool(t, dir, "sync", "provider", "accountablehq")

			assert.NotEqual(t, 0, code)
			assert.Contains(t, stdout+stderr, filepath.Base(path))
			_, other := recordNamed(t, dir, "policies", "Other")
			assert.Equal(t, "new", other["content"], "the others are synced")
			after, err := os.ReadFile(stamp)
			require.NoError(t, err)
			assert.Equal(t, string(before), string(after), "the file was not seen")
			body, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, "{", string(body))

			writeEntity(t, path, record)
			_, _, code = runGrctool(t, dir, "sync", "provider", "accountablehq")
			_, legal := recordNamed(t, dir, "policies", "Legal")
			assert.Equal(t, map[string]string{"unchanged": "retain", "changed": "remote", "gone": "retain"}[remote], legal["content"])
			assert.Equal(t, remote == "gone", code != 0)
		})
	}
}

// M3: a conflict that waits is not dropped because its file cannot be read.
func TestRecheckM3_AConflictIsKeptWhileItsFileCannotBeRead(t *testing.T) {
	f := newFakeAHQ(t)
	f.put("11", map[string]any{"title": "Legal", "content": "retain"})
	dir := ahqWorkspace(t, f, "", "")
	mustAHQSync(t, dir)
	setStored(t, dir, "policies", map[string]any{"content": "LOCAL"})
	f.put("11", map[string]any{"content": "REMOTE"})
	runGrctool(t, dir, "sync", "provider", "accountablehq")
	path, record := entity(t, dir, "policies")
	require.Contains(t, fieldJSON(t, record, "sync_metadata"), "both_modified")
	require.NoError(t, os.WriteFile(path, []byte("{"), 0o600))
	_, _, code := runGrctool(t, dir, "sync", "provider", "accountablehq")
	assert.NotEqual(t, 0, code)
	writeEntity(t, path, record)
	out, _, _ := runGrctool(t, dir, "sync", "provider", "accountablehq")
	assert.Contains(t, out, "POL-0001")
	_, record = entity(t, dir, "policies")
	assert.Equal(t, "LOCAL", record["content"])
	assert.Empty(t, f.takeWrites())
}

// M4: a value that was sent, or set here, is not taken for one grctool worked
// out because it happens to equal it.
func TestRecheckM4_OnlyAValueGrctoolWorkedOutFollowsItsSource(t *testing.T) {
	const quarter = `,"collection_interval":"quarter","completed":false,"last_collected":"2026-01-01T00:00:00Z"`
	const later = `,"completed":true,"last_collected":"2026-02-01T00:00:00Z"`
	task := func(t *testing.T, dir string) string {
		_, record := entity(t, dir, "evidence_tasks")
		return fmt.Sprint(record["status"], " ", record["next_due"])
	}
	description := func(t *testing.T, dir string) any {
		_, record := entity(t, dir, "policies")
		return record["description"]
	}
	t.Run("worked out", func(t *testing.T) {
		f, dir := manyWorkspace(t)
		f.oneTask(quarter)
		f.onePolicy(`,"summary":"A"`)
		mustRun(t, dir, "sync", "--policies")
		mustRun(t, dir, "sync", "--evidence")
		f.oneTask(later)
		f.onePolicy(`,"summary":"B"`)
		mustRun(t, dir, "sync", "--policies")
		mustRun(t, dir, "sync", "--evidence")
		assert.Equal(t, "completed 2026-05-01T00:00:00Z", task(t, dir))
		assert.Equal(t, "B", description(t, dir))
		f.onePolicy(`,"summary":""`)
		mustRun(t, dir, "sync", "--policies")
		assert.Equal(t, "", description(t, dir))
	})
	t.Run("sent", func(t *testing.T) {
		f, dir := manyWorkspace(t)
		f.oneTask(quarter + `,"status":"pending","next_due":"2026-04-01T00:00:00Z"`)
		f.onePolicy(`,"summary":"A","description":"A"`)
		for range 2 {
			mustRun(t, dir, "sync", "--policies")
			mustRun(t, dir, "sync", "--evidence")
			f.oneTask(later)
			f.onePolicy(`,"summary":"B"`)
		}
		assert.Equal(t, "pending 2026-04-01T00:00:00Z", task(t, dir))
		assert.Equal(t, "A", description(t, dir))
		f.onePolicy(`,"summary":""`)
		mustRun(t, dir, "sync", "--policies")
		assert.Equal(t, "A", description(t, dir))
	})
	t.Run("worked out, then sent", func(t *testing.T) {
		f, dir := manyWorkspace(t)
		f.oneTask(quarter)
		f.onePolicy(`,"summary":"A"`)
		mustRun(t, dir, "sync", "--policies")
		mustRun(t, dir, "sync", "--evidence")
		f.oneTask(quarter + `,"status":"pending","next_due":"2026-04-01T00:00:00Z"`)
		f.onePolicy(`,"summary":"A","description":"A"`)
		mustRun(t, dir, "sync", "--policies")
		mustRun(t, dir, "sync", "--evidence")
		f.oneTask(later)
		f.onePolicy(`,"summary":"B"`)
		mustRun(t, dir, "sync", "--policies")
		mustRun(t, dir, "sync", "--evidence")
		assert.Equal(t, "pending 2026-04-01T00:00:00Z", task(t, dir))
		assert.Equal(t, "A", description(t, dir))
	})
	t.Run("worked out, then edited", func(t *testing.T) {
		f, dir := manyWorkspace(t)
		f.oneTask(quarter)
		f.onePolicy(`,"summary":"A"`)
		mustRun(t, dir, "sync", "--policies")
		mustRun(t, dir, "sync", "--evidence")
		setStored(t, dir, "evidence_tasks", map[string]any{"status": "completed", "next_due": "2026-05-01T00:00:00Z"})
		setStored(t, dir, "policies", map[string]any{"description": "B"})
		// The values that the sources now give are those set here.
		f.oneTask(later)
		f.onePolicy(`,"summary":"B"`)
		mustRun(t, dir, "sync", "--policies")
		mustRun(t, dir, "sync", "--evidence")
		f.oneTask(quarter)
		f.onePolicy(`,"summary":"C"`)
		mustRun(t, dir, "sync", "--policies")
		mustRun(t, dir, "sync", "--evidence")
		assert.Equal(t, "completed 2026-05-01T00:00:00Z", task(t, dir))
		assert.Equal(t, "B", description(t, dir))
	})
	t.Run("stored without a mark", func(t *testing.T) {
		f, dir := manyWorkspace(t)
		f.oneTask(quarter)
		f.onePolicy(`,"summary":"A"`)
		mustRun(t, dir, "sync", "--policies")
		mustRun(t, dir, "sync", "--evidence")
		for _, kind := range []string{"policies", "evidence_tasks"} {
			path, record := entity(t, dir, kind)
			meta := record["sync_metadata"].(map[string]any)
			require.NotEmpty(t, meta["derived"], kind)
			delete(meta, "derived")
			if kind == "evidence_tasks" {
				record["priority"] = ""
			}
			writeEntity(t, path, record)
		}
		f.oneTask(later)
		f.onePolicy(`,"summary":"B"`)
		mustRun(t, dir, "sync", "--policies")
		mustRun(t, dir, "sync", "--evidence")
		assert.Equal(t, "pending 2026-04-01T00:00:00Z", task(t, dir))
		assert.Equal(t, "A", description(t, dir))
		_, record := entity(t, dir, "evidence_tasks")
		assert.Equal(t, "medium", record["priority"], "an empty value is worked out")
	})
}

// M4: a policy's text follows its version only when the answer has that text.
func TestRecheckM4_APolicyTextIsNotTakenFromWhatWasNotSent(t *testing.T) {
	const version = `,"current_version":{"id":"1","version":"4"`
	for name, c := range map[string]struct{ first, then, want string }{
		"version without its text": {version + `,"content":"KEEP"}`, version + `}`, "KEEP"},
		"version with null text":   {version + `,"content":"KEEP"}`, version + `,"content":null}`, "KEEP"},
		"another version, no text": {version + `,"content":"KEEP"}`, `,"current_version":{"id":"2","version":"5"}`, "KEEP"},
		"version with new text":    {version + `,"content":"KEEP"}`, version + `,"content":"NEW"}`, "NEW"},
		"version with empty text":  {version + `,"content":"KEEP"}`, version + `,"content":""}`, ""},
		"cleared, old version":     {`,"details":"ACTIVE"` + version + `,"content":"OBSOLETE"}`, `,"details":""`, ""},
		"cleared, version sent":    {`,"details":"ACTIVE"`, `,"details":""` + version + `,"content":"NEW"}`, "NEW"},
	} {
		t.Run(name, func(t *testing.T) {
			tug, ahq, dir := twoProviders(t)
			tug.onePolicy(c.first)
			mustRun(t, dir, "sync", "--policies")
			mustRun(t, dir, "sync", "provider", "accountablehq", "--direction", "outbound")
			for _, answer := range []string{c.then, `,"status":"published"`} {
				tug.onePolicy(answer)
				mustRun(t, dir, "sync", "--policies")
				_, record := entity(t, dir, "policies")
				if c.want == "" {
					assert.Empty(t, record["content"])
				} else {
					assert.Equal(t, c.want, record["content"])
				}
			}
			mustRun(t, dir, "sync", "provider", "accountablehq", "--direction", "outbound")
			ahq.mu.Lock()
			defer ahq.mu.Unlock()
			require.Len(t, ahq.policies, 1)
			for _, policy := range ahq.policies {
				assert.Equal(t, c.want, policy["content"])
			}
		})
	}
}

// M4: a value another provider sent is given too.
func TestRecheckM4_AValueAnotherProviderSentIsGiven(t *testing.T) {
	tug, ahq, dir := twoProviders(t)
	tug.oneTask(`,"completed":false`)
	mustRun(t, dir, "sync", "--evidence")
	mustAHQSync(t, dir)
	_, record := entity(t, dir, "evidence_tasks")
	require.Equal(t, "pending", record["status"])
	id := record["external_ids"].(map[string]any)["accountablehq"].(string)
	ahq.putIn(ahq.tasks, id, map[string]any{"title": "Access reviews", "status": "pending"})
	mustAHQSync(t, dir)
	_, record = entity(t, dir, "evidence_tasks")
	require.Equal(t, "Access reviews", record["name"])
	tug.oneTask(`,"completed":true`)
	mustRun(t, dir, "sync", "--evidence")
	_, record = entity(t, dir, "evidence_tasks")
	assert.Equal(t, "pending", record["status"])
}

// M5: both forms of a link are replaced together, whatever the list holds.
func TestRecheckM5_BothFormsOfTheLinksAreReplaced(t *testing.T) {
	f, dir := manyWorkspace(t)
	f.setBody("/api/org_control/", `{"results":[{"id":21,"name":"AC7 - Logical access"},{"id":22,"name":"AC8 - Other"},{"id":23,"name":"AC9 - Third"}],"num_pages":1}`)
	f.onePolicy("")
	f.oneTask(embeddedAC7)
	requireSync(t, dir)
	embedded := func(record map[string]any, key string) string {
		var ids []string
		list, _ := record[key].([]any)
		for _, item := range list {
			ids = append(ids, item.(map[string]any)["id"].(string))
			assert.NotEmpty(t, item.(map[string]any)["name"])
		}
		return strings.Join(ids, ",")
	}
	check := func(fields, want string) {
		t.Helper()
		_, task := entity(t, dir, "evidence_tasks")
		var ids []string
		list, _ := task["controls"].([]any)
		for _, id := range list {
			ids = append(ids, id.(string))
		}
		assert.Equal(t, want, strings.Join(ids, ","), fields)
		assert.Equal(t, want, embedded(task, "related_controls"), fields)
		for id, ref := range map[string]string{"21": "AC7", "22": "AC8", "23": "AC9"} {
			out := mustRun(t, dir, "control", "view", ref)
			assert.Equal(t, strings.Contains(want, id), strings.Contains(out, "ET-0001"), "%s %s", fields, ref)
		}
	}
	for _, c := range [][2]string{
		{`,"controls":["22"]`, "22"},
		{`,"controls":[23]`, "23"},
		{`,"controls":[{"id":21,"name":"AC7 - Logical access"}]`, "21"},
		{`,"controls":[{"id":"22","name":"AC8 - Other"},23]`, "22,23"},
		{`,"parent_org_controls":[{"id":"21","name":"AC7 - Logical access"}]`, "21"},
		{`,"parent_org_controls":["22",23]`, "22,23"},
		{`,"parent_org_controls":null,"controls":["21"]`, "21"},
		{`,"parent_org_controls":[],"controls":["22"]`, "22"},
		{`,"controls":[ ]`, ""},
		{`,"controls":["21","23"]`, "21,23"},
	} {
		f.oneTask(c[0])
		mustRun(t, dir, "sync", "--evidence")
		check(c[0], c[1])
	}
	for _, unreadable := range []string{`"controls":["22",{"name":"no id"}]`, `"controls":["22",null]`, `"controls":[""]`, `"controls":[["22"]]`,
		`"controls":"22"`, `"controls":[1.5]`, `"parent_org_controls":[{"id":true}]`} {
		f.oneTask("," + unreadable)
		out := failingSync(t, dir, "--evidence")
		assert.Contains(t, out, "328001", unreadable)
		check(unreadable, "21,23")
	}

	for _, c := range [][2]string{{`,"controls":["22"]`, "22"}, {`,"controls":[23,"21"]`, "23,21"}, {`,"controls":[{"id":"22","name":"AC8 - Other"}]`, "22"}} {
		f.onePolicy(c[0])
		mustRun(t, dir, "sync", "--policies")
		_, policy := entity(t, dir, "policies")
		assert.Equal(t, c[1], embedded(policy, "controls"), c[0])
	}
	f.onePolicy(`,"controls":[{"name":"no id"}]`)
	assert.Contains(t, failingSync(t, dir, "--policies"), "11")
	_, policy := entity(t, dir, "policies")
	assert.Equal(t, "22", embedded(policy, "controls"))
}

// M5: the same for the tasks that a control lists, in either field.
func TestRecheckM5_TheTasksOfAControlAreReplaced(t *testing.T) {
	f, dir := manyWorkspace(t)
	f.setBody("/api/org_evidence/", `{"results":[],"num_pages":1}`) // the connection test reads it
	control := func(fields string) {
		f.setBody("/api/org_control/", `{"results":[{"id":21,"name":"AC7 - Logical access"`+fields+`}],"num_pages":1}`)
	}
	tasks := func() string {
		_, record := entity(t, dir, "controls")
		var ids []string
		list, _ := record["related_evidence_tasks"].([]any)
		for _, item := range list {
			ids = append(ids, item.(map[string]any)["id"].(string))
		}
		return strings.Join(ids, ",")
	}
	for _, c := range [][2]string{
		{`,"evidence_tasks":[{"id":328001,"name":"One"},{"id":"328002","name":"Two"}]`, "328001,328002"},
		{``, "328001,328002"},
		{`,"org_evidence":[{"id":328003,"name":"Three"}]`, "328003"},
		{`,"evidence_tasks":["328001",328002]`, "328001,328002"},
		{`,"org_evidence":[]`, ""},
		{`,"evidence_tasks":[{"id":328001,"name":"One"}]`, "328001"},
	} {
		control(c[0])
		mustRun(t, dir, "sync", "--controls")
		assert.Equal(t, c[1], tasks(), c[0])
	}
	control(`,"evidence_tasks":[{"name":"no id"}]`)
	failingSync(t, dir, "--controls")
	assert.Equal(t, "328001", tasks())
}

// M5: a record without an ID is reported, and the others are stored.
func TestRecheckM5_ARecordWithoutAnIDIsReported(t *testing.T) {
	f, dir := manyWorkspace(t)
	for path, flag := range map[string]string{"/api/policy/": "--policies", "/api/org_control/": "--controls", "/api/org_evidence/": "--evidence"} {
		f.setBody("/api/org_evidence/", `{"results":[],"num_pages":1}`)
		f.setBody(path, `{"results":[{"name":"Nameless one"},{"name":"Nameless two"},{"id":7,"name":"Seven"}],"num_pages":1}`)
		out := failingSync(t, dir, flag)
		assert.Contains(t, out, "(Nameless one, Nameless two)")
		assert.Len(t, recordPaths(t, dir, map[string]string{"--policies": "policies", "--controls": "controls", "--evidence": "evidence_tasks"}[flag]), 1)
	}
}

// S1: a task that a control lists before either provider sent it.
func TestRecheckS1_ATaskNamedByAControlKeepsItsNumber(t *testing.T) {
	tug, ahq, dir := twoProviders(t)
	ahq.putIn(ahq.tasks, "328001", map[string]any{"title": "Bins"})
	ahq.putIn(ahq.controls, "22", map[string]any{"name": "Shred"})
	tug.setBody("/api/org_control/", `{"results":[{"id":21,"name":"AC7 - Logical access","evidence_tasks":[{"id":328001,"name":"Access review","controls":["22"]}]}],"num_pages":1}`)
	mustRun(t, dir, "sync", "--controls")
	mustRun(t, dir, "sync", "provider", "accountablehq", "--direction", "inbound")
	tug.setBody("/api/org_control/", sparseControlList)
	tug.setBody("/api/org_evidence/", sparseTaskList)
	requireSync(t, dir)
	review := linkedTo(t, dir, "evidence_tasks", "tugboat", "328001")
	bins := linkedTo(t, dir, "evidence_tasks", "accountablehq", "328001")
	assert.Equal(t, "328001", review["id"])
	assert.NotEqual(t, "328001", bins["id"])
	assert.NotEqual(t, "22", linkedTo(t, dir, "controls", "accountablehq", "22")["id"])
	listed, _ := linkedTo(t, dir, "controls", "tugboat", "21")["related_evidence_tasks"].([]any)
	require.Len(t, listed, 1)
	assert.Equal(t, review["id"], listed[0].(map[string]any)["id"])
}

// S1: a link in a file that cannot be read, and one made by hand, keep their
// numbers too.
func TestRecheckS1_AnImportTakesNoNumberThatAnUnseenLinkMayName(t *testing.T) {
	tug, ahq, dir := twoProviders(t)
	ahq.putIn(ahq.controls, "21", map[string]any{"name": "Shred"})
	tug.taskList(embeddedAC7)
	mustRun(t, dir, "sync", "--evidence")
	path, record := entity(t, dir, "evidence_tasks")
	require.NoError(t, os.WriteFile(path, []byte("{"), 0o600))
	runGrctool(t, dir, "sync", "provider", "accountablehq", "--direction", "inbound")
	writeEntity(t, path, record)
	assert.NotEqual(t, "21", linkedTo(t, dir, "controls", "accountablehq", "21")["id"])
}

// S2: a record in a file that cannot be read was not seen.
func TestRecheckS2_ADamagedFileIsNotSeen(t *testing.T) {
	for _, listed := range []bool{false, true} {
		t.Run(fmt.Sprintf("listed=%v", listed), func(t *testing.T) {
			f, dir := manyWorkspace(t)
			f.setBody("/api/org_evidence/", `{"results":[],"num_pages":1}`) // the connection test reads it
			f.setBody("/api/policy/", richPolicyList)
			mustRun(t, dir, "sync", "--policies")
			path, record := entity(t, dir, "policies")
			record["sync_metadata"].(map[string]any)["last_sync_time"] = map[string]any{"tugboat": "2025-01-01T00:00:00Z"}
			note := syncTime(dir, "tugboat_policy")
			seen := readEntity(t, note)
			seen["last_sync"] = "2025-02-01T00:00:00Z"
			writeEntity(t, note, seen)
			writeEntity(t, path, record)
			require.Contains(t, mustRun(t, dir, "sync", "status", "--stale"), "1 stale")
			require.NoError(t, os.WriteFile(path, []byte("{"), 0o600))
			if !listed {
				f.setBody("/api/policy/", strings.ReplaceAll(richPolicyList, "11", "12"))
			}
			for range 2 {
				runGrctool(t, dir, "sync", "--policies")
			}
			writeEntity(t, path, record)
			stale := mustRun(t, dir, "sync", "status", "--stale")
			assert.Contains(t, stale, "1 stale")
			assert.Contains(t, stale, "tugboat:2025-02-01T00:00:00Z")
			assert.Contains(t, mustRun(t, dir, "index", "list"), "2025-02-01")
		})
	}
}

// pages serves one policy on each page, with what the page says about paging.
func (f *downloadFixture) pages(path string, info string, ids ...int) *int {
	requests := new(int)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.paths[path] = func(w http.ResponseWriter, r *http.Request) {
		var page int
		_, _ = fmt.Sscan(r.URL.Query().Get("page"), &page)
		f.mu.Lock()
		*requests++
		f.mu.Unlock()
		if page > len(ids) {
			http.NotFound(w, r)
			return
		}
		item := ""
		if id := ids[page-1]; id > 0 {
			item = fmt.Sprintf(`{"id":%d,"name":"Page %d"}`, id, id)
		}
		next := "null"
		if page < len(ids) {
			next = fmt.Sprint(page + 1)
		}
		_, _ = fmt.Fprintf(w, `{"results":[%s]%s}`, item, strings.NewReplacer("$page", fmt.Sprint(page), "$next", next).Replace(info))
	}
	return requests
}

// S3: the pages the answer announces are read, however short the first is.
func TestRecheckS3_EveryAnnouncedPageIsRead(t *testing.T) {
	kinds := map[string]string{"/api/policy/": "policies", "/api/org_control/": "controls", "/api/org_evidence/": "evidence_tasks"}
	for _, info := range []string{`,"count":3,"page_size":1,"num_pages":3,"page_number":$page`, `,"num_pages":3`, `,"count":3`, `,"next":$next`, `,"page_size":1,"next":$next`} {
		t.Run(info, func(t *testing.T) {
			f, dir := manyWorkspace(t)
			for path := range kinds {
				f.pages(path, info, 101, 102, 103)
			}
			out := mustRun(t, dir, "sync")
			assert.Contains(t, out, "Policies: 3 total, 3 synced")
			for _, kind := range kinds {
				assert.Len(t, recordPaths(t, dir, kind), 3, kind)
			}
			assert.NotContains(t, mustRun(t, dir, "sync", "validate"), "mismatch")
		})
	}
}

// S3: an answer that contradicts itself is stored and not called complete.
func TestRecheckS3_AContradictoryListingIsPartial(t *testing.T) {
	for name, c := range map[string]struct {
		info string
		ids  []int
		want int
	}{
		"the same page again":       {`,"count":5,"num_pages":5`, []int{101, 102, 101, 101, 101}, 2},
		"a page without records":    {`,"num_pages":4`, []int{101, 0, 103, 104}, 1},
		"fewer than counted":        {`,"count":4,"num_pages":2`, []int{101, 102}, 2},
		"a page that is not there":  {`,"num_pages":9`, []int{101, 102}, 2},
		"more than counted":         {`,"count":0,"num_pages":1`, []int{101}, 1},
		"another page than asked":   {`,"num_pages":3,"page_number":1`, []int{101, 102, 103}, 1},
		"a next page that is past":  {`,"next":1`, []int{101, 102}, 1},
		"none of the counted ones":  {`,"count":4,"num_pages":1`, []int{0}, 0},
		"an endless repeated first": {`,"next":$next`, []int{101, 101, 101, 101, 101, 101}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			f, dir := manyWorkspace(t)
			f.setBody("/api/org_evidence/", `{"results":[],"num_pages":1}`) // the connection test reads it
			requests := f.pages("/api/policy/", c.info, c.ids...)
			out := failingSync(t, dir, "--policies")
			assert.Len(t, recordPaths(t, dir, "policies"), c.want)
			assert.Contains(t, out, "not complete")
			assert.NoFileExists(t, syncTime(dir, "full_sync"))
			f.mu.Lock()
			assert.Less(t, *requests, 6)
			f.mu.Unlock()
		})
	}
}

// N1: the records of one provider are compared with that provider's.
func TestRecheckN1_ValidationComparesTugboatsOwnRecords(t *testing.T) {
	tug, ahq, dir := twoProviders(t)
	tug.setBody("/api/policy/", richPolicyList)
	tug.setBody("/api/org_control/", richControlList)
	tug.taskList(embeddedAC7)
	ahq.put("11", map[string]any{"title": "Legal", "content": "retain"})
	ahq.putIn(ahq.controls, "21", map[string]any{"name": "Shred", "framework": "SOC2"})
	ahq.putIn(ahq.tasks, "328001", map[string]any{"title": "Bins"})
	requireSync(t, dir)
	mustRun(t, dir, "sync", "provider", "accountablehq", "--direction", "inbound")
	out := mustRun(t, dir, "sync", "validate")
	assert.NotContains(t, out, "mismatch")
	assert.NotContains(t, out, "markdown not verified")

	// What is missing for Tugboat is still reported.
	path, _ := recordNamed(t, dir, "policies", "Access Policy")
	require.NoError(t, os.Remove(path))
	control, _ := recordNamed(t, dir, "controls", "Logical access")
	docs := filepath.Join(dir, "data", "docs", "controls", "markdown", strings.TrimSuffix(filepath.Base(control), ".json")+".md")
	require.FileExists(t, docs)
	out, _, _ = runGrctool(t, dir, "sync", "validate")
	assert.Contains(t, out, "Policy count mismatch: local=0, remote=1")
}

// N2: the help says what the flag decides.
func TestRecheckN2_TheHelpSaysThatAWinnerDecidesEveryConflict(t *testing.T) {
	_, dir := newDownloadFixture(t)
	assert.Contains(t, strings.Join(strings.Fields(mustRun(t, dir, "sync", "provider", "--help")), " "), "applies to every conflict in this run")
}
