// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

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

const (
	richPolicyList = `{"results":[{"id":11,"name":"Access Policy","framework":"SOC2","summary":"Who may sign in","details":"Every account needs MFA.","category":"Access","version_num":3,"status":"published",
		"tags":[{"id":7,"name":"identity"}],"assignees":[{"id":5,"first_name":"Ada","last_name":"Lovelace","email":"ada@example.test","is_owner":true}]}],"num_pages":1}`
	richControlList = `{"results":[{"id":21,"name":"AC7 - Logical access","body":"Access is reviewed.","category":"Logical Access","framework":"SOC2","help":"Review quarterly.","codes":"CC6.1","status":"implemented",
		"framework_codes":[{"framework_id":1,"code":"CC6.1","framework_name":"SOC 2"}],
		"tags":[{"id":"9","name":"access"}],"assignees":[{"id":5,"first_name":"Ada","last_name":"Lovelace","email":"ada@example.test"}]}],"num_pages":1}`
	richTask = `{"id":328001,"name":"Access review","collection_interval":"quarter","description":"Export the user list.","guidance":"Include service accounts.","framework":"SOC2",
		"tags":[{"id":"3","name":"quarterly"}],"assignees":[{"id":5,"first_name":"Ada","last_name":"Lovelace","email":"ada@example.test"}]%s}`
	embeddedAC7 = `,"parent_org_controls":[{"id":21,"name":"AC7 - Logical access","body":"Access is reviewed.","category":"Logical Access","status":"implemented","codes":"CC6.1"}]`

	sparsePolicyList  = `{"results":[{"id":11,"name":"Access Policy"}],"num_pages":1}`
	sparseControlList = `{"results":[{"id":21,"name":"AC7 - Logical access"}],"num_pages":1}`
	sparseTaskList    = `{"results":[{"id":328001,"name":"Access review","collection_interval":"quarter"}],"num_pages":1}`
)

// taskList serves the task list, adding the linked controls only when the
// request asks for them, as Tugboat does.
func (f *downloadFixture) taskList(links string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.paths["/api/org_evidence/"] = func(w http.ResponseWriter, r *http.Request) {
		embedded := ""
		if strings.Contains(strings.Join(r.URL.Query()["embeds"], ","), "org_controls") {
			embedded = links
		}
		_, _ = fmt.Fprintf(w, `{"results":[`+richTask+`],"num_pages":1}`, embedded)
	}
}

func (f *downloadFixture) sparseLists() {
	f.setBody("/api/policy/", sparsePolicyList)
	f.setBody("/api/org_control/", sparseControlList)
	f.setBody("/api/org_evidence/", sparseTaskList)
}

// storedRecord reads the JSON file of the record with this ID.
func storedRecord(t *testing.T, dir, kind, id string) map[string]any {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "data", "docs", kind, "json", "*.json"))
	require.NoError(t, err)
	var found []map[string]any
	for _, file := range files {
		body, err := os.ReadFile(file)
		require.NoError(t, err)
		record := map[string]any{}
		require.NoError(t, json.Unmarshal(body, &record), file)
		if record["id"] == id {
			found = append(found, record)
		}
	}
	require.Len(t, found, 1, "%s %s in %v", kind, id, files)
	return found[0]
}

func fieldJSON(t *testing.T, record map[string]any, key string) string {
	t.Helper()
	body, err := json.Marshal(record[key])
	require.NoError(t, err)
	return string(body)
}

func requireSync(t *testing.T, dir string) {
	t.Helper()
	out, err := fullSync(t, dir)
	require.NoError(t, err, "%s", out)
}

func TestSync_FullSyncKeepsWhatAListAnswerLeavesOut(t *testing.T) {
	f, dir := newDownloadFixture(t)
	f.setBody("/api/policy/", richPolicyList)
	f.setBody("/api/org_control/", richControlList)
	f.taskList(embeddedAC7)
	requireSync(t, dir)

	policy := storedRecord(t, dir, "policies", "11")
	control := storedRecord(t, dir, "controls", "21")
	task := storedRecord(t, dir, "evidence_tasks", "328001")
	assert.Equal(t, "Every account needs MFA.", policy["content"])
	assert.Equal(t, "Who may sign in", policy["summary"])
	assert.Equal(t, "Access", policy["category"])
	assert.Contains(t, fieldJSON(t, policy, "tags"), "identity")
	assert.Contains(t, fieldJSON(t, policy, "assignees"), "Ada Lovelace")
	assert.Equal(t, "Access is reviewed.", control["description"])
	assert.Contains(t, fieldJSON(t, control, "framework_codes"), "CC6.1")
	assert.Contains(t, fieldJSON(t, control, "tags"), "access")
	assert.Contains(t, fieldJSON(t, control, "assignees"), "Ada Lovelace")
	assert.Equal(t, `["21"]`, fieldJSON(t, task, "controls"), "the list request asks for the linked controls")
	assert.Contains(t, fieldJSON(t, task, "related_controls"), "Access is reviewed.")
	assert.Equal(t, "Export the user list.", task["description"])
	assert.Equal(t, "Include service accounts.", task["guidance"])
	assert.Contains(t, fieldJSON(t, task, "tags"), "quarterly")
	assert.Contains(t, mustRun(t, dir, "control", "view", "AC7"), "ET-0001")

	// Lists that say nothing about these fields, twice.
	f.sparseLists()
	for round := 1; round <= 2; round++ {
		requireSync(t, dir)
		for kind, before := range map[string]map[string]any{"policies": policy, "controls": control, "evidence_tasks": task} {
			after := storedRecord(t, dir, kind, before["id"].(string))
			for _, key := range []string{"name", "description", "summary", "content", "category", "framework", "status", "help", "codes", "guidance",
				"version_num", "tags", "assignees", "framework_codes", "controls", "related_controls", "reference_id", "priority"} {
				assert.JSONEq(t, fieldJSON(t, before, key), fieldJSON(t, after, key), "sync %d emptied %s %s", round, kind, key)
			}
		}
		assert.Contains(t, mustRun(t, dir, "control", "view", "AC7"), "ET-0001")
	}

	// An answer that does carry a field or the links may change and remove them.
	f.setBody("/api/policy/", `{"results":[{"id":11,"name":"Access Policy","summary":"","tags":[]}],"num_pages":1}`)
	f.setBody("/api/org_evidence/", `{"results":[{"id":328001,"name":"Access review","collection_interval":"quarter","description":"","parent_org_controls":[]}],"num_pages":1}`)
	requireSync(t, dir)
	policy = storedRecord(t, dir, "policies", "11")
	task = storedRecord(t, dir, "evidence_tasks", "328001")
	assert.Empty(t, policy["summary"])
	assert.Empty(t, policy["tags"])
	assert.Equal(t, "Every account needs MFA.", policy["content"])
	assert.Empty(t, task["description"])
	assert.Empty(t, task["controls"])
	assert.Empty(t, task["related_controls"])
	assert.NotContains(t, mustRun(t, dir, "control", "view", "AC7"), "ET-0001")
}

// setStored sets fields of the one stored record of a kind, as detail that
// came from somewhere else than the provider being synced.
func setStored(t *testing.T, dir, kind string, fields map[string]any) {
	t.Helper()
	file, record := entity(t, dir, kind)
	for key, value := range fields {
		record[key] = value
	}
	body, err := json.MarshalIndent(record, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(file, body, 0o600))
}

func TestSync_AccountableHQPullKeepsWhatAccountableHQDoesNotCarry(t *testing.T) {
	f := newFakeAHQ(t)
	f.put("pol-1", map[string]any{"title": "Access", "content": "a", "status": "active"})
	f.putIn(f.controls, "ctl-1", map[string]any{"name": "MFA", "description": "MFA", "framework": "SOC2"})
	f.putIn(f.tasks, "et-1", map[string]any{"title": "Export users", "description": "Export"})
	dir := ahqWorkspace(t, f, "", "")
	mustAHQSync(t, dir)
	tags := []any{map[string]any{"id": "1", "name": "identity"}}
	people := []any{map[string]any{"id": "5", "name": "Ada Lovelace", "email": "ada@example.test"}}
	setStored(t, dir, "policies", map[string]any{"summary": "Who may sign in", "description": "Sign-in rules",
		"framework": "SOC2", "tags": tags, "assignees": people})
	setStored(t, dir, "controls", map[string]any{"help": "Review quarterly.", "codes": "CC6.1", "tags": tags, "assignees": people})
	setStored(t, dir, "evidence_tasks", map[string]any{"guidance": "Include service accounts.",
		"collection_interval": "quarter", "framework": "SOC2", "tags": tags, "assignees": people})
	_, imported := entity(t, dir, "controls")
	_, task := entity(t, dir, "evidence_tasks")
	mustRun(t, dir, "control", "link", imported["reference_id"].(string), "--task", task["reference_id"].(string), "--policy", "POL-0001")

	before := map[string]map[string]any{}
	for _, kind := range []string{"policies", "controls", "evidence_tasks"} {
		_, before[kind] = entity(t, dir, kind)
	}
	require.Contains(t, fieldJSON(t, before["policies"], "controls"), "MFA")
	require.Contains(t, fieldJSON(t, before["evidence_tasks"], "controls"), "ctl-1")

	for round := 1; round <= 2; round++ {
		f.change(f.policies, "pol-1", "content", fmt.Sprintf("remote %d", round))
		f.change(f.controls, "ctl-1", "description", fmt.Sprintf("remote %d", round))
		f.change(f.tasks, "et-1", "description", fmt.Sprintf("remote %d", round))
		mustAHQSync(t, dir)

		for kind, keys := range map[string][]string{
			"policies":       {"summary", "description", "framework", "tags", "assignees", "controls"},
			"controls":       {"help", "codes", "tags", "assignees", "reference_id"},
			"evidence_tasks": {"guidance", "collection_interval", "framework", "tags", "assignees", "controls", "related_controls"},
		} {
			_, after := entity(t, dir, kind)
			for _, key := range keys {
				assert.JSONEq(t, fieldJSON(t, before[kind], key), fieldJSON(t, after, key), "sync %d changed %s %s", round, kind, key)
			}
		}
		_, policy := entity(t, dir, "policies")
		assert.Equal(t, fmt.Sprintf("remote %d", round), policy["content"])
		_, control := entity(t, dir, "controls")
		assert.Equal(t, fmt.Sprintf("remote %d", round), control["description"])
		_, task := entity(t, dir, "evidence_tasks")
		assert.Equal(t, fmt.Sprintf("remote %d", round), task["description"])
	}
}
