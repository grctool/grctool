// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"encoding/json"
	"slices"
	"strings"
)

// placeholders are the whole reports of five GitHub tools before v0.1.0. They
// hold nothing that was read from GitHub.
var placeholders = []string{
	"Detailed permissions report", "Permission matrix report", "Access summary report",
	"Detailed deployment report", "Deployment matrix report", "Deployment summary report",
	"Detailed security features report", "Security features matrix", "Security features summary",
	"Workflow analysis report", "Review analysis report",
}

// PlaceholderAdvice says what to do about such a report.
const PlaceholderAdvice = "this file holds no evidence: a GitHub tool before v0.1.0 wrote a fixed text in place of its report. Delete the file and collect it again"

// IsPlaceholder reports whether a stored file is such a report, as text or in
// the JSON that the tool command prints.
func IsPlaceholder(content []byte) bool {
	if len(content) > 64<<10 {
		return false
	}
	text := strings.TrimSpace(string(content))
	if strings.HasPrefix(text, "{") {
		var printed struct {
			Result string `json:"result"`
			Data   struct {
				Result string `json:"result"`
			} `json:"data"`
		}
		if json.Unmarshal(content, &printed) != nil {
			return false
		}
		if text = strings.TrimSpace(printed.Data.Result); text == "" {
			text = strings.TrimSpace(printed.Result)
		}
	}
	return slices.Contains(placeholders, text)
}
