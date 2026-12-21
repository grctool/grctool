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
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/tugboat/models"
)

// GetEvidenceAttachments retrieves evidence attachments (submissions) from Tugboat Logic with options
func (c *Client) GetEvidenceAttachments(ctx context.Context, opts *models.EvidenceAttachmentListOptions) ([]models.EvidenceAttachment, error) {
	_, attachments, err := c.attachmentsPage(ctx, opts)
	return attachments, err
}

// attachmentsPage requests one page, and returns what the answer says about
// paging.
func (c *Client) attachmentsPage(ctx context.Context, opts *models.EvidenceAttachmentListOptions) (*listPage, []models.EvidenceAttachment, error) {
	endpoint := "/api/org_evidence_attachment/"

	// Build query parameters
	if opts != nil {
		params := make([]string, 0)

		// Add org_evidence filter (evidence task ID)
		if opts.OrgEvidence > 0 {
			params = append(params, "org_evidence="+strconv.Itoa(opts.OrgEvidence))
		}

		// Add observation period filter
		if opts.ObservationPeriod != "" {
			params = append(params, "observation_period="+opts.ObservationPeriod)
		}

		// Add ordering
		if opts.Ordering != "" {
			params = append(params, "ordering="+opts.Ordering)
		} else {
			// Default: newest first
			params = append(params, "ordering=-collected,-created")
		}

		// Add pagination
		if opts.Page > 0 {
			params = append(params, "page="+strconv.Itoa(opts.Page))
		} else {
			params = append(params, "page=1")
		}

		if opts.PageSize > 0 {
			params = append(params, "page_size="+strconv.Itoa(opts.PageSize))
		} else {
			params = append(params, "page_size=25")
		}

		// Add embeds if specified
		if len(opts.Embeds) > 0 {
			for _, embed := range opts.Embeds {
				params = append(params, "embeds="+embed)
			}
		} else {
			// Default embeds to get complete data
			params = append(params, "embeds=attachment")
			params = append(params, "embeds=org_members")
			params = append(params, "embeds=collected_in_window")
			params = append(params, "embeds=org_evidence_subtask")
		}

		// Add type filter
		if opts.Type != "" {
			params = append(params, "type="+opts.Type)
		}

		// Add deleted filter
		if opts.Deleted != nil {
			params = append(params, "deleted="+strconv.FormatBool(*opts.Deleted))
		}

		// Build query string
		if len(params) > 0 {
			endpoint += "?" + strings.Join(params, "&")
		}
	}

	answer, results, err := getPage[[]models.EvidenceAttachment](ctx, c, endpoint)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get evidence attachments: %w", err)
	}
	c.logger.Debug("Parsed evidence attachments response", logger.Int("results_length", len(results)))
	return answer, results, nil
}

// GetAllEvidenceAttachments retrieves all evidence attachments for a task,
// however many pages they take. See allPages for a list that contradicts itself.
func (c *Client) GetAllEvidenceAttachments(ctx context.Context, taskID int, observationPeriod string) ([]models.EvidenceAttachment, error) {
	const pageSize = 100 // the maximum is 200
	return allPages(ctx, "evidence attachments", pageSize, func(a models.EvidenceAttachment) string { return strconv.Itoa(a.ID) },
		func(ctx context.Context, page int) (*listPage, []models.EvidenceAttachment, error) {
			return c.attachmentsPage(ctx, &models.EvidenceAttachmentListOptions{
				OrgEvidence:       taskID,
				ObservationPeriod: observationPeriod,
				Ordering:          "-collected,-created", // Newest first
				Page:              page,
				PageSize:          pageSize,
				// Include all relevant embeds
				Embeds: []string{
					"attachment",
					"org_members",
					"collected_in_window",
					"org_evidence_subtask",
				},
			})
		})
}

// GetEvidenceAttachmentsByTask retrieves all evidence attachments for a specific evidence task
// This is a convenience method that wraps GetAllEvidenceAttachments with a default observation period
func (c *Client) GetEvidenceAttachmentsByTask(ctx context.Context, taskID int) ([]models.EvidenceAttachment, error) {
	return c.GetEvidenceAttachmentsByTaskAndWindow(ctx, taskID, "", "")
}

// GetEvidenceAttachmentsByTaskAndWindow retrieves evidence attachments for a specific task and time window
func (c *Client) GetEvidenceAttachmentsByTaskAndWindow(ctx context.Context, taskID int, startDate, endDate string) ([]models.EvidenceAttachment, error) {
	if startDate == "" {
		startDate = "2013-01-01"
	}
	if endDate == "" {
		// The service compares times with the start of the last day, so without
		// the day after today it would leave out what was collected today.
		endDate = max(startDate, time.Now().UTC().AddDate(0, 0, 1).Format(time.DateOnly))
	}
	observationPeriod := fmt.Sprintf("%s,%s", startDate, endDate)
	return c.GetAllEvidenceAttachments(ctx, taskID, observationPeriod)
}

// GetAttachmentDownloadURL retrieves the download URL for a specific attachment
// The endpoint returns a signed S3 URL that is temporary and will expire
func (c *Client) GetAttachmentDownloadURL(ctx context.Context, attachmentID int) (*models.AttachmentDownloadResponse, error) {
	endpoint := fmt.Sprintf("/api/org_evidence_attachment/%d/download/", attachmentID)

	var response models.AttachmentDownloadResponse
	if err := c.get(ctx, endpoint, &response); err != nil {
		return nil, fmt.Errorf("failed to get attachment download URL for ID %d: %w", attachmentID, err)
	}

	return &response, nil
}

// DownloadAttachment downloads an attachment file to the specified destination path
// This method handles the full download workflow:
// 1. Get the signed S3 URL from Tugboat API
// 2. Download the file from S3
// 3. Save to the destination path
func (c *Client) DownloadAttachment(ctx context.Context, attachmentID int, destPath string) error {
	// Get the download URL
	downloadInfo, err := c.GetAttachmentDownloadURL(ctx, attachmentID)
	if err != nil {
		return fmt.Errorf("failed to get download URL: %w", err)
	}

	// Download from the S3 URL
	c.logger.Debug("Downloading attachment from S3",
		logger.Int("attachment_id", attachmentID),
		logger.String("filename", downloadInfo.OriginalFilename),
		logger.String("dest_path", destPath))

	// Create HTTP request to download from S3
	req, err := http.NewRequestWithContext(ctx, "GET", downloadInfo.URL, nil)
	if err != nil {
		return fmt.Errorf("failed to create download request for attachment %d", attachmentID)
	}

	// Fetch from the signed URL through the guarded client: HTTPS to a public
	// host (or the configured Tugboat origin), with a timeout and per-hop checks.
	client := c.ProtectedDownloadClient(providerDownloadTimeout)
	resp, err := client.Do(req)
	if err != nil {
		var requestErr *url.Error
		if errors.As(err, &requestErr) {
			err = requestErr.Err
		}
		return fmt.Errorf("failed to download file: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download failed with status %d", resp.StatusCode)
	}

	// Create destination file with path validation
	destDir := filepath.Dir(destPath)
	destFilename := filepath.Base(destPath)
	outFile, savedPath, err := safeCreateFile(destDir, destFilename)
	if err != nil {
		return fmt.Errorf("failed to create destination file: %w", err)
	}
	// Copy file content under the shared size cap. A chunked body without a
	// Content-Length must not bypass the limit and fill the disk.
	written, copyErr := io.Copy(outFile, io.LimitReader(resp.Body, MaxFileSize+1))
	if err := errors.Join(copyErr, outFile.Close()); err != nil {
		return fmt.Errorf("failed to write file content: %w", err)
	}
	if written > MaxFileSize {
		return errors.Join(fmt.Errorf("failed to write file content: %w", ErrDownloadTooLarge), os.Remove(savedPath))
	}

	c.logger.Debug("Attachment downloaded successfully",
		logger.Int("attachment_id", attachmentID),
		logger.Field{Key: "bytes_written", Value: written})

	return nil
}

// URLDownloadResult contains the result of downloading a URL
type URLDownloadResult struct {
	Filename     string // Suggested filename (from Content-Disposition or URL)
	ContentType  string // MIME type from Content-Type header
	BytesWritten int64  // Number of bytes written
}

// DownloadFromURL downloads content from an arbitrary URL to the specified directory
// It returns the actual filename used and metadata about the download
// For Tugboat SPA URLs (policies, controls, evidence), it fetches content via API
func (c *Client) DownloadFromURL(ctx context.Context, sourceURL string, destDir string, fallbackName string) (*URLDownloadResult, error) {
	c.logger.Debug("Downloading URL document", logger.String("dest_dir", destDir))

	// Check if this is a Tugboat SPA URL that we should handle via API
	if result, err := c.handleTugboatSPAURL(ctx, sourceURL, destDir, fallbackName); result != nil || err != nil {
		return result, err
	}

	// Standard URL download for non-SPA URLs
	return c.downloadDirectURL(ctx, sourceURL, destDir, fallbackName)
}

// handleTugboatSPAURL checks if the URL is a Tugboat SPA URL and fetches content via API
// Returns nil, nil if this is not a Tugboat SPA URL
func (c *Client) handleTugboatSPAURL(ctx context.Context, sourceURL string, destDir string, fallbackName string) (*URLDownloadResult, error) {
	// Parse the URL to extract resource type and ID
	// Patterns: /org/{org_id}/policies/{id}, /org/{org_id}/controls/{id}, /org/{org_id}/evidence/tasks/{id}

	u, err := url.Parse(sourceURL)
	if err != nil {
		return nil, nil // Not a valid URL, let standard handler deal with it
	}

	// Only handle tugboatlogic.com URLs
	if !isTugboatDownloadHost(u.Hostname()) {
		return nil, nil
	}

	// Match URL patterns
	policyPattern := regexp.MustCompile(`/org/\d+/policies/(\d+)`)
	controlPattern := regexp.MustCompile(`/org/\d+/controls/(\d+)`)
	evidencePattern := regexp.MustCompile(`/org/\d+/evidence/tasks/(\d+)`)

	path := u.Path

	if matches := policyPattern.FindStringSubmatch(path); len(matches) == 2 {
		return c.downloadPolicyContent(ctx, matches[1], destDir, fallbackName)
	}

	if matches := controlPattern.FindStringSubmatch(path); len(matches) == 2 {
		return c.downloadControlContent(ctx, matches[1], destDir, fallbackName)
	}

	if matches := evidencePattern.FindStringSubmatch(path); len(matches) == 2 {
		return c.downloadEvidenceTaskContent(ctx, matches[1], destDir, fallbackName)
	}

	// Not a recognized SPA pattern, let standard handler deal with it
	return nil, nil
}

// downloadPolicyContent fetches policy content via API and saves as markdown
func (c *Client) downloadPolicyContent(ctx context.Context, policyID string, destDir string, fallbackName string) (*URLDownloadResult, error) {
	c.logger.Debug("Fetching policy via API", logger.String("policy_id", policyID))

	// Fetch policy with full details using existing method
	policy, err := c.GetPolicyDetails(ctx, policyID)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch policy %s: %w", policyID, err)
	}

	// Build markdown content
	content := buildPolicyMarkdownFromDetails(policy)

	// Determine filename
	name := "policy"
	if policy.Name != "" {
		name = sanitizeFilename(policy.Name)
	}
	filename := fmt.Sprintf("%s_%s.md", fallbackName, name)

	// Write file
	destPath := filepath.Join(destDir, filename)
	if err := os.WriteFile(destPath, []byte(content), 0600); err != nil {
		return nil, fmt.Errorf("failed to write policy file: %w", err)
	}

	return &URLDownloadResult{
		Filename:     filename,
		ContentType:  "text/markdown",
		BytesWritten: int64(len(content)),
	}, nil
}

// downloadControlContent fetches control content via API and saves as markdown
func (c *Client) downloadControlContent(ctx context.Context, controlID string, destDir string, fallbackName string) (*URLDownloadResult, error) {
	c.logger.Debug("Fetching control via API", logger.String("control_id", controlID))

	// Fetch control with full details using existing method
	control, err := c.GetControlDetails(ctx, controlID)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch control %s: %w", controlID, err)
	}

	// Build markdown content
	content := buildControlMarkdownFromDetails(control)

	// Determine filename
	name := "control"
	if control.Name != "" {
		name = sanitizeFilename(control.Name)
	}
	filename := fmt.Sprintf("%s_%s.md", fallbackName, name)

	// Write file
	destPath := filepath.Join(destDir, filename)
	if err := os.WriteFile(destPath, []byte(content), 0600); err != nil {
		return nil, fmt.Errorf("failed to write control file: %w", err)
	}

	return &URLDownloadResult{
		Filename:     filename,
		ContentType:  "text/markdown",
		BytesWritten: int64(len(content)),
	}, nil
}

// downloadEvidenceTaskContent fetches evidence task content via API and saves as markdown
func (c *Client) downloadEvidenceTaskContent(ctx context.Context, taskID string, destDir string, fallbackName string) (*URLDownloadResult, error) {
	c.logger.Debug("Fetching evidence task via API", logger.String("task_id", taskID))

	// Fetch evidence task with full details using existing method
	task, err := c.GetEvidenceTaskDetails(ctx, taskID)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch evidence task %s: %w", taskID, err)
	}

	// Build markdown content
	content := buildEvidenceTaskMarkdownFromDetails(task)

	// Determine filename
	name := "evidence_task"
	if task.Name != "" {
		name = sanitizeFilename(task.Name)
	}
	filename := fmt.Sprintf("%s_%s.md", fallbackName, name)

	// Write file
	destPath := filepath.Join(destDir, filename)
	if err := os.WriteFile(destPath, []byte(content), 0600); err != nil {
		return nil, fmt.Errorf("failed to write evidence task file: %w", err)
	}

	return &URLDownloadResult{
		Filename:     filename,
		ContentType:  "text/markdown",
		BytesWritten: int64(len(content)),
	}, nil
}

// downloadDirectURL handles standard URL downloads (non-SPA)
func (c *Client) downloadDirectURL(ctx context.Context, sourceURL string, destDir string, fallbackName string) (*URLDownloadResult, error) {
	// Create HTTP request
	req, err := http.NewRequestWithContext(ctx, "GET", sourceURL, nil)
	if err != nil {
		return nil, fmt.Errorf("invalid document URL")
	}

	// Both branches go through the guarded client; Tugboat hosts additionally
	// receive the session cookie. The guard rejects non-HTTPS targets and hosts
	// resolving to loopback, link-local, or private addresses on every redirect
	// hop, so a substituted attachment URL cannot reach internal services.
	if isTugboatDownloadHost(req.URL.Hostname()) && c.cookieHeader != "" {
		req.Header.Set("Cookie", c.cookieHeader)
	}
	resp, err := c.ProtectedDownloadClient(providerDownloadTimeout).Do(req)
	if err != nil {
		if errors.Is(err, errUntrustedDownloadTarget) {
			return nil, fmt.Errorf("document download rejected: %w", err)
		}
		var opErr *net.OpError
		switch {
		case errors.As(err, &opErr):
			return nil, fmt.Errorf("failed to download: %w", opErr)
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			return nil, fmt.Errorf("download canceled or timed out")
		default:
			// Redirect and parsing errors can contain a complete signed URL.
			return nil, fmt.Errorf("document request or redirect failed")
		}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download failed with status %d", resp.StatusCode)
	}

	// Determine filename
	filename := extractFilenameFromResponse(resp, sourceURL, fallbackName)

	// Create destination file with path validation
	outFile, safePath, err := safeCreateFile(destDir, filename)
	if err != nil {
		return nil, fmt.Errorf("failed to create file: %w", err)
	}
	// Copy content under the shared size cap; an unknown Content-Length no
	// longer skips enforcement, and the declared length is still checked.
	written, copyErr := io.Copy(outFile, io.LimitReader(resp.Body, MaxFileSize+1))
	closeErr := outFile.Close()
	if written > MaxFileSize {
		return nil, errors.Join(fmt.Errorf("failed to write content: %w", ErrDownloadTooLarge), os.Remove(safePath))
	}
	if err := errors.Join(copyErr, closeErr); err != nil {
		return nil, errors.Join(fmt.Errorf("failed to write content: %w", err), os.Remove(safePath))
	}
	if resp.ContentLength >= 0 && written != resp.ContentLength {
		return nil, errors.Join(fmt.Errorf("incomplete URL download: got %d bytes, expected %d", written, resp.ContentLength), os.Remove(safePath))
	}

	// Use the sanitized filename from the safe path
	safeFilename := filepath.Base(safePath)

	result := &URLDownloadResult{
		Filename:     safeFilename,
		ContentType:  resp.Header.Get("Content-Type"),
		BytesWritten: written,
	}

	c.logger.Debug("URL download completed",
		logger.String("filename", safeFilename),
		logger.Field{Key: "bytes_written", Value: written})

	return result, nil
}

func isTugboatDownloadHost(host string) bool {
	host = strings.ToLower(host)
	return host == "tugboatlogic.com" || strings.HasSuffix(host, ".tugboatlogic.com")
}

// --- Guarded provider downloads ---
//
// Attachment and document URLs come from provider responses, so they are treated
// as untrusted input: only HTTPS targets whose host resolves to a public unicast
// address may be fetched, plus an exact match on the operator-configured Tugboat
// origin so local development setups keep working. Every redirect hop is checked
// again: scheme/origin rules and, when a proxy carries the connection, the target
// address class in RoundTrip; the dialed address class in the dialer for direct
// connections (proxies themselves may live on private or loopback addresses).

const (
	providerDownloadTimeout = 2 * time.Minute
	maxDownloadRedirects    = 10
	downloadDialTimeout     = 30 * time.Second
)

// errUntrustedDownloadTarget marks a download target rejected by the guard.
var errUntrustedDownloadTarget = errors.New("untrusted download target")

// ipResolver resolves download hosts; swapped in tests to avoid live DNS.
type ipResolver interface {
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
}

// downloadPolicy decides which provider-supplied download targets are reachable.
type downloadPolicy struct {
	baseScheme string // scheme of the configured Tugboat API origin
	baseOrigin string // normalized "host:port" of the configured origin; empty when unset
	resolver   ipResolver
}

func newDownloadPolicy(baseURL string) downloadPolicy {
	policy := downloadPolicy{resolver: net.DefaultResolver}
	u, err := url.Parse(baseURL)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return policy // no usable origin: strict HTTPS-to-public-hosts only
	}
	policy.baseScheme = u.Scheme
	policy.baseOrigin = canonicalOrigin(u)
	return policy
}

// canonicalOrigin normalizes a URL to "host:port", filling in default scheme ports.
func canonicalOrigin(u *url.URL) string {
	port := u.Port()
	if port == "" {
		switch u.Scheme {
		case "http":
			port = "80"
		case "https":
			port = "443"
		}
	}
	return net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

// matchesOrigin reports whether host:port is exactly the configured origin.
func (p downloadPolicy) matchesOrigin(host, port string) bool {
	return p.baseOrigin != "" && net.JoinHostPort(strings.ToLower(host), port) == p.baseOrigin
}

// validate checks a request target before it goes out, and again for every
// redirect hop, because http.Client re-enters RoundTrip per hop.
func (p downloadPolicy) validate(u *url.URL) error {
	if u == nil || u.Hostname() == "" {
		return fmt.Errorf("%w: missing host", errUntrustedDownloadTarget)
	}
	if u.User != nil {
		return fmt.Errorf("%w: %q carries userinfo", errUntrustedDownloadTarget, u.Hostname())
	}
	switch u.Scheme {
	case "https":
		return nil // address class is enforced at dial time
	case "http":
		// Plaintext is only tolerated for the exact configured origin (local dev
		// setups); an https-configured API never downgrades to http targets.
		if p.baseScheme == "http" && p.matchesOrigin(u.Hostname(), portOf(u)) {
			return nil
		}
		return fmt.Errorf("%w: plaintext HTTP is only allowed for the configured Tugboat origin", errUntrustedDownloadTarget)
	default:
		return fmt.Errorf("%w: scheme %q is not allowed", errUntrustedDownloadTarget, u.Scheme)
	}
}

func portOf(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}

// isPublicUnicast reports whether ip may be contacted as a provider download host.
func isPublicUnicast(ip net.IP) bool {
	switch {
	case ip == nil, ip.IsUnspecified(), ip.IsLoopback(), ip.IsPrivate(),
		ip.IsLinkLocalUnicast(), ip.IsMulticast(), ip.IsLinkLocalMulticast(),
		isSharedAddressSpace(ip):
		return false
	}
	return ip.IsGlobalUnicast()
}

// isSharedAddressSpace reports whether ip falls in RFC 6598 carrier-grade NAT
// space (100.64.0.0/10), which is not routable public internet addressing.
func isSharedAddressSpace(ip net.IP) bool {
	v4 := ip.To4()
	return v4 != nil && v4[0] == 100 && v4[1]&0xC0 == 0x40
}

// checkDialAddress rejects direct connections that are not to the configured
// origin or to a host resolving exclusively to public unicast addresses.
func (p downloadPolicy) checkDialAddress(ctx context.Context, address string) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("%w: invalid dial address", errUntrustedDownloadTarget)
	}
	if p.matchesOrigin(host, port) {
		return nil
	}
	return p.checkHostAddresses(ctx, host)
}

// checkTargetAddress applies the same address-class rule to a request target,
// used when a proxy carries the connection and the dialed address is the proxy's.
func (p downloadPolicy) checkTargetAddress(ctx context.Context, u *url.URL) error {
	if p.matchesOrigin(u.Hostname(), portOf(u)) {
		return nil
	}
	return p.checkHostAddresses(ctx, u.Hostname())
}

func (p downloadPolicy) checkHostAddresses(ctx context.Context, host string) error {
	if ip := net.ParseIP(host); ip != nil {
		if !isPublicUnicast(ip) {
			return fmt.Errorf("%w: %s is not a public address", errUntrustedDownloadTarget, host)
		}
		return nil
	}
	addrs, err := p.resolver.LookupIPAddr(ctx, host)
	if err != nil {
		return fmt.Errorf("%w: cannot resolve %q: %w", errUntrustedDownloadTarget, host, err)
	}
	if len(addrs) == 0 {
		return fmt.Errorf("%w: %q resolved to no addresses", errUntrustedDownloadTarget, host)
	}
	for _, addr := range addrs {
		if !isPublicUnicast(addr.IP) {
			return fmt.Errorf("%w: %s does not resolve to a public address", errUntrustedDownloadTarget, host)
		}
	}
	return nil
}

// dialProxiedKey marks a dial whose connection goes to a proxy: the request
// target was already address-checked in RoundTrip, so the dialed address is the
// proxy endpoint and must not be held to the target policy (proxies commonly
// live on loopback or private addresses).
type dialProxiedKey struct{}

// guardedTransport re-validates each request target, including redirect hops.
type guardedTransport struct {
	base     http.RoundTripper
	policy   downloadPolicy
	proxyFor func(req *http.Request) (*url.URL, error)
}

func (g *guardedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := g.policy.validate(req.URL); err != nil {
		return nil, err
	}
	proxyURL, err := g.proxyFor(req)
	if err == nil && proxyURL != nil {
		// The connection goes to the proxy, so the target's address class must
		// be enforced here rather than at dial time, on every hop.
		if err := g.policy.checkTargetAddress(req.Context(), req.URL); err != nil {
			return nil, err
		}
		req = req.Clone(context.WithValue(req.Context(), dialProxiedKey{}, true))
	}
	return g.base.RoundTrip(req)
}

// ProtectedDownloadClient returns an HTTP client for fetching provider-supplied
// download URLs. It requires HTTPS to a host resolving to public unicast
// addresses (the configured Tugboat origin excepted), bounds the total duration,
// caps redirects, and re-checks both the target rules and the dialed address on
// every redirect hop. Cookies are never attached by this client.
func (c *Client) ProtectedDownloadClient(timeout time.Duration) *http.Client {
	return newProtectedDownloadClient(newDownloadPolicy(c.baseURL), http.ProxyFromEnvironment, timeout)
}

// newProtectedDownloadClient builds the guarded download client. proxyFor selects
// the proxy for a request (normally http.ProxyFromEnvironment); injecting it keeps
// proxy behavior testable without mutating process environment.
func newProtectedDownloadClient(policy downloadPolicy, proxyFor func(req *http.Request) (*url.URL, error), timeout time.Duration) *http.Client {
	dialer := &net.Dialer{Timeout: downloadDialTimeout, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		Proxy:               proxyFor,
		TLSHandshakeTimeout: 15 * time.Second,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			// Proxied dials connect to the proxy endpoint, which RoundTrip has
			// already validated against the request target; allow any proxy address.
			if proxied, _ := ctx.Value(dialProxiedKey{}).(bool); !proxied {
				if err := policy.checkDialAddress(ctx, address); err != nil {
					return nil, err
				}
			}
			return dialer.DialContext(ctx, network, address)
		},
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: &guardedTransport{base: transport, policy: policy, proxyFor: proxyFor},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxDownloadRedirects {
				return fmt.Errorf("stopped after %d redirects", maxDownloadRedirects)
			}
			if req.URL.User != nil {
				return fmt.Errorf("%w: redirect carries userinfo", errUntrustedDownloadTarget)
			}
			return nil
		},
	}
}

// buildPolicyMarkdownFromDetails creates markdown content from a PolicyDetails struct
func buildPolicyMarkdownFromDetails(policy *models.PolicyDetails) string {
	var sb strings.Builder

	sb.WriteString(fmt.Sprintf("# %s\n\n", policy.Name))

	if policy.Status != "" {
		sb.WriteString(fmt.Sprintf("**Status:** %s\n\n", policy.Status))
	}

	if policy.Category != "" {
		sb.WriteString(fmt.Sprintf("**Category:** %s\n\n", policy.Category))
	}

	sb.WriteString("---\n\n")

	// Try to get content from various sources
	hasContent := false

	if policy.Summary != "" {
		sb.WriteString("## Summary\n\n")
		sb.WriteString(policy.Summary)
		sb.WriteString("\n\n")
		hasContent = true
	}

	if policy.Details != "" {
		sb.WriteString("## Policy Details\n\n")
		sb.WriteString(policy.Details)
		sb.WriteString("\n\n")
		hasContent = true
	}

	if policy.Description != "" {
		sb.WriteString("## Description\n\n")
		sb.WriteString(policy.Description)
		sb.WriteString("\n\n")
		hasContent = true
	}

	// Get content from current version if available
	if policy.CurrentVersion != nil && policy.CurrentVersion.Content != "" {
		sb.WriteString("## Content\n\n")
		sb.WriteString(policy.CurrentVersion.Content)
		sb.WriteString("\n\n")
		hasContent = true
	}

	if !hasContent {
		sb.WriteString("*No policy content available via API.*\n")
	}

	return sb.String()
}

// buildControlMarkdownFromDetails creates markdown content from a ControlDetails struct
func buildControlMarkdownFromDetails(control *models.ControlDetails) string {
	var sb strings.Builder

	sb.WriteString(fmt.Sprintf("# %s\n\n", control.Name))

	if control.Category != "" {
		sb.WriteString(fmt.Sprintf("**Category:** %s\n\n", control.Category))
	}

	if control.Status != "" {
		sb.WriteString(fmt.Sprintf("**Status:** %s\n\n", control.Status))
	}

	sb.WriteString("---\n\n")

	hasContent := false

	// Body contains the main control description
	if control.Body != "" {
		sb.WriteString("## Description\n\n")
		sb.WriteString(control.Body)
		sb.WriteString("\n\n")
		hasContent = true
	}

	// Help contains guidance
	if control.Help != "" {
		sb.WriteString("## Guidance\n\n")
		sb.WriteString(control.Help)
		sb.WriteString("\n\n")
		hasContent = true
	}

	// MasterContent may have additional guidance
	if control.MasterContent != nil {
		if control.MasterContent.Guidance != "" && control.MasterContent.Guidance != control.Help {
			sb.WriteString("## Additional Guidance\n\n")
			sb.WriteString(control.MasterContent.Guidance)
			sb.WriteString("\n\n")
			hasContent = true
		}
	}

	if !hasContent {
		sb.WriteString("*No control content available via API.*\n")
	}

	return sb.String()
}

// buildEvidenceTaskMarkdownFromDetails creates markdown content from an EvidenceTaskDetails struct
func buildEvidenceTaskMarkdownFromDetails(task *models.EvidenceTaskDetails) string {
	var sb strings.Builder

	sb.WriteString(fmt.Sprintf("# %s\n\n", task.Name))

	if task.Status != "" {
		sb.WriteString(fmt.Sprintf("**Status:** %s\n\n", task.Status))
	}

	if task.CollectionInterval != "" {
		sb.WriteString(fmt.Sprintf("**Collection Interval:** %s\n\n", task.CollectionInterval))
	}

	sb.WriteString("---\n\n")

	hasContent := false

	if task.Description != "" {
		sb.WriteString("## Description\n\n")
		sb.WriteString(task.Description)
		sb.WriteString("\n\n")
		hasContent = true
	}

	// MasterContent contains guidance
	if task.MasterContent != nil && task.MasterContent.Guidance != "" {
		sb.WriteString("## Guidance\n\n")
		sb.WriteString(task.MasterContent.Guidance)
		sb.WriteString("\n\n")
		hasContent = true
	}

	if !hasContent {
		sb.WriteString("*No evidence task content available via API.*\n")
	}

	return sb.String()
}

// extractFilenameFromResponse determines the best filename for a downloaded file
func extractFilenameFromResponse(resp *http.Response, sourceURL string, fallbackName string) string {
	// Try Content-Disposition header first
	if cd := resp.Header.Get("Content-Disposition"); cd != "" {
		if _, params, err := mime.ParseMediaType(cd); err == nil {
			if filename := params["filename"]; filename != "" {
				return sanitizeFilename(filename)
			}
		}
	}

	// Try to extract from URL path
	if u, err := url.Parse(sourceURL); err == nil {
		if path := u.Path; path != "" {
			parts := strings.Split(path, "/")
			if len(parts) > 0 {
				lastPart := parts[len(parts)-1]
				if lastPart != "" && strings.Contains(lastPart, ".") {
					return sanitizeFilename(lastPart)
				}
			}
		}
	}

	// Use fallback with extension based on content type
	ext := getExtensionFromContentType(resp.Header.Get("Content-Type"))
	return fallbackName + ext
}

// getExtensionFromContentType returns a file extension for common MIME types
func getExtensionFromContentType(contentType string) string {
	// Parse the content type (may include charset)
	mediaType, _, _ := mime.ParseMediaType(contentType)

	switch mediaType {
	case "text/html":
		return ".html"
	case "application/pdf":
		return ".pdf"
	case "application/json":
		return ".json"
	case "text/plain":
		return ".txt"
	case "text/csv":
		return ".csv"
	case "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":
		return ".xlsx"
	case "application/vnd.ms-excel":
		return ".xls"
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	default:
		return ".html" // Default to HTML for web pages
	}
}

// sanitizeFilename removes or replaces invalid filename characters
func sanitizeFilename(name string) string {
	// Replace path separators and other problematic characters
	replacer := strings.NewReplacer(
		"/", "_",
		"\\", "_",
		":", "_",
		"*", "_",
		"?", "_",
		"\"", "_",
		"<", "_",
		">", "_",
		"|", "_",
	)
	return replacer.Replace(name)
}

// safeCreateFile creates a file at the given path after validating it's within the base directory.
// This prevents path traversal attacks (G304).
func safeCreateFile(basePath, filename string) (*os.File, string, error) {
	// Clean and sanitize the filename
	cleanFilename := sanitizeFilename(filepath.Base(filename))
	if cleanFilename == "" || cleanFilename == "." || cleanFilename == ".." {
		return nil, "", fmt.Errorf("invalid filename: %q", filename)
	}

	// Construct the full path
	fullPath := filepath.Join(basePath, cleanFilename)

	// Clean the path to resolve any .. or . components
	fullPath = filepath.Clean(fullPath)

	// Verify the path is still within the base directory
	absBase, err := filepath.Abs(basePath)
	if err != nil {
		return nil, "", fmt.Errorf("failed to get absolute base path: %w", err)
	}
	absPath, err := filepath.Abs(fullPath)
	if err != nil {
		return nil, "", fmt.Errorf("failed to get absolute path: %w", err)
	}

	// Ensure the path starts with the base directory
	if !strings.HasPrefix(absPath, absBase+string(filepath.Separator)) && absPath != absBase {
		return nil, "", fmt.Errorf("path traversal detected: %q is outside %q", fullPath, basePath)
	}

	root, err := os.OpenRoot(basePath)
	if err != nil {
		return nil, "", err
	}
	if info, statErr := root.Lstat(cleanFilename); statErr == nil && info.Mode()&os.ModeSymlink != 0 {
		return nil, "", errors.Join(fmt.Errorf("refusing to follow destination symlink %q", fullPath), root.Close())
	} else if statErr != nil && !os.IsNotExist(statErr) {
		return nil, "", errors.Join(fmt.Errorf("inspect destination path: %w", statErr), root.Close())
	}
	file, openErr := root.OpenFile(cleanFilename, os.O_WRONLY|os.O_CREATE, 0600)
	if err := errors.Join(openErr, root.Close()); err != nil {
		if file != nil {
			err = errors.Join(err, file.Close())
		}
		return nil, "", err
	}
	if err := file.Truncate(0); err != nil {
		return nil, "", errors.Join(err, file.Close())
	}

	return file, fullPath, nil
}
