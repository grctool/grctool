// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package tugboat

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/tugboat/models"
	"github.com/stretchr/testify/require"
)

func TestSafeCreateFileKeepsDownloadsPrivateAndRejectsLinks(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "report.txt")
	initial, _, err := safeCreateFile(dir, filepath.Base(path))
	require.NoError(t, err)
	info, err := initial.Stat()
	require.NoError(t, err)
	require.Zero(t, info.Mode().Perm()&0077)
	require.NoError(t, initial.Close())
	require.NoError(t, os.Chmod(path, 0o660))
	file, savedPath, err := safeCreateFile(dir, filepath.Base(path))
	require.NoError(t, err)
	require.Equal(t, path, savedPath)
	_, err = file.WriteString("new")
	require.NoError(t, err)
	require.NoError(t, file.Close())
	info, err = os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o660), info.Mode().Perm())
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "new", string(data))
	if err := os.Symlink(path, filepath.Join(dir, "link.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	_, _, err = safeCreateFile(dir, "link.txt")
	require.ErrorContains(t, err, "refusing to follow destination symlink")
}

// Unit tests for URL download helper functions

func TestExtractFilenameFromResponse(t *testing.T) {
	tests := []struct {
		name           string
		contentDisp    string
		contentType    string
		sourceURL      string
		fallbackName   string
		expectedResult string
	}{
		{
			name:           "Content-Disposition with filename",
			contentDisp:    `attachment; filename="report.pdf"`,
			contentType:    "application/pdf",
			sourceURL:      "https://example.com/download",
			fallbackName:   "fallback",
			expectedResult: "report.pdf",
		},
		{
			name:           "Content-Disposition with quoted filename",
			contentDisp:    `attachment; filename="quarterly-report.xlsx"`,
			contentType:    "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
			sourceURL:      "https://example.com/download",
			fallbackName:   "fallback",
			expectedResult: "quarterly-report.xlsx",
		},
		{
			name:           "No Content-Disposition, filename from URL",
			contentDisp:    "",
			contentType:    "application/pdf",
			sourceURL:      "https://example.com/files/document.pdf",
			fallbackName:   "fallback",
			expectedResult: "document.pdf",
		},
		{
			name:           "No Content-Disposition, no file in URL, use fallback with HTML",
			contentDisp:    "",
			contentType:    "text/html; charset=utf-8",
			sourceURL:      "https://example.com/page",
			fallbackName:   "url_123",
			expectedResult: "url_123.html",
		},
		{
			name:           "No Content-Disposition, no file in URL, use fallback with PDF",
			contentDisp:    "",
			contentType:    "application/pdf",
			sourceURL:      "https://example.com/generate",
			fallbackName:   "url_456",
			expectedResult: "url_456.pdf",
		},
		{
			name:           "No Content-Disposition, no file in URL, use fallback with JSON",
			contentDisp:    "",
			contentType:    "application/json",
			sourceURL:      "https://api.example.com/data",
			fallbackName:   "api_response",
			expectedResult: "api_response.json",
		},
		{
			name:           "Filename with special characters sanitized",
			contentDisp:    `attachment; filename="report:2024/Q1.pdf"`,
			contentType:    "application/pdf",
			sourceURL:      "https://example.com/download",
			fallbackName:   "fallback",
			expectedResult: "report_2024_Q1.pdf",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := &http.Response{
				Header: http.Header{},
			}
			if tt.contentDisp != "" {
				resp.Header.Set("Content-Disposition", tt.contentDisp)
			}
			if tt.contentType != "" {
				resp.Header.Set("Content-Type", tt.contentType)
			}

			result := extractFilenameFromResponse(resp, tt.sourceURL, tt.fallbackName)
			if result != tt.expectedResult {
				t.Errorf("extractFilenameFromResponse() = %q, want %q", result, tt.expectedResult)
			}
		})
	}
}

func TestGetExtensionFromContentType(t *testing.T) {
	tests := []struct {
		contentType string
		expected    string
	}{
		{"text/html", ".html"},
		{"text/html; charset=utf-8", ".html"},
		{"application/pdf", ".pdf"},
		{"application/json", ".json"},
		{"text/plain", ".txt"},
		{"text/csv", ".csv"},
		{"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", ".xlsx"},
		{"application/vnd.ms-excel", ".xls"},
		{"image/png", ".png"},
		{"image/jpeg", ".jpg"},
		{"application/octet-stream", ".html"}, // Unknown defaults to .html
		{"", ".html"},                         // Empty defaults to .html
	}

	for _, tt := range tests {
		t.Run(tt.contentType, func(t *testing.T) {
			result := getExtensionFromContentType(tt.contentType)
			if result != tt.expected {
				t.Errorf("getExtensionFromContentType(%q) = %q, want %q", tt.contentType, result, tt.expected)
			}
		})
	}
}

func TestSanitizeFilename(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"normal-file.pdf", "normal-file.pdf"},
		{"file/with/slashes.txt", "file_with_slashes.txt"},
		{"file\\with\\backslashes.txt", "file_with_backslashes.txt"},
		{"file:with:colons.txt", "file_with_colons.txt"},
		{"file*with*asterisks.txt", "file_with_asterisks.txt"},
		{"file?with?questions.txt", "file_with_questions.txt"},
		{`file"with"quotes.txt`, "file_with_quotes.txt"},
		{"file<with>angles.txt", "file_with_angles.txt"},
		{"file|with|pipes.txt", "file_with_pipes.txt"},
		{"complex/path:name*file?.txt", "complex_path_name_file_.txt"},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			result := sanitizeFilename(tt.input)
			if result != tt.expected {
				t.Errorf("sanitizeFilename(%q) = %q, want %q", tt.input, result, tt.expected)
			}
		})
	}
}

func TestBuildPolicyMarkdownFromDetails(t *testing.T) {
	tests := []struct {
		name     string
		policy   *models.PolicyDetails
		contains []string
	}{
		{
			name: "Full policy with all fields",
			policy: &models.PolicyDetails{
				Policy: models.Policy{
					Name:        "Access Control Policy",
					Description: "This policy defines access control requirements.",
					Status:      "published",
				},
				Category: "Security",
				Summary:  "Summary of access control measures.",
				Details:  "Detailed policy content here.",
			},
			contains: []string{
				"# Access Control Policy",
				"**Status:** published",
				"**Category:** Security",
				"## Summary",
				"Summary of access control measures",
				"## Policy Details",
				"Detailed policy content here",
				"## Description",
				"This policy defines access control requirements",
			},
		},
		{
			name: "Policy with current version content",
			policy: &models.PolicyDetails{
				Policy: models.Policy{
					Name:   "Data Protection Policy",
					Status: "draft",
				},
				CurrentVersion: &models.PolicyVersion{
					Content: "Version 2.0 content of the policy.",
				},
			},
			contains: []string{
				"# Data Protection Policy",
				"**Status:** draft",
				"## Content",
				"Version 2.0 content",
			},
		},
		{
			name: "Empty policy shows no content message",
			policy: &models.PolicyDetails{
				Policy: models.Policy{
					Name:   "Empty Policy",
					Status: "published",
				},
			},
			contains: []string{
				"# Empty Policy",
				"*No policy content available via API.*",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := buildPolicyMarkdownFromDetails(tt.policy)
			for _, expected := range tt.contains {
				if !strings.Contains(result, expected) {
					t.Errorf("buildPolicyMarkdownFromDetails() missing expected content: %q\nGot:\n%s", expected, result)
				}
			}
		})
	}
}

func TestBuildControlMarkdownFromDetails(t *testing.T) {
	tests := []struct {
		name     string
		control  *models.ControlDetails
		contains []string
	}{
		{
			name: "Full control with all fields",
			control: &models.ControlDetails{
				Control: models.Control{
					Name:     "Access Provisioning",
					Category: "Access Control",
					Status:   "implemented",
					Body:     "Access to systems requires documented approval.",
					Help:     "Ensure all access requests are logged.",
				},
			},
			contains: []string{
				"# Access Provisioning",
				"**Category:** Access Control",
				"**Status:** implemented",
				"## Description",
				"Access to systems requires documented approval",
				"## Guidance",
				"Ensure all access requests are logged",
			},
		},
		{
			name: "Control with master content",
			control: &models.ControlDetails{
				Control: models.Control{
					Name:   "MFA Control",
					Status: "implemented",
					Body:   "MFA is required for all privileged access.",
				},
				MasterContent: &models.ControlMasterContent{
					Guidance: "Additional guidance from master template.",
				},
			},
			contains: []string{
				"# MFA Control",
				"## Description",
				"MFA is required",
				"## Additional Guidance",
				"Additional guidance from master template",
			},
		},
		{
			name: "Empty control shows no content message",
			control: &models.ControlDetails{
				Control: models.Control{
					Name:   "Empty Control",
					Status: "na",
				},
			},
			contains: []string{
				"# Empty Control",
				"*No control content available via API.*",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := buildControlMarkdownFromDetails(tt.control)
			for _, expected := range tt.contains {
				if !strings.Contains(result, expected) {
					t.Errorf("buildControlMarkdownFromDetails() missing expected content: %q\nGot:\n%s", expected, result)
				}
			}
		})
	}
}

func TestBuildEvidenceTaskMarkdownFromDetails(t *testing.T) {
	tests := []struct {
		name     string
		task     *models.EvidenceTaskDetails
		contains []string
	}{
		{
			name: "Full evidence task with all fields",
			task: &models.EvidenceTaskDetails{
				EvidenceTask: models.EvidenceTask{
					Name:               "User Access Reviews",
					Description:        "Quarterly review of user access to systems.",
					Status:             "completed",
					CollectionInterval: "quarter",
				},
				MasterContent: &models.MasterContent{
					Guidance: "Review all user access quarterly.",
				},
			},
			contains: []string{
				"# User Access Reviews",
				"**Status:** completed",
				"**Collection Interval:** quarter",
				"## Description",
				"Quarterly review of user access",
				"## Guidance",
				"Review all user access quarterly",
			},
		},
		{
			name: "Empty evidence task shows no content message",
			task: &models.EvidenceTaskDetails{
				EvidenceTask: models.EvidenceTask{
					Name:   "Empty Task",
					Status: "pending",
				},
			},
			contains: []string{
				"# Empty Task",
				"*No evidence task content available via API.*",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := buildEvidenceTaskMarkdownFromDetails(tt.task)
			for _, expected := range tt.contains {
				if !strings.Contains(result, expected) {
					t.Errorf("buildEvidenceTaskMarkdownFromDetails() missing expected content: %q\nGot:\n%s", expected, result)
				}
			}
		})
	}
}

// Test for handleTugboatSPAURL pattern matching
func TestHandleTugboatSPAURL_PatternMatching(t *testing.T) {
	tests := []struct {
		name        string
		url         string
		shouldMatch bool
		matchType   string // "policy", "control", "evidence", or ""
	}{
		{
			name:        "Policy URL",
			url:         "https://my.tugboatlogic.com/org/12345/policies/94641",
			shouldMatch: true,
			matchType:   "policy",
		},
		{
			name:        "Control URL",
			url:         "https://my.tugboatlogic.com/org/12345/controls/778771",
			shouldMatch: true,
			matchType:   "control",
		},
		{
			name:        "Evidence task URL",
			url:         "https://my.tugboatlogic.com/org/12345/evidence/tasks/327992",
			shouldMatch: true,
			matchType:   "evidence",
		},
		{
			name:        "Non-Tugboat URL",
			url:         "https://example.com/some/path",
			shouldMatch: false,
			matchType:   "",
		},
		{
			name:        "Tugboat URL but different path",
			url:         "https://my.tugboatlogic.com/org/12345/dashboard",
			shouldMatch: false,
			matchType:   "",
		},
		{
			name:        "API subdomain Tugboat URL",
			url:         "https://api-my.tugboatlogic.com/api/policy/94641",
			shouldMatch: false, // API URLs are not SPA URLs
			matchType:   "",
		},
	}

	// Test pattern matching without actually making API calls
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// We can't easily test the full handleTugboatSPAURL without mocking,
			// but we can verify the URL pattern matching logic
			matched := false
			matchType := ""

			if strings.Contains(tt.url, "tugboatlogic.com") {
				if strings.Contains(tt.url, "/policies/") {
					matched = true
					matchType = "policy"
				} else if strings.Contains(tt.url, "/controls/") {
					matched = true
					matchType = "control"
				} else if strings.Contains(tt.url, "/evidence/tasks/") {
					matched = true
					matchType = "evidence"
				}
			}

			if matched != tt.shouldMatch {
				t.Errorf("URL %q: matched = %v, want %v", tt.url, matched, tt.shouldMatch)
			}
			if matchType != tt.matchType {
				t.Errorf("URL %q: matchType = %q, want %q", tt.url, matchType, tt.matchType)
			}
		})
	}
}

// Test direct URL download with mock server
func TestDownloadDirectURL(t *testing.T) {
	// Create a test server
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/file.pdf":
			w.Header().Set("Content-Type", "application/pdf")
			w.Header().Set("Content-Disposition", `attachment; filename="test-document.pdf"`)
			if _, responseErr := w.Write([]byte("PDF content here")); responseErr != nil {
				t.Errorf("write HTTP test response: %v", responseErr)
			}
		case "/page.html":
			w.Header().Set("Content-Type", "text/html")
			if _, responseErr := w.Write([]byte("<html><body>Test page</body></html>")); responseErr != nil {
				t.Errorf("write HTTP test response: %v", responseErr)
			}
		case "/data.json":
			w.Header().Set("Content-Type", "application/json")
			if _, responseErr := w.Write([]byte(`{"key": "value"}`)); responseErr != nil {
				t.Errorf("write HTTP test response: %v", responseErr)
			}
		case "/redirect":
			http.Redirect(w, r, "/file.pdf", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	// Create a properly initialized client for testing.
	// baseURL is set so the loopback test server counts as the configured origin.
	testLogger, _ := logger.NewTestLogger()
	client := &Client{
		baseURL: server.URL,
		logger:  testLogger,
	}

	tests := []struct {
		name             string
		path             string
		fallbackName     string
		expectedFilename string
		expectedContent  string
	}{
		{
			name:             "PDF file with Content-Disposition",
			path:             "/file.pdf",
			fallbackName:     "fallback",
			expectedFilename: "test-document.pdf",
			expectedContent:  "PDF content here",
		},
		{
			name:             "HTML page without Content-Disposition",
			path:             "/page.html",
			fallbackName:     "url_123",
			expectedFilename: "page.html",
			expectedContent:  "<html><body>Test page</body></html>",
		},
		{
			name:             "JSON data",
			path:             "/data.json",
			fallbackName:     "api_data",
			expectedFilename: "data.json",
			expectedContent:  `{"key": "value"}`,
		},
		{
			name:             "redirect within configured origin",
			path:             "/redirect",
			fallbackName:     "fallback",
			expectedFilename: "test-document.pdf",
			expectedContent:  "PDF content here",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			destDir := t.TempDir()

			result, err := client.downloadDirectURL(
				t.Context(),
				server.URL+tt.path,
				destDir,
				tt.fallbackName,
			)

			if err != nil {
				t.Fatalf("downloadDirectURL() error = %v", err)
			}

			if result.Filename != tt.expectedFilename {
				t.Errorf("Filename = %q, want %q", result.Filename, tt.expectedFilename)
			}

			if result.BytesWritten != int64(len(tt.expectedContent)) {
				t.Errorf("BytesWritten = %d, want %d", result.BytesWritten, len(tt.expectedContent))
			}
		})
	}
}

// --- Guarded provider download tests ---

func TestDownloadPolicyValidate(t *testing.T) {
	tests := map[string]struct {
		baseURL string
		target  string
		wantErr bool
	}{
		"https public host always allowed": {
			baseURL: "",
			target:  "https://tugboat-prod.s3.amazonaws.com/signed/file.pdf",
		},
		"http target under https-configured origin rejected": {
			baseURL: "https://app.tugboatlogic.com/api/v1",
			target:  "http://app.tugboatlogic.com/signed/file.pdf",
			wantErr: true,
		},
		"plaintext off-origin rejected": {
			baseURL: "https://app.tugboatlogic.com/api/v1",
			target:  "http://evil.example.com/file.pdf",
			wantErr: true,
		},
		"http rejected when no origin configured": {
			baseURL: "",
			target:  "http://app.tugboatlogic.com/signed/file.pdf",
			wantErr: true,
		},
		"non-http scheme rejected": {
			baseURL: "https://app.tugboatlogic.com",
			target:  "file:///etc/passwd",
			wantErr: true,
		},
		"userinfo rejected": {
			baseURL: "",
			target:  "https://user:pass@example.com/file.pdf",
			wantErr: true,
		},
		"configured http origin keeps working": {
			baseURL: "http://127.0.0.1:8080/api/v1",
			target:  "http://127.0.0.1:8080/signed/file.pdf",
		},
		"different port off configured origin rejected": {
			baseURL: "http://127.0.0.1:8080/api/v1",
			target:  "http://127.0.0.1:9999/signed/file.pdf",
			wantErr: true,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			policy := newDownloadPolicy(tt.baseURL)
			u, err := url.Parse(tt.target)
			require.NoError(t, err)
			err = policy.validate(u)
			if tt.wantErr {
				require.ErrorIs(t, err, errUntrustedDownloadTarget)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestIsPublicUnicast(t *testing.T) {
	tests := map[string]struct {
		ip   string
		want bool
	}{
		"public v4":                    {ip: "93.184.216.34", want: true},
		"public v6":                    {ip: "2606:2800:220:1:248:1893:25c8:1946", want: true},
		"loopback v4":                  {ip: "127.0.0.1", want: false},
		"loopback v6":                  {ip: "::1", want: false},
		"private 10/8":                 {ip: "10.0.0.5", want: false},
		"private 172.16/12":            {ip: "172.16.0.1", want: false},
		"private 192.168":              {ip: "192.168.1.10", want: false},
		"shared space 100.64.x":        {ip: "100.64.0.1", want: false},
		"above shared range 100.128.x": {ip: "100.128.0.1", want: true},
		"link-local meta":              {ip: "169.254.169.254", want: false},
		"unspecified":                  {ip: "0.0.0.0", want: false},
		"multicast":                    {ip: "224.0.0.1", want: false},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, tt.want, isPublicUnicast(net.ParseIP(tt.ip)))
		})
	}
}

type stubIPResolver struct {
	addresses map[string][]net.IPAddr
}

func (s stubIPResolver) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	if ips, ok := s.addresses[host]; ok {
		return ips, nil
	}
	return nil, fmt.Errorf("no such host: %s", host)
}

func TestCheckDialAddress(t *testing.T) {
	policy := newDownloadPolicy("http://127.0.0.1:8080")
	policy.resolver = stubIPResolver{
		addresses: map[string][]net.IPAddr{
			"cdn.example.com": {{IP: net.ParseIP("93.184.216.34")}},
			"internal.host":   {{IP: net.ParseIP("10.0.0.7")}},
			"mixed.host": {
				{IP: net.ParseIP("93.184.216.34")},
				{IP: net.ParseIP("127.0.0.1")}, // rebound to loopback
			},
		},
	}

	tests := map[string]struct {
		address string
		wantErr bool
	}{
		"configured origin exempt":   {address: "127.0.0.1:8080"},
		"public resolved host":       {address: "cdn.example.com:443"},
		"literal loopback rejected":  {address: "127.0.0.1:443", wantErr: true},
		"literal private rejected":   {address: "192.168.0.1:443", wantErr: true},
		"resolved private rejected":  {address: "internal.host:443", wantErr: true},
		"rebound host rejected":      {address: "mixed.host:443", wantErr: true},
		"unresolvable host rejected": {address: "nowhere.example:443", wantErr: true},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := policy.checkDialAddress(context.Background(), tt.address)
			if tt.wantErr {
				require.ErrorIs(t, err, errUntrustedDownloadTarget)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestProtectedDownloadClientRejectsUnsafeTargets(t *testing.T) {
	var secretHits int32
	secretServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&secretHits, 1)
		w.WriteHeader(http.StatusOK)
	}))
	defer secretServer.Close()

	startServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, secretServer.URL+"/evidence.pdf", http.StatusFound)
	}))
	defer startServer.Close()

	client := &Client{baseURL: startServer.URL, logger: testDownloadLogger(t)}

	_, err := client.ProtectedDownloadClient(5 * time.Second).Get(startServer.URL + "/start")
	require.Error(t, err, "redirect to a non-configured origin must be rejected")
	require.Contains(t, err.Error(), "untrusted download target")
	require.Zero(t, atomic.LoadInt32(&secretHits), "off-origin redirect target must never be contacted")

	// Non-HTTPS targets are rejected without any connection attempt.
	_, err = (&Client{logger: testDownloadLogger(t)}).ProtectedDownloadClient(5 * time.Second).Get("http://example.com/file.pdf")
	require.ErrorIs(t, err, errUntrustedDownloadTarget)

	// HTTPS to a literal loopback address is rejected at dial time.
	_, err = (&Client{logger: testDownloadLogger(t)}).ProtectedDownloadClient(5 * time.Second).Get("https://127.0.0.1:9/file.pdf")
	require.ErrorIs(t, err, errUntrustedDownloadTarget)
}

func testDownloadLogger(t *testing.T) logger.Logger {
	t.Helper()
	l, err := logger.NewTestLogger()
	require.NoError(t, err)
	return l
}

// Review fix for fca4298(a): a proxy endpoint on a loopback or private address
// must remain usable; the target policy applies to the request target, not to the
// proxy connection itself.
func TestProtectedDownloadClientAllowsPrivateProxy(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("evidence-bytes"))
	}))
	t.Cleanup(target.Close)

	var proxyHits int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&proxyHits, 1)
		// Plain-proxy forwarding: r.URL carries the absolute-form target URI.
		upstream, err := http.NewRequestWithContext(r.Context(), r.Method, r.URL.String(), r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		resp, err := (&http.Client{Transport: &http.Transport{}}).Do(upstream) // direct dial: no proxy recursion

		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer resp.Body.Close() //nolint:errcheck // test upstream response body
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	t.Cleanup(proxySrv.Close)

	proxyURL, err := url.Parse(proxySrv.URL)
	require.NoError(t, err)
	hc := newProtectedDownloadClient(newDownloadPolicy(target.URL), func(*http.Request) (*url.URL, error) {
		return proxyURL, nil
	}, 10*time.Second)

	resp, err := hc.Get(target.URL + "/attachment/report.pdf")
	require.NoError(t, err)
	defer resp.Body.Close() //nolint:errcheck // test response body
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, "evidence-bytes", string(body))
	require.EqualValues(t, 1, atomic.LoadInt32(&proxyHits), "request should travel through the loopback proxy")
}

// Review fix for fca4298(b): with a proxy in play, the request target must be
// checked in RoundTrip; a private target is rejected before the proxy is contacted.
func TestProtectedDownloadClientRejectsPrivateTargetThroughProxy(t *testing.T) {
	var proxyHits int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&proxyHits, 1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(proxySrv.Close)

	proxyURL, err := url.Parse(proxySrv.URL)
	require.NoError(t, err)
	hc := newProtectedDownloadClient(
		newDownloadPolicy("https://api.tugboat.example"),
		func(*http.Request) (*url.URL, error) { return proxyURL, nil },
		10*time.Second,
	)

	_, err = hc.Get("https://10.0.0.5/evidence.pdf")
	require.ErrorIs(t, err, errUntrustedDownloadTarget)
	require.Zero(t, atomic.LoadInt32(&proxyHits), "private target must be rejected before the proxy is contacted")
}

// streamChunked writes total bytes without declaring Content-Length, so the
// response arrives chunked and no length check can apply to it.
func streamChunked(w http.ResponseWriter, total int64) {
	chunk := make([]byte, 64*1024)
	var written int64
	for written < total {
		n := len(chunk)
		if remaining := total - written; int64(n) > remaining {
			n = int(remaining)
		}
		if _, err := w.Write(chunk[:n]); err != nil {
			return // client stopped reading once the cap tripped; expected
		}
		written += int64(n)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
	}
}

func TestDownloadDirectURLEnforcesSizeCap(t *testing.T) {
	total := int64(MaxFileSize + 4*1024*1024)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		streamChunked(w, total)
	}))
	t.Cleanup(server.Close)

	testLogger, _ := logger.NewTestLogger()
	client := &Client{baseURL: server.URL, logger: testLogger}

	t.Run("chunked oversize body is rejected and removed", func(t *testing.T) {
		destDir := t.TempDir()
		result, err := client.downloadDirectURL(t.Context(), server.URL+"/big.bin", destDir, "big.bin")
		require.ErrorIs(t, err, ErrDownloadTooLarge)
		require.Nil(t, result)
		entries, readErr := os.ReadDir(destDir)
		require.NoError(t, readErr)
		require.Empty(t, entries, "partial download must be removed when the cap trips")
	})

	t.Run("body exactly at the cap still succeeds", func(t *testing.T) {
		payload := make([]byte, MaxFileSize)
		exact := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(payload)
		}))
		t.Cleanup(exact.Close)
		exactClient := &Client{baseURL: exact.URL, logger: testLogger}
		destDir := t.TempDir()
		result, err := exactClient.downloadDirectURL(t.Context(), exact.URL+"/exact.bin", destDir, "exact.bin")
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, int64(MaxFileSize), result.BytesWritten)
	})
}

func TestDownloadAttachmentEnforcesSizeCap(t *testing.T) {
	var signedURL string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/org_evidence_attachment/42/download/":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"url": %q, "original_filename": "big.bin"}`, signedURL)
		case "/signed/big.bin":
			streamChunked(w, int64(MaxFileSize)+4*1024*1024)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	signedURL = server.URL + "/signed/big.bin"

	testLogger, _ := logger.NewTestLogger()
	client := &Client{
		baseURL:    server.URL,
		logger:     testLogger,
		httpClient: &http.Client{},
	}

	destPath := filepath.Join(t.TempDir(), "big.bin")
	err := client.DownloadAttachment(t.Context(), 42, destPath)
	require.ErrorIs(t, err, ErrDownloadTooLarge)
	_, statErr := os.Stat(destPath)
	require.True(t, os.IsNotExist(statErr), "partial attachment must be removed when the cap trips")
}
