// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStorageFollowup_IgnoredPathsAreReported(t *testing.T) {
	dir := t.TempDir()
	writeWorkspaceFile(t, dir, ".grctool.yaml", `storage:
  data_dir: ./data
  paths:
    docs: records
    evidence: elsewhere
    prompts: alternative_prompts
    cache: alternative_cache
    prompt_cache: unused_prompt_cache
    summary_cache: unused_summary_cache
    tool_cache: unused_tool_cache
    relationship_cache: unused_relationship_cache
    validation_cache: unused_validation_cache
`)
	_, stderr, code := runGrctool(t, dir, "status")
	require.Equal(t, 0, code)
	for _, key := range []string{"evidence", "prompts", "cache", "prompt_cache", "summary_cache",
		"tool_cache", "relationship_cache", "validation_cache"} {
		assert.Contains(t, stderr, "storage.paths."+key+" is ignored")
	}
	assert.NotContains(t, stderr, "storage.paths.docs is ignored")
	assert.Contains(t, stderr, filepath.Join(dir, "data", "evidence"))
	assert.Contains(t, stderr, "link that whole folder")
	mustRun(t, dir, "policy", "add", "--name", "Access policy")
	records, err := filepath.Glob(filepath.Join(dir, "data", "records", "policies", "json", "*.json"))
	require.NoError(t, err)
	assert.Len(t, records, 1)
	stdout, stderr, code := runGrctool(t, dir, "config", "validate")
	require.Equal(t, 0, code, "%s\n%s", stdout, stderr)
	assert.Contains(t, stdout+stderr, "Storage Configuration: storage.paths.evidence is ignored")
}
