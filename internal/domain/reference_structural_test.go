// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestStructuralReferencesEquivalent(t *testing.T) {
	t.Parallel()

	type pair struct {
		a, b string
	}
	mustMatch := []pair{
		{"CC6.1", "CC-06.1"},
		{"CC6.1", "cc-6.1"},
		{"CC6.1", "CC-6.1"},
		{"A1.2", "A-1.2"},
		{"A1.2", "a1.2"},
		{"PI1.1", "PI-01.1"},
		{"A.5.1", "a.5.1"},
		{"AC-2(1)", "AC-2(1)"},
		{"AC-2(1)", "ac-2(1)"},
	}
	mustNotMatch := []pair{
		{"CC6.1", "CC6.10"},
		{"CC6.1", "CC61"},
		{"CC6.1", "CC6"},
		{"CC6.1", "CC-60.1"},
		{"CC6.1", "77880"},
		{"A1.2", "A1.3"},
		{"PI1.1", "PI1.2"},
		{"AC-2(1)", "AC-2(2)"},
		{"AC-2", "AC-2(1)"},
	}

	for _, tc := range mustMatch {
		tc := tc
		t.Run("match_"+tc.a+"_"+tc.b, func(t *testing.T) {
			t.Parallel()
			assert.True(t, StructuralReferencesEquivalent(tc.a, tc.b), "%q vs %q", tc.a, tc.b)
			assert.True(t, StructuralReferencesEquivalent(tc.b, tc.a))
		})
	}
	for _, tc := range mustNotMatch {
		tc := tc
		t.Run("nomatch_"+tc.a+"_"+tc.b, func(t *testing.T) {
			t.Parallel()
			assert.False(t, StructuralReferencesEquivalent(tc.a, tc.b), "%q vs %q", tc.a, tc.b)
		})
	}
}

func TestParseStructuralReference_Enhancement(t *testing.T) {
	t.Parallel()
	parsed, ok := ParseStructuralReference("AC-2(1)")
	assert.True(t, ok)
	assert.Equal(t, "AC", parsed.letters)
	assert.Equal(t, []int{2}, parsed.segments)
	requireEnh := 1
	assert.Equal(t, &requireEnh, parsed.enhancement)
}

func TestIsBareNumericReference(t *testing.T) {
	t.Parallel()
	assert.True(t, IsBareNumericReference("5"))
	assert.True(t, IsBareNumericReference("94641"))
	assert.False(t, IsBareNumericReference("POL-5"))
	assert.False(t, IsBareNumericReference("CC6.1"))
}
