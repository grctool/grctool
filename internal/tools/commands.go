// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package tools

import "strings"

// commands maps a registry name to the command that runs that tool. A registry
// name that is not here has no command. Every text that tells a person or an
// agent what to run takes it from here: the guide, the prompts, the suggestions.
var commands = func() map[string]string {
	all := map[string]string{"tugboat-sync-wrapper": "grctool tool-management tugboat-sync"}
	for _, name := range []string{"evidence-generator", "evidence-validator", "grctool-run", "storage-read", "storage-write"} {
		all[name] = "grctool tool-management " + name
	}
	for _, name := range []string{
		"atmos-stack-analyzer", "control-summary-generator", "docs-reader", "evidence-relationships",
		"evidence-task-details", "evidence-task-list", "evidence-writer", "github-deployment-access",
		"github-permissions", "github-review-analyzer", "github-searcher", "github-security-features",
		"github-workflow-analyzer", "google-workspace", "name-generator", "policy-summary-generator",
		"prompt-assembler", "terraform-hcl-parser", "terraform-scanner",
	} {
		all[name] = "grctool tool " + name
	}
	return all
}()

// CommandFor returns the command that runs a registered tool, or "" if it has
// none.
func CommandFor(name string) string { return commands[name] }

// collectors start the names of the tools that read evidence from a source.
var collectors = []string{"atmos-", "docs-reader", "github-", "google-workspace", "terraform-", "evidence-relationships", "evidence-task-details"}

// EvidenceCommands lists the registered tools that have a command and read
// evidence or its context.
func EvidenceCommands() []ToolInfo {
	var list []ToolInfo
	for _, info := range ListTools() {
		if info.Command == "" {
			continue
		}
		for _, prefix := range collectors {
			if strings.HasPrefix(info.Name, prefix) {
				list = append(list, info)
				break
			}
		}
	}
	return list
}
