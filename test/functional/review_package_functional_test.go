// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// manualEvidenceWorkspace holds one request with a file added by hand.
func manualEvidenceWorkspace(t *testing.T) string {
	t.Helper()
	dir := linkWorkspace(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "access.csv"), []byte("user,role\nana,admin\n"), 0o600))
	mustRun(t, dir, "tool", "evidence-writer", "--task-ref", "ET-0001", "--title", "Access list",
		"--file", "access.csv", "--format", "csv", "--source-type", "manual")
	return dir
}

func TestReview_WithoutTugboatSuggestsPackage(t *testing.T) {
	dir := manualEvidenceWorkspace(t)
	check := func(review string) {
		t.Helper()
		assert.Contains(t, review, "grctool evidence package --period 2026-Q4")
		assert.NotContains(t, review, "Tugboat")
		assert.NotContains(t, review, "evidence submit")
		assert.NotContains(t, strings.ToLower(review), "submi")
	}

	// Before and after an evaluation, and with no evidence at all.
	check(mustRun(t, dir, "evidence", "review", "ET-0001"))
	mustRun(t, dir, "evidence", "update", "--period", "2026-Q4")
	check(mustRun(t, dir, "evidence", "review", "ET-0001"))
	empty := mustRun(t, dir, "evidence", "review", "ET-0001", "--window", "2020-Q1")
	assert.NotContains(t, strings.ToLower(empty), "submi")
	assert.NotContains(t, empty, "Tugboat")
}

func TestReview_WithTugboatStillSuggestsSubmit(t *testing.T) {
	_, dir := newDownloadFixture(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "access.csv"), []byte("user,role\nana,admin\n"), 0o600))
	mustRun(t, dir, "tool", "evidence-writer", "--task-ref", "ET-0001", "--title", "Access list",
		"--file", "access.csv", "--format", "csv", "--source-type", "manual")
	review := mustRun(t, dir, "evidence", "review", "ET-0001")
	assert.Contains(t, review, "grctool evidence submit ET-0001")
}

func TestPackage_NamesTheSourceReviewShows(t *testing.T) {
	dir := manualEvidenceWorkspace(t)
	review := mustRun(t, dir, "evidence", "review", "ET-0001", "--show-sources")
	require.Contains(t, review, "manual (recorded at generation by")

	// Without a collection record, then with one.
	for _, update := range []bool{false, true} {
		if update {
			mustRun(t, dir, "evidence", "update", "--period", "2026-Q4")
		}
		out := mustRun(t, dir, "evidence", "package", "--period", "2026-Q4", "--output", "pkg.zip")
		list, err := os.ReadFile(filepath.Join(dir, "pkg.csv"))
		require.NoError(t, err)
		for _, text := range []string{out, string(list)} {
			assert.Contains(t, text, "source: manual", "after update: %v", update)
			assert.NotContains(t, text, "not recorded", "after update: %v", update)
		}
	}
}

// A score above the pass mark can still not pass. The review gives the reason.
func TestReview_SaysWhyAScoreAboveThePassMarkDoesNotPass(t *testing.T) {
	dir := manualEvidenceWorkspace(t)
	mustRun(t, dir, "control", "add", "--ref", "AC-9", "--name", "Encryption rotation", "--framework", "SOC2")
	mustRun(t, dir, "control", "link", "AC-9", "--task", "ET-0001")
	mustRun(t, dir, "evidence", "update", "--period", "2026-Q4")

	review := mustRun(t, dir, "evidence", "review", "ET-0001")
	t.Log(review)
	assert.NotContains(t, review, "< 70")
	assert.Contains(t, review, "meets the pass mark of 70, but 1 high-severity issue stops it passing")
	assert.Contains(t, review, "Evidence may not adequately address related controls")
}
