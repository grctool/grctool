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

package auth

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestURLMatchesExpectedHost exercises the host-equality predicate that pins
// Safari cookie capture to a single origin. Before hardening, extraction gated
// on a substring match ("tugboatlogic.com") against the front tab; these cases
// lock in exact host equality instead.
func TestURLMatchesExpectedHost(t *testing.T) {
	t.Parallel()
	const expected = "my.tugboatlogic.com"

	tests := map[string]struct {
		rawURL string
		want   bool
	}{
		"exact host accepted": {
			rawURL: "https://my.tugboatlogic.com/login",
			want:   true,
		},
		"exact host with port 443 accepted": {
			rawURL: "https://my.tugboatlogic.com:443/login",
			want:   true,
		},
		"case-insensitive host accepted": {
			rawURL: "https://MY.TugboatLogic.com/login",
			want:   true,
		},
		"suffix lookalike rejected": {
			rawURL: "https://my.tugboatlogic.com.attacker.example/",
			want:   false,
		},
		"prefix lookalike rejected": {
			rawURL: "https://evilmy.tugboatlogic.com/",
			want:   false,
		},
		"different subdomain rejected": {
			rawURL: "https://other.tugboatlogic.com/",
			want:   false,
		},
		"bare apex domain rejected": {
			rawURL: "https://tugboatlogic.com/",
			want:   false,
		},
		"host encoded in path rejected": {
			rawURL: "https://attacker.example/my.tugboatlogic.com",
			want:   false,
		},
		"query-string trick rejected": {
			rawURL: "https://attacker.example/?next=https://my.tugboatlogic.com/",
			want:   false,
		},
		"userinfo-encoded variant rejected": {
			rawURL: "https://my.tugboatlogic.com@attacker.example/",
			want:   false,
		},
		"percent-encoded userinfo variant rejected": {
			rawURL: "https://my.tugboatlogic.com%40attacker.example/",
			want:   false,
		},
		"http scheme rejected": {
			rawURL: "http://my.tugboatlogic.com/login",
			want:   false,
		},
		"non-standard port rejected": {
			rawURL: "https://my.tugboatlogic.com:8443/login",
			want:   false,
		},
		"empty URL rejected": {
			rawURL: "",
			want:   false,
		},
		"invalid URL rejected": {
			rawURL: "https://%zz",
			want:   false,
		},
		"not-a-url rejected": {
			rawURL: "my.tugboatlogic.com",
			want:   false,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tt.want, urlMatchesExpectedHost(tt.rawURL, expected), "for URL: %s", tt.rawURL)
		})
	}
}

func TestURLMatchesExpectedHost_InvalidExpectedHost(t *testing.T) {
	t.Parallel()
	for _, expected := range []string{"", "  ", "my.tugboatlogic.com\n", "my tugboatlogic.com", "my.tugboatlogic.com att", "%74ugboatlogic.com"} {
		assert.False(t, urlMatchesExpectedHost("https://my.tugboatlogic.com/login", expected),
			"expected host %q must be rejected", expected)
	}
}

func TestWebHostFromURL(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		rawURL string
		want   string
		wantOK bool
	}{
		"api base url derives web host": {
			rawURL: "https://api-my.tugboatlogic.com/api/v1",
			want:   "api-my.tugboatlogic.com",
			wantOK: true,
		},
		"web login url host": {
			rawURL: "https://my.tugboatlogic.com/login",
			want:   "my.tugboatlogic.com",
			wantOK: true,
		},
		"http rejected": {
			rawURL: "http://my.tugboatlogic.com/login",
			wantOK: false,
		},
		"query rejected": {
			rawURL: "https://my.tugboatlogic.com/login?token=x",
			wantOK: false,
		},
		"credentials rejected": {
			rawURL: "https://user:pass@my.tugboatlogic.com/login",
			wantOK: false,
		},
		"invalid host rejected": {
			rawURL: "https:///login",
			wantOK: false,
		},
		"empty rejected": {
			rawURL: "",
			wantOK: false,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := webHostFromURL(tt.rawURL)
			if tt.wantOK {
				require.NoError(t, err)
				assert.Equal(t, tt.want, got)
				return
			}
			require.Error(t, err)
		})
	}
}

func TestParseSafariTabInventory(t *testing.T) {
	t.Parallel()
	output := "1|1|https://my.tugboatlogic.com/login\n1|2|about:blank\r\n2|1|https://example.com/"
	entries := parseSafariTabInventory(output)
	require.Len(t, entries, 3)
	assert.Equal(t, safariTabRef{Window: 1, Tab: 1}, entries[0].ref)
	assert.Equal(t, "https://my.tugboatlogic.com/login", entries[0].URL)
	assert.Equal(t, safariTabRef{Window: 1, Tab: 2}, entries[1].ref)
	assert.Equal(t, "about:blank", entries[1].URL)
	assert.Equal(t, safariTabRef{Window: 2, Tab: 1}, entries[2].ref)

	assert.Empty(t, parseSafariTabInventory(""))
	assert.Empty(t, parseSafariTabInventory("garbage line without separators"))
}

func TestBuildCookieCaptureScript_PinsPositionsOnly(t *testing.T) {
	t.Parallel()
	script := buildCookieCaptureScript(2, 3, "my.tugboatlogic.com")
	assert.Contains(t, script, "tab 3 of window 2")
	assert.Contains(t, script, "document.cookie")
	assert.Contains(t, script, "location.hostname === 'my.tugboatlogic.com'")
}
