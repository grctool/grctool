// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package gdrive

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/filelock"
	"github.com/grctool/grctool/internal/httpretry"
	"github.com/grctool/grctool/internal/naming"
	"golang.org/x/oauth2"
)

const (
	driveDailyLimit   = 12000
	sheetsMinuteLimit = 60
)

type quotaState struct {
	UTCDate     string      `json:"utc_date"`
	Drive       int         `json:"drive"`
	SheetReads  []time.Time `json:"sheet_reads,omitempty"`
	SheetWrites []time.Time `json:"sheet_writes,omitempty"`
}

type quotaTransport struct {
	base     http.RoundTripper
	path     string
	userPath string
	now      func() time.Time
}

func (q quotaTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var quota string
	switch {
	case strings.HasPrefix(req.URL.Path, "/v4/spreadsheets"):
		quota = "Sheets reads"
		if req.Method != http.MethodGet && !strings.HasSuffix(req.URL.Path, ":batchGetByDataFilter") {
			quota = "Sheets writes"
		}
		if q.userPath != "" {
			q.path = q.userPath
		}
	case strings.Contains(req.URL.Path, "/drive/v3/"), strings.HasPrefix(req.URL.Path, "/document/"),
		req.URL.Hostname() == "drive.google.com":
		quota = "Drive"
	}
	if quota != "" {
		if err := q.reserve(req, quota); err != nil {
			// Pass a terminal response through the retry transport. safeHTTP
			// returns the original local error before it reaches the API client.
			return &http.Response{
				StatusCode: http.StatusBadRequest,
				Body:       quotaRefusal{http.NoBody, err},
			}, nil
		}
	}
	return q.base.RoundTrip(req)
}

func (q quotaTransport) reserve(req *http.Request, quota string) error {
	if err := req.Context().Err(); err != nil {
		return err
	}
	for _, name := range []string{q.path, q.path + ".lock"} {
		if err := naming.CheckDataPath(filepath.Dir(q.path), name); err != nil {
			return err
		}
	}
	return filelock.With(q.path+".lock", filelock.DefaultTimeout, func() error {
		if err := req.Context().Err(); err != nil {
			return err
		}
		state := quotaState{}
		err := readJSON(q.path, &state)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("read Google API quota state: %w", err)
		}

		now := q.now().UTC()
		day := now.Format(time.DateOnly)
		if state.UTCDate < day {
			state.Drive, state.UTCDate = 0, day
		}
		if quota != "Drive" {
			times := &state.SheetReads
			if quota == "Sheets writes" {
				times = &state.SheetWrites
			}
			recent := (*times)[:0]
			for _, previous := range *times {
				if now.Sub(previous) < time.Minute {
					recent = append(recent, previous)
				}
			}
			if len(recent) >= sheetsMinuteLimit {
				return fmt.Errorf("quota reached for Google %s (%d requests per minute)", quota, sheetsMinuteLimit)
			}
			*times = append(recent, now)
		} else {
			if state.Drive >= driveDailyLimit {
				return fmt.Errorf("quota reached for Google Drive (%d requests per UTC day)", driveDailyLimit)
			}
			state.Drive++
		}
		return writeJSON(q.path, state)
	})
}

// readJSON and writeJSON are called under a lock on path+".lock".
func readJSON(path string, value any) error {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	data, err := root.ReadFile(filepath.Base(path))
	if err != nil {
		return err
	}
	return json.Unmarshal(data, value)
}

func writeJSON(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return config.WriteNewFile(path, data, 0o600)
}

// googleThrottled recognizes Google's rate-limit reasons on HTTP 403.
// Keep the response readable when the retry budget is exhausted.
func googleThrottled(resp *http.Response) bool {
	if resp.StatusCode != http.StatusForbidden || resp.Body == nil {
		return false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	resp.Body = replayBody{Reader: io.MultiReader(bytes.NewReader(body), resp.Body), Closer: resp.Body}
	if err != nil {
		return false
	}
	var payload struct {
		Error struct {
			Errors []struct{ Reason string }
		}
	}
	if json.Unmarshal(body, &payload) != nil {
		return false
	}
	for _, entry := range payload.Error.Errors {
		if entry.Reason == "rateLimitExceeded" || entry.Reason == "userRateLimitExceeded" {
			return true
		}
	}
	return false
}

// safeHTTP strips provider response bodies after the retry transport has
// checked throttling. Bodies can echo the document or credentials.
type safeHTTP struct{ base http.RoundTripper }

type quotaRefusal struct {
	io.ReadCloser
	cause error
}

type driveHTTPError struct {
	method, path string
	status       int
}

func (e driveHTTPError) Error() string {
	return fmt.Sprintf("Google API %s %s returned HTTP %d", e.method, e.path, e.status)
}

func (e driveHTTPError) HTTPStatus() int { return e.status }

func (s safeHTTP) RoundTrip(req *http.Request) (*http.Response, error) {
	transport := s.base
	if oneAttempt, _ := req.Context().Value(singleSheetAttemptKey{}).(bool); oneAttempt {
		// Retain a definite refusal (including 429) for the create result.
		// An ambiguous response cannot safely be followed by a second create.
		if retry, ok := transport.(*httpretry.Transport); ok && retry.Base != nil {
			transport = retry.Base
		}
	}
	resp, err := transport.RoundTrip(req)
	var oauthErr *oauth2.RetrieveError
	if errors.As(err, &oauthErr) && oauthErr.Response != nil {
		return nil, nothingSent{driveHTTPError{"POST", "OAuth token", oauthErr.Response.StatusCode}}
	}
	if resp != nil {
		if refused, ok := resp.Body.(quotaRefusal); ok {
			return nil, nothingSent{refused.cause}
		}
	}
	if err != nil || resp.StatusCode < 400 {
		return resp, err
	}
	_ = resp.Body.Close()
	return nil, driveHTTPError{req.Method, req.URL.EscapedPath(), resp.StatusCode}
}

type replayBody struct {
	io.Reader
	io.Closer
}
