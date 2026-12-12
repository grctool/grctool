// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package gdrive

import (
	"fmt"
	"html"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	atxHeading    = regexp.MustCompile(`^([ \t]*)(#{1,6})([ \t]+)(.*)$`)
	listItem      = regexp.MustCompile(`^([ \t]*)(\\?[-+*]|[0-9]+[.)])([ \t]+)(.*)$`)
	headingAnchor = regexp.MustCompile(`[ \t]+\{#[^{}[:space:]]+\}[ \t]*$`)
	tableDivider  = regexp.MustCompile(`^[ \t]*\|?[ \t]*:?-+:?[ \t]*(?:\|[ \t]*:?-+:?[ \t]*)+\|?[ \t]*$`)
)

type markdownBlock struct {
	text, gap string
	kind      string
	line      int
}

// lineEnding is the line ending most lines of a text have.
func lineEnding(text string) string {
	crlf := strings.Count(text, "\r\n")
	if crlf > strings.Count(text, "\n")-crlf {
		return "\r\n"
	}
	return "\n"
}

// withLineEnding gives every line of a text the same ending.
func withLineEnding(text, ending string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if ending == "\n" {
		return text
	}
	return strings.ReplaceAll(text, "\n", ending)
}

// markdownBlocks stores the local text and its following whitespace verbatim.
// A list item and a table row each supply their own alignment point.
func markdownBlocks(source string) (string, []markdownBlock) {
	type span struct {
		start, end, line int
		kind             string
	}
	lines := strings.SplitAfter(source, "\n")
	var spans []span
	var current span
	var fence string
	flush := func() {
		if current.kind != "" {
			spans = append(spans, current)
			current = span{}
		}
	}
	offset := 0
	for i, line := range lines {
		start := offset
		offset += len(line)
		raw := strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		trimmed := strings.TrimSpace(raw)
		if fence != "" {
			current.end = start + len(raw)
			if strings.HasPrefix(trimmed, fence) && strings.Trim(trimmed, fence[:1]) == "" {
				fence = ""
				flush()
			}
			continue
		}
		kind := "paragraph"
		switch {
		case trimmed == "":
			flush()
			continue
		case strings.HasPrefix(trimmed, "`"+"``") || strings.HasPrefix(trimmed, "~~~"):
			kind = "code"
			fence = trimmed[:len(trimmed)-len(strings.TrimLeft(trimmed, trimmed[:1]))]
		case atxHeading.MatchString(raw):
			kind = "heading"
		case listItem.MatchString(raw):
			kind = "list item"
		case strings.HasPrefix(trimmed, "|") || tableDivider.MatchString(raw) ||
			strings.Contains(raw, "|") && (i+1 < len(lines) && tableDivider.MatchString(strings.TrimSpace(lines[i+1])) || current.kind == "table row"):
			kind = "table row"
		}
		if kind != "paragraph" || current.kind != "paragraph" && current.kind != "list item" {
			flush()
		}
		if current.kind == "" {
			current = span{start: start, line: i + 1, kind: kind}
		}
		current.end = start + len(raw)
	}
	flush()
	if len(spans) == 0 {
		return source, nil
	}
	blocks := make([]markdownBlock, 0, len(spans))
	for i, item := range spans {
		end := len(source)
		if i+1 < len(spans) {
			end = spans[i+1].start
		}
		blocks = append(blocks, markdownBlock{source[item.start:item.end], source[item.end:end], item.kind, item.line})
	}
	return source[:spans[0].start], blocks
}

func (b markdownBlock) key() string {
	text := b.text
	if b.kind == "heading" {
		text = headingAnchor.ReplaceAllString(text, "")
	}
	if b.kind == "list item" {
		first, rest, _ := strings.Cut(text, "\n")
		text = listItem.FindStringSubmatch(first)[4] + rest
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, html.UnescapeString(text))
}

func (b markdownBlock) location() string {
	return fmt.Sprintf("%s at line %d", b.kind, b.line)
}

type blockPair struct{ left, right int }

// orderedBlockPairs requires shared keys to appear in document order. Duplicate
// keys can use their ordinal position only when both sides have the same count.
func orderedBlockPairs(left, right []markdownBlock, exact bool) ([]blockPair, error) {
	key := func(block markdownBlock) string {
		if exact {
			return block.text
		}
		if value := block.key(); value != "" {
			return value
		}
		return "\x00" + block.text
	}
	counts := make(map[string]int)
	positions := make(map[string][]int)
	for _, block := range left {
		counts[key(block)]++
	}
	for i, block := range right {
		positions[key(block)] = append(positions[key(block)], i)
	}
	pairs := []blockPair{{-1, -1}}
	ordinals := make(map[string]int)
	for i, block := range left {
		value := key(block)
		found := positions[value]
		if (counts[value] > 1 || len(found) > 1) && counts[value] != len(found) {
			if exact || strings.HasPrefix(value, "\x00") {
				continue // punctuation-only blocks can only be fixed by their neighbours
			}
			return nil, fmt.Errorf("Drive export has ambiguous block matches near %s: duplicate block count changed", block.location()) //nolint:staticcheck // ST1005: Drive is the product name.
		}
		if len(found) == 0 {
			continue
		}
		j := found[ordinals[value]]
		ordinals[value]++
		if j <= pairs[len(pairs)-1].right {
			return nil, fmt.Errorf("Drive export has ambiguous block matches near %s: block order changed", block.location()) //nolint:staticcheck // ST1005: Drive is the product name.
		}
		pairs = append(pairs, blockPair{i, j})
	}
	return append(pairs, blockPair{len(left), len(right)}), nil
}

// Exact export matches take precedence over keys. Keys fill the spaces between
// exact matches, without mistaking a punctuation edit for an unchanged block.
func compareExportBlocks(old, next []markdownBlock) ([]blockPair, error) {
	keyed, err := orderedBlockPairs(old, next, false)
	if err != nil {
		return nil, err
	}
	exact, err := orderedBlockPairs(old, next, true)
	if err != nil {
		return nil, err
	}
	pairs := []blockPair{exact[0]}
	n := 1
	for i := 1; i < len(exact); i++ {
		before, after := exact[i-1], exact[i]
		for n < len(keyed) && keyed[n].left < after.left {
			pair := keyed[n]
			if pair.left > before.left && pair.right > before.right && pair.right < after.right {
				pairs = append(pairs, pair)
			}
			n++
		}
		pairs = append(pairs, after)
	}
	return pairs, nil
}

// mergeExportedBlocks puts the changes between two exports into the local text.
// The exports' line endings are not an edit: what is inserted or changed takes
// the local text's.
func (p *GDriveSyncProvider) mergeExportedBlocks(local, previous, next string) (string, []string, error) {
	eol := lineEnding(local)
	previous, next = withLineEnding(previous, "\n"), withLineEnding(next, "\n")
	if previous == next {
		return local, nil, nil
	}
	prefix, source := markdownBlocks(local)
	_, old := markdownBlocks(previous)
	_, updated := markdownBlocks(next)
	bindings, err := p.templateBindings(local)
	if err != nil {
		return next, nil, fmt.Errorf("cannot render local Markdown for Drive alignment: %w", err)
	}
	rendered := slices.Clone(source)
	variables := make([][]templateBinding, len(source))
	offset := len(prefix)
	for i, block := range source {
		for len(bindings) > 0 && bindings[0].start < offset+len(block.text) {
			binding := bindings[0]
			bindings = bindings[1:]
			binding.start -= offset
			binding.end -= offset
			variables[i] = append(variables[i], binding)
		}
		rendered[i].text = withLineEnding(renderBindings(block.text, variables[i]), "\n")
		offset += len(block.text) + len(block.gap)
	}
	localPairs, err := orderedBlockPairs(rendered, old, false)
	if err != nil {
		return next, nil, err
	}
	owners := make([]int, len(old))
	matched := make([]bool, len(old))
	for i := 1; i < len(localPairs); i++ {
		before, after := localPairs[i-1], localPairs[i]
		if after.left-before.left != after.right-before.right {
			return next, nil, fmt.Errorf("cannot match local blocks to the last Drive export near %s", blockLocation(old, before.right+1))
		}
		for j := before.right + 1; j < after.right; j++ {
			owners[j] = before.left + j - before.right
		}
		if after.right < len(old) {
			owners[after.right], matched[after.right] = after.left, true
		}
	}

	remotePairs, err := compareExportBlocks(old, updated)
	if err != nil {
		return next, nil, err
	}
	var lost []string
	var merged []markdownBlock
	appendMatch := func(i, j int) error {
		owner := owners[i]
		original := source[owner]
		if old[i].text != updated[j].text {
			if !matched[i] || old[i].kind != updated[j].kind {
				return fmt.Errorf("cannot place Drive edit at %s", old[i].location())
			}
			styled := restyleBlock(rendered[owner], old[i], updated[j])
			baseline := restyleBlock(rendered[owner], old[i], old[i])
			var discarded []string
			original.text, discarded = restoreBlockVariables(original.text, baseline, styled, variables[owner])
			original.text = withLineEnding(original.text, eol)
			lost = append(lost, discarded...)
		}
		merged = append(merged, original)
		return nil
	}
	for i := 1; i < len(remotePairs); i++ {
		before, after := remotePairs[i-1], remotePairs[i]
		oldCount, newCount := after.left-before.left-1, after.right-before.right-1
		switch {
		case oldCount > 0 && oldCount == newCount:
			for offset := 1; offset <= oldCount; offset++ {
				if err := appendMatch(before.left+offset, before.right+offset); err != nil {
					return next, nil, err
				}
			}
		case oldCount > 0 && newCount > 0:
			return next, nil, fmt.Errorf("cannot place Drive edits near %s", blockLocation(old, before.left+1))
		case oldCount > 0:
			for j := before.left + 1; j < after.left; j++ {
				if !matched[j] {
					return next, nil, fmt.Errorf("cannot place Drive deletion at %s", old[j].location())
				}
				for _, binding := range variables[owners[j]] {
					lost = append(lost, binding.name)
				}
			}
		case newCount > 0:
			for j := before.right + 1; j < after.right; j++ {
				block := updated[j]
				// Only remove a known conversion wrapper on inserted headings.
				// An insertion has no original marker, indentation, or cell padding.
				if block.kind == "heading" {
					if sample, ok := nearestHeading(old, matched, after.left); ok {
						block.text = restyleHeading(block.text, old[sample].text, rendered[owners[sample]].text)
					}
				}
				block.text, block.gap = withLineEnding(block.text, eol), withLineEnding(block.gap, eol)
				merged = append(merged, block)
			}
		}
		if after.left < len(old) {
			if err := appendMatch(after.left, after.right); err != nil {
				return next, nil, err
			}
		}
	}
	var out strings.Builder
	out.WriteString(prefix)
	for i, block := range merged {
		out.WriteString(block.text)
		out.WriteString(block.gap)
		if i+1 < len(merged) && block.gap == "" {
			if block.kind == merged[i+1].kind && (block.kind == "list item" || block.kind == "table row") {
				out.WriteString(eol)
			} else {
				out.WriteString(eol + eol)
			}
		}
	}
	return out.String(), lost, nil
}

func blockLocation(blocks []markdownBlock, index int) string {
	if index >= len(blocks) {
		return "the end of the document"
	}
	return blocks[index].location()
}

func nearestHeading(blocks []markdownBlock, matched []bool, split int) (int, bool) {
	for distance := 0; distance < len(blocks); distance++ {
		for _, index := range []int{split + distance, split - distance - 1} {
			if index >= 0 && index < len(blocks) && matched[index] && blocks[index].kind == "heading" {
				return index, true
			}
		}
	}
	return 0, false
}

func restyleBlock(local, old, next markdownBlock) string {
	text := next.text
	switch old.kind {
	case "heading":
		text = restyleHeading(text, old.text, local.text)
	case "list item":
		localPrefix, oldPrefix, newPrefix := listPrefix(local.text), listPrefix(old.text), listPrefix(text)
		if localPrefix != "" && oldPrefix == newPrefix {
			text = localPrefix + strings.TrimPrefix(text, newPrefix)
		}
	case "table row":
		text = restyleTableRow(text, old.text, local.text)
	case "code":
		return text
	}
	if strings.Contains(old.text, "“") && !strings.ContainsAny(local.text, "“”") && strings.Contains(local.text, "\"") {
		text = strings.NewReplacer("“", "\"", "”", "\"").Replace(text)
	}
	if strings.ContainsAny(old.text, "‘’") && !strings.ContainsAny(local.text, "‘’") && strings.Contains(local.text, "'") {
		text = strings.NewReplacer("‘", "'", "’", "'").Replace(text)
	}
	if strings.Contains(old.text, `\-`) && strings.Contains(local.text, " - ") && !strings.Contains(local.text, `\-`) {
		// Inline spaced dashes can be unescaped without introducing a list.
		for i := 0; i < len(text); i++ {
			if text[i] == ' ' && strings.HasPrefix(text[i:], ` \- `) {
				line := strings.LastIndexByte(text[:i], '\n') + 1
				if strings.TrimSpace(text[line:i]) != "" {
					text = text[:i+1] + text[i+2:]
				}
			}
		}
	}
	if strings.Contains(old.text, "&#95;") && strings.Contains(local.text, `\_`) && !strings.Contains(local.text, "&#95;") {
		text = strings.ReplaceAll(text, "&#95;", `\_`)
	} else if (strings.Contains(old.text, `\_`) || strings.Contains(old.text, "&#95;")) &&
		strings.Contains(local.text, "_") && !strings.Contains(local.text, `\_`) {
		// An underscore inside a word cannot introduce Markdown emphasis.
		text = unescapeWordUnderscores(text)
	}
	return text
}

func listPrefix(text string) string {
	first, _, _ := strings.Cut(text, "\n")
	parts := listItem.FindStringSubmatch(first)
	if parts == nil {
		return ""
	}
	return parts[1] + parts[2] + parts[3]
}

func restyleHeading(text, previous, local string) string {
	next := atxHeading.FindStringSubmatch(text)
	old := atxHeading.FindStringSubmatch(previous)
	source := atxHeading.FindStringSubmatch(local)
	if next == nil || old == nil || source == nil {
		return text
	}
	body := next[4]
	if anchor := headingAnchor.FindString(old[4]); anchor != "" && headingAnchor.FindString(source[4]) == "" && strings.HasSuffix(body, anchor) {
		body = strings.TrimSuffix(body, anchor)
	}
	oldBody := headingAnchor.ReplaceAllString(old[4], "")
	if boldHeading(oldBody) && !boldHeading(source[4]) && boldHeading(body) {
		body = body[2 : len(body)-2]
	}
	indent, spacing := next[1], next[3]
	if next[1] == old[1] && next[3] == old[3] {
		indent, spacing = source[1], source[3]
	}
	return indent + next[2] + spacing + body
}

func boldHeading(text string) bool {
	return len(text) > 4 && strings.HasPrefix(text, "**") && strings.HasSuffix(text, "**")
}

func restyleTableRow(text, previous, local string) string {
	next, old, source := splitTableCells(text), splitTableCells(previous), splitTableCells(local)
	if len(next) == 0 || len(next) != len(old) || len(next) != len(source) {
		return text
	}
	for i, cell := range next {
		if cell == old[i] {
			next[i] = source[i]
		} else if strings.TrimSpace(source[i]) != "" {
			leading := len(source[i]) - len(strings.TrimLeft(source[i], " \t"))
			trailing := len(strings.TrimRight(source[i], " \t"))
			next[i] = source[i][:leading] + strings.TrimSpace(cell) + source[i][trailing:]
		}
	}
	return strings.Join(next, "|")
}

func splitTableCells(text string) []string {
	var cells []string
	var start, ticks int
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '\\':
			if ticks == 0 && i+1 < len(text) {
				i++
			}
		case '`':
			end := i + 1
			for end < len(text) && text[end] == '`' {
				end++
			}
			switch {
			case ticks == 0:
				ticks = end - i
			case ticks == end-i:
				ticks = 0
			}
			i = end - 1
		case '|':
			if ticks == 0 {
				cells = append(cells, text[start:i])
				start = i + 1
			}
		}
	}
	if ticks != 0 {
		return nil
	}
	return append(cells, text[start:])
}

func unescapeWordUnderscores(text string) string {
	word := func(b byte) bool {
		return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
	}
	var out strings.Builder
	for i := 0; i < len(text); i++ {
		width := 0
		switch {
		case strings.HasPrefix(text[i:], `\_`):
			width = 2
		case strings.HasPrefix(text[i:], "&#95;"):
			width = 5
		}
		if width > 0 && i > 0 && i+width < len(text) && word(text[i-1]) && word(text[i+width]) {
			out.WriteByte('_')
			i += width - 1
		} else {
			out.WriteByte(text[i])
		}
	}
	return out.String()
}

// restoreBlockVariables uses exact text around the expansion, never the
// alignment key, to prove that the variable survived the edit.
func restoreBlockVariables(local, old, next string, bindings []templateBinding) (string, []string) {
	if len(bindings) == 0 {
		return next, nil
	}
	limit := min(len(old), len(next))
	var head, tail int
	for head < limit && old[head] == next[head] {
		head++
	}
	for tail < limit-head && old[len(old)-1-tail] == next[len(next)-1-tail] {
		tail++
	}
	type restored struct {
		start, end int
		binding    templateBinding
	}
	var kept []restored
	var lost []string
	for _, binding := range bindings {
		if binding.value == "" || strings.Count(old, binding.value) != 1 || strings.Count(next, binding.value) != 1 {
			lost = append(lost, binding.name)
			continue
		}
		i, j := strings.Index(old, binding.value), strings.Index(next, binding.value)
		end := j + len(binding.value)
		oldEnd := i + len(binding.value)
		oldBefore, _ := utf8.DecodeLastRuneInString(old[:i])
		newBefore, _ := utf8.DecodeLastRuneInString(next[:j])
		oldAfter, _ := utf8.DecodeRuneInString(old[oldEnd:])
		newAfter, _ := utf8.DecodeRuneInString(next[end:])
		boundaryMatches := wordRune(oldBefore) == wordRune(newBefore) && wordRune(oldAfter) == wordRune(newAfter)
		if boundaryMatches && (i == j && end <= head || len(old)-i == len(next)-j && j >= len(next)-tail ||
			sharedVariableContext(old[:i], next[:j], old[oldEnd:], next[end:])) {
			kept = append(kept, restored{j, end, binding})
		} else {
			lost = append(lost, binding.name)
		}
	}
	slices.SortFunc(kept, func(a, b restored) int { return a.start - b.start })
	var out strings.Builder
	end := 0
	for i, match := range kept {
		if i > 0 && kept[i-1].end > match.start || i+1 < len(kept) && match.end > kept[i+1].start {
			lost = append(lost, match.binding.name)
			continue
		}
		out.WriteString(next[end:match.start])
		out.WriteString(local[match.binding.start:match.binding.end])
		end = match.end
	}
	out.WriteString(next[end:])
	return out.String(), lost
}

func sharedVariableContext(oldLeft, newLeft, oldRight, newRight string) bool {
	var left, right int
	for left < min(len(oldLeft), len(newLeft)) && oldLeft[len(oldLeft)-1-left] == newLeft[len(newLeft)-1-left] {
		left++
	}
	for right < min(len(oldRight), len(newRight)) && oldRight[right] == newRight[right] {
		right++
	}
	return strings.ContainsFunc(oldLeft[len(oldLeft)-left:], wordRune) && strings.ContainsFunc(oldRight[:right], wordRune)
}

func wordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}
