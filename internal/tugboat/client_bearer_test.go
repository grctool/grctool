// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package tugboat

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestClient_BearerAuthentication verifies that a configured bearer token is
// sent on API requests, and that explicit bearer tokens take precedence over
// cookie-derived credentials when both are present.
func TestClient_BearerAuthentication(t *testing.T) {
	tests := map[string]struct {
		bearerToken    string
		cookieHeader   string
		wantAuthHeader string
		wantCookie     string
	}{
		"bearer-only config sends Authorization": {
			bearerToken:    "tok-explicit",
			wantAuthHeader: "Bearer tok-explicit",
		},
		"bearer plus cookie prefers explicit bearer": {
			bearerToken:    "tok-explicit",
			cookieHeader:   "session=abc123",
			wantAuthHeader: "Bearer tok-explicit",
			wantCookie:     "",
		},
		"no credentials send no auth header": {
			wantAuthHeader: "",
			wantCookie:     "",
		},
		"whitespace around bearer token is trimmed": {
			bearerToken:    "  tok-trimmed  ",
			wantAuthHeader: "Bearer tok-trimmed",
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var gotAuth, gotCookie string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotAuth = r.Header.Get("Authorization")
				gotCookie = r.Header.Get("Cookie")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"data":[]}`))
			}))
			defer srv.Close()

			client := NewClient(&config.TugboatConfig{
				BaseURL:      srv.URL,
				OrgID:        "4242",
				Timeout:      5 * time.Second,
				BearerToken:  tt.bearerToken,
				CookieHeader: tt.cookieHeader,
			}, nil)

			resp, err := client.makeRequest(context.Background(), http.MethodGet, "/api/test", nil)
			require.NoError(t, err)
			resp.Body.Close()

			assert.Equal(t, tt.wantAuthHeader, gotAuth)
			assert.Equal(t, tt.wantCookie, gotCookie)
		})
	}
}
