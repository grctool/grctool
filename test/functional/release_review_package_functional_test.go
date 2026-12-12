// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"encoding/csv"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func usersWorkspace(t *testing.T) (dir, window, raw string) {
	t.Helper()
	dir, window = layoutWorkspace(t)
	mustRun(t, dir, "request", "add", "--period", "audit", "--statement", "Show users")
	mustRun(t, dir, "request", "map", "AR-0002", "ET-0001")
	rel := "data/evidence/ET-0001/" + window + "/01_users.csv"
	writeWorkspaceFile(t, dir, rel, "alice,admin\n")
	return dir, window, filepath.Join(dir, filepath.FromSlash(rel))
}

func packageAudit(t *testing.T, dir string, args ...string) (string, int) {
	t.Helper()
	return combined(t, dir, append([]string{"evidence", "package", "--period", "audit"}, args...)...)
}

// B7: a short row is refused, and a named column is the only one matched.
func TestReviewB7_UnevenRowsAreRefused(t *testing.T) {
	dir, _, _ := usersWorkspace(t)
	for name, body := range map[string]string{
		"short": "Comment,Request\nfirst,Show users\nShow users\n",
		"long":  "Comment,Request\nfirst,Show users\na,b,c\n",
	} {
		writeWorkspaceFile(t, dir, "list.csv", body)
		for _, args := range [][]string{{"--match-column", "Request"}, nil} {
			out, code := packageAudit(t, dir, append(args, "--from", "list.csv", "--output", "bad.zip")...)
			assert.NotEqual(t, 0, code, "%s: %s", name, out)
			assert.Contains(t, out, "row 3")
		}
		assert.NoFileExists(t, filepath.Join(dir, "bad.zip"))
		assert.NoFileExists(t, filepath.Join(dir, "bad.csv"))
	}
	// An empty cell in the named column matches nothing.
	writeWorkspaceFile(t, dir, "list.csv", "Comment,Request\nShow users,\n")
	out, code := packageAudit(t, dir, "--match-column", "Request", "--from", "list.csv", "--output", "ok.zip")
	require.Equal(t, 0, code, out)
	assert.Contains(t, out, "not matched")
}

// B8: an output never replaces an input, raw evidence or the other output.
func TestReviewB8_OutputsNeverReplaceInputs(t *testing.T) {
	dir, window, raw := usersWorkspace(t)
	const list = "Request\nShow users\n"
	writeWorkspaceFile(t, dir, "audit.csv", list)
	require.NoError(t, os.Symlink(filepath.Join(dir, "data"), filepath.Join(dir, "linked")))
	require.NoError(t, os.Symlink(filepath.Join(dir, "audit.csv"), filepath.Join(dir, "alias.csv")))
	inside := "data/evidence/ET-0001/" + window + "/01_users.zip"
	for name, args := range map[string][]string{
		"raw evidence":     {"--output", inside},
		"linked data":      {"--output", strings.Replace(inside, "data", "linked", 1)},
		"new data folder":  {"--output", "data/out/deep/pkg.zip"},
		"the request list": {"--from", "audit.csv", "--output", "audit.zip"},
		"an alias of it":   {"--from", "audit.csv", "--output", "alias.zip"},
		"the zip is csv":   {"--output", "answer.csv"},
		"the zip is CSV":   {"--output", "answer.CSV"},
	} {
		out, code := packageAudit(t, dir, args...)
		assert.NotEqual(t, 0, code, "%s: %s", name, out)
		assert.Contains(t, out, "--output", name)
	}
	data, err := os.ReadFile(raw)
	require.NoError(t, err)
	assert.Equal(t, "alice,admin\n", string(data))
	data, err = os.ReadFile(filepath.Join(dir, "audit.csv"))
	require.NoError(t, err)
	assert.Equal(t, list, string(data))
	for _, name := range []string{"answer.csv", "audit.zip", "alias.zip", "data/out", inside} {
		_, err := os.Lstat(filepath.Join(dir, name))
		assert.ErrorIs(t, err, os.ErrNotExist, name)
	}
}

// B8: evidence kept in a linked folder is inside the data folder too.
func TestReviewB8_OutputInALinkedEvidenceFolderIsRefused(t *testing.T) {
	dir, window, _ := usersWorkspace(t)
	require.NoError(t, os.Rename(filepath.Join(dir, "data", "evidence"), filepath.Join(dir, "shared")))
	require.NoError(t, os.Symlink(filepath.Join(dir, "shared"), filepath.Join(dir, "data", "evidence")))
	out, code := packageAudit(t, dir, "--output", "shared/ET-0001/"+window+"/01_users.zip")
	assert.NotEqual(t, 0, code, out)
	data, err := os.ReadFile(filepath.Join(dir, "shared", "ET-0001", window, "01_users.csv"))
	require.NoError(t, err)
	assert.Equal(t, "alice,admin\n", string(data))
}

// B9: the package passes what review passes, also for scores stored earlier.
func TestReviewB9_PackageAndReviewAgreeOnPassing(t *testing.T) {
	dir, window, _ := usersWorkspace(t)
	mustRun(t, dir, "evidence", "update", "--task", "ET-0001", "--window", window)
	path := filepath.Join(dir, "data", "docs", "evidence_collections.json")
	stored, err := os.ReadFile(path)
	require.NoError(t, err)
	var cols struct {
		Records []map[string]any `json:"records"`
	}
	require.NoError(t, json.Unmarshal(stored, &cols))
	detail := cols.Records[0]["evaluation"].(map[string]any)
	if detail["overall_status"] == "pass" {
		// Make it a stored warning, as an earlier version recorded one.
		detail["overall_status"], detail["overall_score"] = "warning", 59.5
		cols.Records[0]["score"] = 59.5
	}
	for _, detailed := range []bool{true, false} {
		cols.Records[0]["pass"] = true
		if !detailed {
			delete(cols.Records[0], "evaluation")
		}
		data, err := json.Marshal(cols)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, data, 0o600))
		out := mustRun(t, dir, "evidence", "review", "ET-0001", "--window", window)
		assert.Contains(t, out, "NOT READY")
		out, code := packageAudit(t, dir, "--window", window, "--output", "score.zip", "--strict")
		require.Equal(t, 0, code, out)
		description := zipEntry(t, filepath.Join(dir, "score.zip"), "AR-0002_Show_users/description.md")
		assert.Contains(t, description, "pass=false", "detailed %v", detailed)
		list, err := os.ReadFile(filepath.Join(dir, "score.csv"))
		require.NoError(t, err)
		for _, text := range []string{description, out, string(list)} {
			assert.Contains(t, text, "is below the pass mark of 70", "detailed %v", detailed)
		}
	}
}

// B10: scoring a file is not collecting it.
func TestReviewB10_EvaluationIsNotACollection(t *testing.T) {
	dir, _, _ := usersWorkspace(t)
	const window = "2024-Q1"
	for _, how := range [][]string{
		{"evidence", "update", "--task", "ET-0001", "--window", window},
		{"evidence", "evaluate", "ET-0001", "--window", window},
	} {
		writeWorkspaceFile(t, dir, "data/evidence/ET-0001/"+window+"/old.csv", "sample\n")
		old := filepath.Join(dir, "data/evidence/ET-0001", window, "old.csv")
		require.NoError(t, os.Chtimes(old, time.Now(), time.Date(2024, 2, 1, 12, 0, 0, 0, time.UTC)))
		mustRun(t, dir, how...)
		out, code := packageAudit(t, dir, "--window", window, "--output", "old.zip", "--strict")
		require.Equal(t, 0, code, out)
		description := zipEntry(t, filepath.Join(dir, "old.zip"), "AR-0002_Show_users/description.md")
		assert.Contains(t, description, "Collected: not recorded", "%v", how)
		assert.Contains(t, out, "collected not recorded")
		sources := mustRun(t, dir, "evidence", "review", "ET-0001", "--window", window, "--show-sources")
		assert.Contains(t, sources, "Collected: not recorded")
		require.NoError(t, os.Remove(filepath.Join(dir, "data", "docs", "evidence_collections.json")))
	}

	// A date an earlier version invented is not shown either.
	writeWorkspaceFile(t, dir, "data/docs/evidence_collections.json",
		`{"records":[{"task_ref":"ET-0001","window":"2024-Q1","collected_at":"2026-12-12T16:43:44Z","score":80,"pass":true,"evaluated":true}]}`)
	out, code := packageAudit(t, dir, "--window", window, "--output", "old.zip")
	require.Equal(t, 0, code, out)
	assert.NotContains(t, out, "2026-12-12")
	assert.NotContains(t, mustRun(t, dir, "evidence", "collections", "--task", "ET-0001"), "2026-12-12")
}

// B11: a package that cannot be written leaves the old files.
func TestReviewB11_FailedPackageKeepsTheOldFiles(t *testing.T) {
	dir, _, _ := usersWorkspace(t)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "fail.zip"), 0o700))
	writeWorkspaceFile(t, dir, "fail.csv", "OLD")
	out, code := packageAudit(t, dir, "--output", "fail.zip")
	assert.Equal(t, 2, code, out)
	data, err := os.ReadFile(filepath.Join(dir, "fail.csv"))
	require.NoError(t, err)
	assert.Equal(t, "OLD", string(data))

	require.NoError(t, os.Mkdir(filepath.Join(dir, "other.csv"), 0o700))
	writeWorkspaceFile(t, dir, "other.zip", "OLD")
	out, code = packageAudit(t, dir, "--output", "other.zip")
	assert.Equal(t, 2, code, out)
	data, err = os.ReadFile(filepath.Join(dir, "other.zip"))
	require.NoError(t, err)
	assert.Equal(t, "OLD", string(data))
}

// B12: every row of the list has its own folder.
func TestReviewB12_RepeatedRequestsKeepAFolderPerRow(t *testing.T) {
	dir, window, _ := usersWorkspace(t)
	writeWorkspaceFile(t, dir, "audit.csv", "Request,Team\nShow users,Sales\nShow users,Support\n")
	for range 2 { // the names are the same each time
		out, code := packageAudit(t, dir, "--from", "audit.csv", "--output", "answer.zip", "--strict")
		require.Equal(t, 0, code, out)
		names := zipNames(t, filepath.Join(dir, "answer.zip"))
		for _, folder := range []string{"AR-0002_Show_users", "AR-0002_Show_users_2"} {
			assert.Contains(t, names, folder+"/description.md")
			assert.Contains(t, names, folder+"/raw/ET-0001/"+window+"/01_users.csv")
			assert.Contains(t, out, folder)
		}
		rows, err := csv.NewReader(strings.NewReader(zipEntry(t, filepath.Join(dir, "answer.zip"), "request.csv"))).ReadAll()
		require.NoError(t, err)
		assert.Len(t, rows, 3)
	}
}

// B18: evidence nobody scored is not called ready.
func TestReviewB18_UnevaluatedEvidenceIsNotReady(t *testing.T) {
	for name, dir := range map[string]string{
		"local":   manualEvidenceWorkspace(t),
		"tugboat": first(second(uploadFixture(t, map[string]string{"a.csv": "alice,admin\n"}))),
	} {
		out := mustRun(t, dir, "evidence", "review", "ET-0001", "--window", currentQuarter())
		assert.Contains(t, out, "NOT EVALUATED", name)
		assert.Contains(t, out, "grctool evidence evaluate ET-0001 --window "+currentQuarter(), name)
		assert.NotContains(t, out, "READY", name)
		assert.NotContains(t, out, "✓ Addresses key requirements", name)
	}
}

func second(_ *downloadFixture, dir, window string) (string, string) { return dir, window }
