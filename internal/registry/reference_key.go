// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"strconv"
	"strings"
	"unicode"
)

// ReferenceKey is the comparison key for a reference. Two references with the
// same key are the same reference, whatever spelling a person typed.
//
// The key ignores case, the separator between the letters and the number, and
// leading zeros in every number. A parenthesised enhancement is kept as its own
// part, so these hold:
//
//	CC6.1 = CC-6.1 = CC-06.1 = cc6.1        POL-1 = pol-0001 = POL0001
//	CC6.1 != CC6.10                          AC-2(1) != AC-2(10) != AC-2
//	A.5.1 = a5.1                             P36 = p36 != POL-36
//
// The same structural idea as domain.StructuralReferencesEquivalent on the
// honest-status branch, kept in this package because it also needs a map key.
// A reference that does not parse is keyed by its upper-cased text.
func ReferenceKey(ref string) string {
	trimmed := strings.TrimSpace(ref)
	upper := strings.ToUpper(trimmed)
	i := 0
	for i < len(upper) && unicode.IsLetter(rune(upper[i])) {
		i++
	}
	if i == 0 || i == len(upper) {
		return upper
	}
	letters, tail := upper[:i], upper[i:]
	switch tail[0] {
	case '-', '.', ' ', '_':
		tail = tail[1:]
	}

	enhancement := ""
	if open := strings.LastIndex(tail, "("); open >= 0 && strings.HasSuffix(tail, ")") {
		n, err := strconv.Atoi(strings.TrimSpace(tail[open+1 : len(tail)-1]))
		if err != nil {
			return upper
		}
		enhancement = "(" + strconv.Itoa(n) + ")"
		tail = strings.TrimSpace(tail[:open])
	}

	parts := strings.FieldsFunc(tail, func(r rune) bool { return r == '.' || r == '-' || r == '_' })
	if len(parts) == 0 {
		return upper
	}
	nums := make([]string, 0, len(parts))
	for _, part := range parts {
		n, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil {
			return upper
		}
		nums = append(nums, strconv.Itoa(n))
	}
	return letters + "|" + strings.Join(nums, ".") + enhancement
}
