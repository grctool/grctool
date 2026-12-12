// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package sync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/grctool/grctool/internal/logger"
)

// Error classes reported by a sync alert.
const (
	ErrorClassLocked      = "lock_held"
	ErrorClassCanceled    = "canceled"
	ErrorClassTimeout     = "timeout"
	ErrorClassAuth        = "auth"
	ErrorClassRateLimited = "rate_limited"
	ErrorClassAPI         = "api_error"
	ErrorClassNetwork     = "network"
	ErrorClassOther       = "error"
)

// ErrSyncRunning reports that another process is syncing the same provider.
var ErrSyncRunning = errors.New("another sync of this provider is already running")

const (
	defaultWebhookTimeout = 5 * time.Second
	maxWebhookTimeout     = 30 * time.Second
)

// ClassifyFailure names the kind of an error without repeating any of it.
func ClassifyFailure(err error) string {
	var status interface{ HTTPStatus() int }
	var netErr net.Error
	switch {
	case errors.Is(err, ErrSyncRunning):
		return ErrorClassLocked
	case errors.Is(err, context.Canceled):
		return ErrorClassCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return ErrorClassTimeout
	case errors.As(err, &status):
		switch code := status.HTTPStatus(); {
		case code == http.StatusUnauthorized || code == http.StatusForbidden:
			return ErrorClassAuth
		case code == http.StatusTooManyRequests:
			return ErrorClassRateLimited
		default:
			return ErrorClassAPI
		}
	case errors.As(err, &netErr):
		if netErr.Timeout() {
			return ErrorClassTimeout
		}
		return ErrorClassNetwork
	default:
		return ErrorClassOther
	}
}

// FailureCounts are the totals of a failed sync.
type FailureCounts struct {
	Pulled    int `json:"pulled"`
	Pushed    int `json:"pushed"`
	Conflicts int `json:"conflicts"`
	Manual    int `json:"manual"`
	Errors    int `json:"errors"`
}

// Failure is everything an alert says: no entity names, content, error text
// or credentials.
type Failure struct {
	Event      string        `json:"event"`
	Provider   string        `json:"provider"`
	Counts     FailureCounts `json:"counts"`
	ErrorClass string        `json:"error_class"`
}

// NewFailure describes a provider sync that returned err, or whose result
// lists failures. It reports false when the sync succeeded.
func NewFailure(provider string, result *OrchestratorResult, err error) (Failure, bool) {
	f := Failure{Event: "sync_failed", Provider: provider}
	if result != nil {
		f.Counts = FailureCounts{Pulled: result.PullCount, Pushed: result.PushCount,
			Conflicts: result.ConflictCount, Manual: result.ManualCount, Errors: len(result.Errors)}
		if len(result.Errors) > 0 {
			f.ErrorClass = ErrorClassOther
			if len(result.Failures) > 0 {
				f.ErrorClass = ClassifyFailure(result.Failures[0])
			}
		}
	}
	if err != nil {
		f.ErrorClass = ClassifyFailure(err)
		f.Counts.Errors = max(f.Counts.Errors, 1)
	}
	return f, f.ErrorClass != ""
}

// Alerter reports failed syncs to the log and, when configured, a webhook.
type Alerter struct {
	Log        logger.Logger
	WebhookURL string        // empty means no webhook
	Timeout    time.Duration // bounded to 30s; zero means 5s
}

// Alert never fails: a problem delivering the webhook is only logged. It is
// sent even when ctx was cancelled, within the webhook timeout.
func (a Alerter) Alert(ctx context.Context, f Failure) {
	log := a.Log
	if log == nil {
		log = logger.NewNoop()
	}
	log.Error("ALERT: provider sync failed",
		logger.String("provider", f.Provider),
		logger.String("error_class", f.ErrorClass),
		logger.Int("pulled", f.Counts.Pulled),
		logger.Int("pushed", f.Counts.Pushed),
		logger.Int("conflicts", f.Counts.Conflicts),
		logger.Int("errors", f.Counts.Errors),
	)
	if a.WebhookURL == "" {
		return
	}
	if err := a.post(ctx, f); err != nil {
		log.Warn("sync alert webhook was not delivered", logger.String("reason", err.Error()))
	}
}

// post sends the webhook. Its errors never carry the URL, which may hold a token.
func (a Alerter) post(ctx context.Context, f Failure) error {
	target, err := url.Parse(a.WebhookURL)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" {
		return errors.New("webhook_url is not an http or https URL")
	}
	body, err := json.Marshal(f)
	if err != nil {
		return errors.New("cannot encode the alert")
	}
	timeout := a.Timeout
	if timeout <= 0 {
		timeout = defaultWebhookTimeout
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), min(timeout, maxWebhookTimeout))
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.WebhookURL, bytes.NewReader(body))
	if err != nil {
		return errors.New("cannot build the request")
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New(ClassifyFailure(err))
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("webhook answered %d", resp.StatusCode)
	}
	return nil
}
