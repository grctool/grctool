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

package utils

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEscapePathSegment(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		id      string
		wantErr bool
		wantEsc string // only checked when wantErr is false
	}{
		// Plain identifiers pass through unchanged.
		"numeric id":                            {id: "94641", wantEsc: "94641"},
		"alphanumeric with dash and underscore": {id: "ET-0001_x2", wantEsc: "ET-0001_x2"},
		"dotted but not a relative element":     {id: "policy.v2", wantEsc: "policy.v2"},
		"tilde":                                 {id: "~team", wantEsc: "~team"},

		// Characters that are legal inside a segment are percent-encoded.
		"space":   {id: "my policy", wantEsc: "my%20policy"},
		"percent": {id: "100%", wantEsc: "100%25"},
		// "+" is a sub-delim that stays literal in a path segment; it is
		// only special inside query strings.
		"plus": {id: "a+b", wantEsc: "a+b"},

		// Anything that could alter request structure is rejected.
		"empty":             {id: "", wantErr: true},
		"dot":               {id: ".", wantErr: true},
		"dot dot":           {id: "..", wantErr: true},
		"slash":             {id: "other/id", wantErr: true},
		"leading slash":     {id: "/admin", wantErr: true},
		"query marker":      {id: "id?debug=1", wantErr: true},
		"fragment marker":   {id: "id#section", wantErr: true},
		"backslash":         {id: `other\id`, wantErr: true},
		"newline":           {id: "id\nnext", wantErr: true},
		"tab":               {id: "id\tvalue", wantErr: true},
		"null byte":         {id: "id\x00tail", wantErr: true},
		"delete character":  {id: "id\x7f", wantErr: true},
		"control character": {id: "id\x01", wantErr: true},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := EscapePathSegment(tt.id)
			if tt.wantErr {
				assert.Error(t, err)
				assert.Empty(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantEsc, got)
		})
	}
}

func TestEscapePathSegment_RoundTrip(t *testing.T) {
	t.Parallel()

	ids := []string{
		"94641",
		"ET-0001_x2",
		"policy.v2",
		"my policy",
		"100%",
		"a+b",
		"ünicode-id-free",
	}

	for _, id := range ids {
		t.Run(id, func(t *testing.T) {
			escaped, err := EscapePathSegment(id)
			require.NoError(t, err)
			unescaped, err := url.PathUnescape(escaped)
			require.NoError(t, err)
			assert.Equal(t, id, unescaped)
		})
	}
}
