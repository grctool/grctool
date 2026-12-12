// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

// Tests for the defects an independent review found in the AccountableHQ sync.

package functional

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// reviewWorkspace holds one imported policy, pol-1.
func reviewWorkspace(t *testing.T, fields map[string]any) (*fakeAHQ, string) {
	t.Helper()
	f := newFakeAHQ(t)
	seed := map[string]any{"title": "Access", "content": "original", "status": "active"}
	for name, value := range fields {
		seed[name] = value
	}
	f.put("pol-1", seed)
	dir := ahqWorkspace(t, f, "", "")
	mustAHQSync(t, dir)
	f.takeWrites()
	return f, dir
}

func localContent(t *testing.T, dir string) any {
	t.Helper()
	_, policy := localPolicy(t, dir, "pol-1")
	return policy["content"]
}

// editLocalAt edits a policy and says when.
func editLocalAt(t *testing.T, dir string, at time.Time, content string) {
	t.Helper()
	path, policy := localPolicy(t, dir, "pol-1")
	policy["content"], policy["updated_at"] = content, at.Format(time.RFC3339)
	writeEntity(t, path, policy)
}

func writesOf(writes []string, method string) []string {
	var out []string
	for _, write := range writes {
		if strings.HasPrefix(write, method+" ") {
			out = append(out, write)
		}
	}
	return out
}

func policyFiles(t *testing.T, dir string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "data", "docs", "policies", "json", "*.json"))
	require.NoError(t, err)
	return files
}

func TestAHQReview_RemoteEditBehindTheLastSyncTimeIsSeen(t *testing.T) {
	f, dir := reviewWorkspace(t, nil)
	// A server with a slow clock, or the same second as the last run.
	f.put("pol-1", map[string]any{"content": "remote", "updated_at": "2020-01-01T00:00:00Z"})
	editLocal(t, dir, "pol-1", map[string]any{"content": "local"})

	out := mustAHQSync(t, dir, "--direction", "outbound")

	assert.Contains(t, out, "manual 1")
	assert.Empty(t, f.takeWrites())
	assert.Equal(t, "remote", f.get("pol-1", "content"))
}

func TestAHQReview_EveryPageOfAListingIsRead(t *testing.T) {
	f := newFakeAHQ(t)
	f.pageSize = 1
	for _, id := range []string{"pol-1", "pol-2", "pol-3"} {
		f.put(id, map[string]any{"title": id, "content": "text"})
	}
	dir := ahqWorkspace(t, f, "", "")

	mustAHQSync(t, dir)
	assert.Len(t, policyFiles(t, dir), 3)

	// A total the pages do not add up to is an error, not a short result.
	f.intercept = func(method, collection, id string, _ map[string]any) (int, string) {
		if method == http.MethodGet && collection == "policies" && id == "" {
			return http.StatusOK, `{"data":[{"id":"pol-1","title":"pol-1"}],"meta":{"total":5}}`
		}
		return 0, ""
	}
	stdout, stderr, code := ahqSync(t, dir)
	assert.NotEqual(t, 0, code)
	assert.Contains(t, stdout+stderr, "reports 5 records but only 1 could be read")
}

func TestAHQReview_RemoteEditAfterTheListingIsNotOverwritten(t *testing.T) {
	f, dir := reviewWorkspace(t, nil)
	editLocal(t, dir, "pol-1", map[string]any{"content": "local"})
	f.intercept = func(method, collection, id string, _ map[string]any) (int, string) {
		if method != http.MethodGet || collection != "policies" || id != "" {
			return 0, ""
		}
		f.mu.Lock()
		old, _ := json.Marshal(map[string]any{"data": []any{f.policies["pol-1"]}})
		f.mu.Unlock()
		f.put("pol-1", map[string]any{"content": "remote"})
		return http.StatusOK, string(old)
	}

	out := mustAHQSync(t, dir, "--direction", "outbound")

	assert.Contains(t, out, "manual 1")
	assert.Empty(t, f.takeWrites())
	assert.Equal(t, "remote", f.get("pol-1", "content"))
}

func TestAHQReview_LocalEditDuringAPullIsKept(t *testing.T) {
	f, dir := reviewWorkspace(t, nil)
	f.put("pol-1", map[string]any{"content": "remote"})
	path, _ := localPolicy(t, dir, "pol-1")
	edited := false
	f.intercept = func(method, _, id string, _ map[string]any) (int, string) {
		if method == http.MethodGet && id == "pol-1" && !edited {
			edited = true
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(data), "original", "local", 1)), 0o600))
		}
		return 0, ""
	}

	out := mustAHQSync(t, dir)

	assert.Contains(t, out, "was changed locally during the sync")
	assert.Equal(t, "local", localContent(t, dir))
	f.intercept = nil
	assert.Contains(t, mustAHQSync(t, dir), "manual 1")
	assert.Equal(t, "local", localContent(t, dir))
}

func TestAHQReview_WriteIsNotRepeatedOverAnInterveningEdit(t *testing.T) {
	for _, method := range []string{http.MethodPatch, http.MethodPut} {
		t.Run(method, func(t *testing.T) {
			f, dir := reviewWorkspace(t, nil)
			editLocal(t, dir, "pol-1", map[string]any{"content": "local"})
			done := false
			f.intercept = func(m, _, _ string, fields map[string]any) (int, string) {
				if method == http.MethodPut && m == http.MethodPatch {
					return http.StatusMethodNotAllowed, ""
				}
				if m == method && !done {
					done = true
					f.put("pol-1", map[string]any{"content": fields["content"]})
					f.put("pol-1", map[string]any{"content": "remote"})
					return http.StatusServiceUnavailable, ""
				}
				return 0, ""
			}

			out := mustAHQSync(t, dir, "--direction", "outbound")

			assert.Contains(t, out, "manual 1")
			assert.Len(t, writesOf(f.takeWrites(), method), 1)
			assert.Equal(t, "remote", f.get("pol-1", "content"))
		})
	}
}

func TestAHQReview_AWriteThatArrivedIsNotSentAgain(t *testing.T) {
	f, dir := reviewWorkspace(t, nil)
	editLocal(t, dir, "pol-1", map[string]any{"content": "local"})
	f.intercept = func(method, _, _ string, fields map[string]any) (int, string) {
		if method == http.MethodPatch {
			f.put("pol-1", map[string]any{"content": fields["content"]})
			return http.StatusServiceUnavailable, ""
		}
		return 0, ""
	}

	out := mustAHQSync(t, dir, "--direction", "outbound")

	assert.Contains(t, out, "Pushed: 1")
	assert.Len(t, f.takeWrites(), 1)
}

func TestAHQReview_SameFieldEditedAfterTheWriteIsNotMarkedSeen(t *testing.T) {
	f, dir := reviewWorkspace(t, nil)
	editLocal(t, dir, "pol-1", map[string]any{"content": "local"})
	patched := false
	f.intercept = func(method, _, id string, _ map[string]any) (int, string) {
		switch {
		case method == http.MethodPatch:
			patched = true
		case method == http.MethodGet && id == "pol-1" && patched:
			patched = false
			f.put("pol-1", map[string]any{"content": "remote"})
		}
		return 0, ""
	}
	mustAHQSync(t, dir, "--direction", "outbound")

	out := mustAHQSync(t, dir)

	assert.Contains(t, out, "manual 1")
	assert.Equal(t, "local", localContent(t, dir))
	assert.Equal(t, "remote", f.get("pol-1", "content"))
}

// localWorkspace has one unpublished local policy.
func localWorkspace(t *testing.T) (*fakeAHQ, string) {
	t.Helper()
	f := newFakeAHQ(t)
	dir := ahqWorkspace(t, f, "", "")
	out, code := grc(t, dir, "policy", "add", "--name", "Local")
	require.Equal(t, 0, code, out)
	return f, dir
}

func linkedID(t *testing.T, dir string) any {
	t.Helper()
	_, policy := entity(t, dir, "policies")
	ids, _ := policy["external_ids"].(map[string]any)
	return ids["accountablehq"]
}

func TestAHQReview_CreateWithALostAnswerIsReportedThenLinkedByTheOperator(t *testing.T) {
	f, dir := localWorkspace(t)
	f.intercept = func(method, _, _ string, fields map[string]any) (int, string) {
		if method == http.MethodPost {
			delete(fields, "id")
			f.put("accepted", fields)
			return http.StatusBadGateway, ""
		}
		return 0, ""
	}
	_, _, code := ahqSync(t, dir)
	require.NotEqual(t, 0, code)
	f.intercept = nil

	stdout, stderr, code := ahqSync(t, dir)

	assert.NotEqual(t, 0, code)
	assert.Contains(t, stdout+stderr, "candidates: accepted")
	assert.Nil(t, linkedID(t, dir), "a matching record is not proof")

	mustAHQSync(t, dir, "--link", "POL-0001=accepted")
	assert.Equal(t, "accepted", linkedID(t, dir))
	assert.Len(t, writesOf(f.takeWrites(), http.MethodPost), 1)
	assert.Len(t, policyFiles(t, dir), 1)
}

func TestAHQReview_ASuccessWithoutAnIDIsNotACreate(t *testing.T) {
	f, dir := localWorkspace(t)
	f.intercept = func(method, _, _ string, _ map[string]any) (int, string) {
		if method == http.MethodPost {
			f.put("accepted", map[string]any{"title": "Local", "content": "rewritten by the server"})
			return http.StatusCreated, `{"data":{}}`
		}
		return 0, ""
	}
	stdout, stderr, code := ahqSync(t, dir)
	require.NotEqual(t, 0, code, "a create without an ID is not a success")
	assert.Contains(t, stdout+stderr, "without a record ID")
	f.intercept = nil

	stdout, stderr, code = ahqSync(t, dir)

	assert.NotEqual(t, 0, code)
	assert.Contains(t, stdout+stderr, "candidates: accepted")
	assert.Len(t, writesOf(f.takeWrites(), http.MethodPost), 1)
	assert.Len(t, policyFiles(t, dir), 1)

	// The operator may ask for it to be sent again.
	mustAHQSync(t, dir, "--retry-create", "POL-0001")
	assert.Len(t, writesOf(f.takeWrites(), http.MethodPost), 1)
	_, policy := localPolicy(t, dir, "created-1")
	assert.Equal(t, "POL-0001", policy["reference_id"])
}

func TestAHQReview_RemoteIDIsSavedBeforeAnythingElseIsAsked(t *testing.T) {
	f, dir := localWorkspace(t)
	saved := false
	f.intercept = func(method, _, id string, _ map[string]any) (int, string) {
		if method == http.MethodGet && id == "created-1" {
			saved = linkedID(t, dir) == "created-1"
		}
		return 0, ""
	}

	mustAHQSync(t, dir)

	assert.True(t, saved, "the ID was not on the local record when the new record was read")
}

// A run that stops after the ID is saved leaves the sent values as the common
// copy, so a later local edit is told from a remote one by content.
func TestAHQReview_EditAfterAnUnreadCreateIsKept(t *testing.T) {
	f, dir := localWorkspace(t)
	f.intercept = func(method, _, id string, _ map[string]any) (int, string) {
		if method == http.MethodGet && id == "created-1" {
			return http.StatusForbidden, ""
		}
		return 0, ""
	}
	_, _, code := ahqSync(t, dir)
	require.NotEqual(t, 0, code)
	f.intercept = nil
	handEdit(t, dir, "policies", "content", "written after the create")

	mustAHQSync(t, dir)

	_, policy := entity(t, dir, "policies")
	assert.Equal(t, "written after the create", policy["content"])
}

func TestAHQReview_TwoLocalRecordsOnOneRemoteAreReportedAndNotWritten(t *testing.T) {
	f, dir := reviewWorkspace(t, nil)
	path, policy := localPolicy(t, dir, "pol-1")
	policy["content"] = "first"
	writeEntity(t, path, policy)
	policy["id"], policy["reference_id"], policy["content"] = "second", "POL-9999", "second"
	writeEntity(t, filepath.Join(filepath.Dir(path), "POL-9999_second.json"), policy)

	stdout, stderr, code := ahqSync(t, dir, "--direction", "outbound")

	assert.NotEqual(t, 0, code)
	assert.Contains(t, stdout+stderr, "are all linked to accountablehq record pol-1")
	assert.Empty(t, f.takeWrites())
}

func writeEntity(t *testing.T, path string, entity map[string]any) {
	t.Helper()
	data, err := json.Marshal(entity)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0o600))
}

func TestAHQReview_FailedImportIsTriedAgain(t *testing.T) {
	f := newFakeAHQ(t)
	f.put("pol-1", map[string]any{"title": "One"})
	f.put("pol-2", map[string]any{"title": "Two"})
	dir := ahqWorkspace(t, f, "", "")
	f.intercept = func(_, _, id string, _ map[string]any) (int, string) {
		if id == "pol-2" {
			return http.StatusForbidden, ""
		}
		return 0, ""
	}
	_, _, code := ahqSync(t, dir)
	require.NotEqual(t, 0, code)
	require.Len(t, policyFiles(t, dir), 1)
	f.intercept = nil

	mustAHQSync(t, dir)

	assert.Len(t, policyFiles(t, dir), 2)
}

func TestAHQReview_NewestWinsUsesTheVersionsCompared(t *testing.T) {
	f, dir := reviewWorkspace(t, nil)
	now := time.Now().UTC()
	editLocalAt(t, dir, now.Add(time.Minute), "local")
	f.put("pol-1", map[string]any{"content": "listed", "updated_at": now.Add(30 * time.Second).Format(time.RFC3339)})
	// The record moves on between the listing and the read of it.
	f.intercept = func(method, _, id string, _ map[string]any) (int, string) {
		if method == http.MethodGet && id == "pol-1" {
			f.put("pol-1", map[string]any{"content": "newest",
				"updated_at": now.Add(2 * time.Minute).Format(time.RFC3339)})
		}
		return 0, ""
	}

	mustAHQSync(t, dir, "--conflict-policy", "newest_wins")

	assert.Empty(t, f.takeWrites())
	assert.Equal(t, "newest", localContent(t, dir))
}

func TestAHQReview_NewestWinsLeavesEqualTimesToTheOperator(t *testing.T) {
	f, dir := reviewWorkspace(t, nil)
	same := time.Now().UTC().Add(time.Minute)
	editLocalAt(t, dir, same, "local")
	f.put("pol-1", map[string]any{"content": "remote", "updated_at": same.Format(time.RFC3339)})

	out := mustAHQSync(t, dir, "--conflict-policy", "newest_wins")

	assert.Contains(t, out, "manual 1")
	assert.Contains(t, out, "newest_wins cannot tell")
	assert.Empty(t, f.takeWrites())
}

func TestAHQReview_FullUpdateKeepsFieldsGrctoolDoesNotKnow(t *testing.T) {
	f, dir := reviewWorkspace(t, map[string]any{"owner": "ciso", "review_date": "2027-01-01",
		"approval_status": "approved", "custom": "keep"})
	f.replace = true
	f.refuse = map[string]int{"PATCH pol-1": http.StatusMethodNotAllowed}
	editLocal(t, dir, "pol-1", map[string]any{"owner": ""})

	mustAHQSync(t, dir, "--direction", "outbound")

	assert.Equal(t, "", f.get("pol-1", "owner"))
	assert.Equal(t, "keep", f.get("pol-1", "custom"))
	assert.Equal(t, "2027-01-01", f.get("pol-1", "review_date"))
	assert.Equal(t, "approved", f.get("pol-1", "approval_status"))
}

func TestAHQReview_ResponseBodiesStayOutOfErrorsLogsAndState(t *testing.T) {
	const marker = "PRIVATE-DOCUMENT-TEXT"
	f := newFakeAHQ(t)
	f.put("pol-1", map[string]any{"title": "Access", "content": "original"})
	dir := ahqWorkspace(t, f, "", `schedules:
  schedules:
    - {name: daily, cron: "0 2 * * *", provider: accountablehq, enabled: true}
`)
	seen := func(out string) {
		t.Helper()
		assert.NotContains(t, out, marker)
		require.NoError(t, filepath.Walk(filepath.Join(dir, "data"), func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() {
				return err
			}
			data, err := os.ReadFile(path)
			assert.NotContains(t, string(data), marker, path)
			return err
		}))
	}

	// A failed read, through a scheduled run.
	f.intercept = func(_, _, id string, _ map[string]any) (int, string) {
		if id != "" {
			return http.StatusForbidden, marker
		}
		return 0, ""
	}
	out, code := grc(t, dir, "schedule", "run", "daily", "--force")
	require.NotEqual(t, 0, code)
	assert.Contains(t, out, "403")
	seen(out)

	// A refused write.
	f.intercept = nil
	mustAHQSync(t, dir)
	editLocal(t, dir, "pol-1", map[string]any{"name": "Access v2"})
	f.intercept = func(method, _, _ string, _ map[string]any) (int, string) {
		if method == http.MethodPatch {
			return http.StatusUnprocessableEntity, marker
		}
		return 0, ""
	}
	stdout, stderr, code := ahqSync(t, dir, "--direction", "outbound")
	require.NotEqual(t, 0, code)
	assert.Contains(t, stdout+stderr, "PATCH /api/v1/policies/pol-1 answered HTTP 422")
	seen(stdout + stderr)
}

func TestAHQReview_ScheduleKindDependsOnlyOnItsConfiguration(t *testing.T) {
	f := newFakeAHQ(t)
	f.put("pol-1", map[string]any{"title": "Access"})
	dir := ahqWorkspace(t, f, "", `schedules:
  schedules:
    - {name: mixed, trigger: manual, provider: accountablehq, enabled: true}
  task_mappings:
    - {schedules: [mixed], tag: collect, tools: [docs-reader]}
`)

	// No task carries the tag yet; the schedule still collects evidence.
	out, _ := grc(t, dir, "schedule", "run", "mixed")
	assert.NotContains(t, out, "Provider sync")
	assert.Contains(t, out, "has task mappings: it collects evidence and does not sync")
	assert.Empty(t, policyFiles(t, dir))

	out, _ = grc(t, dir, "config", "validate")
	assert.Contains(t, out, "has task mappings: it collects evidence and does not sync")
}

func TestAHQReview_ExplicitlyClearedValuesAreImported(t *testing.T) {
	f, dir := reviewWorkspace(t, map[string]any{"owner": "ciso", "approval_status": "approved"})

	// Left out of the answer: not reported, so the local value stays.
	f.mu.Lock()
	delete(f.policies["pol-1"], "owner")
	f.mu.Unlock()
	f.put("pol-1", map[string]any{"content": "v2"})
	mustAHQSync(t, dir)
	_, policy := localPolicy(t, dir, "pol-1")
	assert.Equal(t, "ciso", policy["owner"])

	// Sent empty: cleared.
	f.put("pol-1", map[string]any{"owner": "", "approval_status": ""})
	mustAHQSync(t, dir)
	_, policy = localPolicy(t, dir, "pol-1")
	assert.Empty(t, policy["owner"])
	assert.Empty(t, policy["approval_status"])
}

func TestAHQReview_ContentAndVersionComeFromOneRead(t *testing.T) {
	f, dir := reviewWorkspace(t, nil)
	f.put("pol-1", map[string]any{"content": "version 2"})
	reads := 0
	f.intercept = func(method, _, id string, _ map[string]any) (int, string) {
		if method == http.MethodGet && id == "pol-1" {
			if reads++; reads == 2 {
				f.put("pol-1", map[string]any{"content": "version 3"})
			}
		}
		return 0, ""
	}

	mustAHQSync(t, dir)

	version := map[any]string{"version 2": "2", "version 3": "3"}[localContent(t, dir)]
	assert.Equal(t, version, syncMeta(t, dir, "pol-1", "remote_version"))
}

func TestAHQReview_AWriteThatCannotBeReadBackFails(t *testing.T) {
	f, dir := reviewWorkspace(t, nil)
	editLocal(t, dir, "pol-1", map[string]any{"content": "local"})
	patched := false
	f.intercept = func(method, _, id string, _ map[string]any) (int, string) {
		if method == http.MethodPatch {
			patched = true
		} else if id == "pol-1" && patched {
			return http.StatusForbidden, ""
		}
		return 0, ""
	}

	stdout, stderr, code := ahqSync(t, dir, "--direction", "outbound")

	assert.NotEqual(t, 0, code)
	assert.Contains(t, stdout+stderr, "could not be read back")
	f.intercept = nil
	assert.Contains(t, mustAHQSync(t, dir), "Conflicts: 0")
}

func TestAHQReview_FailureToRecordTheSyncTimeFails(t *testing.T) {
	f, dir := reviewWorkspace(t, nil)
	stamp := filepath.Join(dir, "data", "docs", "sync_times", "provider_accountablehq.json")
	f.intercept = func(_, collection, id string, _ map[string]any) (int, string) {
		if info, err := os.Stat(stamp); err == nil && !info.IsDir() && collection == "policies" && id == "" {
			require.NoError(t, os.Remove(stamp))
			require.NoError(t, os.Mkdir(stamp, 0o755))
		}
		return 0, ""
	}

	stdout, stderr, code := ahqSync(t, dir)

	assert.NotEqual(t, 0, code)
	assert.Contains(t, stdout+stderr, "failed to record sync time")
}

func TestAHQReview_DryRunRejectsBadPoliciesAndListsWhatWouldBeSent(t *testing.T) {
	f, dir := reviewWorkspace(t, nil)
	editLocal(t, dir, "pol-1", map[string]any{"content": "local"})

	out := mustAHQSync(t, dir, "--dry-run", "--direction", "outbound")
	assert.Contains(t, out, "Would send policy POL-0001: content")
	assert.Empty(t, f.takeWrites())
	mustAHQSync(t, dir, "--direction", "outbound")
	assert.Len(t, f.takeWrites(), 1, "the dry run recorded the edit as sent")

	config := filepath.Join(dir, ".grctool.yaml")
	data, err := os.ReadFile(config)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(config,
		append(data, "sync:\n  policy_conflict_policies: {pol-1: bad_policy}\n"...), 0o600))
	stdout, stderr, code := ahqSync(t, dir, "--dry-run")
	assert.NotEqual(t, 0, code)
	assert.Contains(t, stdout+stderr, `invalid conflict policy "bad_policy"`)
}

func TestAHQReview_PlainSyncCountsUnsentLocalEdits(t *testing.T) {
	f, dir := reviewWorkspace(t, nil)
	editLocal(t, dir, "pol-1", map[string]any{"content": "local"})

	out := mustAHQSync(t, dir)

	assert.Contains(t, out, "1 linked record(s) have local edits that were not sent; --direction outbound sends them")
	assert.Empty(t, f.takeWrites())
}
