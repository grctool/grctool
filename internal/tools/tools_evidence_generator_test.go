// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package tools

import (
	"context"
	"testing"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/storage"
	"github.com/grctool/grctool/internal/testhelpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newEvidenceGeneratorWithTasks creates a generator backed by a real storage
// instance seeded with the given tasks, for tests that exercise task-ref
// resolution.
func newEvidenceGeneratorWithTasks(t *testing.T, tasks ...*domain.EvidenceTask) *EvidenceGeneratorTool {
	t.Helper()

	dataDir := t.TempDir()
	cfg := newTestConfig(dataDir)

	st, err := storage.NewStorage(cfg.Storage)
	require.NoError(t, err)

	for _, task := range tasks {
		require.NoError(t, st.SaveEvidenceTask(task))
	}

	return &EvidenceGeneratorTool{
		config:      cfg,
		logger:      testhelpers.NewStubLogger(),
		dataService: &SimpleDataService{storage: st},
		storage:     st,
	}
}

// ---------------------------------------------------------------------------
// resolveTaskID (via canonical storage resolver)
// ---------------------------------------------------------------------------

func TestEvidenceGenerator_ResolveTask_NativeExternalUnknown(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	task := &domain.EvidenceTask{
		ID:          "327992",
		ReferenceID: "ET-0001",
		Name:        "GitHub Repository Access Controls",
		ExternalIDs: map[string]string{"tugboat": "789"},
	}
	egt := newEvidenceGeneratorWithTasks(t, task)

	t.Run("native reference", func(t *testing.T) {
		t.Parallel()
		got, err := egt.dataService.GetEvidenceTask(ctx, "ET-0001")
		require.NoError(t, err)
		assert.Equal(t, "327992", got.ID)
	})

	t.Run("external ID", func(t *testing.T) {
		t.Parallel()
		got, err := egt.dataService.GetEvidenceTask(ctx, "789")
		require.NoError(t, err)
		assert.Equal(t, "327992", got.ID)
	})

	t.Run("unknown ID returns resolver not-found error", func(t *testing.T) {
		t.Parallel()
		_, err := egt.dataService.GetEvidenceTask(ctx, "ET-9999")
		require.Error(t, err)
		var notFound *storage.TaskNotFoundError
		assert.ErrorAs(t, err, &notFound)
	})
}

// ---------------------------------------------------------------------------
// extractTaskIDFromPrompt
// ---------------------------------------------------------------------------

func TestExtractTaskIDFromPrompt_UsesResolver(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	task := &domain.EvidenceTask{
		ID:          "327992",
		ReferenceID: "ET-0001",
		Name:        "GitHub Repository Access Controls",
	}
	egt := newEvidenceGeneratorWithTasks(t, task)

	t.Run("known ET reference resolves to task ID", func(t *testing.T) {
		t.Parallel()
		prompt := "Evidence Task: ET1\nGenerate evidence for access controls."
		taskID := egt.extractTaskIDFromPrompt(ctx, prompt)
		assert.Equal(t, "327992", taskID)
	})

	t.Run("unknown ET reference yields empty string, not an offset ID", func(t *testing.T) {
		t.Parallel()
		// The old arithmetic-offset fallback would have derived a task ID
		// here via a hardcoded offset. It must not resolve to anything
		// since no task ET-9999 exists.
		prompt := "Evidence Task: ET9999\nGenerate evidence for access controls."
		taskID := egt.extractTaskIDFromPrompt(ctx, prompt)
		assert.Equal(t, "", taskID)
	})

	t.Run("no ET reference yields empty string", func(t *testing.T) {
		t.Parallel()
		prompt := "Just some random content\nNo task references"
		taskID := egt.extractTaskIDFromPrompt(ctx, prompt)
		assert.Equal(t, "", taskID)
	})
}
