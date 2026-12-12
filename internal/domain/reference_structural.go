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
	keyA, okA := StructuralReferenceKey(a)
	keyB, okB := StructuralReferenceKey(b)
	return okA && okB && keyA == keyB
}

// StructuralReferenceKey returns the canonical key of a valid structural reference.
func StructuralReferenceKey(ref string) (string, bool) {
	parsed, ok := ParseStructuralReference(ref)
	if !ok {
		return "", false
	}
	segments := make([]string, 0, len(parsed.segments))
	for _, segment := range parsed.segments {
		segments = append(segments, strconv.Itoa(segment))
	}
	key := parsed.letters + "|" + strings.Join(segments, ".")
	if parsed.enhancement != nil {
		key += "(" + strconv.Itoa(*parsed.enhancement) + ")"
	}
	return key, true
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
