//go:build functional

// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package functional

import (
	"archive/zip"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// One workspace goes through everything v0.1.0 joins: local records, evidence
// written, scored and submitted, both sync providers in a schedule, and a
// strict package. One binary; every server is on loopback.
func TestJoin_EndToEnd(t *testing.T) {
	ahq := newFakeAHQ(t)
	drive := newTestDrive(t)
	var uploads []string
	redirect := true
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := fixtureUploadName(w, r)
		uploads = append(uploads, name)
		if redirect {
			redirect = false
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		_, _ = fmt.Fprint(w, `{"success":true}`)
	}))
	t.Cleanup(collector.Close)

	// driveWorkspace makes the service account key; the config here replaces its.
	dir := driveWorkspace(t, drive, "")
	t.Setenv("TUGBOAT_API_KEY", "fixture-api-key")
	writeWorkspaceFile(t, dir, ".grctool.yaml", fmt.Sprintf(`
tugboat:
  base_url: %[1]q
  org_id: "42"
  username: fixture-user
  password: fixture-password
  collector_urls:
    ET-0001: %[1]q
storage:
  data_dir: %[2]q
providers:
  providers:
    - name: accountablehq
      type: accountablehq
      enabled: true
      settings:
        base_url: %[3]q
        api_key: %[4]q
    - name: gdrive
      type: gdrive
      enabled: true
      settings:
        credentials_file: %[5]q
        root_folder_id: root
        api_endpoint: %[6]q
        scope_policies_enabled: true
        scope_controls_enabled: true
        scope_evidence_tasks_enabled: true
schedules:
  schedules:
    - {name: sync-accountablehq, trigger: manual, provider: accountablehq, enabled: true}
    - {name: sync-drive, trigger: manual, provider: gdrive, enabled: true}
    - {name: after-sync, trigger: event, event: post_sync, enabled: true}
  task_mappings:
    - {task_ref: ET-0001, tools: [evidence-task-list], schedules: [after-sync]}
`, collector.URL, filepath.Join(dir, "data"), ahq.URL, ahqKey, filepath.Join(dir, "google.json"), drive.URL))

	// A policy, a control, a request, and the task that answers it.
	mustRun(t, dir, "policy", "add", "--name", "Access Policy")
	mustRun(t, dir, "control", "add", "--name", "Multi-factor sign-in", "--ref", "CC6.1")
	mustRun(t, dir, "request", "add", "--period", "now", "--statement", "Show access reviews")
	mustRun(t, dir, "request", "task", "add", "--for", "AR-0001", "--name", "Access review")

	// Evidence written, scored and submitted.
	window := quarter(time.Now())
	content := "user,reviewed_by,reviewed_at\nalex,sam," + time.Now().Format("2006-01-02") + "\n"
	mustRun(t, dir, "tool", "evidence-writer", "--task-ref", "ET-0001", "--title", "Access review",
		"--format", "csv", "--content", content, "--source-type", "manual")
	written, err := filepath.Glob(filepath.Join(dir, "data", "evidence", "ET-0001*", window, "*.csv"))
	require.NoError(t, err)
	require.Len(t, written, 1)
	name := filepath.Base(written[0])
	mustRun(t, dir, "evidence", "evaluate", "ET-0001", "--window", window)
	assert.Contains(t, mustRun(t, dir, "evidence", "review", "ET-0001", "--window", window), "Overall Score:")

	// The collector redirects the first upload: unclear, and not sent again.
	submit := []string{"evidence", "submit", "ET-0001", "--window", window}
	out, code := grc(t, dir, submit...)
	require.NotEqual(t, 0, code, out)
	assert.Contains(t, out, name+": unknown")
	out, code = grc(t, dir, submit...)
	require.NotEqual(t, 0, code, out)
	assert.Len(t, uploads, 1)
	mustRun(t, dir, append(submit, "--force")...)
	assert.Len(t, uploads, 2)

	// Each provider in its schedule. A sync inside a run raises no event.
	for _, schedule := range []string{"sync-accountablehq", "sync-drive"} {
		out = mustRun(t, dir, "schedule", "run", schedule)
		assert.NotContains(t, out, "after-sync", "a scheduled sync raised post_sync again")
		assert.NotContains(t, out, "error:")
	}
	assert.Len(t, ahq.policies, 1)
	assert.Len(t, ahq.controls, 1)
	assert.Len(t, ahq.tasks, 1)
	var published []string
	drive.mu.Lock()
	for _, file := range drive.files {
		published = append(published, file.Name)
	}
	drive.mu.Unlock()
	assert.Contains(t, strings.Join(published, "\n"), "Access Policy")
	assert.Contains(t, fmt.Sprint(drive.sheetValues), "Multi-factor sign-in")
	assert.Contains(t, fmt.Sprint(drive.sheetValues), "Access review")

	// Nothing changed, so a second run of each writes nothing.
	ahq.takeWrites()
	drive.takeWrites()
	mustRun(t, dir, "schedule", "run", "sync-accountablehq")
	mustRun(t, dir, "schedule", "run", "sync-drive")
	assert.Empty(t, ahq.takeWrites())
	assert.Empty(t, drive.takeWrites())

	// A sync the operator runs does raise the event.
	assert.Contains(t, mustRun(t, dir, "sync", "provider", "accountablehq"), "Executing schedule: after-sync")

	zipPath := filepath.Join(dir, "audit.zip")
	mustRun(t, dir, "evidence", "package", "--period", "now", "--window", window, "--strict", "--output", zipPath)
	archive, err := zip.OpenReader(zipPath)
	require.NoError(t, err)
	defer archive.Close()
	packaged := false
	for _, file := range archive.File {
		if strings.HasSuffix(file.Name, "/raw/ET-0001/"+window+"/"+name) {
			body, err := file.Open()
			require.NoError(t, err)
			data, err := io.ReadAll(body)
			require.NoError(t, err)
			require.NoError(t, body.Close())
			want, err := os.ReadFile(filepath.Join(filepath.Dir(written[0]), ".submitted", name))
			require.NoError(t, err)
			assert.Equal(t, string(want), string(data))
			packaged = true
		}
	}
	assert.True(t, packaged, "the submitted evidence is in the package")
}
