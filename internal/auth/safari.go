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

package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/appcontext"
)

// SafariAuth handles automatic cookie capture using Safari on macOS.
//
// This implementation uses AppleScript to:
// 1. Open Safari to the Tugboat Logic login page
// 2. Wait for user to complete authentication (supports Touch ID, Face ID, 1Password)
// 3. Automatically extract cookies using document.cookie JavaScript via AppleScript
// 4. Parse the base64-encoded JSON token cookie to extract the bearer token
// 5. Fall back to manual cookie extraction if automatic extraction fails
//
// Advantages over other browsers:
// - No profile corruption (Safari doesn't use profiles like Chrome)
// - Native macOS integration with Keychain and biometric auth
// - Preserves all extensions and bookmarks
// - Can extract bearer token from non-httpOnly cookies automatically
//
// Requirements:
// - macOS only (uses AppleScript)
// - Safari Developer settings: "Allow JavaScript from Apple Events" enabled for automatic extraction
type SafariAuth struct {
	BaseURL string
	Timeout time.Duration
}

// NewSafariAuth creates a new Safari-based authentication handler
func NewSafariAuth(baseURL string) *SafariAuth {
	return &SafariAuth{
		BaseURL: baseURL,
		Timeout: 5 * time.Minute,
	}
}

// Login launches Safari and uses AppleScript to automate cookie capture.
//
// Flow:
// 1. Checks macOS compatibility
// 2. Tests Safari JavaScript automation permissions
// 3. Opens Safari to Tugboat Logic login page
// 4. Waits for user authentication
// 5. Extracts cookies via AppleScript (document.cookie)
// 6. Parses bearer token from base64-encoded JSON token cookie
// 7. Retries if cookies are found but no valid token (up to 3 attempts)
// 8. Falls back to manual extraction if automatic fails
//
// Returns AuthCredentials with both cookie header and extracted bearer token.
func (s *SafariAuth) Login(ctx context.Context) (*AuthCredentials, error) {
	if runtime.GOOS != "darwin" {
		return nil, fmt.Errorf("safari automation is only supported on macOS")
	}
	loginURL := s.buildWebLoginURL()
	cmd, err := safariLoginCommand(ctx, loginURL)
	if err != nil {
		return nil, err
	}
	expectedHost, err := webHostFromURL(loginURL)
	if err != nil {
		return nil, fmt.Errorf("deriving expected web host: %w", err)
	}

	appcontext.Printf(ctx, "🦎 Starting automatic cookie capture with Safari...\n")
	appcontext.Printf(ctx, "🍎 Safari will open automatically with your existing cookies and extensions!\n")
	appcontext.Printf(ctx, "🔑 Use Touch ID, Face ID, or Keychain for seamless authentication\n\n")

	// Check if Safari JavaScript automation is enabled
	if checkErr := s.checkSafariAutomation(); checkErr != nil {
		appcontext.Printf(ctx, "⚠️  %v\n\n", checkErr)
	}

	appcontext.Printf(ctx, "🦎 Opening Safari to: %s\n", loginURL)
	appcontext.Printf(ctx, "⏳ Waiting for login... (timeout: %v)\n\n", s.Timeout)

	// Open Safari with the login URL
	if runErr := cmd.Run(); runErr != nil {
		return nil, fmt.Errorf("failed to open Safari: %w", runErr)
	}

	appcontext.Printf(ctx, "📋 Please complete the following steps:\n")
	appcontext.Printf(ctx, "   1. Log in to Tugboat Logic in Safari (use Touch ID/Face ID if available)\n")
	appcontext.Printf(ctx, "   2. After successful login, we'll automatically extract cookies\n\n")

	// Wait a moment for Safari to load
	time.Sleep(3 * time.Second)

	// Use AppleScript to extract cookies from Safari with retry logic
	appcontext.Printf(ctx, "🔄 Attempting to extract cookies using AppleScript...\n")

	cookies, err := s.extractCookiesFromSafariWithRetry(ctx, expectedHost)
	if err != nil {
		return nil, fmt.Errorf("automatic cookie extraction failed: %w", err)
	}

	appcontext.Printf(ctx, "✅ Authentication successful with Safari!\n")
	appcontext.Printf(ctx, "🍪 Extracted %d characters of cookie data\n", len(cookies.CookieHeader))
	if cookies.BearerToken != "" {
		appcontext.Printf(ctx, "🔑 Bearer token extracted successfully\n")
	}

	return cookies, nil
}

func safariLoginCommand(ctx context.Context, loginURL string) (*exec.Cmd, error) {
	parsed, err := url.Parse(loginURL)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, fmt.Errorf("safari login requires an HTTPS URL with a host and no credentials, query, or fragment")
	}
	return exec.CommandContext(ctx, "/usr/bin/open", "-a", "Safari", loginURL), nil // #nosec G204 -- An absolute executable receives a validated HTTPS URL as a single argument.
}

// isValidHostName reports whether host is a syntactically plausible DNS host
// name safe to embed in an AppleScript comparison (letters, digits, dots,
// hyphens only). It rejects empty names, control characters, whitespace and
// any percent-encoded or userinfo-bearing form.
func isValidHostName(host string) bool {
	if host == "" {
		return false
	}
	for _, r := range host {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-':
		default:
			return false
		}
	}
	return true
}

// webHostFromURL returns the lowercased hostname of rawURL. The URL must be
// https with no credentials, query, fragment or explicit port, so the result
// unambiguously identifies a single origin.
func webHostFromURL(rawURL string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", fmt.Errorf("invalid URL %q", rawURL)
	}
	if parsed.Scheme != "https" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("URL %q is not a clean HTTPS URL", rawURL)
	}
	if p := parsed.Port(); p != "" && p != "443" {
		return "", fmt.Errorf("URL %q has a non-standard port", rawURL)
	}
	host := strings.ToLower(parsed.Hostname())
	if !isValidHostName(host) {
		return "", fmt.Errorf("URL %q has an invalid host", rawURL)
	}
	return host, nil
}

// urlMatchesExpectedHost is the host-equality predicate used to pin cookie
// capture to a single tab origin. It accepts rawURL only when its parsed host
// equals expectedHost exactly. Substring tricks such as
// https://my.tugboatlogic.com.attacker.example/ or
// https://attacker.example/?next=my.tugboatlogic.com are rejected, as are
// userinfo-, query- or fragment-encoded variants and empty/invalid URLs.
func urlMatchesExpectedHost(rawURL, expectedHost string) bool {
	expectedHost = strings.ToLower(expectedHost)
	if !isValidHostName(expectedHost) {
		return false
	}
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	if parsed.Scheme != "https" || parsed.User != nil {
		return false
	}
	if p := parsed.Port(); p != "" && p != "443" {
		return false
	}
	host := strings.ToLower(parsed.Hostname())
	return host != "" && host == expectedHost
}

// safariTabRef identifies one Safari tab by its window and tab position.
type safariTabRef struct {
	Window int
	Tab    int
}

// safariTabEntry pairs a tab position with its URL.
type safariTabEntry struct {
	ref safariTabRef
	URL string
}

// parseSafariTabInventory parses AppleScript output of "window|tab|URL" lines
// into tab references with their URLs.
func parseSafariTabInventory(output string) []safariTabEntry {
	var entries []safariTabEntry
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "|", 3)
		if len(parts) != 3 {
			continue
		}
		var w, t int
		if _, err := fmt.Sscanf(parts[0], "%d", &w); err != nil {
			continue
		}
		if _, err := fmt.Sscanf(parts[1], "%d", &t); err != nil {
			continue
		}
		entries = append(entries, safariTabEntry{ref: safariTabRef{Window: w, Tab: t}, URL: parts[2]})
	}
	return entries
}

// safariTabInventoryScript returns an AppleScript program that lists every
// open tab as "windowIndex|tabIndex|URL", one per line.
const safariTabInventoryScript = `tell application "Safari"
	set outputLines to {}
	set winIndex to 0
	repeat with w in windows
		set winIndex to winIndex + 1
		set tabIndex to 0
		-- Some windows have no tabs and empty tabs have no URL; skip those.
		try
			repeat with t in tabs of w
				set tabIndex to tabIndex + 1
				try
					set end of outputLines to (winIndex as text) & "|" & (tabIndex as text) & "|" & (URL of t)
				end try
			end repeat
		end try
	end repeat
	set AppleScript's text item delimiters to linefeed
	return outputLines as text
end tell`

// buildCookieCaptureScript returns an AppleScript program that reads
// document.cookie from the tab at the given window/tab positions. Tabs can move
// after the inventory is taken, so the page checks its own origin in the same
// step and returns nothing from any other one. host must pass isValidHostName.
func buildCookieCaptureScript(window, tab int, host string) string {
	return fmt.Sprintf(
		"tell application \"Safari\"\n\tdo JavaScript \"location.protocol === 'https:' && location.hostname === '%s' ? document.cookie : ''\" in tab %d of window %d\nend tell",
		strings.ToLower(host), tab, window)
}

// checkSafariAutomation verifies if Safari JavaScript automation is enabled
func (s *SafariAuth) checkSafariAutomation() error {
	// Try a simple JavaScript test
	testScript := `tell application "Safari" to do JavaScript "1+1" in current tab of front window`
	cmd := exec.Command("osascript", "-e", testScript)
	output, err := cmd.CombinedOutput()

	if err != nil && strings.Contains(string(output), "Allow JavaScript from Apple Events") {
		return fmt.Errorf("safari automation requires enabling 'Allow JavaScript from Apple Events' in Developer settings")
	}

	return nil
}

// extractCookiesFromSafariWithRetry attempts to extract cookies with retry logic for token validation.
// Each attempt re-scans Safari for a tab whose host equals expectedHost, so the captured
// origin is re-validated after every sleep between retries.
func (s *SafariAuth) extractCookiesFromSafariWithRetry(ctx context.Context, expectedHost string) (*AuthCredentials, error) {
	maxRetries := 3
	for attempt := 1; attempt <= maxRetries; attempt++ {
		appcontext.Printf(ctx, "🔍 Extraction attempt %d/%d...\n", attempt, maxRetries)

		cookies, err := s.extractCookiesFromSafari(ctx, expectedHost)
		if err != nil {
			// If we can't extract cookies at all, return the error
			return nil, err
		}

		// Check if we got a valid bearer token
		if cookies.BearerToken != "" {
			appcontext.Printf(ctx, "✅ Valid bearer token found on attempt %d\n", attempt)
			return cookies, nil
		}

		// We have cookies but no valid token
		if attempt < maxRetries {
			appcontext.Printf(ctx, "⚠️  Cookies extracted but no valid bearer token found\n")
			appcontext.Printf(ctx, "💡 This often happens when the token cookie isn't set immediately after login\n")
			appcontext.Printf(ctx, "📋 Please try one of the following in Safari:\n")
			appcontext.Printf(ctx, "   1. Refresh the page (⌘R)\n")
			appcontext.Printf(ctx, "   2. Navigate to another page in Tugboat Logic\n")
			appcontext.Printf(ctx, "   3. Wait a moment for the session to fully initialize\n")
			appcontext.Printf(ctx, "⏳ Retrying in 5 seconds... (attempt %d/%d)\n\n", attempt+1, maxRetries)

			time.Sleep(5 * time.Second)
		} else {
			// Final attempt failed
			appcontext.Printf(ctx, "❌ No valid bearer token found after %d attempts\n", maxRetries)
			appcontext.Printf(ctx, "🍪 Cookies were captured but they don't contain the authentication token\n")
			appcontext.Printf(ctx, "💡 Try running 'grctool auth login' again - this often works on the second attempt\n")
			return nil, fmt.Errorf("no valid bearer token found in cookies after %d attempts", maxRetries)
		}
	}

	// This should never be reached, but just in case
	return nil, fmt.Errorf("failed to extract valid credentials after retries")
}

// extractCookiesFromSafari uses AppleScript to get cookies from Safari.
//
// It never trusts the front tab: the inventory script enumerates every open
// tab, Go selects one whose parsed host equals expectedHost exactly via
// urlMatchesExpectedHost, and document.cookie is then read from that pinned
// tab. If no tab matches the expected host, extraction fails rather than
// capturing cookies from an unrelated origin.
func (s *SafariAuth) extractCookiesFromSafari(ctx context.Context, expectedHost string) (*AuthCredentials, error) {
	invCmd := exec.Command("osascript", "-e", safariTabInventoryScript)
	invOutput, invErr := invCmd.CombinedOutput()
	if invErr != nil {
		return nil, fmt.Errorf("failed to enumerate Safari tabs: %w (output: %s)", invErr, string(invOutput))
	}

	var pinned *safariTabEntry
	inventory := parseSafariTabInventory(string(invOutput))
	for i := range inventory {
		if urlMatchesExpectedHost(inventory[i].URL, expectedHost) {
			pinned = &inventory[i]
			break
		}
	}
	if pinned == nil {
		return nil, fmt.Errorf("no open Safari tab has host %q; complete the login on %s before retrying", expectedHost, expectedHost)
	}

	script := buildCookieCaptureScript(pinned.ref.Window, pinned.ref.Tab, expectedHost)
	cmd := exec.Command("osascript", "-e", script) // #nosec G204 -- script is built from integers and a validated host name via buildCookieCaptureScript.
	output, err := cmd.CombinedOutput()
	if err != nil {
		// Check if it's the JavaScript permission error
		outputStr := string(output)
		if strings.Contains(outputStr, "Allow JavaScript from Apple Events") {
			appcontext.Printf(ctx, "⚠️  Safari requires permission to execute JavaScript via AppleScript\n")
			appcontext.Printf(ctx, "📋 To enable automatic cookie extraction:\n")
			appcontext.Printf(ctx, "   1. Open Safari → Settings (⌘,)\n")
			appcontext.Printf(ctx, "   2. Go to the Advanced tab\n")
			appcontext.Printf(ctx, "   3. Check 'Show features for web developers'\n")
			appcontext.Printf(ctx, "   4. Go to the Developer tab (now visible)\n")
			appcontext.Printf(ctx, "   5. Check 'Allow JavaScript from Apple Events'\n")
			appcontext.Printf(ctx, "   6. Run this command again\n\n")
			return nil, fmt.Errorf("safari JavaScript permission required")
		}
		return nil, fmt.Errorf("AppleScript failed: %w (output: %s)", err, outputStr)
	}

	cookieHeader := strings.TrimSpace(string(output))
	if cookieHeader == "" {
		return nil, fmt.Errorf("no cookies found - please ensure you're logged into Tugboat Logic in Safari")
	}

	// Extract bearer token from cookie if present
	bearerToken := extractBearerTokenFromSafari(cookieHeader)

	// Create credentials (even if no token found - let caller handle validation)
	credentials := &AuthCredentials{
		CookieHeader: cookieHeader,
		BearerToken:  bearerToken,
		CapturedAt:   time.Now(),
		ExpiresAt:    time.Now().Add(24 * time.Hour), // Default 24h expiry
	}

	return credentials, nil
}

// buildWebLoginURL converts API URL to web login URL
func (s *SafariAuth) buildWebLoginURL() string {
	webURL := strings.Replace(s.BaseURL, "api-my.tugboatlogic.com", "my.tugboatlogic.com", 1)
	webURL = strings.Replace(webURL, "/api", "", 1)
	return webURL + "/login"
}

// extractBearerTokenFromSafari attempts to extract a bearer token from the cookie string.
//
// Tugboat Logic stores the bearer token in a base64-encoded JSON cookie named "token".
// The JSON structure contains: {"access_token": "...", "token_type": "Bearer", ...}
// This function decodes the base64, parses the JSON, and extracts access_token.
//
// Falls back to checking other common token cookie names if the main token cookie
// is not found or cannot be decoded.
func extractBearerTokenFromSafari(cookieStr string) string {
	// Look for token patterns in the cookie
	cookies := strings.Split(cookieStr, ";")
	for _, cookie := range cookies {
		cookie = strings.TrimSpace(cookie)
		parts := strings.SplitN(cookie, "=", 2)
		if len(parts) != 2 {
			continue
		}

		key := strings.TrimSpace(parts[0])
		value := strings.TrimSpace(parts[1])

		// Check for the "token" cookie that Tugboat uses
		if key == "token" {
			// The token cookie contains base64-encoded JSON with the actual bearer token
			decoded, err := base64.StdEncoding.DecodeString(value)
			if err != nil {
				// If base64 decode fails, this is not a valid Tugboat token cookie
				// Don't return the raw value as it's likely a session cookie, not a bearer token
				continue
			}

			// Parse the JSON to extract the access_token
			var tokenData struct {
				AccessToken string `json:"access_token"`
				TokenType   string `json:"token_type"`
			}
			if err := json.Unmarshal(decoded, &tokenData); err == nil && tokenData.AccessToken != "" {
				return tokenData.AccessToken
			}
			// If JSON parsing fails or no access_token, continue looking for other tokens
		}

		// Fallback: Check for other common token cookie names
		if strings.Contains(strings.ToLower(key), "bearer") ||
			strings.Contains(strings.ToLower(key), "auth") {
			// Attempt to decode if it looks like a JWT or bearer token
			if strings.Count(value, ".") == 2 || len(value) > 20 {
				return value
			}
		}
	}

	return ""
}
