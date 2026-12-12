// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package sync

import (
	"testing"
	"time"

	"github.com/grctool/grctool/internal/domain"
	"github.com/stretchr/testify/assert"
)

func TestMergePulledPolicy_KeepsWhatTheProviderDoesNotReport(t *testing.T) {
	t.Parallel()
	approved := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	local := &domain.Policy{
		ID: "n1", ReferenceID: "POL-0001", Owner: "ciso", ApprovalStatus: "approved",
		LastApprovedAt: &approved, ReviewInterval: "6m", VersionNum: 2, Version: "2",
		SyncMetadata: &domain.SyncMetadata{ContentHash: map[string]string{"tugboat": "t1"}},
	}
	remote := &domain.Policy{ID: "pol-1", Name: "new name"}

	got := mergePulledPolicy(local, remote, "accountablehq", "pol-1", "h1", time.Now())

	assert.Equal(t, "new name", got.Name)
	assert.Equal(t, "ciso", got.Owner)
	assert.Equal(t, "approved", got.ApprovalStatus)
	assert.Equal(t, &approved, got.LastApprovedAt)
	assert.Equal(t, "6m", got.ReviewInterval)
	assert.Equal(t, 2, got.VersionNum)
	assert.Equal(t, "2", got.Version)
	// Another provider's sync record survives the pull.
	assert.Equal(t, map[string]string{"tugboat": "t1", "accountablehq": "h1"}, got.SyncMetadata.ContentHash)
}
