// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package accountablehq

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/grctool/grctool/internal/httpretry"
	"github.com/grctool/grctool/internal/utils"
)

// MaxResponseBody caps how many bytes of an API answer are read into memory,
// matching the GitHub tool's cap so an oversized response cannot exhaust the
// process.
const MaxResponseBody = 64 << 20

// Compile-time interface assertion.
var _ AccountableHQClient = (*HTTPClient)(nil)

// HTTPClient implements AccountableHQClient using real HTTP calls.
// Endpoint paths are configurable to support API discovery validation.
type HTTPClient struct {
	baseURL    string
	apiKey     string
	httpClient *http.Client
	retry      httpretry.Policy

	// etags holds the last strong ETag read for each record URL, sent as
	// If-Match on the next write to it.
	mu    sync.Mutex
	etags map[string]string
}

// HTTPClientConfig holds configuration for the HTTP client.
type HTTPClientConfig struct {
	BaseURL string
	APIKey  string
	Timeout time.Duration // per attempt
	// Retry controls rate-limit and transient-failure handling. The zero
	// value uses the httpretry defaults.
	Retry httpretry.Policy
}

// NewHTTPClient creates a real HTTP client for AccountableHQ.
func NewHTTPClient(cfg HTTPClientConfig) *HTTPClient {
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	return &HTTPClient{
		baseURL: strings.TrimRight(cfg.BaseURL, "/"),
		apiKey:  cfg.APIKey,
		retry:   cfg.Retry,
		httpClient: &http.Client{
			Timeout:       timeout,
			CheckRedirect: httpretry.RefuseWriteRedirects,
		},
	}
}

// API collections.
const (
	collectionPolicies      = "policies"
	collectionControls      = "controls"
	collectionEvidenceTasks = "evidence_tasks"
)

// apiResponse wraps the AccountableHQ API response envelope.
type apiResponse struct {
	Data json.RawMessage `json:"data"`
	Meta *apiMeta        `json:"meta,omitempty"`
}

type apiMeta struct {
	Page    int `json:"page"`
	PerPage int `json:"per_page"`
	Total   int `json:"total"`
}

// StatusError is an HTTP error answer from AccountableHQ. Its message names the
// request and classifies the status. It never repeats the response body: a
// server can echo a document or a credential back, and these errors reach the
// terminal, logs, the audit trail and schedule state.
type StatusError struct {
	Status  int
	message string
}

func (e *StatusError) Error() string { return e.message }

// HTTPStatus reports the response status, for error classification.
func (e *StatusError) HTTPStatus() int { return e.Status }

// statusClass names the kind of failure a status stands for.
func statusClass(status int) string {
	switch {
	case status == http.StatusUnauthorized:
		return "authentication failed"
	case status == http.StatusForbidden:
		return "access denied"
	case status == http.StatusNotFound:
		return "not found"
	case status == http.StatusConflict, status == http.StatusPreconditionFailed:
		return "the record changed"
	case status == http.StatusTooManyRequests:
		return "rate limited"
	case status >= 500:
		return "server error"
	}
	return "request rejected"
}

func statusError(resp *http.Response, what string) error {
	method, path := "", ""
	if resp.Request != nil {
		method, path = resp.Request.Method, resp.Request.URL.Path
	}
	return &StatusError{Status: resp.StatusCode, message: fmt.Sprintf("%s: %s %s answered HTTP %d (%s)",
		what, method, path, resp.StatusCode, statusClass(resp.StatusCode))}
}

// do sends one API request, retrying throttled and transient failures.
func (c *HTTPClient) do(ctx context.Context, method, url string, payload []byte) (*http.Response, error) {
	var body io.Reader
	if payload != nil {
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	c.setHeaders(req)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method == http.MethodPut || method == http.MethodPatch {
		if etag := c.etag(url); etag != "" {
			req.Header.Set("If-Match", etag)
		}
	}
	return httpretry.Do(c.httpClient, req, c.retry)
}

func (c *HTTPClient) etag(url string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.etags[url]
}

// noteETag remembers the validator of a record just read. A weak ETag cannot
// be used with If-Match.
func (c *HTTPClient) noteETag(url, etag string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if etag == "" || strings.HasPrefix(etag, "W/") {
		delete(c.etags, url)
		return
	}
	if c.etags == nil {
		c.etags = map[string]string{}
	}
	c.etags[url] = etag
}

// create posts a new record and returns its ID. A POST is resent only when the
// server refused it for rate limiting, so a retry cannot create a second copy.
func (c *HTTPClient) create(ctx context.Context, collection, what string, record any) (string, error) {
	data, err := json.Marshal(record)
	if err != nil {
		return "", fmt.Errorf("marshal %s: %w", what, err)
	}
	resp, err := c.do(ctx, http.MethodPost, fmt.Sprintf("%s/api/v1/%s", c.baseURL, collection), data)
	if err != nil {
		return "", fmt.Errorf("create %s: %w", what, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return "", statusError(resp, fmt.Sprintf("create %s failed", what))
	}
	var result struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", fmt.Errorf("create %s: the server's answer (HTTP %d) is not the expected JSON", what, resp.StatusCode)
	}
	if result.Data.ID == "" {
		return "", fmt.Errorf("create %s: the server answered HTTP %d without a record ID", what, resp.StatusCode)
	}
	return result.Data.ID, nil
}

// send issues a request whose response body is not needed.
func (c *HTTPClient) send(ctx context.Context, method, collection, id, verb, what string, record any) error {
	var data []byte
	if record != nil {
		var err error
		if data, err = json.Marshal(record); err != nil {
			return fmt.Errorf("marshal %s: %w", what, err)
		}
	}
	endpoint, err := recordURL(c.baseURL, collection, id)
	if err != nil {
		return fmt.Errorf("%s %s: %w", verb, what, err)
	}
	resp, err := c.do(ctx, method, endpoint, data)
	if err != nil {
		return fmt.Errorf("%s %s: %w", verb, what, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return statusError(resp, fmt.Sprintf("%s %s %s failed", verb, what, id))
	}
	if method == http.MethodDelete {
		return nil
	}
	// An answer with a body must be about the record that was written. Without
	// one, the read that follows the write says what became of it.
	answer, err := utils.ReadLimited(resp.Body, MaxResponseBody)
	if err != nil {
		return fmt.Errorf("%s %s %s: read the answer: %w", verb, what, id, err)
	}
	if len(bytes.TrimSpace(answer)) == 0 {
		return nil
	}
	var envelope apiResponse
	if json.Unmarshal(answer, &envelope) == nil && len(envelope.Data) > 0 {
		answer = envelope.Data
	}
	if err := checkID(answer, what, id); err != nil {
		return fmt.Errorf("%s %s %s: %w", verb, what, id, err)
	}
	return nil
}

// checkID fails unless data is a record carrying the ID that was asked for.
func checkID(data []byte, what, id string) error {
	var record struct {
		ID any `json:"id"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if decoder.Decode(&record) != nil || record.ID == nil {
		return fmt.Errorf("the server's answer for %s %s does not say which record it is", what, id)
	}
	if got := fmt.Sprint(record.ID); got != id {
		return fmt.Errorf("the server answered with %s %s when %s was asked for", what, got, id)
	}
	return nil
}

// recordURL builds /api/v1/<collection>/<id> with both segments escaped as
// single path segments. Values that could alter the request path are rejected
// before any request leaves the process.
func recordURL(baseURL, collection, id string) (string, error) {
	collectionSeg, err := utils.EscapePathSegment(collection)
	if err != nil {
		return "", fmt.Errorf("invalid collection %q: %w", collection, err)
	}
	idSeg, err := utils.EscapePathSegment(id)
	if err != nil {
		return "", fmt.Errorf("invalid record ID %q: %w", id, err)
	}
	return fmt.Sprintf("%s/api/v1/%s/%s", baseURL, collectionSeg, idSeg), nil
}

func (c *HTTPClient) TestConnection(ctx context.Context) error {
	resp, err := c.do(ctx, http.MethodGet, c.baseURL+"/api/v1/policies?per_page=1", nil)
	if err != nil {
		return fmt.Errorf("connection test: %w", err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode >= 400:
		return statusError(resp, "connection test failed")
	}
	return nil
}

// Patch changes only the given fields of a record. The values are absolute, so
// sending the same patch twice cannot create a duplicate and it is retried.
func (c *HTTPClient) Patch(ctx context.Context, collection, id string, fields map[string]any) error {
	return c.send(httpretry.WithIdempotent(ctx), http.MethodPatch, collection, id, "update", noun(collection), fields)
}

// Record returns a record as the server holds it, including fields grctool
// does not know.
func (c *HTTPClient) Record(ctx context.Context, collection, id string) (map[string]any, error) {
	endpoint, err := recordURL(c.baseURL, collection, id)
	if err != nil {
		return nil, err
	}
	body, _, err := c.doGet(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber() // numbers go back exactly as they came
	var record map[string]any
	if err := decoder.Decode(&record); err != nil || len(record) == 0 {
		return nil, fmt.Errorf("the server's answer for %s %s is not a JSON record", noun(collection), id)
	}
	if err := checkID(body, noun(collection), id); err != nil {
		return nil, err
	}
	return record, nil
}

// Replace sends a whole record. The caller builds it from Record, so that
// fields grctool does not know are kept.
func (c *HTTPClient) Replace(ctx context.Context, collection, id string, record map[string]any) error {
	return c.send(ctx, http.MethodPut, collection, id, "replace", noun(collection), record)
}

func noun(collection string) string {
	switch collection {
	case collectionPolicies:
		return "policy"
	case collectionControls:
		return "control"
	default:
		return "evidence task"
	}
}

func (c *HTTPClient) ListPolicies(ctx context.Context, page, pageSize int) ([]AHQPolicy, int, error) {
	if pageSize == 0 {
		pageSize = 25
	}
	url := fmt.Sprintf("%s/api/v1/policies?page=%d&per_page=%d", c.baseURL, page+1, pageSize) // API is 1-indexed

	body, meta, err := c.doGet(ctx, url)
	if err != nil {
		return nil, 0, err
	}

	var policies []AHQPolicy
	if err := json.Unmarshal(body, &policies); err != nil {
		return nil, 0, errNotJSON("policies")
	}

	total := 0 // the server gave none
	if meta != nil {
		total = meta.Total
	}
	return policies, total, nil
}

func (c *HTTPClient) GetPolicy(ctx context.Context, id string) (*AHQPolicy, error) {
	endpoint, err := recordURL(c.baseURL, collectionPolicies, id)
	if err != nil {
		return nil, err
	}

	body, _, err := c.doGet(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	if err := checkID(body, "policy", id); err != nil {
		return nil, err
	}

	var policy AHQPolicy
	if err := json.Unmarshal(body, &policy); err != nil {
		return nil, errNotJSON("policy")
	}
	return &policy, nil
}

func (c *HTTPClient) CreatePolicy(ctx context.Context, policy *AHQPolicy) (string, error) {
	return c.create(ctx, collectionPolicies, "policy", policy)
}

func (c *HTTPClient) UpdatePolicy(ctx context.Context, id string, policy *AHQPolicy) error {
	return c.send(ctx, http.MethodPut, collectionPolicies, id, "update", "policy", policy)
}

func (c *HTTPClient) DeletePolicy(ctx context.Context, id string) error {
	return c.send(ctx, http.MethodDelete, collectionPolicies, id, "delete", "policy", nil)
}

func (c *HTTPClient) ListControls(ctx context.Context, page, pageSize int) ([]AHQControl, int, error) {
	if pageSize == 0 {
		pageSize = 25
	}
	url := fmt.Sprintf("%s/api/v1/controls?page=%d&per_page=%d", c.baseURL, page+1, pageSize) // API is 1-indexed

	body, meta, err := c.doGet(ctx, url)
	if err != nil {
		return nil, 0, err
	}

	var controls []AHQControl
	if err := json.Unmarshal(body, &controls); err != nil {
		return nil, 0, errNotJSON("controls")
	}

	total := 0 // the server gave none
	if meta != nil {
		total = meta.Total
	}
	return controls, total, nil
}

func (c *HTTPClient) GetControl(ctx context.Context, id string) (*AHQControl, error) {
	endpoint, err := recordURL(c.baseURL, collectionControls, id)
	if err != nil {
		return nil, err
	}

	body, _, err := c.doGet(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	if err := checkID(body, "control", id); err != nil {
		return nil, err
	}

	var control AHQControl
	if err := json.Unmarshal(body, &control); err != nil {
		return nil, errNotJSON("control")
	}
	return &control, nil
}

func (c *HTTPClient) CreateControl(ctx context.Context, control *AHQControl) (string, error) {
	return c.create(ctx, collectionControls, "control", control)
}

func (c *HTTPClient) UpdateControl(ctx context.Context, id string, control *AHQControl) error {
	return c.send(ctx, http.MethodPut, collectionControls, id, "update", "control", control)
}

func (c *HTTPClient) DeleteControl(ctx context.Context, id string) error {
	return c.send(ctx, http.MethodDelete, collectionControls, id, "delete", "control", nil)
}

func (c *HTTPClient) ListEvidenceTasks(ctx context.Context, page, pageSize int) ([]AHQEvidenceTask, int, error) {
	if pageSize == 0 {
		pageSize = 25
	}
	url := fmt.Sprintf("%s/api/v1/evidence_tasks?page=%d&per_page=%d", c.baseURL, page+1, pageSize) // API is 1-indexed

	body, meta, err := c.doGet(ctx, url)
	if err != nil {
		return nil, 0, err
	}

	var tasks []AHQEvidenceTask
	if err := json.Unmarshal(body, &tasks); err != nil {
		return nil, 0, errNotJSON("evidence tasks")
	}

	total := 0 // the server gave none
	if meta != nil {
		total = meta.Total
	}
	return tasks, total, nil
}

func (c *HTTPClient) GetEvidenceTask(ctx context.Context, id string) (*AHQEvidenceTask, error) {
	endpoint, err := recordURL(c.baseURL, collectionEvidenceTasks, id)
	if err != nil {
		return nil, err
	}

	body, _, err := c.doGet(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	if err := checkID(body, "evidence task", id); err != nil {
		return nil, err
	}

	var task AHQEvidenceTask
	if err := json.Unmarshal(body, &task); err != nil {
		return nil, errNotJSON("evidence task")
	}
	return &task, nil
}

func (c *HTTPClient) CreateEvidenceTask(ctx context.Context, task *AHQEvidenceTask) (string, error) {
	return c.create(ctx, collectionEvidenceTasks, "evidence task", task)
}

func (c *HTTPClient) UpdateEvidenceTask(ctx context.Context, id string, task *AHQEvidenceTask) error {
	return c.send(ctx, http.MethodPut, collectionEvidenceTasks, id, "update", "evidence task", task)
}

func (c *HTTPClient) DeleteEvidenceTask(ctx context.Context, id string) error {
	return c.send(ctx, http.MethodDelete, collectionEvidenceTasks, id, "delete", "evidence task", nil)
}

// errNotJSON reports an unreadable answer without quoting any of it.
func errNotJSON(what string) error {
	return fmt.Errorf("parse %s: the server's answer is not the expected JSON", what)
}

func (c *HTTPClient) setHeaders(req *http.Request) {
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "grctool/1.0")
}

func (c *HTTPClient) doGet(ctx context.Context, url string) (json.RawMessage, *apiMeta, error) {
	resp, err := c.do(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("HTTP request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return nil, nil, statusError(resp, "API error")
	}
	c.noteETag(url, resp.Header.Get("ETag"))

	body, err := utils.ReadLimited(resp.Body, MaxResponseBody)
	if err != nil {
		return nil, nil, fmt.Errorf("read response: %w", err)
	}

	// Try envelope format first
	var envelope apiResponse
	if err := json.Unmarshal(body, &envelope); err == nil && len(envelope.Data) > 0 {
		return envelope.Data, envelope.Meta, nil
	}

	// Fall back to raw body (no envelope)
	return body, nil, nil
}
