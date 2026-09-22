// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"testing"

	"github.com/grctool/grctool/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func sampleResolverTasks() []domain.EvidenceTask {
	return []domain.EvidenceTask{
		{
			ID:          "327992",
			ReferenceID: "ET-0001",
			Name:        "GitHub Repository Access Controls",
			ExternalIDs: map[string]string{"tugboat": "789"},
		},
		{
			ID:          "327993",
			ReferenceID: "ET-0002",
			Name:        "Google Workspace Access Review",
		},
	}
}

func TestResolveEvidenceTask_NativeRef(t *testing.T) {
	t.Parallel()
	tasks := sampleResolverTasks()

	for _, ref := range []string{"ET-0001", "ET1", "et-1", "ET 1"} {
		t.Run(ref, func(t *testing.T) {
			got, err := ResolveEvidenceTask(tasks, ref)
			require.NoError(t, err)
			assert.Equal(t, "327992", got.ID)
		})
	}
}

func TestResolveEvidenceTask_NumericID(t *testing.T) {
	t.Parallel()
	tasks := sampleResolverTasks()

	got, err := ResolveEvidenceTask(tasks, "327993")
	require.NoError(t, err)
	assert.Equal(t, "ET-0002", got.ReferenceID)

	// Whitespace is trimmed before matching.
	got, err = ResolveEvidenceTask(tasks, "  327993  ")
	require.NoError(t, err)
	assert.Equal(t, "ET-0002", got.ReferenceID)
}

func TestResolveEvidenceTask_ExternalID(t *testing.T) {
	t.Parallel()
	tasks := sampleResolverTasks()

	got, err := ResolveEvidenceTask(tasks, "789")
	require.NoError(t, err)
	assert.Equal(t, "327992", got.ID)
}

func TestResolveEvidenceTask_UnknownID(t *testing.T) {
	t.Parallel()
	tasks := sampleResolverTasks()

	_, err := ResolveEvidenceTask(tasks, "does-not-exist")
	require.Error(t, err)

	var notFound *TaskNotFoundError
	require.ErrorAs(t, err, &notFound)
	assert.Contains(t, err.Error(), "does-not-exist")
}

func TestLocalDataStore_GetEvidenceTask_NativeAndExternal(t *testing.T) {
	t.Parallel()
	lds := newTestLocalDataStore(t)
	s := newTestStorage(t)

	task := &domain.EvidenceTask{
		ID:          "327992",
		ReferenceID: "ET-0001",
		Name:        "GitHub Repository Access Controls",
		ExternalIDs: map[string]string{"tugboat": "789"},
	}
	require.NoError(t, lds.SaveEvidenceTask(task))
	require.NoError(t, s.SaveEvidenceTask(task))

	for _, ref := range []string{"327992", "ET-0001", "ET1", "et-1", "ET 1", "789"} {
		ldsTask, ldsErr := lds.GetEvidenceTask(ref)
		sTask, sErr := s.GetEvidenceTask(ref)

		require.NoError(t, ldsErr, "LocalDataStore lookup for %q", ref)
		require.NoError(t, sErr, "Storage lookup for %q", ref)
		assert.Equal(t, sTask.ID, ldsTask.ID, "mismatch resolving %q", ref)
	}

	_, ldsErr := lds.GetEvidenceTask("does-not-exist")
	_, sErr := s.GetEvidenceTask("does-not-exist")
	assert.Error(t, ldsErr)
	assert.Error(t, sErr)
}
