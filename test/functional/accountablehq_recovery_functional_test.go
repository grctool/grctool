// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

// Tests for the ways around FEAT-001's rules: redirects, wrong answers,
// invented agreement, held creates and recovery messages.

package functional

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/grctool/grctool/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// redirecting passes requests to the fake, except that the first write of a
// method is answered with a redirect back to the same URL.
func redirecting(t *testing.T, f *fakeAHQ, dir, method string, status int) *atomic.Int32 {
	t.Helper()
	var seen atomic.Int32
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == method && seen.Add(1) == 1 {
			w.Header().Set("Location", r.URL.RequestURI())
			w.WriteHeader(status)
			return
		}
		f.serve(w, r)
	}))
	t.Cleanup(front.Close)
	config := dir + "/.grctool.yaml"
	data, err := os.ReadFile(config)
	require.NoError(t, err)
	require.Contains(t, string(data), f.URL)
	require.NoError(t, os.WriteFile(config, []byte(strings.ReplaceAll(string(data), f.URL, front.URL)), 0o600))
	return &seen
}

func TestAHQRecovery_ARedirectedWriteIsNotSentAgain(t *testing.T) {
	for name, status := range map[string]int{"307": http.StatusTemporaryRedirect, "308": http.StatusPermanentRedirect, "303": http.StatusSeeOther} {
		t.Run("create "+name, func(t *testing.T) {
			f, dir := localWorkspace(t)
			sent := redirecting(t, f, dir, http.MethodPost, status)

			assert.Contains(t, ahqFails(t, dir), "--retry-create")
			assert.Equal(t, int32(1), sent.Load())
			assert.Nil(t, linkedID(t, dir))
		})
		t.Run("update "+name, func(t *testing.T) {
			f, dir := reviewWorkspace(t, nil)
			editLocal(t, dir, "pol-1", map[string]any{"content": "local"})
			sent := redirecting(t, f, dir, http.MethodPatch, status)

			ahqFails(t, dir, "--direction", "outbound")
			assert.Equal(t, int32(1), sent.Load())
			assert.Empty(t, f.takeWrites())
		})
	}
}

func TestAHQRecovery_AnAnswerForAnotherRecordIsNotApplied(t *testing.T) {
	t.Run("detail", func(t *testing.T) {
		f, dir := reviewWorkspace(t, nil)
		f.put("pol-1", map[string]any{"content": "newer"})
		f.intercept = func(method, _, id string, _ map[string]any) (int, string) {
			if method == http.MethodGet && id == "pol-1" {
				return http.StatusOK, `{"data":{"id":"pol-2","title":"Other","content":"someone else's"}}`
			}
			return 0, ""
		}

		assert.Contains(t, ahqFails(t, dir), "pol-2 when pol-1 was asked for")
		assert.Equal(t, "original", localContent(t, dir))
	})
	t.Run("write", func(t *testing.T) {
		f, dir := reviewWorkspace(t, nil)
		editLocal(t, dir, "pol-1", map[string]any{"content": "local"})
		f.intercept = func(method, _, _ string, _ map[string]any) (int, string) {
			if method == http.MethodPatch {
				return http.StatusOK, `{"data":{"id":"pol-2"}}`
			}
			return 0, ""
		}

		assert.Contains(t, ahqFails(t, dir, "--direction", "outbound"), "pol-2 when pol-1 was asked for")
	})
}

// A linked record with no local owner: the owner is taken into the file, not
// merely remembered, so that nothing clears it later.
func TestAHQRecovery_ARemoteOwnerIsNeverClearedByALink(t *testing.T) {
	f, dir := localWorkspace(t)
	f.put("p1", map[string]any{"title": "Local", "content": "", "status": "draft", "owner": "theirs"})

	mustAHQSync(t, dir, "--link", "POL-0001=p1", "--direction", "inbound")
	assert.Equal(t, "theirs", policyByRef(t, dir, "POL-0001")["owner"])
	mustAHQSync(t, dir, "--direction", "outbound")

	assert.Equal(t, "theirs", f.get("p1", "owner"))
	assert.Empty(t, f.takeWrites())
}

func TestAHQRecovery_AClearedOwnerAgainstAChangedOneIsAConflict(t *testing.T) {
	f, dir := reviewWorkspace(t, map[string]any{"owner": "first"})
	require.NoError(t, os.RemoveAll(dir+"/data/.sync"))
	editLocal(t, dir, "pol-1", map[string]any{"owner": ""})
	f.put("pol-1", map[string]any{"owner": "second"})

	for range 2 {
		out := mustAHQSync(t, dir, "--direction", "outbound")
		assert.Contains(t, out, "manual 1")
	}
	assert.Equal(t, "second", f.get("pol-1", "owner"))
	assert.Empty(t, f.takeWrites())
}

// A create leaves empty values out, so there is nothing it could fail to store.
func TestAHQRecovery_ACreateSendsNoEmptyValue(t *testing.T) {
	f, dir := localWorkspace(t)

	mustAHQSync(t, dir)

	posts := writesOf(f.takeWrites(), http.MethodPost)
	require.Len(t, posts, 1)
	_, body, _ := strings.Cut(posts[0], "{")
	var sent map[string]any
	require.NoError(t, json.Unmarshal([]byte("{"+body), &sent))
	for name, value := range sent {
		assert.NotEqual(t, "", value, name)
	}
}

func TestAHQRecovery_NothingIsCreatedWhileTheListingIsIncomplete(t *testing.T) {
	f, dir := localWorkspace(t)
	f.put("shown", map[string]any{"title": "Shown", "content": "x"})
	f.noPaging = true // the same page whatever is asked, and no total

	out := mustAHQSync(t, dir)

	assert.Contains(t, out, "no policy is created")
	assert.Contains(t, out, "waiting: POL-0001")
	assert.Contains(t, out, "Look in accountablehq itself")
	assert.Contains(t, out, "--retry-create REF")
	assert.Empty(t, writesOf(f.takeWrites(), http.MethodPost))

	// The way out the note names: one create, for the named record only.
	added, code := grc(t, dir, "policy", "add", "--name", "Second")
	require.Equal(t, 0, code, added)
	out = mustAHQSync(t, dir, "--retry-create", "POL-0001")
	assert.Len(t, writesOf(f.takeWrites(), http.MethodPost), 1)
	assert.Contains(t, out, "waiting: POL-0003")

	out = mustAHQSync(t, dir)
	assert.Empty(t, writesOf(f.takeWrites(), http.MethodPost))
	assert.NotContains(t, out, "POL-0001")
}

func TestAHQRecovery_AnExplicitNullClearsTheApprovalDate(t *testing.T) {
	f, dir := reviewWorkspace(t, map[string]any{"approval_status": "approved", "approved_at": "2026-02-01T00:00:00Z"})
	_, policy := localPolicy(t, dir, "pol-1")
	require.NotEmpty(t, policy["last_approved_date"])
	f.put("pol-1", map[string]any{"approved_at": nil})

	mustAHQSync(t, dir)

	_, policy = localPolicy(t, dir, "pol-1")
	assert.Empty(t, policy["last_approved_date"])
	assert.Equal(t, "approved", policy["approval_status"])
}

func TestAHQRecovery_ARefusedWriteStillTakesOverWhatItRead(t *testing.T) {
	f, dir := reviewWorkspace(t, map[string]any{"approval_status": "draft"})
	editLocal(t, dir, "pol-1", map[string]any{"content": "local"})
	f.intercept = func(method, _, _ string, _ map[string]any) (int, string) {
		if method == http.MethodPatch {
			f.put("pol-1", map[string]any{"approval_status": "approved"})
			return http.StatusForbidden, ""
		}
		return 0, ""
	}

	ahqFails(t, dir, "--direction", "outbound")

	_, policy := localPolicy(t, dir, "pol-1")
	assert.Equal(t, "approved", policy["approval_status"])
}

func TestAHQRecovery_APartlyStoredUpdateNamesBothParts(t *testing.T) {
	f, dir := reviewWorkspace(t, nil)
	editLocal(t, dir, "pol-1", map[string]any{"status": "retired", "owner": "ciso"})
	f.intercept = func(method, _, _ string, _ map[string]any) (int, string) {
		if method == http.MethodPatch {
			f.put("pol-1", map[string]any{"status": "retired"})
			return http.StatusOK, ""
		}
		return 0, ""
	}

	out := ahqFails(t, dir, "--direction", "outbound")

	assert.Contains(t, out, "without owner; stored: status")
	assert.NotContains(t, out, "copy is unchanged")
}

func TestAHQRecovery_RepeatingARecoveryMakesNoSecondRecord(t *testing.T) {
	f, dir := reviewWorkspace(t, nil)
	f.mu.Lock()
	delete(f.policies, "pol-1")
	f.mu.Unlock()
	mustAHQSync(t, dir, "--unlink", "POL-0001")
	assert.Contains(t, mustAHQSync(t, dir, "--unlink", "POL-0001"), "already unlinked")

	for range 2 {
		mustAHQSync(t, dir, "--unlink", "POL-0001", "--retry-create", "POL-0001")
	}
	out := mustAHQSync(t, dir, "--retry-create", "POL-0001")

	assert.Contains(t, out, "already linked")
	assert.NotContains(t, out, "--unlink")
	assert.Len(t, writesOf(f.takeWrites(), http.MethodPost), 1)
}

func TestAHQRecovery_TwoNamesForOneRecordChangeNothing(t *testing.T) {
	f, dir := localWorkspace(t)
	f.put("p1", map[string]any{"title": "One", "content": "x"})
	f.put("p2", map[string]any{"title": "Two", "content": "x"})
	_, policy := entity(t, dir, "policies")

	out := ahqFails(t, dir, "--link", "POL-0001=p1", "--link", policy["id"].(string)+"=p2")

	assert.Contains(t, out, "twice")
	assert.Nil(t, linkedID(t, dir))
}

func TestAHQRecovery_WhatWasSavedBeforeAFailureIsReported(t *testing.T) {
	f, dir := reviewWorkspace(t, nil)
	out, code := grc(t, dir, "policy", "add", "--name", "Other")
	require.Equal(t, 0, code, out)
	f.put("p2", map[string]any{"title": "Two", "content": "x"})
	var other string
	for _, path := range policyFiles(t, dir) {
		if strings.Contains(path, "POL-0002") {
			other = path
		}
	}
	f.intercept = func(method, _, id string, _ map[string]any) (int, string) {
		if method == http.MethodGet && id == "p2" {
			// The file to be linked goes away after it was checked.
			_ = os.Remove(other)
		}
		return 0, ""
	}

	out = ahqFails(t, dir, "--unlink", "POL-0001", "--link", "POL-0002=p2")

	assert.Contains(t, out, "already done and saved: policy POL-0001 unlinked")
}

// Do exactly what the damaged-state message says, with two lost creates.
func TestAHQRecovery_FollowingTheDamagedStateMessageSendsNothingTwice(t *testing.T) {
	f, dir := localWorkspace(t)
	out, code := grc(t, dir, "policy", "add", "--name", "Second")
	require.Equal(t, 0, code, out)
	f.intercept = func(method, _, _ string, body map[string]any) (int, string) {
		if method != http.MethodPost {
			return 0, ""
		}
		f.put(strings.ToLower(body["title"].(string)), body)
		return http.StatusBadGateway, ""
	}
	ahqFails(t, dir)
	f.intercept = nil
	f.takeWrites()
	require.NoError(t, os.WriteFile(statePath(dir), []byte(`{"entities":`), 0o600))

	message := ahqFails(t, dir)
	for _, step := range []string{"move the file aside", "--direction inbound --link REFERENCE=REMOTE_ID", "only then run a normal sync"} {
		require.Contains(t, message, step)
	}
	require.NoError(t, os.Rename(statePath(dir), statePath(dir)+".damaged"))
	mustAHQSync(t, dir, "--direction", "inbound", "--link", "POL-0001=local")
	mustAHQSync(t, dir, "--direction", "inbound", "--link", "POL-0002=second")
	after := mustAHQSync(t, dir)

	// The imported copy is not offered for publishing as a second record.
	assert.NotContains(t, after, "--retry-create")

	assert.Empty(t, writesOf(f.takeWrites(), http.MethodPost))
	assert.Equal(t, "local", linkOf(policyByRef(t, dir, "POL-0001")))
	assert.Equal(t, "second", linkOf(policyByRef(t, dir, "POL-0002")))
}

// A write answered without saying which record is not taken at its word, and
// what of it did arrive is named.
func TestAHQRecovery_AnUnclearAnswerNamesWhatWasStored(t *testing.T) {
	f, dir := reviewWorkspace(t, nil)
	editLocal(t, dir, "pol-1", map[string]any{"status": "retired", "content": "local"})
	f.intercept = func(method, _, _ string, _ map[string]any) (int, string) {
		if method == http.MethodPatch {
			f.put("pol-1", map[string]any{"status": "retired"})
			return http.StatusOK, `{}`
		}
		return 0, ""
	}

	out := ahqFails(t, dir, "--direction", "outbound")

	assert.Contains(t, out, "stored: status; not confirmed: content")
	assert.NotContains(t, out, "Nothing was overwritten")
	assert.NotContains(t, out, "changed after it was compared")
}

// Google's client follows redirects by itself; a write must not be one of them.
func TestDriveRecovery_ARedirectedCreateIsNotSentAgain(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	writeDrivePolicy(t, dir, domain.Policy{ID: "local-1", ReferenceID: "POL-0001", Name: "Policy", Content: "body"})
	var posts atomic.Int32
	f.mu.Lock()
	f.intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodPost || r.URL.Path != "/upload/drive/v3/files" || posts.Add(1) > 1 {
			return false
		}
		w.Header().Set("Location", r.URL.RequestURI())
		w.WriteHeader(http.StatusTemporaryRedirect)
		return true
	}
	f.mu.Unlock()

	out, err := RunFunctional(t, dir, "sync", "provider", "gdrive")

	require.Error(t, err, out)
	assert.Contains(t, out, "server may have created it")
	assert.Equal(t, int32(1), posts.Load())
}
