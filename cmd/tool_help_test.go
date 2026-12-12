// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestToolHelp_GroupsRegisteredTools(t *testing.T) {
	help := groupedToolHelp()
	assert.Contains(t, help, "Registered tools by category")
	assert.Contains(t, help, "terraform:")
	assert.Contains(t, help, "terraform-scanner")
	assert.NotContains(t, help, "terraform-security-indexer")
	assert.Contains(t, help, "Global Flags")

	// Every category heading is followed by at least one tool name.
	sections := strings.Split(help, "Registered tools by category:")
	require.Len(t, sections, 2)
	assert.NotContains(t, sections[1], "(none registered)")
}

func TestToolHelp_DoesNotCreateDirectories(t *testing.T) {
	dir := t.TempDir()
	oldWd, err := os.Getwd()
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.Chdir(oldWd) })
	require.NoError(t, os.Chdir(dir))

	help := groupedToolHelp()
	assert.Contains(t, help, "Flags")
	assert.Contains(t, help, "Global Flags")
	_, err = os.Stat(filepath.Join(dir, "data"))
	assert.True(t, os.IsNotExist(err))
	_, err = os.Stat(filepath.Join(dir, ".cache"))
	assert.True(t, os.IsNotExist(err))
}

func TestToolCommandHelp_IncludesLongDescription(t *testing.T) {
	var buf bytes.Buffer
	terraformEnhancedCmd.SetOut(&buf)
	terraformEnhancedCmd.SetErr(&buf)
	require.NoError(t, terraformEnhancedCmd.Help())

	out := buf.String()
	assert.Contains(t, out, "Terraform")
	assert.Contains(t, out, "scan")
	assert.Contains(t, out, "--pattern")
}

func TestUnknownToolError_NamesToolManagement(t *testing.T) {
	managed := unknownToolError("storage-read")
	require.Error(t, managed)
	assert.Contains(t, managed.Error(), "tool-management")
	assert.Contains(t, managed.Error(), "storage-read")

	other := unknownToolError("nope")
	require.Error(t, other)
	assert.Contains(t, other.Error(), "unknown tool")
	assert.NotContains(t, other.Error(), "tool-management")
}
