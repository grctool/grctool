// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package tools

import (
	"encoding/json"
	"regexp"
	"strings"
)

var (
	listItem   = regexp.MustCompile(`^\s*(?:[-*•]|\d+[.)])\s+(.+)$`)
	headerLine = regexp.MustCompile(`^#{1,6}\s+(.+)$`)
)

// firstParagraph returns the first paragraph of a stored text.
func firstParagraph(text string) string {
	for _, paragraph := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n\n") {
		paragraph = strings.TrimSpace(paragraph)
		if paragraph != "" && !headerLine.MatchString(paragraph) {
			return strings.Join(strings.Fields(paragraph), " ")
		}
	}
	return ""
}

// listItems returns the list items of a stored text. A text without a list
// gives none; nothing is made up in their place.
func listItems(text string) []string { return matchingLines(listItem, text) }

// headings returns the Markdown headings of a stored text.
func headings(text string) []string { return matchingLines(headerLine, text) }

func matchingLines(pattern *regexp.Regexp, text string) []string {
	items := []string{}
	for _, line := range strings.Split(text, "\n") {
		if match := pattern.FindStringSubmatch(strings.TrimRight(line, "\r")); match != nil {
			items = append(items, strings.TrimSpace(match[1]))
		}
	}
	return items
}

// asJSON writes plain data, for which encoding cannot fail.
func asJSON(value interface{}) string {
	data, err := json.Marshal(value)
	if err != nil {
		return "null"
	}
	return string(data)
}
