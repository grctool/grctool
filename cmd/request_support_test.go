// Copyright 2026 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package cmd

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/models"
	"github.com/grctool/grctool/internal/requests"
	"github.com/grctool/grctool/internal/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFindEvidenceTaskResolvesAliases(t *testing.T) {
	tasks := []domain.EvidenceTask{{ID: "internal", ReferenceID: "ET-0001", ExternalIDs: map[string]string{"tugboat": "327992"}}}
	for _, ref := range []string{"ET-1", "327992"} {
		got := findEvidenceTask(tasks, ref)
		require.NotNil(t, got, ref)
		require.Equal(t, "ET-0001", got.ReferenceID)
	}
}

func TestCanonicalEvidenceTaskRef(t *testing.T) {
	tasks := []domain.EvidenceTask{{ReferenceID: "ET-0001", ExternalIDs: map[string]string{"tugboat": "327992"}}}
	for _, alias := range []string{"ET-1", "327992"} {
		require.Equal(t, "ET-0001", canonicalEvidenceTaskRef(tasks, alias))
	}
}

// The interval is the reason no window can be chosen, so review says that.
func TestReviewWindowNamesUnsupportedInterval(t *testing.T) {
	_, err := reviewWindow(&domain.EvidenceTask{ReferenceID: "ET-0001", CollectionInterval: "weekly"})
	require.ErrorContains(t, err, "weekly collection has no window label")
}

// What is already in a window may be the only copy of it, so collecting writes
// a new file beside it.
func TestToolCollectorNeverOverwritesEvidence(t *testing.T) {
	require.NoError(t, tools.RegisterTool(fixedTool{}))
	dir := t.TempDir()
	window := filepath.Join(dir, "evidence", "ET-0001", "2026-Q1")
	require.NoError(t, os.MkdirAll(window, 0o750))
	existing := filepath.Join(window, requests.ToolFileName(fixedTool{}.Name()))
	require.NoError(t, os.WriteFile(existing, []byte("earlier"), 0o600))

	_, runs, err := toolCollector{dataDir: dir}.Collect(context.Background(), "ET-0001", "2026-Q1", []string{fixedTool{}.Name()})
	require.NoError(t, err)
	kept, err := os.ReadFile(existing)
	require.NoError(t, err)
	assert.Equal(t, "earlier", string(kept))
	require.Len(t, runs, 1)
	require.NotEqual(t, filepath.Base(existing), runs[0].FileName())
	written, err := os.ReadFile(filepath.Join(window, runs[0].FileName()))
	require.NoError(t, err)
	assert.Equal(t, "new output", string(written))

	// The record dates the file it wrote, not the one that was there.
	at := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	require.NoError(t, requests.SaveCollections(dir, requests.Collections{Records: []requests.Collection{
		{TaskRef: "ET-0001", Window: "2026-Q1", CollectedAt: at, Tools: []string{fixedTool{}.Name()}, ToolRuns: runs},
	}}))
	times, err := requests.ReadCollectedTimes(dir, "ET-0001", "2026-Q1")
	require.NoError(t, err)
	_, dated := times.File(runs[0].FileName(), runs[0].SHA256)
	assert.True(t, dated)
	_, dated = times.File(filepath.Base(existing), runs[0].SHA256)
	assert.False(t, dated)
}

type fixedTool struct{}

func (fixedTool) Name() string                               { return "fixed-output-test-tool" }
func (fixedTool) Description() string                        { return "returns fixed output" }
func (fixedTool) GetClaudeToolDefinition() models.ClaudeTool { return models.ClaudeTool{} }
func (fixedTool) Execute(context.Context, map[string]interface{}) (string, *models.EvidenceSource, error) {
	return "new output", nil, nil
}

func TestFindEvidenceTaskPrefersExactStoredReference(t *testing.T) {
	tasks := []domain.EvidenceTask{
		{ID: "CUSTOM-7", ReferenceID: "ET-0001"},
		{ID: "2", ReferenceID: "CUSTOM-7"},
		{ID: "3", ReferenceID: "SOC-A"},
	}
	for _, ref := range []string{"CUSTOM-7", "SOC-A"} {
		got := findEvidenceTask(tasks, ref)
		require.NotNil(t, got, ref)
		require.Equal(t, ref, got.ReferenceID)
	}
}
