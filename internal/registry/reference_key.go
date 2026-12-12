// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"strings"

	"github.com/grctool/grctool/internal/domain"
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
// A reference that does not parse is keyed by its upper-cased text.
func ReferenceKey(ref string) string {
	if key, ok := domain.StructuralReferenceKey(ref); ok {
		return key
	}
	return strings.ToUpper(strings.TrimSpace(ref))
}
