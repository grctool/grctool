// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

// Package github holds the tools that read evidence from GitHub. Every tool
// reads through a session, which pages every list to its end and tells a
// refused read (403 or 404) from a failed one. A refused read is named in the
// report; a failed one ends the tool with an error.
package github

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/httpretry"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/transport"
	"github.com/grctool/grctool/internal/vcr"
)

const (
	apiURL = "https://api.github.com"
	// apiURLVariable replaces apiURL in tests. Only a loopback address is
	// accepted, because the token is sent there.
	apiURLVariable = "GRCTOOL_GITHUB_API_URL"

	jsonAccept = "application/vnd.github+json"
	rawAccept  = "application/vnd.github.raw+json"

	pageSize     = 100
	maxPages     = 1000
	maxBody      = 64 << 20
	cacheMaxAge  = 30 * time.Minute
	searchPerMin = 30
)

// Client reads the GitHub REST API. It is safe for concurrent use.
type Client struct {
	httpClient *http.Client
	logger     logger.Logger
	baseURL    string
	baseErr    error
	token      string
	noToken    bool // recorded answers need no token
	repository string
	maxIssues  int
	cacheDir   string

	searchGap  time.Duration
	searchLock sync.Mutex
	nextSearch time.Time
}

// NewClient creates a client from the configuration. The token comes from
// auth.github.token or evidence.tools.github.api_token.
func NewClient(cfg *config.Config, log logger.Logger) *Client {
	settings := cfg.Evidence.Tools.GitHub
	token := strings.TrimSpace(cfg.Auth.GitHub.Token)
	if token == "" {
		token = strings.TrimSpace(settings.APIToken)
	}
	client := &Client{
		logger: log, token: token, repository: settings.Repository, maxIssues: settings.MaxIssues,
		cacheDir: filepath.Join(cfg.Storage.DataDir, "github_cache", "responses"),
	}
	client.baseURL, client.baseErr = baseURL(os.Getenv(apiURLVariable))

	var base http.RoundTripper
	if recorded := vcr.FromEnvironment(); recorded != nil && recorded.Enabled {
		base = vcr.New(recorded)
		client.cacheDir = ""
		client.noToken = recorded.Mode == vcr.ModePlayback
	} else {
		base = transport.NewLoggingTransport(http.DefaultTransport, log.WithComponent("github-api-client"))
	}
	client.httpClient = &http.Client{
		Timeout:   2 * time.Minute,
		Transport: &httpretry.Transport{Base: base, Policy: httpretry.Policy{MaxRetries: 2}},
	}

	perMinute := settings.RateLimit
	if perMinute <= 0 {
		perMinute = searchPerMin
	}
	client.searchGap = time.Minute / time.Duration(perMinute)
	return client
}

// baseURL returns the API address. An override must name this computer.
func baseURL(override string) (string, error) {
	if override == "" {
		return apiURL, nil
	}
	parsed, err := url.Parse(override)
	if err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.User == nil {
		if ip := net.ParseIP(parsed.Hostname()); ip != nil && ip.IsLoopback() {
			return strings.TrimSuffix(override, "/"), nil
		}
	}
	return "", fmt.Errorf("%s is for tests and accepts only a loopback address, such as http://127.0.0.1:8080", apiURLVariable)
}

// apiError is an answer from GitHub other than success.
type apiError struct {
	status  int
	message string
	limited bool
}

func (e *apiError) Error() string {
	if e.limited {
		return fmt.Sprintf("the GitHub rate limit is used up (GitHub answered %d: %s)", e.status, e.message)
	}
	return fmt.Sprintf("GitHub answered %d: %s", e.status, e.message)
}

// refusal returns the error when GitHub answered that the token may not read
// this, or that it does not exist. GitHub answers 404 for both.
func refusal(err error) (*apiError, bool) {
	var answer *apiError
	if errors.As(err, &answer) && !answer.limited && (answer.status == http.StatusForbidden || answer.status == http.StatusNotFound) {
		return answer, true
	}
	return nil, false
}

// session is one run of one tool against one repository.
type session struct {
	*Client
	ctx      context.Context
	owner    string
	repo     string
	useCache bool
	started  time.Time
	oldest   time.Time // when the oldest answer used was read
	cached   bool      // an answer came from the cache
	files    *bool     // whether the token may read the files, once known
}

var repositoryName = regexp.MustCompile(`^[a-zA-Z0-9_.-]+/[a-zA-Z0-9_.-]+$`)

// open starts a session. Without a repository parameter it uses the configured one.
func (c *Client) open(ctx context.Context, repository string, useCache bool) (*session, error) {
	if c.baseErr != nil {
		return nil, c.baseErr
	}
	if repository == "" {
		repository = c.repository
	}
	if repository == "" {
		return nil, errors.New("no repository: pass --repository owner/repo or set evidence.tools.github.repository")
	}
	if !repositoryName.MatchString(repository) {
		return nil, fmt.Errorf("repository %q is not in the form owner/repo", repository)
	}
	if c.token == "" && !c.noToken {
		return nil, errors.New("no GitHub token: set auth.github.token, sign in with 'gh auth login', or set GITHUB_TOKEN")
	}
	owner, repo, _ := strings.Cut(repository, "/")
	now := time.Now()
	return &session{Client: c, ctx: ctx, owner: owner, repo: repo, useCache: useCache, started: now, oldest: now}, nil
}

func (s *session) repository() string { return s.owner + "/" + s.repo }

// repoPath is a path below the repository. Each part is escaped.
func (s *session) repoPath(parts ...string) string {
	path := "/repos/" + url.PathEscape(s.owner) + "/" + url.PathEscape(s.repo)
	for _, part := range parts {
		path += "/" + url.PathEscape(part)
	}
	return path
}

// answer is a successful response. Next says that GitHub has another page.
type answer struct {
	Body   []byte    `json:"body"`
	Next   bool      `json:"next"`
	Paged  bool      `json:"paged"`
	ReadAt time.Time `json:"read_at"`
}

// get reads one path.
func (s *session) get(path, accept string) (*answer, error) {
	if hit := s.load(path, accept); hit != nil {
		s.cached = true
		if hit.ReadAt.Before(s.oldest) {
			s.oldest = hit.ReadAt
		}
		return hit, nil
	}
	req, err := http.NewRequestWithContext(s.ctx, http.MethodGet, s.baseURL+path, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create the GitHub request: %w", logger.SafeError(err))
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "grctool/1.0")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if s.token != "" {
		req.Header.Set("Authorization", "Bearer "+s.token)
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to read GitHub: %w", logger.SafeError(err))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, fmt.Errorf("failed to read the GitHub answer: %w", logger.SafeError(err))
	}
	if len(body) > maxBody {
		return nil, fmt.Errorf("the GitHub answer is larger than %d MiB", maxBody>>20)
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		return nil, s.refuse(resp, body)
	}
	link := resp.Header.Get("Link")
	result := &answer{Body: body, Next: strings.Contains(link, `rel="next"`), Paged: link != "", ReadAt: time.Now()}
	s.save(path, accept, result)
	return result, nil
}

func (s *session) refuse(resp *http.Response, body []byte) error {
	var said struct {
		Message string `json:"message"`
	}
	message := http.StatusText(resp.StatusCode)
	if json.Unmarshal(body, &said) == nil && said.Message != "" {
		message = said.Message
	}
	if s.token != "" {
		message = strings.ReplaceAll(message, s.token, "[REDACTED]")
	}
	message = strings.TrimSuffix(oneLine(logger.SafeText(message)), ".")
	if runes := []rune(message); len(runes) > 200 {
		message = string(runes[:200]) + "..."
	}
	limited := resp.StatusCode == http.StatusTooManyRequests ||
		resp.StatusCode == http.StatusForbidden && (resp.Header.Get("X-RateLimit-Remaining") == "0" ||
			resp.Header.Get("Retry-After") != "" || strings.Contains(strings.ToLower(message), "rate limit"))
	return &apiError{status: resp.StatusCode, message: message, limited: limited}
}

// read decodes one JSON object.
func (s *session) read(path string, into any) error {
	got, err := s.get(path, jsonAccept)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(got.Body, into); err != nil {
		return fmt.Errorf("GitHub sent an answer that is not the expected JSON: %w", err)
	}
	return nil
}

// exists reports whether a path answers, without its content.
func (s *session) exists(path string) error {
	_, err := s.get(path, jsonAccept)
	return err
}

// mayReadFiles tells whether the token may read the files of the repository.
// GitHub answers 404 for a missing file and also for a token without access, so
// only a readable root proves that a file is not there.
func (s *session) mayReadFiles() (bool, error) {
	if s.files != nil {
		return *s.files, nil
	}
	err := s.exists(s.repoPath("contents"))
	refused, is := refusal(err)
	if err != nil && !is {
		return false, fmt.Errorf("the files of the repository: %w", err)
	}
	// GitHub says this only to those who may read the repository.
	may := err == nil || strings.Contains(strings.ToLower(refused.message), "repository is empty")
	s.files = &may
	return may, nil
}

// absent tells whether err, the answer to a read of a file or folder, proves
// that it does not exist.
func (s *session) absent(err error) (bool, error) {
	if refused, ok := refusal(err); !ok || refused.status != http.StatusNotFound {
		return false, nil
	}
	return s.mayReadFiles()
}

// pages calls each with the items of every page until GitHub has no more or
// each returns false. Key names the field with the list when a page is an
// object; a plain list needs none.
func pages[T any](s *session, path, key string, each func([]T) (bool, error)) error {
	separator := "?"
	if strings.Contains(path, "?") {
		separator = "&"
	}
	for page := 1; page <= maxPages; page++ {
		got, err := s.get(fmt.Sprintf("%s%sper_page=%d&page=%d", path, separator, pageSize, page), jsonAccept)
		if err != nil {
			return err
		}
		raw := got.Body
		if key != "" {
			var object map[string]json.RawMessage
			if err := json.Unmarshal(raw, &object); err != nil {
				return fmt.Errorf("GitHub sent an answer that is not the expected JSON: %w", err)
			}
			if raw = object[key]; raw == nil {
				return fmt.Errorf("the GitHub answer has no field %q", key)
			}
		}
		var items []T
		if err := json.Unmarshal(raw, &items); err != nil {
			return fmt.Errorf("GitHub sent an answer that is not the expected JSON: %w", err)
		}
		more, err := each(items)
		if err != nil || !more {
			return err
		}
		// Without a Link header, a full page may have a successor.
		if !got.Next && (got.Paged || len(items) < pageSize) {
			return nil
		}
	}
	return fmt.Errorf("the GitHub list has more than %d pages", maxPages)
}

// all reads a list to its end.
func all[T any](s *session, path, key string) ([]T, error) {
	var list []T
	err := pages(s, path, key, func(items []T) (bool, error) {
		list = append(list, items...)
		return true, nil
	})
	return list, err
}

// waitForSearch keeps the search API within its own rate limit.
func (s *session) waitForSearch() error {
	s.searchLock.Lock()
	now := time.Now()
	at := s.nextSearch
	if at.Before(now) {
		at = now
	}
	s.nextSearch = at.Add(s.searchGap)
	s.searchLock.Unlock()
	timer := time.NewTimer(time.Until(at))
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-s.ctx.Done():
		return s.ctx.Err()
	}
}

// cacheFile names the cached answer. The token is part of the name, because
// GitHub answers each token differently.
func (s *session) cacheFile(path, accept string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{s.baseURL, path, accept, s.token}, "\x00")))
	return fmt.Sprintf("%x.json", sum)
}

func (s *session) load(path, accept string) *answer {
	if !s.useCache || s.cacheDir == "" {
		return nil
	}
	root, err := os.OpenRoot(s.cacheDir)
	if err != nil {
		return nil
	}
	defer root.Close()
	data, err := root.ReadFile(s.cacheFile(path, accept))
	if err != nil {
		return nil
	}
	var hit answer
	if json.Unmarshal(data, &hit) != nil {
		return nil
	}
	if age := time.Since(hit.ReadAt); age < 0 || age > cacheMaxAge {
		return nil
	}
	return &hit
}

// save keeps an answer for the next run. Failing to only costs a request.
func (s *session) save(path, accept string, result *answer) {
	if s.cacheDir == "" {
		return
	}
	data, err := json.Marshal(result)
	if err == nil {
		err = os.MkdirAll(s.cacheDir, 0o700)
	}
	if err == nil {
		var root *os.Root
		if root, err = os.OpenRoot(s.cacheDir); err == nil {
			err = errors.Join(root.WriteFile(s.cacheFile(path, accept), data, 0o600), root.Close())
		}
	}
	if err != nil {
		s.logger.Warn("Failed to keep a GitHub answer in the cache", logger.Error(err))
	}
}

func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }
