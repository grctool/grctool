// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

// Package notevidence recognizes files that earlier versions stored among the
// evidence, but that hold none. Evaluation, validation, review and update all
// ask it, so that they agree.
package notevidence

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/grctool/grctool/internal/tools/github"
)

// FailedAdvice says what to do about a report of a collection that failed.
const FailedAdvice = "this file is not complete evidence: evidence-generator wrote it although a tool had failed. Delete the file and collect it again"

// failedSource is how evidence-generator describes a source that failed. The
// words NOT COLLECTED came after v0.0.5.
var (
	failedSource   = regexp.MustCompile(`^(NOT COLLECTED\. )?Tool \S+ failed: `)
	failedMarkdown = regexp.MustCompile(`(?m)^### \d+\. .*\n\n\*\*Resource:\*\* (NOT COLLECTED\. )?Tool \S+ failed: `)
	// A report that a person wrote can have the same title and quote a failure.
	generated = regexp.MustCompile(`^# Evidence for Task .*\n\n\*\*Generated:\*\* \d{4}-\d\d-\d\d \d\d:\d\d:\d\d\n`)
	failedRow = regexp.MustCompile(`(?m)^\d+,[^,"\n]*,"(NOT COLLECTED\. )?Tool \S+ failed: `)
)

// Reason says why a stored file is no evidence. It is empty for any other file.
func Reason(content []byte) string {
	switch {
	case github.IsPlaceholder(content):
		return github.PlaceholderAdvice
	case failedCollection(content, 3):
		return FailedAdvice
	}
	return ""
}

// failedCollection looks at each form in which evidence-generator reports: the
// three output formats, its JSON answer, and that answer as a command prints it.
func failedCollection(content []byte, depth int) bool {
	content = bytes.TrimSpace(bytes.ReplaceAll(content, []byte("\r\n"), []byte("\n")))
	if depth == 0 || !bytes.Contains(content, []byte("failed: ")) {
		return false
	}
	switch {
	case bytes.HasPrefix(content, []byte("# Evidence for Task ")):
		return generated.Match(content) && failedMarkdown.Match(content)
	case bytes.HasPrefix(content, []byte("Source,Type,Description,Content,Metadata")):
		return failedRow.Match(content)
	case !bytes.HasPrefix(content, []byte("{")):
		return false
	}
	var report struct {
		Synthesis *string `json:"synthesis"`
		Sources   []struct {
			Resource string `json:"resource"`
			Metadata struct {
				Success *bool `json:"success"`
			} `json:"metadata"`
		} `json:"sources"`
		Result string `json:"result"`
		Data   struct {
			Result string `json:"result"`
		} `json:"data"`
	}
	if json.Unmarshal(content, &report) != nil {
		return false
	}
	if report.Synthesis != nil {
		for _, source := range report.Sources {
			if failedSource.MatchString(source.Resource) && source.Metadata.Success != nil && !*source.Metadata.Success {
				return true
			}
		}
		return false
	}
	inner := report.Result
	if strings.TrimSpace(inner) == "" {
		inner = report.Data.Result
	}
	return failedCollection([]byte(inner), depth-1)
}
