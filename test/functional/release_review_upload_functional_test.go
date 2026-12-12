// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/grctool/grctool/internal/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// B3: a late upload is not dated today.
func TestReviewB3_UploadCarriesADateInItsWindow(t *testing.T) {
	setup := func(t *testing.T, meta string) (*downloadFixture, string, *[]string) {
		f, dir, window := submissionFixture(t, map[string]string{"a.csv": "alice,admin\n"})
		if meta != "" {
			writeWorkspaceFile(t, window, ".generation/metadata.yaml", meta)
		}
		var dates []string
		f.mu.Lock()
		f.paths[reviewCollector] = func(w http.ResponseWriter, r *http.Request) {
			f.mu.Lock()
			defer f.mu.Unlock()
			dates = append(dates, r.FormValue("collected"))
			_, _ = fmt.Fprint(w, `{"success":true}`)
		}
		f.mu.Unlock()
		return f, dir, &dates
	}
	meta := func(at string) string {
		return "generated_at: " + at + "\ntask_ref: ET-0001\nwindow: 2026-Q3\nfiles_generated:\n  - path: a.csv\n    generated_at: " + at + "\n"
	}

	t.Run("no recorded date asks", func(t *testing.T) {
		f, dir, dates := setup(t, "")
		out, err := submitWindow(t, dir, "2026-Q3")
		assert.Error(t, err, out)
		assert.Contains(t, out, "--collected-date")
		assert.Contains(t, out, "2026-07-01")
		assert.Contains(t, out, "2026-09-30")
		assert.Zero(t, f.requests(reviewCollector))
		for _, bad := range []string{"2026-10-01", "2026-06-30", "soon"} {
			out, err = submitWindow(t, dir, "2026-Q3", "--collected-date", bad)
			assert.Error(t, err, out)
			assert.Contains(t, out, bad)
		}
		assert.Zero(t, f.requests(reviewCollector))
		out, err = submitWindow(t, dir, "2026-Q3", "--collected-date", "2026-09-30")
		require.NoError(t, err, out)
		assert.Equal(t, []string{"2026-09-30"}, *dates)
		// A later run has nothing to send and needs no date.
		out, err = submitWindow(t, dir, "2026-Q3")
		require.NoError(t, err, out)
	})
	t.Run("recorded date in the window", func(t *testing.T) {
		_, dir, dates := setup(t, meta("2026-08-04T10:00:00Z"))
		out, err := submitWindow(t, dir, "2026-Q3")
		require.NoError(t, err, out)
		assert.Equal(t, []string{"2026-08-04"}, *dates)
	})
	t.Run("recorded date outside the window asks", func(t *testing.T) {
		f, dir, _ := setup(t, meta("2026-11-04T10:00:00Z"))
		out, err := submitWindow(t, dir, "2026-Q3")
		assert.Error(t, err, out)
		assert.Contains(t, out, "--collected-date")
		assert.Zero(t, f.requests(reviewCollector))
	})
}

// B4: only a clear success is an acceptance.
func TestReviewB4_UnclearAnswersAreNotAccepted(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
	}{
		{202, `{"status":"pending"}`}, {202, `{"success":true}`}, {202, ""}, {204, ""},
		{200, `{"success":null,"status":"unknown"}`}, {200, `{"success":null}`},
		{200, `{"success":true,"status":"pending"}`}, {200, `{"status":"queued"}`},
		{200, `{"message":"hello"}`}, {200, `{"success":tr`}, {200, "<html>Sign in</html>"},
	} {
		t.Run(fmt.Sprint(tc.status, tc.body), func(t *testing.T) {
			f, dir, window := uploadFixture(t, map[string]string{"a.csv": "alice,admin\n"})
			f.respond(reviewCollector, tc.status, tc.body)
			for range 2 {
				out, err := submitWindow(t, dir, filepath.Base(window))
				assert.Error(t, err, out)
				assert.Contains(t, out, "Status: unknown")
				assert.NotContains(t, out, "a.csv: accepted")
			}
			assert.Equal(t, 1, f.requests(reviewCollector))
			assert.FileExists(t, filepath.Join(window, "a.csv"))
		})
	}
}

// B4: what stays an acceptance.
func TestReviewB4_ClearSuccessIsAccepted(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
	}{
		{200, `{"success":true}`}, {201, `{"id":7}`}, {200, `{"status":"accepted"}`}, {200, ""}, {200, "OK"},
	} {
		f, dir, window := uploadFixture(t, map[string]string{"a.csv": "alice,admin\n"})
		f.respond(reviewCollector, tc.status, tc.body)
		out, err := submitWindow(t, dir, filepath.Base(window))
		assert.NoError(t, err, "%v: %s", tc, out)
		assert.Contains(t, out, "Status: submitted")
	}
}

// B5: a server error after the file was sent does not say it was not stored.
func TestReviewB5_ServerErrorIsNotSentTwice(t *testing.T) {
	for _, status := range []int{500, 502, 503, 504} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			f, dir, window := uploadFixture(t, map[string]string{"a.csv": "alice,admin\n"})
			f.respond(reviewCollector, status, "upstream timeout")
			for range 2 {
				out, err := submitWindow(t, dir, filepath.Base(window))
				assert.Error(t, err, out)
				assert.Contains(t, out, "Status: unknown")
			}
			assert.Equal(t, 1, f.requests(reviewCollector))
			f.respond(reviewCollector, 200, `{"success":true}`)
			out, err := submitWindow(t, dir, filepath.Base(window), "--force")
			require.NoError(t, err, out)
			assert.Equal(t, 2, f.requests(reviewCollector))
		})
	}
	t.Run("a refusal can be sent again", func(t *testing.T) {
		f, dir, window := uploadFixture(t, map[string]string{"a.csv": "alice,admin\n"})
		f.respond(reviewCollector, 400, "bad file")
		for range 2 {
			out, err := submitWindow(t, dir, filepath.Base(window))
			assert.Error(t, err, out)
			assert.Contains(t, out, "Status: submission_failed")
		}
		assert.Equal(t, 2, f.requests(reviewCollector))
	})
}

func readHistory(t *testing.T, window string) (models.SubmissionHistory, string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(window, ".submission", "history.yaml"))
	require.NoError(t, err)
	var history models.SubmissionHistory
	require.NoError(t, yaml.Unmarshal(data, &history))
	return history, string(data)
}

// B16: what the collector answered is in the history, without secrets.
func TestReviewB16_CollectorAnswerIsRecorded(t *testing.T) {
	f, dir, window := uploadFixture(t, map[string]string{"a.csv": "alice,admin\n"})
	f.respond(reviewCollector, 200, `{"success":true,"id":177,"status":"accepted","message":"accepted job number 177 for fixture-api-key","token":"hidden-token"}`)
	out, err := submitWindow(t, dir, filepath.Base(window))
	require.NoError(t, err, out)
	history, text := readHistory(t, window)
	require.Len(t, history.Entries, 1)
	assert.Contains(t, text, "accepted job number 177")
	require.Len(t, history.Entries[0].Uploads, 1)
	require.NotNil(t, history.Entries[0].Uploads[0].Receipt)
	assert.Equal(t, "177", history.Entries[0].Uploads[0].Receipt.ID)
	assert.True(t, strings.HasPrefix(history.Entries[0].SubmissionID, "upload-"))
	assert.Equal(t, "177", history.Entries[0].Response.SubmissionID)
	assert.NotContains(t, text, "fixture-api-key")
	assert.NotContains(t, text, "hidden-token")
}

// B17: an acceptance by one collector says nothing about another.
func TestReviewB17_ChangedCollectorNeedsForce(t *testing.T) {
	const other = "/api/v0/evidence/collector/102/"
	f, dir, window := uploadFixture(t, map[string]string{"a.csv": "alice,admin\n"})
	quarter := filepath.Base(window)
	f.respond(reviewCollector, 200, `{"success":true}`)
	out, err := submitWindow(t, dir, quarter)
	require.NoError(t, err, out)

	var mu sync.Mutex
	var sent []string
	var refuse string
	f.mu.Lock()
	f.paths[other] = func(w http.ResponseWriter, r *http.Request) {
		name := fixtureUploadName(w, r)
		mu.Lock()
		defer mu.Unlock()
		sent = append(sent, name)
		if name == refuse {
			http.Error(w, "bad file", http.StatusBadRequest)
			return
		}
		_, _ = fmt.Fprint(w, `{"success":true}`)
	}
	f.mu.Unlock()
	config := filepath.Join(dir, ".grctool.yaml")
	data, err := os.ReadFile(config)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(config, []byte(strings.ReplaceAll(string(data), "/101/", "/102/")), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(window, "b.csv"), []byte("bob,user\n"), 0o600))

	for range 2 {
		out, err = submitWindow(t, dir, quarter)
		assert.Error(t, err, out)
		assert.Contains(t, out, "collector address")
		assert.Contains(t, out, "changed")
		assert.Contains(t, out, "--force")
	}
	assert.Empty(t, sent)

	// Forced: everything goes to the new address, and a refused file can be
	// sent again without repeating the accepted one.
	refuse = "b.csv"
	out, err = submitWindow(t, dir, quarter, "--force")
	assert.Error(t, err, out)
	assert.ElementsMatch(t, []string{"a.csv", "b.csv"}, sent)
	refuse, sent = "", nil
	out, err = submitWindow(t, dir, quarter)
	require.NoError(t, err, out)
	assert.Equal(t, []string{"b.csv"}, sent)
	sent = nil
	out, err = submitWindow(t, dir, quarter)
	require.NoError(t, err, out)
	assert.Empty(t, sent)

	_, text := readHistory(t, window)
	assert.NotContains(t, text, "/collector/")
}
