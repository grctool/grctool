// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGenerate_PromptListsLinkedControlsAndPolicies(t *testing.T) {
	dir := linkWorkspace(t)
	// More controls than the old list cut off at, and one that is not linked.
	for i := 1; i <= 7; i++ {
		ref := fmt.Sprintf("CC7.%d", i)
		mustRun(t, dir, "control", "add", "--ref", ref, "--name", "Monitoring "+ref, "--framework", "SOC2",
			"--description", "Alerts are reviewed for "+ref)
		if i < 7 {
			mustRun(t, dir, "control", "link", ref, "--task", "ET-0001", "--policy", "POL-0001")
		}
	}
	mustRun(t, dir, "evidence", "generate", "ET-0001", "--window", "2026-Q4")
	prompts, err := filepath.Glob(filepath.Join(dir, "data", "evidence", "*ET-0001*", "2026-Q4", ".context", "assembly-prompt.md"))
	require.NoError(t, err)
	require.Len(t, prompts, 1)
	body, err := os.ReadFile(prompts[0])
	require.NoError(t, err)
	prompt := string(body)
	for i := 1; i <= 6; i++ {
		ref := fmt.Sprintf("CC7.%d", i)
		assert.Contains(t, prompt, fmt.Sprintf("**[%s] Monitoring %s** - Alerts are reviewed for %s", ref, ref, ref))
	}
	assert.NotContains(t, prompt, "CC7.7")
	assert.Contains(t, prompt, "**[POL-0001] Access Control Policy**")
}
