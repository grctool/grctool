// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// toolWorkspace has an access task with a control and a policy, and Terraform
// code.
func toolWorkspace(t *testing.T) string {
	t.Helper()
	dir := providerFreeWorkspace(t)
	write := func(path, content string) {
		path = filepath.Join(dir, path)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	}
	soon := time.Now().AddDate(0, 0, 3).Format(time.RFC3339)
	past := time.Now().AddDate(0, 0, -3).Format(time.RFC3339)
	write("data/docs/evidence_tasks/json/ET-0201_201_task.json", fmt.Sprintf(`{"id":"201","reference_id":"ET-0201","name":"GitHub repository access and Terraform infrastructure policy",
		"description":"Show who has access","guidance":"Collect:\n- Export the member list\n- Show the review","framework":"SOC2","category":"Infrastructure","next_due":%q,"controls":["901"]}`, soon))
	write("data/docs/evidence_tasks/json/ET-0202_202_task.json", fmt.Sprintf(`{"id":"202","reference_id":"ET-0202","name":"Late review","description":"d","next_due":%q}`, past))
	write("data/docs/controls/json/CC6.1_901.json", `{"id":"901","reference_id":"CC6.1","name":"Logical access to production systems","description":"Access is limited.\n\n- Access needs approval\n- Access is reviewed each quarter","framework":"SOC2","framework_codes":[{"code":"CC6.1","framework":"SOC2"}]}`)
	write("code/main.tf", "resource \"aws_kms_key\" \"orders\" {\n  enable_key_rotation = true\n}\n")
	return dir
}

var promptCommand = regexp.MustCompile("grctool( [a-z][a-z0-9-]*)+")

// requireRunnable runs the help of every command that a text names, with the
// flags it is named with. A parent command answers for a name that does not
// exist, so the usage line must name the whole command.
func requireRunnable(t *testing.T, dir, text string) []string {
	t.Helper()
	seen := map[string]bool{}
	var list []string
	text = regexp.MustCompile(`\\\n\s*`).ReplaceAllString(text, "")
	for _, line := range strings.Split(text, "\n") {
		for _, at := range promptCommand.FindAllStringIndex(line, -1) {
			code := strings.Count(line[:at[0]], "`")%2 == 1 || strings.TrimSpace(line[:at[0]]) == ""
			if !code {
				continue // a sentence about grctool
			}
			rest, _, _ := strings.Cut(line[at[1]:], "`")
			rest, _, _ = strings.Cut(rest, "|") // the next command has its own flags
			command := line[at[0]:at[1]]
			key := command + rest
			if seen[key] {
				continue
			}
			seen[key] = true
			list = append(list, command)
			stdout, stderr, status := runGrctool(t, dir, append(strings.Fields(command)[1:], "--help")...)
			require.Equal(t, 0, status, "%s: %s", command, stderr)
			help := stdout + stderr
			usage := regexp.MustCompile(`Usage:\n  (grctool[^\[<\n]*)`).FindStringSubmatch(help)
			require.NotNil(t, usage, "%s has no usage line:\n%s", command, help)
			path := strings.TrimSpace(usage[1])
			assert.True(t, command == path || strings.HasPrefix(command, path+" ") && regexp.MustCompile(regexp.QuoteMeta(path)+` (\[[a-eg-z]|<)`).MatchString(help), "%q is not a command; the help is for %q", command, path)
			assert.False(t, strings.Contains(help, "Available Commands:") && command != path, "%q is not a command of %q", command, path)
			for _, flag := range regexp.MustCompile(`--[a-z][a-z-]*`).FindAllString(rest, -1) {
				assert.True(t, strings.Contains(help, flag), "%s does not have %s", command, flag)
			}
		}
	}
	return list
}

func TestGeneratedPrompts_NameOnlyRunnableCommands(t *testing.T) {
	dir := toolWorkspace(t)
	stdout := mustRun(t, dir, "tool", "prompt-assembler", "--task-ref", "ET-0201", "--context-level", "comprehensive", "--save-to-file=false")
	var envelope struct {
		Data struct {
			Result string `json:"result"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &envelope), "%s", stdout)
	var prompt struct {
		Text string `json:"prompt_text"`
	}
	require.NoError(t, json.Unmarshal([]byte(envelope.Data.Result), &prompt))
	commands := requireRunnable(t, dir, prompt.Text)
	for _, want := range []string{"grctool tool terraform-scanner", "grctool tool github-permissions", "grctool tool docs-reader", "grctool tool google-workspace"} {
		assert.Contains(t, commands, want)
	}
	assertNone(t, prompt.Text, "terraform_analyzer", "github-enhanced", "tugboat-sync-wrapper", "--output json")

	generated := mustRun(t, dir, "evidence", "generate", "ET-0201", "--window", "2026-Q3")
	requireRunnable(t, dir, generated)
	files := 0
	require.NoError(t, filepath.Walk(filepath.Join(dir, "data", "evidence"), func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || filepath.Ext(path) != ".md" {
			return err
		}
		files++
		content, err := os.ReadFile(path)
		require.NoError(t, err)
		requireRunnable(t, dir, string(content))
		return nil
	}))
	require.GreaterOrEqual(t, files, 2)

	// What status suggests can be run too.
	status := mustRun(t, dir, "status", "task", "ET-0201")
	assertNone(t, status, "terraform-security-analyzer", "terraform-security-indexer")

	var listed struct {
		Data struct {
			Tools []struct{ Name, Command string } `json:"tools"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(mustRun(t, dir, "tool", "list")), &listed))
	for _, tool := range listed.Data.Tools {
		if tool.Command != "" {
			require.Equal(t, []string{tool.Command}, requireRunnable(t, dir, "`"+tool.Command+"`"))
		}
	}

	// The guides init writes come from the same list.
	mustRun(t, dir, "init", "--output", filepath.Join(dir, "other.yaml"))
	guide, err := os.ReadFile(filepath.Join(dir, "CLAUDE.md"))
	require.NoError(t, err)
	requireRunnable(t, dir, string(guide)+readTree(t, filepath.Join(dir, ".grctool", "docs")))
}

func TestEvidenceGenerate_NamesToolsThatGaveNothing(t *testing.T) {
	dir := toolWorkspace(t)
	stdout, stderr, code := runGrctool(t, dir, "evidence", "generate", "ET-0201", "--window", "2026-Q3", "--with-tool-data", "--tools", "terraform-scanner,no-such-tool")
	require.Equal(t, 0, code, "%s", stderr)
	assertAll(t, stdout+stderr, "these tools gave no evidence", "no-such-tool", "terraform-scanner")
}
