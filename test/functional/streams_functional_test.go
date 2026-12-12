// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every command that reads a workspace puts its result on stdout, so that
// "grctool ... > file" holds it, and a JSON result is nothing but JSON.
// Commands that need a provider or a network are not run here.
func TestReadCommandsPutTheirResultOnStdout(t *testing.T) {
	dir, window := layoutWorkspace(t)
	config, err := os.ReadFile(filepath.Join(dir, ".grctool.yaml"))
	require.NoError(t, err)
	writeWorkspaceFile(t, dir, ".grctool.yaml", string(config)+
		"evidence:\n  tools:\n    terraform:\n      enabled: true\n      scan_paths: [\""+filepath.Join(dir, "tf")+"/*.tf\"]\n")
	writeWorkspaceFile(t, dir, "tf/main.tf", "resource \"aws_s3_bucket\" \"logs\" {\n  bucket = \"logs\"\n}\n")
	writeWorkspaceFile(t, dir, "data/docs/controls/json/CC6.1_900.json",
		`{"id":"900","reference_id":"CC6.1","name":"Logical access","framework":"SOC2","external_ids":{"tugboat":"900"}}`)
	mustRun(t, dir, "policy", "add", "--name", "Access Control")
	mustRun(t, dir, "evidence", "generate", "ET-0001", "--window", window)
	mustRun(t, dir, "tool", "evidence-writer", "--task-ref", "ET-0001", "--title", "Review notes", "--content", "# Reviewed")

	text := []struct {
		command string
		want    string
	}{
		{"version", "grctool version"},
		{"agent-context", "evidence-workflow"},
		{"auth status", "Authentication Status"},
		{"config show", "lifecycle:"},
		{"config validate", "Overall Status"},
		{"control list", "Logical access"},
		{"control view CC6.1", "Control ID"},
		{"policy list", "Access Control"},
		{"policy view POL-0001", "Access Control"},
		{"evidence list", "Access review"},
		{"evidence view ET-0001", "# ET-0001"},
		{"evidence map ET-0001", "Tasks by Framework"},
		{"evidence collections --task ET-0001", "COLLECTED_AT"},
		{"evidence review ET-0001", "Evidence Review: ET-0001"},
		{"evidence evaluate ET-0001 --window " + window, "Overall"},
		{"evidence verify-downloads", "No retrieved evidence files checked"},
		{"evidence package --period now --dry-run", "AR-0001"},
		{"index list", "Logical access"},
		{"index lookup --provider tugboat --external-id 900", "CC6.1"},
		{"lifecycle status", "policy Lifecycle"},
		{"provider status", "No providers registered"},
		{"request list --period now", "AR-0001"},
		{"request coverage --period now", "AR-0001"},
		{"request suggest --period now", "REQUEST"},
		{"schedule list", "No schedules configured"},
		{"schedule status", "Overdue"},
		{"status", "Evidence Status Dashboard"},
		{"status task ET-0001", "ET-0001: Access review"},
		{"status scan", "Scan complete"},
		{"sync audit-log", "No sync audit entries"},
		{"sync status", "Sync Status"},
		{"sync summary", "Sync Summary"},
		{"sync validate", "Sync Validation Results"},
		{"validate-data", "DATA VALIDATION REPORT"},
		{"terraform-index status", "No index found"},
	}
	for _, tt := range text {
		t.Run(tt.command, func(t *testing.T) {
			stdout, stderr, code := runGrctool(t, dir, strings.Fields(tt.command)...)
			assert.Equal(t, 0, code, "stderr: %s", stderr)
			assert.Contains(t, stdout, tt.want, "stderr: %s", stderr)
		})
	}

	machine := []string{
		"evidence collections --task ET-0001 --output json",
		"index list --json",
		"index lookup --provider tugboat --external-id 900 --json",
		"lifecycle status --output json",
		"provider status --json",
		"request list --period now --output json",
		"request coverage --period now --output json",
		"request suggest --period now --output json",
		"schedule status --output json",
		"sync audit-log --json",
		"sync status --json",
		"sync validate --json",
		"validate-data --json",
		"tool list",
		"tool stats",
		"tool evidence-task-list",
		"tool evidence-task-details --task-ref ET-0001",
		"tool evidence-relationships --task-ref ET-0001",
		"tool control-summary-generator --task-ref ET-0001 --control-id 900",
		"tool policy-summary-generator --task-ref ET-0001 --policy-id POL-0001",
		"tool prompt-assembler --task-ref ET-0001",
		"tool docs-reader --query access",
		"tool name-generator --document-type control --reference-id CC6.1",
		"tool context summary --output-dir " + filepath.Join(dir, "context"),
		"tool terraform-scanner",
		"tool terraform-hcl-parser --scan-paths " + filepath.Join(dir, "tf", "*.tf"),
		"tool atmos-stack-analyzer",
		"tool-management evidence-validator --task-ref ET-0001",
		"tool-management grctool-run --command control --args list",
		"tool-management storage-read --path docs/controls/json/CC6.1_900.json",
	}
	for _, command := range machine {
		t.Run(command, func(t *testing.T) {
			// A tool that fails still answers in JSON, so the exit code is
			// not part of what is checked here.
			stdout, stderr, _ := runGrctool(t, dir, strings.Fields(command)...)
			assert.True(t, json.Valid([]byte(stdout)), "stdout is not JSON: %q\nstderr: %s", stdout, stderr)
		})
	}

	t.Run("grctool-run returns what the command printed", func(t *testing.T) {
		stdout := mustRun(t, dir, "tool-management", "grctool-run", "--command", "control", "--args", "list")
		assert.Contains(t, stdout, "Logical access")
	})
}
