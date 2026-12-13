// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNameGeneratorHelp_ClaimsNoModel(t *testing.T) {
	dir := providerFreeWorkspace(t)
	help := mustRun(t, dir, "tool", "name-generator", "--help")
	assert.NotContains(t, help, "Claude AI")
	assert.Contains(t, help, "It calls no model")
	list := mustRun(t, dir, "tool", "list")
	assert.NotContains(t, list, "using Claude AI")
}

// Registry names that no command runs.
var toolsWithoutACommand = []string{
	"github-enhanced", "terraform-evidence-query", "terraform-query-interface", "terraform-security-analyzer",
	"terraform-security-indexer", "terraform_analyzer", "terraform_snippets", "terraform-snippets", "tugboat-sync-wrapper",
}

func TestGeneratedGuides_ListOnlyRunnableTools(t *testing.T) {
	dir := t.TempDir()
	_, stderr, code := runGrctoolBare(t, dir, "init")
	require.Equal(t, 0, code, stderr)
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join(dir, name))
		require.NoError(t, err)
		return string(data)
	}
	claude := read("CLAUDE.md")
	capabilities := read(".grctool/docs/tool-capabilities.md")
	for name, guide := range map[string]string{"CLAUDE.md": claude, "tool-capabilities.md": capabilities} {
		for _, tool := range toolsWithoutACommand {
			assert.NotContains(t, guide, tool, "%s names %s", name, tool)
		}
		assert.NotContains(t, guide, "--dry-run\n```", "%s: tools have no --dry-run flag", name)
	}

	section := claude[strings.Index(claude, "### Available Tools by Category"):]
	section = section[:strings.Index(section, "## 🏷️")]
	listed := map[string]bool{}
	for _, match := range regexp.MustCompile("(?m)^- `([^`]+)`").FindAllStringSubmatch(section, -1) {
		command := match[1]
		require.True(t, strings.HasPrefix(command, "grctool "), "%q is not a command", command)
		listed[command] = true
		help := mustRun(t, dir, append(strings.Fields(command)[1:], "--help")...)
		assert.Contains(t, help, "Usage:\n  "+command+" [flags]", "%q does not run", command)
	}
	assert.Contains(t, claude, "List all 25 ", "the count is of the tools listed")

	// Every tool command is listed. These three describe the tools.
	for _, parent := range []string{"tool", "tool-management"} {
		help := mustRun(t, dir, parent, "--help")
		commands := help[strings.Index(help, "Available Commands:"):strings.Index(help, "\nFlags:")]
		for _, match := range regexp.MustCompile(`(?m)^  (\S+)`).FindAllStringSubmatch(commands, -1) {
			switch match[1] {
			case "context", "list", "stats":
			default:
				assert.True(t, listed["grctool "+parent+" "+match[1]], "grctool %s %s is not listed", parent, match[1])
			}
		}
	}
}
