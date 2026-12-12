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

package transport

import (
	"net/http"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/logger"
)

// LoggingTransport wraps an http.RoundTripper to log requests and responses: the
// method, the URL without user, query and fragment, the status, the sizes and a
// few harmless headers. Bodies are never logged, at any level: they hold
// evidence, signed links and credentials.
type LoggingTransport struct {
	Transport http.RoundTripper
	Logger    logger.Logger
}

// NewLoggingTransport creates a new logging transport
func NewLoggingTransport(transport http.RoundTripper, log logger.Logger) *LoggingTransport {
	if transport == nil {
		transport = http.DefaultTransport
	}
	if log == nil {
		log = logger.WithComponent("http")
		// If global logger isn't initialized, create a default one
		if log == nil {
			defaultConfig := logger.DefaultConfig()
			newLog, err := logger.New(defaultConfig)
			if err == nil {
				log = newLog.WithComponent("http")
			}
		}
	}
	return &LoggingTransport{
		Transport: transport,
		Logger:    log,
	}
}

// RoundTrip implements the http.RoundTripper interface
func (t *LoggingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	start := time.Now()

	// Debug log: method, URL, and basic info
	t.Logger.Debug("http request",
		logger.String("method", req.Method),
		logger.String("url", logger.SafeURL(req.URL)),
		logger.String("host", req.Host),
		logger.Int("content_length", int(req.ContentLength)),
	)

	t.Logger.Trace("http request details", headerFields(req.Header)...)

	// Execute the request
	resp, err := t.Transport.RoundTrip(req)

	duration := time.Since(start)

	if err != nil {
		t.Logger.Debug("http request failed",
			logger.String("method", req.Method),
			logger.String("url", logger.SafeURL(req.URL)),
			logger.Duration("duration", duration),
			logger.Error(err),
		)
		return nil, err
	}

	// Debug log: response code and basic info
	t.Logger.Debug("http response",
		logger.String("method", req.Method),
		logger.String("url", logger.SafeURL(req.URL)),
		logger.Int("status_code", resp.StatusCode),
		logger.String("status", resp.Status),
		logger.Duration("duration", duration),
		logger.Int("content_length", int(resp.ContentLength)),
	)

	t.Logger.Trace("http response details", headerFields(resp.Header)...)

	return resp, nil
}

// loggedHeaders are the only headers logged. Any other may hold a credential,
// under a name nobody thought of.
var loggedHeaders = []string{
	"Accept", "Content-Length", "Content-Type", "Date", "Location", "Retry-After", "User-Agent",
	"X-Github-Api-Version", "X-Github-Request-Id", "X-Ratelimit-Limit", "X-Ratelimit-Remaining", "X-Ratelimit-Reset", "X-Request-Id",
}

func headerFields(header http.Header) []logger.Field {
	var fields []logger.Field
	for _, name := range loggedHeaders {
		for _, value := range header.Values(name) {
			if name == "Location" {
				value = logger.SafeURLText(value)
			}
			fields = append(fields, logger.String("header_"+strings.ReplaceAll(strings.ToLower(name), "-", "_"), value))
		}
	}
	return fields
}
