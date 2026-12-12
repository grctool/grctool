// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"strconv"
	"strings"
	"unicode"
)

type structuralReference struct {
	letters     string
	segments    []int
	enhancement *int
}

func (a structuralReference) equal(b structuralReference) bool {
	if a.letters != b.letters || len(a.segments) != len(b.segments) {
		return false
	}
	for i := range a.segments {
		if a.segments[i] != b.segments[i] {
			return false
		}
	}
	switch {
	case a.enhancement == nil && b.enhancement == nil:
		return true
	case a.enhancement == nil || b.enhancement == nil:
		return false
	default:
		return *a.enhancement == *b.enhancement
	}
}

func ParseStructuralReference(ref string) (structuralReference, bool) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return structuralReference{}, false
	}

	upper := strings.ToUpper(trimmed)
	i := 0
	for i < len(upper) && unicode.IsLetter(rune(upper[i])) {
		i++
	}
	if i == 0 || i == len(upper) {
		return structuralReference{}, false
	}
	letters := upper[:i]
	tail := upper[i:]
	if len(tail) > 0 && isLetterNumberSeparator(rune(tail[0])) {
		tail = tail[1:]
	}
	if tail == "" {
		return structuralReference{}, false
	}

	var enhancement *int
	if open := strings.LastIndex(tail, "("); open >= 0 && strings.HasSuffix(tail, ")") {
		inner := tail[open+1 : len(tail)-1]
		if n, err := strconv.Atoi(strings.TrimSpace(inner)); err == nil {
			enhancement = &n
			tail = strings.TrimSpace(tail[:open])
		}
	}

	segments, ok := parseNumericSegments(tail)
	if !ok || len(segments) == 0 {
		return structuralReference{}, false
	}

	return structuralReference{
		letters:     letters,
		segments:    segments,
		enhancement: enhancement,
	}, true
}

func StructuralReferencesEquivalent(a, b string) bool {
	parsedA, okA := ParseStructuralReference(a)
	parsedB, okB := ParseStructuralReference(b)
	if !okA || !okB {
		return false
	}
	return parsedA.equal(parsedB)
}

func isLetterNumberSeparator(r rune) bool {
	switch r {
	case '-', '.', ' ', '_':
		return true
	default:
		return false
	}
}

func parseNumericSegments(tail string) ([]int, bool) {
	tail = strings.TrimSpace(tail)
	if tail == "" {
		return nil, false
	}

	var parts []string
	if strings.ContainsAny(tail, ".-_") {
		for _, chunk := range strings.FieldsFunc(tail, func(r rune) bool {
			return r == '.' || r == '-' || r == '_'
		}) {
			chunk = strings.TrimSpace(chunk)
			if chunk == "" {
				return nil, false
			}
			parts = append(parts, chunk)
		}
	} else {
		parts = []string{tail}
	}

	segments := make([]int, 0, len(parts))
	for _, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil {
			return nil, false
		}
		segments = append(segments, n)
	}
	return segments, true
}

func IsBareNumericReference(ref string) bool {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return false
	}
	for _, r := range trimmed {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
