// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

// Package httpretry resends HTTP requests that a provider throttled or failed
// transiently. It honors Retry-After, otherwise backs off exponentially with
// jitter, caps both the number of retries and the total time spent waiting,
// and stops when the request context is cancelled.
//
// A write is resent only when that cannot create a duplicate:
//   - GET, HEAD, OPTIONS, TRACE, PUT and DELETE are idempotent and are resent
//     on throttling, on 500, 502, 503 and 504, and on transport errors;
//   - POST and PATCH are resent only when the server refused the request
//     without acting on it (throttling), unless the caller marked the request
//     with WithIdempotent.
//
// Idempotent is not the same as safe: a record can change between two
// attempts. A caller that knows what the record must still look like sets
// WithRetryCheck, and is asked before every resend.
//
// Use Do with a plain *http.Client, or wrap a client's RoundTripper in a
// Transport for libraries that only accept an *http.Client.
package httpretry

import (
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/logger"
)

// Defaults used for zero Policy fields.
const (
	DefaultMaxRetries   = 4
	DefaultBaseDelay    = 500 * time.Millisecond
	DefaultMaxDelay     = 30 * time.Second
	DefaultMaxTotalWait = 2 * time.Minute
)

// drainLimit bounds how much of a discarded response body is read so that the
// connection can be reused.
const drainLimit = 64 << 10

// Policy configures retrying. The zero value uses the defaults.
type Policy struct {
	// MaxRetries is the number of resends after the first attempt. A negative
	// value disables retrying.
	MaxRetries int
	// BaseDelay is the first backoff step; each retry doubles it.
	BaseDelay time.Duration
	// MaxDelay caps one backoff step. It does not shorten a Retry-After.
	MaxDelay time.Duration
	// MaxTotalWait caps the time spent waiting between attempts of one request.
	// A Retry-After that does not fit in what is left ends the retrying.
	MaxTotalWait time.Duration

	// Throttled reports whether a response other than 429 also means the
	// request was rate limited and not acted on (Google APIs answer 403 with a
	// rateLimitExceeded reason). An implementation that reads the body must
	// replace it.
	Throttled func(*http.Response) bool

	// Sleep, Jitter and Now are replaced in tests. Sleep must return the
	// context error when the context ends first; Jitter returns [0,1).
	Sleep  func(ctx context.Context, d time.Duration) error
	Jitter func() float64
	Now    func() time.Time
}

type idempotentKey struct{}

// WithIdempotent marks requests made with ctx as safe to send twice, so a POST
// or PATCH is retried like a GET. Use it only when a repeat cannot create a
// second record: an update that sets absolute values, or a request carrying an
// idempotency key the server honors.
func WithIdempotent(ctx context.Context) context.Context {
	return context.WithValue(ctx, idempotentKey{}, true)
}

type retryCheckKey struct{}

// WithRetryCheck asks check before a request made with ctx is sent again. An
// error from it ends the retrying and is returned in place of the response.
// check must not use ctx for requests of its own.
func WithRetryCheck(ctx context.Context, check func() error) context.Context {
	return context.WithValue(ctx, retryCheckKey{}, check)
}

// CheckRetry runs the check set on ctx, if any. A caller that itself sends a
// write a second time, such as a full update after a refused partial one, calls
// it first.
func CheckRetry(ctx context.Context) error {
	if check, ok := ctx.Value(retryCheckKey{}).(func() error); ok {
		return check()
	}
	return nil
}

func idempotent(req *http.Request) bool {
	switch req.Method {
	case "", http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace,
		http.MethodPut, http.MethodDelete:
		return true
	}
	marked, _ := req.Context().Value(idempotentKey{}).(bool)
	return marked
}

// RefuseWriteRedirects is an http.Client CheckRedirect. Following a redirect
// sends a write again (307, 308) or turns it into a read (301 to 303), so the
// redirect answer to a write is handed to the caller, which does not know what
// became of it. Reads are redirected as usual.
func RefuseWriteRedirects(_ *http.Request, via []*http.Request) error {
	switch via[0].Method {
	case "", http.MethodGet, http.MethodHead, http.MethodOptions:
		if len(via) < 10 {
			return nil
		}
		return errors.New("stopped after 10 redirects")
	}
	return http.ErrUseLastResponse
}

// Do sends req with client, retrying according to p. The client's Timeout
// applies to each attempt; the waits between attempts are outside it. When
// retrying ends without success, Do returns the last response or error.
func Do(client *http.Client, req *http.Request, p Policy) (*http.Response, error) {
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := p.run(req, client.Do)
	return resp, logger.SafeError(err)
}

// Transport applies a Policy to every request sent through Base. Do not set
// http.Client.Timeout on the client using it: that timeout would cover the
// waits too. Bound the request context instead.
type Transport struct {
	Base   http.RoundTripper // nil means http.DefaultTransport
	Policy Policy
}

// RoundTrip implements http.RoundTripper.
func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.Base
	if base == nil {
		base = http.DefaultTransport
	}
	return t.Policy.run(req, base.RoundTrip)
}

func (p Policy) run(req *http.Request, send func(*http.Request) (*http.Response, error)) (*http.Response, error) {
	p = p.withDefaults()
	ctx := req.Context()
	// A body that cannot be rewound cannot be sent a second time.
	replayable := req.Body == nil || req.Body == http.NoBody || req.GetBody != nil

	var waited time.Duration
	attemptReq := req
	for attempt := 0; ; attempt++ {
		resp, err := send(attemptReq)
		if !replayable || attempt >= p.MaxRetries || ctx.Err() != nil || !p.retriable(req, resp, err) {
			return resp, err
		}

		delay, ok := p.delay(attempt, resp, p.MaxTotalWait-waited)
		if !ok {
			return resp, err
		}
		next := req.Clone(ctx)
		if req.GetBody != nil {
			body, bodyErr := req.GetBody()
			if bodyErr != nil {
				return resp, err
			}
			next.Body = body
		}
		if resp != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, drainLimit))
			_ = resp.Body.Close()
		}
		if sleepErr := p.Sleep(ctx, delay); sleepErr != nil {
			return nil, sleepErr
		}
		waited += delay
		if checkErr := CheckRetry(ctx); checkErr != nil {
			return nil, checkErr
		}
		attemptReq = next
	}
}

func (p Policy) retriable(req *http.Request, resp *http.Response, err error) bool {
	if err != nil {
		// The request may have reached the server.
		return idempotent(req)
	}
	if resp.StatusCode == http.StatusTooManyRequests || (p.Throttled != nil && p.Throttled(resp)) {
		return true
	}
	switch resp.StatusCode {
	case http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return idempotent(req)
	}
	return false
}

// delay returns how long to wait before the next attempt. It reports false
// when the wait does not fit in the remaining budget.
func (p Policy) delay(attempt int, resp *http.Response, remaining time.Duration) (time.Duration, bool) {
	if resp != nil {
		if after, ok := retryAfter(resp.Header.Get("Retry-After"), p.Now()); ok {
			if after > remaining {
				return 0, false
			}
			// Never earlier than asked; spread clients a little past it.
			return min(after+time.Duration(p.Jitter()*float64(p.BaseDelay)), remaining), true
		}
	}
	step := p.MaxDelay
	if attempt < 30 {
		if d := p.BaseDelay << attempt; d > 0 && d < step {
			step = d
		}
	}
	d := step/2 + time.Duration(p.Jitter()*float64(step/2))
	if remaining <= 0 {
		return 0, false
	}
	return min(d, remaining), true
}

// retryAfter parses a Retry-After value: delay seconds or an HTTP date.
func retryAfter(value string, now time.Time) (time.Duration, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		if seconds < 0 {
			return 0, false
		}
		// Anything past a year would overflow and is over any budget anyway.
		return time.Duration(min(seconds, 365*24*3600)) * time.Second, true
	}
	when, err := http.ParseTime(value)
	if err != nil {
		return 0, false
	}
	return max(when.Sub(now), 0), true
}

func (p Policy) withDefaults() Policy {
	if p.MaxRetries == 0 {
		p.MaxRetries = DefaultMaxRetries
	}
	if p.BaseDelay <= 0 {
		p.BaseDelay = DefaultBaseDelay
	}
	if p.MaxDelay <= 0 {
		p.MaxDelay = DefaultMaxDelay
	}
	if p.MaxTotalWait <= 0 {
		p.MaxTotalWait = DefaultMaxTotalWait
	}
	if p.Sleep == nil {
		p.Sleep = sleep
	}
	if p.Jitter == nil {
		p.Jitter = rand.Float64
	}
	if p.Now == nil {
		p.Now = time.Now
	}
	return p
}

func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return ctx.Err()
	}
}
