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

package tugboat

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grctool/grctool/internal/logger"
)

// controlDetailErrTests exercises the error paths of the control-detail calls.
// The provider body may echo credentials; whatever ends up in the returned
// error must be redacted by cleanAnswer, never repeated verbatim.
func TestControlDetailErrorsRedactProviderBody(t *testing.T) {
	const plantedSecret = "tb-secret-token-9f8e7d6c5b4a3210"

	tests := map[string]struct {
		call         func(c *Client) error
		statusCode   int
		responseBody string
	}{
		"GetControlDetails HTTP error": {
			call:         func(c *Client) error { _, err := c.GetControlDetails(context.Background(), "123"); return err },
			statusCode:   http.StatusInternalServerError,
			responseBody: `{"detail":"invalid api_key: ` + plantedSecret + `"}`,
		},
		"GetControlDetails parse failure": {
			call:         func(c *Client) error { _, err := c.GetControlDetails(context.Background(), "123"); return err },
			statusCode:   http.StatusOK,
			responseBody: `<html>gateway error containing ` + plantedSecret + `</html>`,
		},
		"GetControlDetailsWithEvidenceEmbeds HTTP error": {
			call: func(c *Client) error {
				_, err := c.GetControlDetailsWithEvidenceEmbeds(context.Background(), "123")
				return err
			},
			statusCode:   http.StatusForbidden,
			responseBody: `{"detail":"forbidden, session ` + plantedSecret + `"}`,
		},
		"GetControlDetailsWithEvidenceEmbeds parse failure": {
			call: func(c *Client) error {
				_, err := c.GetControlDetailsWithEvidenceEmbeds(context.Background(), "123")
				return err
			},
			statusCode:   http.StatusOK,
			responseBody: `not json but echoing ` + plantedSecret,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.statusCode)
				_, _ = w.Write([]byte(tt.responseBody))
			}))
			defer server.Close()

			client := &Client{
				baseURL:    server.URL,
				httpClient: server.Client(),
				apiKey:     plantedSecret, // the provider echoes this back; it must be redacted
				logger:     logger.WithComponent("test"),
			}

			err := tt.call(client)
			require.Error(t, err)
			msg := err.Error()
			assert.NotContains(t, msg, plantedSecret, "error must not repeat the raw provider body")
			assert.Contains(t, msg, "[REDACTED]", "redacted placeholder expected in place of the secret")
		})
	}
}

func TestControlDetailErrorsRedactConfiguredBearerToken(t *testing.T) {
	const token = "tb-secret-token-9f8e7d6c5b4a3210"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("rejected " + r.Header.Get("Authorization")))
	}))
	defer server.Close()
	client := &Client{
		baseURL:     server.URL,
		httpClient:  server.Client(),
		bearerToken: token,
		logger:      logger.WithComponent("test"),
	}

	_, err := client.GetControlDetails(context.Background(), "123")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), token)
	assert.Contains(t, err.Error(), "[REDACTED]")
}

// TestControlDetailParseErrorTruncatesBody keeps the historical behaviour that
// debug bodies in errors stay short even when the provider answers verbosely.
func TestControlDetailParseErrorTruncatesBody(t *testing.T) {
	longBody := strings.Repeat("x", 500)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(longBody))
	}))
	defer server.Close()

	client := &Client{
		baseURL:    server.URL,
		httpClient: server.Client(),
		logger:     logger.WithComponent("test"),
	}

	_, err := client.GetControlDetails(context.Background(), "123")
	require.Error(t, err)
	// The embedded body must be truncated to at most 200 characters.
	assert.LessOrEqual(t, len(strings.SplitN(err.Error(), "body: ", 2)[1]), 200)
}

func TestHandleResponseRedactsConfiguredTokenInErrorCode(t *testing.T) {
	const token = "tb-secret-token-9f8e7d6c5b4a3210"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":"bad ` + token + `","message":"nope"}}`))
	}))
	defer server.Close()
	client := &Client{
		baseURL:     server.URL,
		httpClient:  server.Client(),
		bearerToken: token,
		logger:      logger.WithComponent("test"),
	}

	resp, err := http.Get(server.URL)
	require.NoError(t, err)
	err = client.handleResponse(resp, nil)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), token)
	assert.Contains(t, err.Error(), "[REDACTED]")
}
