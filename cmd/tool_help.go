// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"
)

func installToolHelp() {
	toolCmd.SetHelpFunc(func(cmd *cobra.Command, args []string) {
		out := cmd.OutOrStdout()
		if cmd != toolCmd {
			// UsageString omits Long, which is where a tool describes itself.
			// Child help has to include it or `tool terraform-scanner --help`
			// never says Terraform.
			if long := strings.TrimSpace(cmd.Long); long != "" {
				fmt.Fprintln(out, long)
				fmt.Fprintln(out)
			} else if short := strings.TrimSpace(cmd.Short); short != "" {
				fmt.Fprintln(out, short)
				fmt.Fprintln(out)
			}
			fmt.Fprint(out, cmd.UsageString())
			return
		}
		fmt.Fprint(out, groupedToolHelp())
	})
}

// groupedToolHelp lists the tool commands under a category. It uses the cobra
// command tree, not the tool registry, so help does not construct tools or
// create their directories. A registry name that is not a command is omitted.
func groupedToolHelp() string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(toolCmd.Long))
	b.WriteString("\n\nRegistered tools by category:\n\n")

	groups := map[string][]*cobra.Command{}
	var categories []string
	children := toolCmd.Commands()
	for _, child := range children {
		if !child.IsAvailableCommand() {
			continue
		}
		category := toolCommandCategory(child.Name())
		if _, ok := groups[category]; !ok {
			categories = append(categories, category)
		}
		groups[category] = append(groups[category], child)
	}
	sort.Strings(categories)
	if len(categories) == 0 {
		b.WriteString("  (none registered)\n\n")
	}
	for _, category := range categories {
		items := groups[category]
		sort.Slice(items, func(i, j int) bool { return items[i].Name() < items[j].Name() })
		fmt.Fprintf(&b, "%s:\n", category)
		for _, item := range items {
			fmt.Fprintf(&b, "  %s\n", item.Name())
			if desc := strings.TrimSpace(item.Short); desc != "" {
				fmt.Fprintf(&b, "    %s\n", desc)
			}
		}
		b.WriteString("\n")
	}
	b.WriteString("\n")
	b.WriteString(toolCmd.UsageString())
	return b.String()
}

func toolCommandCategory(name string) string {
	switch {
	case strings.Contains(name, "terraform") || strings.Contains(name, "atmos"):
		return "terraform"
	case strings.HasPrefix(name, "github"):
		return "github"
	case strings.Contains(name, "google"):
		return "google"
	case strings.Contains(name, "evidence"):
		return "evidence"
	default:
		return "general"
	}
}

func unknownToolError(name string) error {
	for _, child := range toolMgmtCmd.Commands() {
		if child.Name() == name {
			return configError(fmt.Errorf("unknown tool %q; it is registered under tool-management, run 'grctool tool-management %s'", name, name))
		}
	}
	return configError(fmt.Errorf("unknown tool %q", name))
}
