// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

// Tests for the engine's rules in FEAT-001: what it may not infer.

package functional

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func ahqFails(t *testing.T, dir string, args ...string) string {
	t.Helper()
	stdout, stderr, code := ahqSync(t, dir, args...)
	require.NotEqual(t, 0, code, stdout+stderr)
	require.NotContains(t, stdout+stderr, "panic:")
	return stdout + stderr
}

func statePath(dir string) string {
	return filepath.Join(dir, "data", ".sync", "state", "accountablehq.json")
}

func policyByRef(t *testing.T, dir, ref string) map[string]any {
	t.Helper()
	for _, path := range policyFiles(t, dir) {
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		var policy map[string]any
		require.NoError(t, json.Unmarshal(data, &policy))
		if policy["reference_id"] == ref {
			return policy
		}
	}
	t.Fatalf("no policy %s", ref)
	return nil
}

func linkOf(policy map[string]any) any {
	ids, _ := policy["external_ids"].(map[string]any)
	return ids["accountablehq"]
}

// loseCreate publishes the local policy and loses the answer. stored is what
// the server made of it, nil for nothing.
func loseCreate(t *testing.T, f *fakeAHQ, dir string, stored map[string]any, args ...string) {
	t.Helper()
	f.intercept = func(method, _, _ string, _ map[string]any) (int, string) {
		if method != http.MethodPost {
			return 0, ""
		}
		if stored != nil {
			f.put("accepted", stored)
		}
		return http.StatusBadGateway, ""
	}
	ahqFails(t, dir, args...)
	f.intercept = nil
	f.takeWrites()
}

// Finding 1.
func TestAHQRules_AMatchingRecordIsNotProofOfALostCreate(t *testing.T) {
	f, dir := localWorkspace(t)
	f.put("older", map[string]any{"title": "Local", "content": "", "status": "draft"})
	loseCreate(t, f, dir, nil, "--direction", "outbound")

	out := ahqFails(t, dir)
	assert.Contains(t, out, "candidates: older")
	handEdit(t, dir, "policies", "content", "an unrelated local edit")
	ahqFails(t, dir, "--direction", "outbound")

	assert.Empty(t, f.takeWrites())
	assert.Nil(t, linkedID(t, dir))
}

// Finding 2.
func TestAHQRules_ACreateIsAllowedOnlyWhereOneCanBeSent(t *testing.T) {
	f, dir := localWorkspace(t)
	loseCreate(t, f, dir, map[string]any{"title": "Local", "content": "normalized"})

	out := ahqFails(t, dir, "--direction", "inbound", "--retry-create", "POL-0001")
	assert.Contains(t, out, "sends nothing")
	ahqFails(t, dir)
	assert.Empty(t, writesOf(f.takeWrites(), http.MethodPost))

	// Looking does not use it up either.
	assert.Contains(t, mustAHQSync(t, dir, "--dry-run", "--retry-create", "POL-0001"), "Would create policy POL-0001")
	ahqFails(t, dir)
	assert.Empty(t, f.takeWrites())
}

// Finding 3.
func TestAHQRules_AgreementRepairsAFailedStateSave(t *testing.T) {
	f, dir := reviewWorkspace(t, nil)
	lock := statePath(dir) + ".lock"
	require.NoError(t, os.RemoveAll(lock))
	require.NoError(t, os.Mkdir(lock, 0o755))
	f.put("pol-1", map[string]any{"content": "second"})
	ahqFails(t, dir)
	require.NoError(t, os.Remove(lock))
	mustAHQSync(t, dir)

	// Local moves on while the remote copy goes back to where it began.
	editLocal(t, dir, "pol-1", map[string]any{"content": "third"})
	f.put("pol-1", map[string]any{"content": "original"})
	out := mustAHQSync(t, dir, "--direction", "outbound")

	assert.Contains(t, out, "manual 1")
	assert.Empty(t, f.takeWrites())
}

// Finding 4.
func TestAHQRules_WithoutACommonCopyTheListProvesNothing(t *testing.T) {
	f, dir := reviewWorkspace(t, nil)
	require.NoError(t, os.RemoveAll(filepath.Join(dir, "data", ".sync")))
	editLocal(t, dir, "pol-1", map[string]any{"content": "local"})
	f.mu.Lock()
	old, err := json.Marshal(map[string]any{"data": []any{f.policies["pol-1"]}})
	f.mu.Unlock()
	require.NoError(t, err)
	f.put("pol-1", map[string]any{"content": "remote"})
	f.intercept = func(method, collection, id string, _ map[string]any) (int, string) {
		if method == http.MethodGet && collection == "policies" && id == "" {
			return http.StatusOK, string(old) // the listing lags
		}
		return 0, ""
	}

	out := mustAHQSync(t, dir, "--direction", "outbound")

	assert.Contains(t, out, "manual 1")
	assert.Empty(t, f.takeWrites())
}

// Finding 5.
func TestAHQRules_AFieldTheAnswerLeavesOutIsNotStored(t *testing.T) {
	f, dir := reviewWorkspace(t, nil)
	editLocal(t, dir, "pol-1", map[string]any{"owner": "ciso"})
	f.refuse = map[string]int{"PATCH pol-1": http.StatusForbidden}

	for range 2 {
		out := ahqFails(t, dir, "--direction", "outbound")
		assert.Contains(t, out, "answered HTTP 403")
		assert.NotContains(t, out, "the record holds it")
		assert.Len(t, f.takeWrites(), 1, "the edit is still to be sent")
	}

	// Accepted, but still not in the answer: not confirmed either.
	f.refuse = nil
	f.intercept = func(method, _, _ string, _ map[string]any) (int, string) {
		if method == http.MethodPatch {
			return http.StatusOK, `{"data":{"id":"pol-1"}}`
		}
		return 0, ""
	}
	assert.Contains(t, ahqFails(t, dir, "--direction", "outbound"), "answered without owner")
}

// Finding 6.
func TestAHQRules_EveryFullUpdateIsBuiltFromAReadJustMade(t *testing.T) {
	for name, intervene := range map[string]bool{"changed before the first": false, "changed before the second": true} {
		t.Run(name, func(t *testing.T) {
			f, dir := reviewWorkspace(t, map[string]any{"custom": "first"})
			f.replace = true
			editLocal(t, dir, "pol-1", map[string]any{"content": "local"})
			reads, refused, puts := 0, false, 0
			f.intercept = func(method, _, id string, _ map[string]any) (int, string) {
				switch {
				case method == http.MethodPatch:
					refused = true
					return http.StatusMethodNotAllowed, ""
				case method == http.MethodPut:
					if puts++; puts == 1 && intervene {
						f.put("pol-1", map[string]any{"custom": "theirs"})
						return http.StatusServiceUnavailable, ""
					}
				case method == http.MethodGet && id == "pol-1" && refused && !intervene:
					// The second read after the refusal is the last before the write.
					if reads++; reads == 2 {
						f.put("pol-1", map[string]any{"custom": "theirs"})
					}
				}
				return 0, ""
			}

			out := mustAHQSync(t, dir, "--direction", "outbound")

			assert.Equal(t, "theirs", f.get("pol-1", "custom"))
			assert.Len(t, writesOf(f.takeWrites(), http.MethodPut), 1)
			if intervene {
				assert.Contains(t, out, "manual 1")
			}
		})
	}
}

// Finding 7.
func TestAHQRules_ADamagedStateFileStopsTheSyncAndSaysWhatRemovingItCosts(t *testing.T) {
	for _, damaged := range []string{`{"entities":{"policy/pol-1":null}}`, `{"entities":{"create/policy/x":null}}`, `{"entities":{`} {
		f, dir := reviewWorkspace(t, nil)
		require.NoError(t, os.WriteFile(statePath(dir), []byte(damaged), 0o600))

		stdout, stderr, code := ahqSync(t, dir)

		assert.Equal(t, 1, code, stdout+stderr)
		assert.Contains(t, stdout+stderr, "sent twice")
		assert.Contains(t, stdout+stderr, "--link")
		assert.NotContains(t, stdout+stderr, "panic:")
		assert.Empty(t, f.takeWrites())
	}
}

// Finding 8.
func TestAHQRules_TwoFilesWithOneNativeIDAreNotTouched(t *testing.T) {
	f, dir := reviewWorkspace(t, nil)
	// An interrupted rename: the new file is written, the old one still there.
	_, policy := localPolicy(t, dir, "pol-1")
	policy["name"], policy["content"] = "Renamed", "newer"
	writeEntity(t, filepath.Join(filepath.Dir(policyFiles(t, dir)[0]), "POL-0001_pol-1_zz.json"), policy)

	out := ahqFails(t, dir, "--direction", "outbound")

	assert.Contains(t, out, "2 files hold the ID pol-1")
	assert.Empty(t, f.takeWrites())
	assert.Len(t, policyFiles(t, dir), 2)
}

// Finding 9.
func TestAHQRules_AnImportNeverTakesALocalID(t *testing.T) {
	f, dir := localWorkspace(t)
	_, local := entity(t, dir, "policies")
	handEdit(t, dir, "policies", "content", "only here")
	f.put(local["id"].(string), map[string]any{"title": "Unrelated", "content": "remote"})

	mustAHQSync(t, dir, "--direction", "inbound")

	assert.Len(t, policyFiles(t, dir), 2)
	assert.Equal(t, "only here", policyByRef(t, dir, "POL-0001")["content"])
	assert.NotEqual(t, local["id"], policyByRef(t, dir, "POL-0002")["id"])
}

// Finding 10.
func TestAHQRules_ApprovalIsTakenOverWhereverItDiffers(t *testing.T) {
	t.Run("both made the same edit", func(t *testing.T) {
		f, dir := reviewWorkspace(t, map[string]any{"approval_status": "draft"})
		editLocal(t, dir, "pol-1", map[string]any{"content": "same"})
		f.put("pol-1", map[string]any{"content": "same", "approval_status": "approved"})

		mustAHQSync(t, dir)

		_, policy := localPolicy(t, dir, "pol-1")
		assert.Equal(t, "approved", policy["approval_status"])
	})
	t.Run("approved as the edit was pushed", func(t *testing.T) {
		f, dir := reviewWorkspace(t, map[string]any{"approval_status": "draft"})
		editLocal(t, dir, "pol-1", map[string]any{"content": "local"})
		f.intercept = func(method, _, _ string, _ map[string]any) (int, string) {
			if method == http.MethodPatch {
				f.put("pol-1", map[string]any{"content": "local", "approval_status": "approved"})
				return http.StatusOK, `{}`
			}
			return 0, ""
		}

		mustAHQSync(t, dir, "--direction", "outbound")

		_, policy := localPolicy(t, dir, "pol-1")
		assert.Equal(t, "approved", policy["approval_status"])
	})
}

// Finding 11.
func TestAHQRules_ACreateAnsweredWithAKnownIDLinksNothing(t *testing.T) {
	f, dir := reviewWorkspace(t, nil)
	out, code := grc(t, dir, "policy", "add", "--name", "Separate")
	require.Equal(t, 0, code, out)
	f.intercept = func(method, _, _ string, _ map[string]any) (int, string) {
		if method == http.MethodPost {
			return http.StatusOK, `{"data":{"id":"pol-1"}}`
		}
		return 0, ""
	}

	out = ahqFails(t, dir)

	assert.Contains(t, out, "already exists")
	assert.Nil(t, linkOf(policyByRef(t, dir, "POL-0002")))
	assert.NotContains(t, ahqFails(t, dir), "are all linked")
}

// An accepted create the server renamed has been imported as a second record.
func TestAHQRules_LinkingTakesOverFromTheImportedCopy(t *testing.T) {
	f, dir := localWorkspace(t)
	loseCreate(t, f, dir, map[string]any{"title": "Renamed by the server", "content": ""})

	out := ahqFails(t, dir)
	assert.Contains(t, out, "accepted (imported as POL-0002)")

	out = mustAHQSync(t, dir, "--link", "POL-0001=accepted")
	assert.Contains(t, out, "POL-0002 was imported from record accepted; it is kept, unlinked and not published")
	assert.Equal(t, "accepted", linkOf(policyByRef(t, dir, "POL-0001")))
	assert.Nil(t, linkOf(policyByRef(t, dir, "POL-0002")))
	mustAHQSync(t, dir)
	assert.Empty(t, writesOf(f.takeWrites(), http.MethodPost))
}

func TestAHQRules_LinkAndUnlinkWithoutEditingFiles(t *testing.T) {
	f, dir := reviewWorkspace(t, nil)
	out, code := grc(t, dir, "policy", "add", "--name", "Other")
	require.Equal(t, 0, code, out)

	// Another record holds it and was not imported from it in this state.
	require.NoError(t, os.RemoveAll(filepath.Join(dir, "data", ".sync")))
	out = ahqFails(t, dir, "--link", "POL-0002=pol-1")
	assert.Contains(t, out, "--unlink POL-0001")
	assert.Contains(t, ahqFails(t, dir, "--link", "POL-0002=missing"), "cannot link POL-0002")
	assert.Contains(t, mustAHQSync(t, dir, "--dry-run", "--retry-create", "POL-0001"), "already linked")
	assert.Empty(t, f.takeWrites())

	// Unlinked, a record is not published again by itself.
	mustAHQSync(t, dir, "--unlink", "POL-0001", "--link", "POL-0002=pol-1", "--conflict-policy", "manual")
	out = mustAHQSync(t, dir, "--direction", "outbound")
	assert.Contains(t, out, "is unlinked and not published")
	assert.Empty(t, writesOf(f.takeWrites(), http.MethodPost))
	assert.Equal(t, "pol-1", linkOf(policyByRef(t, dir, "POL-0002")))
	assert.Nil(t, linkOf(policyByRef(t, dir, "POL-0001")))
}

func TestAHQRules_ADeletedRecordIsPublishedAgainOnRequest(t *testing.T) {
	f, dir := reviewWorkspace(t, nil)
	f.mu.Lock()
	delete(f.policies, "pol-1")
	f.mu.Unlock()
	f.put("other", map[string]any{"title": "Other", "content": "x"})
	assert.Contains(t, ahqFails(t, dir), "--unlink <reference> --retry-create <reference>")

	mustAHQSync(t, dir, "--unlink", "POL-0001", "--retry-create", "POL-0001")

	assert.Len(t, writesOf(f.takeWrites(), http.MethodPost), 1)
	assert.Equal(t, "created-1", linkOf(policyByRef(t, dir, "POL-0001")))
}

func TestAHQRules_AnEvidenceScheduleWithAProviderLabelStaysEvidence(t *testing.T) {
	f := newFakeAHQ(t)
	f.put("pol-1", map[string]any{"title": "Access"})
	dir := ahqWorkspace(t, f, "", `schedules:
  schedules:
    - {name: labelled, trigger: manual, provider: accountablehq, scope: evidence, enabled: true}
    - {name: tugboat, trigger: manual, provider: tugboat, enabled: true}
`)

	out, code := grc(t, dir, "schedule", "run", "labelled")
	assert.Equal(t, 0, code, out)
	assert.Contains(t, out, "remove `scope: evidence`")
	assert.NotContains(t, out, "Provider sync")
	assert.Empty(t, policyFiles(t, dir))

	out, code = grc(t, dir, "schedule", "run", "tugboat")
	assert.Equal(t, 0, code, out)
	assert.NotContains(t, out, "Provider sync")
}

func TestAHQRules_AServerThatIgnoresPagingDeletesNothing(t *testing.T) {
	f, dir := reviewWorkspace(t, nil)
	f.put("pol-2", map[string]any{"title": "Two", "content": "x"})
	mustAHQSync(t, dir)
	// The same short page whatever is asked, and no total.
	f.intercept = func(method, collection, id string, _ map[string]any) (int, string) {
		if method == http.MethodGet && collection == "policies" && id == "" {
			return http.StatusOK, `[{"id":"pol-2","title":"Two","content":"x"}]`
		}
		return 0, ""
	}

	out := mustAHQSync(t, dir)

	assert.Contains(t, out, "the policy listing may be incomplete: accountablehq ignores paging and gives no total")
	assert.False(t, strings.Contains(out, "deleted in"), out)
}

// A schedule must raise the alert, not only print a note.
func TestAHQRules_AMissingLinkedRecordFailsAScheduledRun(t *testing.T) {
	for name, keep := range map[string]bool{"one record": true, "empty listing": false} {
		t.Run(name, func(t *testing.T) {
			f := newFakeAHQ(t)
			f.put("pol-1", map[string]any{"title": "Access", "content": "x"})
			dir := ahqWorkspace(t, f, "", `schedules:
  schedules:
    - {name: daily, trigger: manual, provider: accountablehq, enabled: true}
`)
			mustAHQSync(t, dir)
			f.mu.Lock()
			delete(f.policies, "pol-1")
			f.mu.Unlock()
			if keep {
				f.put("other", map[string]any{"title": "Other", "content": "y"})
			}

			out, code := grc(t, dir, "schedule", "run", "daily", "--force")

			assert.NotEqual(t, 0, code, out)
			assert.Contains(t, out, "ALERT: provider sync failed")
		})
	}
}
