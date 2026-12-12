// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package submission

import (
	"bufio"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/grctool/grctool/internal/naming"

	"github.com/grctool/grctool/internal/models"
	"github.com/grctool/grctool/internal/services/validation"
	"github.com/grctool/grctool/internal/storage"
)

// Markdown narratives can cite source files or links. Binary evidence and raw
// tool data are themselves source material and have no narrative structure.
type narrativeQualityRule struct{}

var (
	placeholderText = regexp.MustCompile(`(?i)\b(TODO|TBD|PLACEHOLDER|FIXME|XXX)\b`)
	evidenceField   = regexp.MustCompile(`(?i)^\s*(?:[-*]\s+)?\**(task(?: reference)?|collected(?: date)?|period|evidence|sources?|references?)\**\s*:\**\s*(.*)$`)
	evidenceLink    = regexp.MustCompile(`\[[^\]]+\]\([^)]+\)`)
)

func (narrativeQualityRule) Validate(_, _ string, files []models.EvidenceFileRef, store *storage.Storage) validation.EvidenceValidationRuleResult {
	result := validation.EvidenceValidationRuleResult{
		Check: models.ValidationCheck{Code: "NARRATIVE_QUALITY", Name: "Evidence Narrative Quality", Severity: "warning", Status: "passed"},
	}
	for _, file := range files {
		if !strings.EqualFold(filepath.Ext(file.Filename), ".md") {
			continue
		}
		result.Warnings = append(result.Warnings, narrativeWarnings(filepath.Join(store.GetBaseDir(), file.RelativePath), file.Filename)...)
	}
	if len(result.Warnings) > 0 {
		result.Check.Status = "warning"
		result.Check.Message = fmt.Sprintf("Found %d evidence narrative issue(s)", len(result.Warnings))
	}
	return result
}

func narrativeWarnings(path, filename string) []models.ValidationError {
	var warnings []models.ValidationError
	warn := func(code, message string) {
		warnings = append(warnings, models.ValidationError{Code: code, Severity: "warning", Field: filename, Message: message})
	}
	file, err := naming.OpenRegularFile(path)
	if err != nil {
		warn("NARRATIVE_UNREADABLE", fmt.Sprintf("Unable to read evidence narrative: %v", err))
		return warnings
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 4096), 1024*1024)
	var cited, placeholder bool
	for scanner.Scan() {
		line := scanner.Text()
		placeholder = placeholder || placeholderText.MatchString(line)
		cited = cited || evidenceLink.MatchString(line)
		field := evidenceField.FindStringSubmatch(line)
		if len(field) == 0 {
			continue
		}
		value := strings.Trim(field[2], " *_`\t")
		if value == "" {
			warn("NARRATIVE_EMPTY_FIELD", fmt.Sprintf("Fill in the %s field", field[1]))
		} else if label := strings.ToLower(field[1]); strings.HasPrefix(label, "source") || strings.HasPrefix(label, "reference") {
			cited = true
		}
	}
	if err := scanner.Err(); err != nil {
		warn("NARRATIVE_UNREADABLE", fmt.Sprintf("Unable to read evidence narrative: %v", err))
	}
	if placeholder {
		warn("NARRATIVE_PLACEHOLDER", "Replace placeholder text with evidence")
	}
	if !cited {
		warn("NARRATIVE_MISSING_SOURCE", "Cite the evidence sources with a source field or Markdown link")
	}
	return warnings
}
