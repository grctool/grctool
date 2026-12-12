// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package tools

import "testing"

// docs-reader once limited min_relevance to 1 with MaxLength, which counts
// characters, so its own default of 0.1 was rejected.
func TestValidateParameterValue_NumberRange(t *testing.T) {
	relevance := ValidationRule{Type: "float", Range: &NumberRange{Min: 0, Max: 1}}
	results := ValidationRule{Type: "int", Range: &NumberRange{Min: 1, Max: 100}}
	for _, tc := range []struct {
		name  string
		rule  ValidationRule
		value interface{}
		rules []string
	}{
		{"default relevance", relevance, 0.1, nil},
		{"many digits", relevance, 0.123456, nil},
		{"lower bound", relevance, 0.0, nil},
		{"upper bound", relevance, 1.0, nil},
		{"too high", relevance, 5.0, []string{"range"}},
		{"negative", relevance, -0.1, []string{"range"}},
		{"not a number", relevance, "high", []string{"type"}},
		{"NaN", relevance, "NaN", []string{"range"}},
		{"results in range", results, 20, nil},
		{"results too high", results, 101, []string{"range"}},
		{"results negative", results, -1, []string{"range"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := &ValidationResult{Valid: true, Normalized: map[string]string{}}
			if err := (&Validator{}).validateParameterValue("x", tc.value, tc.rule, res); err != nil {
				t.Fatal(err)
			}
			if res.Valid != (len(tc.rules) == 0) || len(res.Errors) != len(tc.rules) {
				t.Fatalf("valid=%v errors=%+v, want rules %v", res.Valid, res.Errors, tc.rules)
			}
			for i, r := range tc.rules {
				if res.Errors[i].Rule != r {
					t.Errorf("rule %q, want %q", res.Errors[i].Rule, r)
				}
			}
		})
	}
}
