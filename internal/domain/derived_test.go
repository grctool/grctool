// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDerive(t *testing.T) {
	none := map[string]bool{}
	day := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	task := EvidenceTask{Name: "Access review", CollectionInterval: "quarter", LastCollected: &day}
	Derive(&task, none)
	assert.Equal(t, "pending", task.Status)
	assert.Equal(t, "medium", task.Priority)
	assert.Equal(t, "2026-04-01", task.NextDue.Format(time.DateOnly))
	assert.Empty(t, task.Framework)
	assert.NotContains(t, task.SyncMetadata.Derived, "framework", "nothing was worked out")

	// The marks survive the file, and working out again changes nothing.
	body, err := json.Marshal(task)
	require.NoError(t, err)
	var stored EvidenceTask
	require.NoError(t, json.Unmarshal(body, &stored))
	Derive(&stored, none)
	again, err := json.Marshal(stored)
	require.NoError(t, err)
	assert.JSONEq(t, string(body), string(again))

	// Only a value that fits its mark follows the source.
	stored.Priority = "high"
	stored.Completed, stored.CollectionInterval = true, "year"
	Derive(&stored, map[string]bool{"next_due": true})
	assert.Equal(t, "completed", stored.Status)
	assert.Equal(t, "high", stored.Priority)
	assert.Equal(t, "2026-04-01", stored.NextDue.Format(time.DateOnly))
	assert.NotContains(t, stored.SyncMetadata.Derived, "priority")
	assert.NotContains(t, stored.SyncMetadata.Derived, "next_due")

	// A value without a mark was given.
	given := EvidenceTask{Status: "pending", Completed: true}
	Derive(&given, none)
	assert.Equal(t, "pending", given.Status)

	// A provider that does not say what it sent has nothing worked out.
	silent := EvidenceTask{}
	Derive(&silent, nil)
	assert.Nil(t, silent.SyncMetadata)
}

func TestDerive_ThePolicyTextFollowsItsVersion(t *testing.T) {
	policy := Policy{Summary: "A", CurrentVersion: &PolicyVersion{Content: "one"}, Content: ""}
	Derive(&policy, map[string]bool{"content": true, "description": true, VersionText: true})
	assert.Empty(t, policy.Description, "sent empty")
	assert.Equal(t, "one", policy.Content)
	policy.CurrentVersion.Content = "two"
	Derive(&policy, map[string]bool{})
	assert.Equal(t, "one", policy.Content, "the answer had no text of the version")
	Derive(&policy, map[string]bool{VersionText: true})
	assert.Equal(t, "two", policy.Content)
	assert.Equal(t, "A", policy.Description, "an empty value is worked out")

	ForgetDerived(&policy, &Policy{Content: "two"})
	policy.CurrentVersion.Content = "three"
	Derive(&policy, map[string]bool{VersionText: true})
	assert.Equal(t, "two", policy.Content, "another provider sent it")
}

func TestNextDueSupportsAllWindowIntervals(t *testing.T) {
	at := time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC)
	for interval, want := range map[string]time.Time{
		"six_month": at.AddDate(0, 6, 0), " Quarterly ": at.AddDate(0, 3, 0), "ANNUALLY": at.AddDate(1, 0, 0),
	} {
		got := NextDue(&at, interval)
		if got == nil || !got.Equal(want) {
			t.Errorf("NextDue(%q) = %v, want %v", interval, got, want)
		}
	}
}
