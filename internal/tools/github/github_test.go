// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/logger"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBaseURL(t *testing.T) {
	t.Parallel()
	for override, want := range map[string]string{"": apiURL, "http://127.0.0.1:80/": "http://127.0.0.1:80", "https://[::1]:1": "https://[::1]:1"} {
		got, err := baseURL(override)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
	for _, override := range []string{"http://localhost:1", "https://example.com", "http://127.0.0.1.example.com", "http://u:p@127.0.0.1", "ftp://127.0.0.1", "127.0.0.1:80"} {
		_, err := baseURL(override)
		assert.Error(t, err, override)
	}
}

func TestIsPlaceholder(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"Workflow analysis report", "Review analysis report\n", `{"ok":true,"data":{"result":"Detailed permissions report"}}`, `{"result":"Security features matrix"}`} {
		assert.True(t, IsPlaceholder([]byte(text)), text)
	}
	for _, text := range []string{"", "{", "# Workflow analysis report\n\nTwo workflows.", `{"ok":true,"data":{"result":"# GitHub repository access"}}`, "The Workflow analysis report"} {
		assert.False(t, IsPlaceholder([]byte(text)), text)
	}
}

func testSession(t *testing.T, handler http.HandlerFunc) *session {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	t.Setenv(apiURLVariable, server.URL)
	t.Setenv("VCR_MODE", "off")
	cfg := &config.Config{Storage: config.StorageConfig{DataDir: t.TempDir()}}
	cfg.Auth.GitHub.Token = "fixture"
	log, err := logger.New(&logger.Config{Level: logger.ErrorLevel, Format: "text", Output: "stderr"})
	require.NoError(t, err)
	s, err := NewClient(cfg, log).open(context.Background(), "acme/app", false)
	require.NoError(t, err)
	return s
}

// A server without Link headers is read until a page is not full.
func TestAll_PagesWithoutLink(t *testing.T) {
	s := testSession(t, func(w http.ResponseWriter, r *http.Request) {
		count := map[string]int{"1": pageSize, "2": pageSize, "3": 1}[r.URL.Query().Get("page")]
		items := make([]account, count)
		for i := range items {
			items[i].Login = fmt.Sprint(r.URL.Query().Get("page"), "-", i)
		}
		_ = json.NewEncoder(w).Encode(items)
	})
	list, err := all[account](s, "/x", "")
	require.NoError(t, err)
	assert.Len(t, list, 2*pageSize+1)
	assert.Equal(t, "3-0", list[2*pageSize].Login)
}

func TestRefusal_IsNotARateLimit(t *testing.T) {
	headers := map[string]string{}
	status, body := 403, `{"message":"no access with fixture"}`
	s := testSession(t, func(w http.ResponseWriter, _ *http.Request) {
		for key, value := range headers {
			w.Header().Set(key, value)
		}
		w.WriteHeader(status)
		_, _ = fmt.Fprint(w, body)
	})
	err := s.exists("/x")
	refused, ok := refusal(err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, "no access with [REDACTED]", refused.message)

	headers["X-RateLimit-Remaining"] = "0"
	err = s.exists("/x")
	_, ok = refusal(err)
	assert.False(t, ok)
	require.ErrorContains(t, err, "rate limit")

	headers, status, body = map[string]string{}, 200, `{"broken`
	var into map[string]any
	require.ErrorContains(t, s.read("/x", &into), "not the expected JSON")
	_, err = all[account](s, "/x", "")
	require.Error(t, err)
}

func TestTools_Definitions(t *testing.T) {
	t.Parallel()
	log, err := logger.New(&logger.Config{Level: logger.ErrorLevel, Format: "text", Output: "stderr"})
	require.NoError(t, err)
	names := map[string]bool{}
	for _, tool := range Tools(NewClient(&config.Config{}, log)) {
		assert.False(t, names[tool.Name()])
		names[tool.Name()] = true
		definition := tool.GetClaudeToolDefinition()
		assert.Equal(t, tool.Name(), definition.Name)
		assert.Contains(t, definition.InputSchema["properties"], "repository")
		_, _, err := tool.Execute(context.Background(), map[string]any{"repository": "not a repository", "query": "x"})
		assert.Error(t, err)
	}
	assert.Len(t, names, 7)
}

func TestMatcherAndTriggers(t *testing.T) {
	t.Parallel()
	w := parseWorkflow(".github/workflows/release.yml", "name: Ship [it]\non: [push, pull_request_target]\njobs:\n  a:\n    uses: acme/x/.github/workflows/y.yml@main\n")
	require.Empty(t, w.problem)
	assert.Equal(t, []string{"push", "pull_request_target"}, w.triggers)
	for pattern, want := range map[string]bool{"release.yml": true, "SHIP*": true, "ship [it]": true, "*workflows/rel*": true, "rel": false, "ship i": false} {
		match, err := matcher([]string{pattern})
		require.NoError(t, err)
		assert.Equal(t, want, match(&w), pattern)
	}
	assert.True(t, unpinned(w.jobs[0].uses))
	assert.False(t, unpinned("a/b@"+strings.Repeat("a", 40)))
	assert.False(t, unpinned("./local"))
	assert.NotEmpty(t, func() string { w := parseWorkflow("x.yml", "jobs: ["); return w.problem }())
}
