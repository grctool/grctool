// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package testhelpers

import (
	"regexp"
	"strings"
)

// DriveMarkdownExport models the two conversion modes of the loopback Drive.
var fakeTableSeparator = regexp.MustCompile(`^\|[ |:\-]+\|$`)

func DriveMarkdownExport(source string, harsh bool) string {
	if harsh {
		return harshDriveMarkdown(source)
	}
	lines := strings.Split(strings.TrimSpace(source), "\n")
	revised := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimRight(line, " \t")
		if text, ok := strings.CutPrefix(line, "- "); ok {
			line = "* " + text
		}
		if fakeTableSeparator.MatchString(line) {
			cells := strings.Split(strings.Trim(line, "|"), "|")
			for j, cell := range cells {
				cell = strings.TrimSpace(cell)
				cells[j] = " " + strings.ReplaceAll(cell, strings.Trim(cell, ":"), "---") + " "
			}
			line = "|" + strings.Join(cells, "|") + "|"
		}
		if line == "" && len(revised) > 0 && revised[len(revised)-1] == "" {
			continue
		}
		revised = append(revised, strings.ReplaceAll(line, `\_`, `&#95;`))
	}
	return strings.Join(revised, "\n")
}

var driveOrderedItem = regexp.MustCompile(`(?m)^\d+\. `)
var driveHeading = regexp.MustCompile(`(?m)^(#+) (.*)$`)

// headings in bold, curly quotes, escaped dashes and underscores, lists renumbered and respaced, hard line ends
func harshDriveMarkdown(s string) string {
	s = driveHeading.ReplaceAllString(s, "$1 **$2** {#anchor}")
	s = regexp.MustCompile(`"([^"]*)"`).ReplaceAllString(s, "“$1”")
	s = strings.ReplaceAll(s, " - ", " \\- ")
	s = strings.ReplaceAll(s, "_", "\\_")
	s = regexp.MustCompile(`(?m)^(\s*)- `).ReplaceAllString(s, "$1* ")
	s = driveOrderedItem.ReplaceAllString(s, "1. ")
	s = strings.ReplaceAll(s, "|---|---|", "| :---- | :---- |")
	s = strings.ReplaceAll(s, "\n* ", "\n\n* ")
	return strings.ReplaceAll(s, "\n\n\n", "\n\n") + "\n"
}
