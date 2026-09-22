// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package tools

import (
	"context"
	"testing"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/storage"
	"github.com/grctool/grctool/internal/testhelpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ---------------------------------------------------------------------------
// Execute — task reference resolution
// ---------------------------------------------------------------------------

func TestEvidenceTaskDetails_ResolvesExternalID(t *testing.T) {
	t.Parallel()

	dataDir := t.TempDir()
	st, err := storage.NewStorage(config.StorageConfig{DataDir: dataDir})
	require.NoError(t, err)

	task := &domain.EvidenceTask{
		ID:          "327992",
		ReferenceID: "ET-0001",
		Name:        "GitHub Repository Access Controls",
		Framework:   "SOC2",
		ExternalIDs: map[string]string{"tugboat": "789"},
	}
	require.NoError(t, st.SaveEvidenceTask(task))

	cfg := newTestConfig(dataDir)
	tool := NewEvidenceTaskDetailsTool(cfg, testhelpers.NewStubLogger())
	require.NotNil(t, tool)

	_, source, err := tool.Execute(context.Background(), map[string]interface{}{
		"task_ref": "789",
	})
	require.NoError(t, err)
	require.NotNil(t, source)
	assert.Equal(t, "327992", source.Metadata["task_id"])
	assert.Equal(t, "ET-0001", source.Metadata["reference_id"])
}
