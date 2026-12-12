// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The program reaches the fake Google through a proxy and trusts it through
// SSL_CERT_FILE, which macOS does not read, so this runs on the others only.
func TestGoogleWorkspace_ReportsOnlyWhatItRead(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("macOS does not read SSL_CERT_FILE")
	}
	dir := providerFreeWorkspace(t)
	answers := map[string]string{
		"oauth2.googleapis.com/token":                     `{"access_token":"fake-access-token","token_type":"Bearer","expires_in":3600}`,
		"www.googleapis.com/drive/v3/files/folder1":       `{"id":"folder1","name":"Policies","mimeType":"application/vnd.google-apps.folder","owners":[{"displayName":"Olga Owner"}],"createdTime":"2024-01-02T03:04:05Z","modifiedTime":"2025-02-03T04:05:06Z"}`,
		"www.googleapis.com/drive/v3/files":               `{"nextPageToken":"more","files":[{"id":"f1","name":"Access Policy","mimeType":"application/vnd.google-apps.document","owners":[{"displayName":"Olga Owner"}],"modifiedTime":"2025-03-04T05:06:07Z"}]}`,
		"www.googleapis.com/drive/v3/files/doc1":          `{"id":"doc1","name":"Access Policy","mimeType":"application/vnd.google-apps.document","owners":[{"displayName":"Olga Owner"}],"createdTime":"2024-01-02T03:04:05Z","modifiedTime":"2025-03-04T05:06:07Z"}`,
		"docs.googleapis.com/v1/documents/doc1":           `{"documentId":"doc1","title":"Access Policy","revisionId":"rev-77","body":{"content":[{"paragraph":{"elements":[{"textRun":{"content":"Badges are returned.\n"}}]}},{"table":{"rows":1}}]}}`,
		"sheets.googleapis.com/v4/spreadsheets/s1":        `{"spreadsheetId":"s1","properties":{"title":"Reviews"},"sheets":[{"properties":{"title":"Q3 2025"}},{"properties":{"title":"Q4 2025"}}]}`,
		"sheets.googleapis.com/v4/spreadsheets/s1/values": `{"values":[["User","Days"],["alice",42]]}`,
		"forms.googleapis.com/v1/forms/form1":             `{"formId":"form1","info":{"title":"Training"},"items":[{"title":"Did you read it?","questionItem":{"question":{"textQuestion":{}}}}]}`,
		"forms.googleapis.com/v1/forms/form1/responses":   `{"responses":[{"responseId":"r-1","createTime":"2025-05-06T07:08:09Z","lastSubmittedTime":"2025-05-06T07:08:10Z","answers":{"q":{"textAnswers":{"answers":[{"value":"secret answer"}]}}}}]}`,
	}
	var mu sync.Mutex
	var queries []string
	proxy, certFile := fakeGitHub(t, dir, func(w http.ResponseWriter, r *http.Request) {
		key := r.Host + r.URL.Path
		if i := strings.Index(key, "/values/"); i >= 0 {
			key = key[:i+len("/values")]
		}
		mu.Lock()
		defer mu.Unlock()
		queries = append(queries, r.URL.Path+" "+r.URL.Query().Get("q"))
		w.Header().Set("Content-Type", "application/json")
		answer, ok := answers[key]
		if !ok {
			w.WriteHeader(http.StatusForbidden)
			answer = `{"error":{"code":403,"message":"not shared"}}`
		}
		_, _ = fmt.Fprint(w, answer)
	})
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	credentials, err := json.Marshal(map[string]string{
		"type": "service_account", "client_email": "reader@fixture.invalid", "private_key_id": "1", "token_uri": "https://oauth2.googleapis.com/token",
		"private_key": string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})),
	})
	require.NoError(t, err)
	credentialsFile := filepath.Join(dir, "service.json")
	require.NoError(t, os.WriteFile(credentialsFile, credentials, 0o600))

	run := func(args ...string) (string, error) {
		cmd := evidenceDownloadCommand(t, dir)
		cmd.Args = append([]string{cmd.Args[0], "tool", "google-workspace"}, args...)
		cmd.Env = append(cmd.Env, "GOOGLE_APPLICATION_CREDENTIALS="+credentialsFile, "HTTPS_PROXY="+proxy, "NO_PROXY=127.0.0.1", "SSL_CERT_FILE="+certFile)
		var stderr strings.Builder
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			err = fmt.Errorf("%w: %s", err, stderr.String())
		}
		return string(out), err
	}
	read := func(args ...string) string {
		t.Helper()
		out, err := run(args...)
		require.NoError(t, err, "%s", out)
		return out
	}
	// The report has the time of the run in two places; a document's own times
	// never hold it.
	today := time.Now().Format("2006-01-02")
	noInventedTimes := func(out string) {
		t.Helper()
		assertNone(t, out, "created_at", "modified_at", "Last Modified", "**Created**: "+today, `"editors"`)
	}

	folder := read("--document-id", "folder1", "--search-query", "owner's")
	assertAll(t, folder, "Access Policy", "Olga Owner", "2025-03-04", "more files in this folder than the 1 listed", "Permissions, sharing settings, editors")
	mu.Lock()
	assert.Contains(t, strings.Join(queries, "\n"), `fullText contains 'owner\'s'`)
	mu.Unlock()

	assertAll(t, read("--document-id", "doc1"), "Badges are returned.", "Olga Owner", "2025-03-04", "2024-01-02", "rev-77", "text in tables (1 in this document)")
	doc := read("--document-id", "doc1", "--document-type", "docs", "--include-revisions")
	assertAll(t, doc, "Badges are returned.", "rev-77", "The revision history that --include-revisions asks for", "Owner and times are not known")
	noInventedTimes(doc)

	sheet := read("--document-id", "s1", "--document-type", "sheets")
	assertAll(t, sheet, "alice | 42", "other sheets (1 in this file)")
	noInventedTimes(sheet)

	form := read("--document-id", "form1", "--document-type", "forms")
	assertAll(t, form, "Did you read it?", "Type: text", "Responses: 1", "r-1", "the answers in the responses")
	assertNone(t, form, "secret answer", "accepting_responses")
	noInventedTimes(form)
	mu.Lock()
	delete(answers, "forms.googleapis.com/v1/forms/form1/responses")
	mu.Unlock()
	form = read("--document-id", "form1", "--document-type", "forms")
	assertAll(t, form, "the responses: ", "not shared")
	assertNone(t, form, "Responses: 0")

	out, err := run("--document-id", "private", "--document-type", "docs")
	require.Error(t, err)
	assertAll(t, out, "not shared", `"ok": false`)
}
