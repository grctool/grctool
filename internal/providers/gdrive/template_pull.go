// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package gdrive

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/grctool/grctool/internal/domain"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	mdtext "github.com/yuin/goldmark/text"
)

// The first alternatives consume Markdown constructs before the variable alternatives.
var templateToken = regexp.MustCompile("(?m)^[ \\t]*(?:[-+*]|[0-9]+[.)])[ \\t]+\\[[xX ]\\]|`+[^`]*`+|\\\\.|!?\\[[^\\]\\n]*\\](?:\\([^\\n]*?\\)|\\[[^\\]\\n]*\\]|:)|!\\[[^\\]\\n]*\\]|\\[\\^[^\\]\\n]*\\]|\\{\\{([^{}\\n]+)\\}\\}|\\[([^\\]\\n]+)\\]")
var referenceDefinition = regexp.MustCompile(`(?m)^ {0,3}\[([^\]\n]+)\]:`)

func markdownCodeRanges(source string) []mdtext.Segment {
	reader := mdtext.NewReader([]byte(source))
	document := goldmark.DefaultParser().Parse(reader)
	var ranges []mdtext.Segment
	_ = ast.Walk(document, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering && (node.Kind() == ast.KindCodeBlock || node.Kind() == ast.KindFencedCodeBlock) {
			lines := node.Lines()
			for i := 0; i < lines.Len(); i++ {
				ranges = append(ranges, lines.At(i))
			}
		}
		return ast.WalkContinue, nil
	})
	return ranges
}

type templateBinding struct {
	start, end  int
	name, value string
}

func (p *GDriveSyncProvider) templateBindings(source string) ([]templateBinding, error) {
	if p.variables == nil || !strings.ContainsAny(source, "{[") {
		return nil, nil
	}
	code := markdownCodeRanges(source)
	inCode := func(offset int) bool {
		return slices.ContainsFunc(code, func(segment mdtext.Segment) bool {
			return segment.Start <= offset && offset < segment.Stop
		})
	}
	references := make(map[string]bool)
	for _, match := range referenceDefinition.FindAllStringSubmatchIndex(source, -1) {
		if !inCode(match[0]) {
			references[strings.ToLower(strings.Join(strings.Fields(source[match[2]:match[3]]), " "))] = true
		}
	}
	var bindings []templateBinding
	for _, hit := range templateToken.FindAllStringSubmatchIndex(source, -1) {
		if inCode(hit[0]) {
			continue
		}
		start, stop := hit[2], hit[3]
		if start < 0 {
			start, stop = hit[4], hit[5]
			if start < 0 || references[strings.ToLower(strings.Join(strings.Fields(source[start:stop]), " "))] {
				continue
			}
		}
		name := strings.TrimSpace(source[start:stop])
		value, known := p.variables[name]
		if !known {
			if hit[2] >= 0 {
				bindings = append(bindings, templateBinding{hit[0], hit[1], name, ""})
				return bindings, fmt.Errorf("missing variable: %s", name)
			}
			continue
		}
		bindings = append(bindings, templateBinding{hit[0], hit[1], name, value})
	}
	return bindings, nil
}

func (p *GDriveSyncProvider) expandTemplate(source string) (string, []string, error) {
	bindings, err := p.templateBindings(source)
	var names []string
	for _, binding := range bindings {
		names = append(names, binding.name)
	}
	if err != nil {
		return source, names, err
	}
	return renderBindings(source, bindings), names, nil
}

func renderBindings(source string, bindings []templateBinding) string {
	if len(bindings) == 0 {
		return source
	}
	var result strings.Builder
	end := 0
	for _, binding := range bindings {
		result.WriteString(source[end:binding.start])
		result.WriteString(binding.value)
		end = binding.end
	}
	result.WriteString(source[end:])
	return result.String()
}

// mergeTemplate restores variables only in unchanged complete lines outside
// the changed block. Repeated lines, multi-line expansions and edits to a
// variable's line are ambiguous and require a conflict decision.
func (p *GDriveSyncProvider) mergeTemplate(raw, remote string) (string, []string) {
	rendered, variables, err := p.expandTemplate(raw)
	if len(variables) == 0 {
		return remote, nil
	}
	names := make(map[string]bool)
	for _, name := range variables {
		names[name] = true
	}
	if err != nil {
		return remote, slices.Sorted(maps.Keys(names))
	}
	if strings.TrimSpace(rendered) == strings.TrimSpace(remote) {
		return raw, nil
	}

	source := strings.Split(raw, "\n")
	old := strings.Split(rendered, "\n")
	next := strings.Split(remote, "\n")
	if len(source) != len(old) {
		return remote, slices.Sorted(maps.Keys(names))
	}
	head, tail := 0, 0
	for head < min(len(old), len(next)) && old[head] == next[head] {
		head++
	}
	for tail < min(len(old), len(next))-head && old[len(old)-1-tail] == next[len(next)-1-tail] {
		tail++
	}

	var lost []string
	for index, line := range source {
		if line == old[index] {
			continue
		}
		expanded, tokens, expandErr := p.expandTemplate(line)
		if len(tokens) == 0 {
			continue
		}
		target := index
		if index >= len(old)-tail {
			target += len(next) - len(old)
		}
		preserved := (index < head || index >= len(old)-tail) &&
			lineCount(old, old[index]) == 1 && lineCount(next, old[index]) == 1
		if preserved {
			preserved = expandErr == nil && expanded == old[index]
		}
		if preserved {
			next[target] = line
			continue
		}
		lost = append(lost, tokens...)
	}
	merged := strings.Join(next, "\n")
	check, _, err := p.expandTemplate(merged)
	if err != nil || check != remote {
		return remote, slices.Sorted(maps.Keys(names))
	}
	slices.Sort(lost)
	return merged, slices.Compact(lost)
}

func lineCount(lines []string, value string) int {
	count := 0
	for _, line := range lines {
		if line == value {
			count++
		}
	}
	return count
}

// MergeExportedPolicy applies edits relative to the last Markdown export.
// The engine supplies the separately stored remote copy for this comparison.
func (p *GDriveSyncProvider) MergeExportedPolicy(local, remote *domain.Policy, previous map[string]string) (*domain.Policy, []string, error) {
	merged := *local
	merged.Content = withLineEnding(remote.Content, lineEnding(local.Content))
	var titleLost []string
	if remote.Name != previous["title"] {
		merged.Name, titleLost = p.mergeTemplate(local.Name, remote.Name)
	}
	body, bodyLost, err := p.mergeExportedBlocks(local.Content, previous["content"], remote.Content)
	if err == nil {
		merged.Content = body
	}
	lost := append(titleLost, bodyLost...)
	slices.Sort(lost)
	return &merged, slices.Compact(lost), err
}

func matchesExportedBlock(local, remote string) bool {
	if equivalentMarkdown(local, remote) {
		return true
	}
	lines := strings.Split(local, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " \t\r")
	}
	return equivalentMarkdown(strings.Join(lines, "\n"), remote)
}
