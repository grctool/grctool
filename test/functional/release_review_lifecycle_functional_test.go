// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// B14: the reason for an audit period transition is kept.
func TestReviewB14_AuditPeriodReasonIsRecorded(t *testing.T) {
	dir := feat003Workspace(t)
	mustRun(t, dir, "lifecycle", "transition", "audit_period", "soc2-2026", "review", "--reason", "intake complete")
	files, err := filepath.Glob(filepath.Join(dir, "data", ".state", "audit_period_state.yaml"))
	require.NoError(t, err)
	require.Len(t, files, 1)
	data, err := os.ReadFile(files[0])
	require.NoError(t, err)
	assert.Contains(t, string(data), "reason: intake complete")
}

// B15: what lifecycle transition records is what schedule status reads.
func TestReviewB15_RecordedApprovalsAndTestsSetDueDates(t *testing.T) {
	dir := feat003Workspace(t)
	writeWorkspaceFile(t, dir, "data/docs/policies/json/POL-1_p1.json", `{"id":"p1","reference_id":"POL-1","name":"Access policy","version":"3","lifecycle_state":"draft"}`)
	writeWorkspaceFile(t, dir, "data/docs/policies/json/POL-2_p2.json", `{"id":"p2","reference_id":"POL-2","name":"Other policy"}`)
	writeWorkspaceFile(t, dir, "data/docs/controls/json/CC6.1_c1.json", `{"id":"c1","reference_id":"CC6.1","name":"Logical access","tested_date":"2001-01-01T00:00:00Z"}`)
	for _, step := range []string{"policy p1 review", "policy p1 approved", "control CC6.1 implemented", "control CC6.1 tested"} {
		mustRun(t, dir, append([]string{"lifecycle", "transition"}, strings.Fields(step)...)...)
	}
	out := mustRun(t, dir, "schedule", "status")
	assert.NotContains(t, out, "Access policy")
	assert.Contains(t, out, "Other policy  status: never_approved")
	assert.NotContains(t, out, "CC6.1")
	stdout, _, code := runGrctool(t, dir, "schedule", "status", "--output", "json")
	require.Equal(t, 0, code)
	assert.NotContains(t, stdout, "Access policy")
	assert.NotContains(t, stdout, "CC6.1")

	state := func() string {
		data, err := os.ReadFile(filepath.Join(dir, "data", ".state", "lifecycle_state.yaml"))
		require.NoError(t, err)
		return string(data)
	}
	assert.Contains(t, state(), "approved_version: 1")
	for _, to := range []string{"published", "review", "approved"} {
		mustRun(t, dir, "lifecycle", "transition", "policy", "p1", to)
	}
	assert.Contains(t, state(), "approved_version: 2")

	// An approval long ago is due again.
	old := strings.ReplaceAll(state(), time.Now().UTC().Format("2006-"), "2020-")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "data", ".state", "lifecycle_state.yaml"), []byte(old), 0o600))
	out = mustRun(t, dir, "schedule", "status")
	assert.Contains(t, out, "Access policy  status: overdue")
	assert.Contains(t, out, "last_tested: 2020-")
}
