// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// writtenForms are a secret as it is, URL-encoded, and in base64 wherever it
// starts in what was encoded.
func writtenForms(secret string) []string {
	forms := []string{secret, url.QueryEscape(secret), url.PathEscape(secret)}
	for _, encoding := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
		for offset := range 3 {
			encoded := encoding.EncodeToString([]byte(strings.Repeat("x", offset) + secret))
			// The first and last characters depend on what is around the secret.
			forms = append(forms, encoded[4:len(encoded)-4])
		}
	}
	return forms
}

// fakeGitHub answers as api.github.com on 127.0.0.1. It returns the address of a
// proxy that leads every connection there, and the certificate file to trust.
func fakeGitHub(t *testing.T, dir string, handler http.HandlerFunc) (proxy, certFile string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), DNSNames: []string{"api.github.com", "*.googleapis.com"}, IsCA: true, BasicConstraintsValid: true,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	certFile = filepath.Join(dir, "fake-github.pem")
	require.NoError(t, os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600))

	github := httptest.NewUnstartedServer(handler)
	github.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	github.StartTLS()
	t.Cleanup(github.Close)
	tunnel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			http.Error(w, "only a tunnel", http.StatusBadRequest)
			return
		}
		upstream, err := net.Dial("tcp", github.Listener.Addr().String())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		// The client speaks as soon as it has the answer, so take the connection
		// first, and read what the server has already taken from it.
		client, buffered, err := http.NewResponseController(w).Hijack()
		if err != nil {
			_ = upstream.Close()
			return
		}
		_, _ = io.WriteString(client, "HTTP/1.1 200 Connection established\r\n\r\n")
		go func() { _, _ = io.Copy(upstream, buffered); _ = upstream.Close() }()
		_, _ = io.Copy(client, upstream)
		_ = client.Close()
	}))
	t.Cleanup(tunnel.Close)
	return tunnel.URL, certFile
}

// SEC-015: with request logging on at trace level, no credential reaches the
// log file or either output stream, whatever the client and the answer.
func TestRequestLog_HoldsNoCredentials(t *testing.T) {
	secrets := map[string]string{}
	secret := func(where string) string {
		value := fmt.Sprintf("S3cret/%s+%dzQ", where, len(secrets))
		secrets[where] = value
		return value
	}
	f, dir, window := uploadFixture(t, map[string]string{"a.csv": "user,note\nalice," + secret("evidencebody") + "\n"})
	quarter := filepath.Base(window)
	configFile := filepath.Join(dir, ".grctool.yaml")
	token := secret("accesstoken")
	cookie := "token=" + base64.StdEncoding.EncodeToString([]byte(`{"access_token":"`+token+`"}`))
	configure := func(collector, cookieHeader string) {
		t.Helper()
		base := strings.Replace(f.server.URL, "http://", "http://base:"+url.QueryEscape(secrets["baseurlpassword"])+"@", 1)
		require.NoError(t, os.WriteFile(configFile, fmt.Appendf(nil, `
tugboat:
  base_url: %q
  org_id: "42"
  username: fixture-user
  password: %q
  cookie_header: %q
  log_api_requests: true
  log_api_responses: true
  collector_urls:
    ET-0001: %q
storage:
  data_dir: %q
`, base, secrets["password"], cookieHeader, collector, filepath.Join(dir, "data")), 0o600))
	}
	for _, where := range []string{"password", "apikey", "baseurlpassword", "plaincookie", "collectorquery", "collectorfragment",
		"setcookie", "responseheader", "responsebody", "redirectpassword", "redirectquery", "githubtoken", "proxypassword"} {
		secret(where)
	}
	query := "?key=" + url.QueryEscape(secrets["collectorquery"]) + "#" + url.QueryEscape(secrets["collectorfragment"])
	collector := f.server.URL + reviewCollector + query
	target := "http://u:" + url.QueryEscape(secrets["redirectpassword"]) + "@127.0.0.1:1/next?sig=" + url.QueryEscape(secrets["redirectquery"])

	var asGitHub atomic.Int32
	proxy, certFile := fakeGitHub(t, dir, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Set-Cookie", "session="+secrets["setcookie"])
		w.Header().Set("X-Session-Token", secrets["responseheader"])
		if r.URL.Path != "/user" {
			asGitHub.Add(1)
			w.Header().Set("Location", target)
			w.WriteHeader(http.StatusFound)
			return
		}
		_, _ = fmt.Fprint(w, `{"login":"fixture"}`)
	})
	logFile := filepath.Join(dir, "run.log")
	var printed strings.Builder
	run := func(args ...string) {
		t.Helper()
		cmd := evidenceDownloadCommand(t, dir)
		cmd.Args = append([]string{cmd.Args[0], "--config", configFile, "--log-level", "trace", "--log-file-level", "trace", "--log-file", logFile}, args...)
		cmd.Env = append(cmd.Env, "TUGBOAT_API_KEY="+secrets["apikey"], "GITHUB_TOKEN="+secrets["githubtoken"], "GH_TOKEN=",
			"HTTPS_PROXY="+strings.Replace(proxy, "http://", "http://proxy:"+url.QueryEscape(secrets["proxypassword"])+"@", 1), "NO_PROXY=127.0.0.1", "SSL_CERT_FILE="+certFile)
		out, _ := cmd.CombinedOutput()
		printed.Write(out)
	}
	answer := func(path string, status int, body string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.paths[path] = func(w http.ResponseWriter, r *http.Request) {
			_ = fixtureUploadName(httptest.NewRecorder(), r)
			w.Header().Set("Set-Cookie", "session="+secrets["setcookie"])
			w.Header().Set("X-Session-Token", secrets["responseheader"])
			if status/100 == 3 {
				w.Header().Set("Location", target)
			}
			w.WriteHeader(status)
			_, _ = fmt.Fprint(w, body)
		}
	}
	echo := fmt.Sprintf("bad key %s for fixture-user:%s at %s (%s, %s)", secrets["apikey"], secrets["password"], collector,
		base64.StdEncoding.EncodeToString([]byte("fixture-user:"+secrets["password"])), secrets["collectorquery"])

	// Uploads: refused with an echo, redirected, unreachable, accepted.
	configure(collector, cookie)
	run("evidence", "submit", "ET-0001", "--window", quarter, "--dry-run")
	for status, body := range map[int]string{400: echo, 302: "", 503: echo} {
		answer(reviewCollector, status, body)
		run("evidence", "submit", "ET-0001", "--window", quarter, "--force")
	}
	configure("http://127.0.0.1:1"+reviewCollector+query, cookie)
	run("evidence", "submit", "ET-0001", "--window", quarter, "--force")
	configure(collector, cookie)
	answer(reviewCollector, 200, `{"success":true,"token":"`+secrets["responsebody"]+`"}`)
	run("evidence", "submit", "ET-0001", "--window", quarter, "--force")
	assert.Positive(t, f.requests(reviewCollector))

	// Reads, with the token and with a cookie that holds none.
	const listing = "/api/org_evidence/"
	for _, cookieHeader := range []string{cookie, "session=" + secrets["plaincookie"]} {
		configure(collector, cookieHeader)
		for status, body := range map[int]string{200: `{"results":[],"token":"` + secrets["responsebody"] + `"}`, 302: "", 401: echo + cookieHeader + token} {
			for _, path := range []string{listing, "/api/policy/", "/api/org_control/"} {
				answer(path, status, body)
			}
			run("sync")
		}
	}
	// GitHub, whose answers redirect to a signed link.
	run("tool", "github-permissions", "--repository", "example/repo")
	run("tool", "github-searcher", "--query", "security")

	data, err := os.ReadFile(logFile)
	require.NoError(t, err)
	logged := string(data)
	assert.Contains(t, logged, "http request details")
	assert.Contains(t, logged, "http response details")
	assert.Contains(t, logged, f.server.URL+reviewCollector)
	if runtime.GOOS != "darwin" {
		// macOS does not read SSL_CERT_FILE, so the program refuses the fake
		// GitHub there. The tunnel and its password are still used.
		assert.Positive(t, asGitHub.Load())
		assert.Contains(t, logged, "https://api.github.com/")
	}
	for where, value := range secrets {
		for _, form := range writtenForms(value) {
			for place, text := range map[string]string{"log": logged, "output": printed.String()} {
				if i := strings.Index(text, form); i >= 0 {
					t.Errorf("%s is in the %s as %q: %.300q", where, place, form, text[max(0, i-150):])
				}
			}
		}
	}
	history, err := os.ReadFile(filepath.Join(window, ".submission", "history.yaml"))
	require.NoError(t, err)
	for _, where := range []string{"password", "apikey", "collectorquery", "collectorfragment", "redirectpassword", "redirectquery", "responsebody"} {
		for _, form := range writtenForms(secrets[where]) {
			assert.NotContains(t, string(history), form, where)
		}
	}
}
