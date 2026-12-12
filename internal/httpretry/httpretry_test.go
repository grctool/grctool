// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package httpretry

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// server answers each request with the next status, repeating the last one,
// and records the bodies it received.
type server struct {
	mu         sync.Mutex
	statuses   []int
	retryAfter string
	bodies     []string
	*httptest.Server
}

func newServer(t *testing.T, retryAfter string, statuses ...int) *server {
	t.Helper()
	s := &server{statuses: statuses, retryAfter: retryAfter}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		defer s.mu.Unlock()
		status := s.statuses[min(len(s.bodies), len(s.statuses)-1)]
		s.bodies = append(s.bodies, string(body))
		if status >= 400 && s.retryAfter != "" {
			w.Header().Set("Retry-After", s.retryAfter)
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *server) calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.bodies)
}

// recorder is a Policy whose waits are recorded instead of slept.
func recorder(waits *[]time.Duration) Policy {
	return Policy{
		BaseDelay: time.Second,
		Jitter:    func() float64 { return 0.5 },
		Sleep: func(ctx context.Context, d time.Duration) error {
			*waits = append(*waits, d)
			return ctx.Err()
		},
	}
}

func send(t *testing.T, ctx context.Context, url, method, body string, p Policy) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, url, strings.NewReader(body))
	require.NoError(t, err)
	resp, err := Do(http.DefaultClient, req, p)
	if resp != nil {
		t.Cleanup(func() { _ = resp.Body.Close() })
	}
	return resp, err
}

func TestDo_HonorsRetryAfterAndReplaysBody(t *testing.T) {
	t.Parallel()
	s := newServer(t, "7", 429, 429, 200)
	var waits []time.Duration

	resp, err := send(t, context.Background(), s.URL, http.MethodPut, "payload", recorder(&waits))
	require.NoError(t, err)
	assert.Equal(t, 200, resp.StatusCode)
	assert.Equal(t, []string{"payload", "payload", "payload"}, s.bodies)
	// 7s asked for, plus jitter of half the base delay.
	assert.Equal(t, []time.Duration{7500 * time.Millisecond, 7500 * time.Millisecond}, waits)
}

func TestDo_HonorsRetryAfterDate(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s := newServer(t, now.Add(10*time.Second).Format(http.TimeFormat), 503, 200)
	var waits []time.Duration
	p := recorder(&waits)
	p.Now = func() time.Time { return now }
	p.Jitter = func() float64 { return 0 }

	resp, err := send(t, context.Background(), s.URL, http.MethodGet, "", p)
	require.NoError(t, err)
	assert.Equal(t, 200, resp.StatusCode)
	assert.Equal(t, []time.Duration{10 * time.Second}, waits)
}

func TestDo_BacksOffExponentiallyWithJitterAndCapsRetries(t *testing.T) {
	t.Parallel()
	s := newServer(t, "", 500)
	var waits []time.Duration
	p := recorder(&waits)
	p.MaxRetries = 3
	p.MaxDelay = 3 * time.Second

	resp, err := send(t, context.Background(), s.URL, http.MethodGet, "", p)
	require.NoError(t, err)
	assert.Equal(t, 500, resp.StatusCode)
	assert.Equal(t, 4, s.calls())
	// Half of each step is fixed and half is jitter; the third step is capped.
	assert.Equal(t, []time.Duration{750 * time.Millisecond, 1500 * time.Millisecond, 2250 * time.Millisecond}, waits)
}

func TestDo_CapsTotalWait(t *testing.T) {
	t.Parallel()
	calls := 0
	client := &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		calls++
		return &http.Response{
			StatusCode: http.StatusTooManyRequests,
			Header:     http.Header{"Retry-After": []string{"40"}},
			Body:       http.NoBody,
		}, nil
	})}
	var waits []time.Duration
	p := recorder(&waits)
	p.MaxTotalWait = time.Minute
	p.Now = func() time.Time { return time.Unix(0, 0) }

	req, err := http.NewRequest(http.MethodGet, "https://example.invalid", nil)
	require.NoError(t, err)
	resp, err := Do(client, req, p)
	require.NoError(t, err)
	assert.Equal(t, 429, resp.StatusCode)
	// A second 40s wait does not fit in the minute, so it is not taken and
	// nothing is sent earlier than the server asked.
	assert.Equal(t, 2, calls)
	assert.Equal(t, []time.Duration{40*time.Second + 500*time.Millisecond}, waits)
}

func TestDo_WritesAreResentOnlyWhenNoDuplicateIsPossible(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		method     string
		status     int
		idempotent bool
		calls      int
	}{
		"POST refused by throttling": {http.MethodPost, 429, false, 2},
		"POST after server error":    {http.MethodPost, 500, false, 1},
		"POST after unavailable":     {http.MethodPost, 503, false, 1},
		"PATCH after server error":   {http.MethodPatch, 502, false, 1},
		"PATCH marked idempotent":    {http.MethodPatch, 502, true, 2},
		"PUT after server error":     {http.MethodPut, 500, false, 2},
		"DELETE after timeout":       {http.MethodDelete, 504, false, 2},
		"GET client error":           {http.MethodGet, 404, false, 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newServer(t, "", tc.status, 200)
			var waits []time.Duration
			ctx := context.Background()
			if tc.idempotent {
				ctx = WithIdempotent(ctx)
			}
			_, err := send(t, ctx, s.URL, tc.method, "x", recorder(&waits))
			require.NoError(t, err)
			assert.Equal(t, tc.calls, s.calls())
		})
	}
}

func TestDo_TransportErrorResendsOnlyIdempotentRequests(t *testing.T) {
	t.Parallel()
	for method, want := range map[string]int{http.MethodGet: 5, http.MethodPost: 1} {
		calls := 0
		var waits []time.Duration
		client := &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
			calls++
			return nil, io.ErrUnexpectedEOF
		})}
		req, err := http.NewRequest(method, "http://127.0.0.1:9", nil)
		require.NoError(t, err)
		_, err = Do(client, req, recorder(&waits))
		require.ErrorIs(t, err, io.ErrUnexpectedEOF)
		assert.Equal(t, want, calls, method)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDo_StopsWhenContextIsCancelled(t *testing.T) {
	t.Parallel()
	s := newServer(t, "60", 429)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)

	start := time.Now()
	resp, err := send(t, ctx, s.URL, http.MethodGet, "", Policy{})
	assert.Nil(t, resp)
	require.ErrorIs(t, err, context.Canceled)
	assert.Less(t, time.Since(start), 30*time.Second)
	assert.Equal(t, 1, s.calls())
}

func TestTransport_RetriesAndAsksThrottledHook(t *testing.T) {
	t.Parallel()
	s := newServer(t, "", 403, 200)
	var waits []time.Duration
	p := recorder(&waits)
	p.Throttled = func(r *http.Response) bool { return r.StatusCode == http.StatusForbidden }
	client := &http.Client{Transport: &Transport{Policy: p}}

	// POST: a throttled request was not acted on, so it is safe to resend.
	resp, err := client.Post(s.URL, "text/plain", strings.NewReader("x"))
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, 200, resp.StatusCode)
	assert.Equal(t, []string{"x", "x"}, s.bodies)
}
