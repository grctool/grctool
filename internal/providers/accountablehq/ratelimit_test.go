// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package accountablehq

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/httpretry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// throttleServer answers the first `failures` requests with status, then 200.
func throttleServer(t *testing.T, status, failures int) (*HTTPClient, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, r.Method+" "+string(body))
		if len(seen) <= failures {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, "secret-key "+strings.Repeat("x", 1000))
			return
		}
		_, _ = io.WriteString(w, `{"data":{"id":"pol-9","title":"T"}}`)
	}))
	t.Cleanup(srv.Close)
	client := NewHTTPClient(HTTPClientConfig{
		BaseURL: srv.URL,
		APIKey:  "secret-key",
		Retry:   httpretry.Policy{BaseDelay: time.Millisecond, MaxRetries: 2},
	})
	return client, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), seen...)
	}
}

func TestHTTPClient_RetriesThrottledRequests(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	client, seen := throttleServer(t, http.StatusTooManyRequests, 2)
	got, err := client.GetPolicy(ctx, "pol-9")
	require.NoError(t, err)
	assert.Equal(t, "T", got.Title)
	assert.Len(t, seen(), 3)

	// A refused create was not acted on, so it is resent with its body.
	client, seen = throttleServer(t, http.StatusTooManyRequests, 1)
	id, err := client.CreatePolicy(ctx, &AHQPolicy{Title: "new"})
	require.NoError(t, err)
	assert.Equal(t, "pol-9", id)
	calls := seen()
	require.Len(t, calls, 2)
	assert.Equal(t, calls[0], calls[1])
	assert.Contains(t, calls[1], `"title":"new"`)

	client, seen = throttleServer(t, http.StatusBadGateway, 1)
	require.NoError(t, client.Patch(ctx, collectionPolicies, "pol-9", map[string]any{"title": "p"}))
	assert.Equal(t, []string{`PATCH {"title":"p"}`, `PATCH {"title":"p"}`}, seen())
}

func TestHTTPClient_DoesNotResendACreateThatMayHaveHappened(t *testing.T) {
	t.Parallel()
	client, seen := throttleServer(t, http.StatusInternalServerError, 10)
	_, err := client.CreateControl(context.Background(), &AHQControl{Name: "c"})
	require.Error(t, err)
	assert.Len(t, seen(), 1)
}

func TestHTTPClient_GivesUpAndKeepsErrorShortAndRedacted(t *testing.T) {
	t.Parallel()
	client, seen := throttleServer(t, http.StatusTooManyRequests, 10)
	err := client.UpdatePolicy(context.Background(), "pol-9", &AHQPolicy{Title: "t"})
	require.Error(t, err)
	assert.Len(t, seen(), 3)

	var status *StatusError
	require.True(t, errors.As(err, &status))
	assert.Equal(t, http.StatusTooManyRequests, status.HTTPStatus())
	assert.Contains(t, err.Error(), "429")
	assert.NotContains(t, err.Error(), "secret-key")
	assert.Less(t, len(err.Error()), 300)
}
