// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	tugboat "github.com/grctool/grctool/internal/tugboat/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setDownloadTask(t *testing.T, dir, record string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "data", "docs", "evidence_tasks", "json", "ET-0001_328001_Access.json"), []byte(record), 0o600))
}

// B6: a number another provider gave is not a Tugboat ID.
func TestReviewB6_DownloadUsesOnlyTheTugboatID(t *testing.T) {
	for name, record := range map[string]string{
		"linked to another provider": `{"id":"328001","reference_id":"ET-0001","name":"Access review","external_ids":{"accountablehq":"328001"}}`,
		"blank link":                 `{"id":"328001","reference_id":"ET-0001","name":"Access review","external_ids":{"tugboat":" ","accountablehq":"328001"}}`,
		"unlinked from another": `{"id":"328001","reference_id":"ET-0001","name":"Access review",` +
			`"sync_metadata":{"last_sync_time":{"accountablehq":"2026-01-01T00:00:00Z"}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			f, dir := newDownloadFixture(t)
			f.addFile(44, "users.csv", "other users")
			setDownloadTask(t, dir, record)
			out := assertDownloadCommand(t, dir, "download", "ET-0001")
			assert.Contains(t, out, "nothing to download")
			assert.NoDirExists(t, filepath.Join(dir, "data", "evidence", "ET-0001"))
		})
	}
	for name, record := range map[string]string{
		"v0.0.5 record": `{"id":"328001","reference_id":"ET-0001","name":"Access review"}`,
		"v0.0.5 record linked later": `{"id":"328001","reference_id":"ET-0001","name":"Access review",` +
			`"external_ids":{"accountablehq":"9","tugboat":"328001"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			f, dir := newDownloadFixture(t)
			f.addFile(44, "users.csv", "my users")
			setDownloadTask(t, dir, record)
			assertDownloadCommand(t, dir, "download", "ET-0001")
			assertArchiveContent(t, evidenceArchive(t, dir), "users.csv", "my users")
		})
	}
}

// Tugboat has its own block in the configuration, so a list of other providers
// does not take it away.
func TestDownload_WorksBesideAnotherProvider(t *testing.T) {
	f, _, dir := twoProviders(t)
	f.oneTask("")
	mustRun(t, dir, "sync")
	f.addFile(44, "users.csv", "my users")
	for _, flags := range [][]string{nil, {"--provider", "tugboat"}} {
		mustRun(t, dir, append([]string{"evidence", "download", "ET-0001"}, flags...)...)
		assertArchiveContent(t, evidenceArchive(t, dir), "users.csv", "my users")
		require.NoError(t, os.RemoveAll(evidenceArchive(t, dir)))
	}
	assert.Contains(t, mustRun(t, dir, "provider", "status"), "tugboat")
}

// B13: the last day of a window includes a submission with a time.
func TestReviewB13_LastDayOfTheWindowIsIncluded(t *testing.T) {
	f, dir := newDownloadFixture(t)
	f.mu.Lock()
	f.items = []tugboat.EvidenceAttachment{{ID: 44, Type: "file", Collected: "2025-09-30T12:00:00Z",
		Attachment: &tugboat.AttachmentFile{OriginalFilename: "users.csv"}}}
	// A provider that does not filter by time of day.
	f.anyPeriod = true
	f.mu.Unlock()
	for _, scope := range [][]string{{"--window", "2025-Q3"}, {"--start-date", "2025-09-01", "--end-date", "2025-09-30"}, {"--start-date", "2025-09-30"}} {
		out := assertDownloadCommand(t, dir, append([]string{"download", "ET-0001", "--list-only", "--output", "json"}, scope...)...)
		assert.Contains(t, out, "users.csv", "%v", scope)
	}
	out := assertDownloadCommand(t, dir, "download", "ET-0001", "--list-only", "--output", "json", "--window", "2025-Q4")
	assert.NotContains(t, out, "users.csv")
}

// B20: a task with no provider ID gets a document in JSON and silence in quiet.
func TestReviewB20_NoProviderIDKeepsTheOutputFormat(t *testing.T) {
	_, dir := newDownloadFixture(t)
	for _, record := range []string{
		`{"id":"local-1","reference_id":"ET-0001","name":"Access review"}`,
		`{"id":"local-1","reference_id":"ET-0001","name":"Access review","external_ids":{"accountablehq":"9"}}`,
	} {
		setDownloadTask(t, dir, record)
		stdout, _, code := runGrctool(t, dir, "evidence", "download", "ET-0001", "--list-only", "--output", "json")
		require.Equal(t, 0, code)
		var doc struct {
			TaskRef     string `json:"task_ref"`
			Submissions []any  `json:"submissions"`
		}
		require.NoError(t, json.Unmarshal([]byte(stdout), &doc), "%q", stdout)
		assert.Equal(t, "ET-0001", doc.TaskRef)
		assert.NotNil(t, doc.Submissions)
		for _, extra := range [][]string{{"--list-only"}, nil} {
			stdout, stderr, code := runGrctool(t, dir, append([]string{"evidence", "download", "ET-0001", "--output", "quiet"}, extra...)...)
			assert.Equal(t, 0, code)
			assert.Empty(t, stdout)
			assert.NotContains(t, stderr, "nothing to download")
		}
	}
}
