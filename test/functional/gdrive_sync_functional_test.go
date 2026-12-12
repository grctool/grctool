// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/filelock"
	"github.com/grctool/grctool/internal/testhelpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/sheets/v4"
)

const driveDocMIME = "application/vnd.google-apps.document"

type testDriveRevision struct {
	ID       string    `json:"id"`
	Modified time.Time `json:"modifiedTime"`
	content  string
}

type testDriveFile struct {
	ID         string              `json:"id"`
	Name       string              `json:"name"`
	Type       string              `json:"mimeType"`
	Modified   time.Time           `json:"modifiedTime"`
	Parents    []string            `json:"parents"`
	Properties map[string]string   `json:"appProperties,omitempty"`
	Trashed    bool                `json:"trashed,omitempty"`
	Version    int64               `json:"version,string"`
	History    []testDriveRevision `json:"-"`
}

type testDrive struct {
	t *testing.T
	*httptest.Server
	mu                  sync.Mutex
	files               map[string]*testDriveFile
	requests            []string
	writes              []string
	throttleAt          time.Time
	retryWait           time.Duration
	revisionUnavailable bool
	intercept           func(http.ResponseWriter, *http.Request) bool
	sheetValues         map[string][][]interface{}
	sheetRules          map[string][]*sheets.ConditionalFormatRule
	echoMarkdown        bool
	harshMarkdown       bool
	// drift, when set, is a later change in how Google converts: it applies to
	// every export although nobody edited a Doc.
	drift func(string) string
}

func newTestDrive(t *testing.T) *testDrive {
	t.Helper()
	f := &testDrive{t: t, files: map[string]*testDriveFile{},
		sheetValues: map[string][][]interface{}{}, sheetRules: map[string][]*sheets.ConditionalFormatRule{},
	}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	return f
}

func (f *testDrive) setContent(id string, modified, revised time.Time, content string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	file := f.files[id]
	if file == nil {
		file = &testDriveFile{ID: id, Name: "Policy", Type: driveDocMIME, Parents: []string{"root"}}
		f.files[id] = file
	}
	file.Version++
	file.Modified = modified
	file.History = append(file.History, testDriveRevision{ID: fmt.Sprint(len(file.History) + 1), Modified: revised, content: content})
}

func (f *testDrive) takeWrites() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	writes := f.writes
	f.writes = nil
	return writes
}

func (f *testDrive) serve(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	w.Header().Set("Content-Type", "application/json")
	reply := func(data any) { _ = json.NewEncoder(w).Encode(data) }
	if r.URL.Path == "/token" {
		reply(map[string]any{"access_token": "loopback-token", "token_type": "Bearer", "expires_in": 3600})
		return
	}
	if r.Header.Get("Authorization") != "Bearer loopback-token" {
		http.Error(w, "expected loopback token", http.StatusUnauthorized)
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, r.Method+" "+r.URL.String()+" "+string(raw))
	if f.intercept != nil && f.intercept(w, r) {
		return
	}
	path := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/upload"), "/drive/v3")
	switch {
	case path == "/about":
		reply(map[string]any{})
	case r.Method == "GET" && path == "/files":
		query := r.URL.Query().Get("q")
		var files []*testDriveFile
		for _, file := range f.files {
			if !file.Trashed && len(file.Parents) > 0 && strings.Contains(query, fmt.Sprintf("%q in parents", file.Parents[0])) &&
				(!strings.Contains(query, "mimeType =") || strings.Contains(query, fmt.Sprintf("%q", file.Type))) {
				files = append(files, file)
			}
		}
		reply(map[string]any{"files": files})
	case r.Method == "POST" && path == "/files":
		var file testDriveFile
		content := f.readUpload(r, raw, &file)
		if !f.throttleAt.IsZero() && f.retryWait == 0 && file.Type == driveDocMIME {
			if f.throttleAt.Equal(time.Unix(1, 0)) {
				f.throttleAt = time.Now()
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusTooManyRequests)
				reply(map[string]any{"error": map[string]any{"code": 429}})
				return
			}
			f.retryWait = time.Since(f.throttleAt)
		}
		file.ID = fmt.Sprintf("file-%d", len(f.files)+1)
		file.Version = 1
		file.Modified = time.Now().UTC()
		if file.Type == driveDocMIME {
			file.History = []testDriveRevision{{ID: "1", Modified: file.Modified, content: content}}
		}
		f.files[file.ID] = &file
		f.writes = append(f.writes, r.Method+" "+path+" "+string(raw))
		reply(file)
	case strings.HasPrefix(path, "/v4/spreadsheets/"):
		f.serveSheet(w, r, strings.TrimPrefix(path, "/v4/spreadsheets/"), raw, reply)
	case strings.HasPrefix(path, "/files/"):
		f.serveFile(w, r, strings.Split(strings.TrimPrefix(path, "/files/"), "/"), raw, reply)
	case strings.HasPrefix(path, "/revision-export/"):
		parts := strings.Split(strings.TrimPrefix(path, "/revision-export/"), "/")
		for _, revision := range f.files[parts[0]].History {
			if revision.ID == parts[1] {
				_, _ = io.WriteString(w, f.exportMarkdown(revision.content))
				return
			}
		}
		http.NotFound(w, r)
	default:
		f.t.Errorf("unexpected Drive request %s %s", r.Method, r.URL)
		http.NotFound(w, r)
	}
}

func (f *testDrive) serveFile(w http.ResponseWriter, r *http.Request, parts []string, raw []byte, reply func(any)) {
	id := parts[0]
	file := f.files[id]
	if file == nil {
		http.NotFound(w, r)
		return
	}
	if len(parts) == 1 {
		if r.Method == "PATCH" {
			file.Version++
			f.writes = append(f.writes, r.Method+" "+r.URL.Path+" "+string(raw))
			var metadata struct {
				Trashed bool
				Name    string
			}
			if strings.HasPrefix(r.URL.Path, "/upload/") {
				content := f.readUpload(r, raw, &metadata)
				file.Modified = time.Now().UTC()
				file.History = append(file.History, testDriveRevision{ID: fmt.Sprint(len(file.History) + 1), Modified: file.Modified, content: content})
			} else {
				_ = json.Unmarshal(raw, &metadata)
			}
			if metadata.Trashed {
				file.Trashed = true
			}
			if metadata.Name != "" {
				file.Name = metadata.Name
			}
		}
		reply(file)
		return
	}
	switch parts[1] {
	case "export":
		_, _ = io.WriteString(w, f.exportMarkdown(file.History[len(file.History)-1].content))
	case "revisions":
		if f.revisionUnavailable {
			http.Error(w, "revisions unavailable", http.StatusForbidden)
			return
		}
		if len(parts) == 2 {
			reply(map[string]any{"revisions": file.History})
		} else {
			reply(map[string]any{"exportLinks": map[string]string{"text/markdown": f.URL + "/revision-export/" + id + "/" + parts[2]}})
		}
	case "permissions":
		if r.Method == "POST" {
			f.writes = append(f.writes, r.Method+" "+r.URL.Path+" "+string(raw))
			reply(map[string]any{"id": "external-viewer"})
		} else {
			reply(map[string]any{"permissions": []any{}})
		}
	default:
		f.t.Errorf("unexpected Drive request %s %s", r.Method, r.URL)
		http.NotFound(w, r)
	}
}

func (f *testDrive) exportMarkdown(source string) string {
	out := source
	if !f.echoMarkdown {
		out = testhelpers.DriveMarkdownExport(source, f.harshMarkdown)
	}
	if f.drift != nil {
		out = f.drift(out)
	}
	return out
}

func (f *testDrive) serveSheet(w http.ResponseWriter, r *http.Request, path string, raw []byte, reply func(any)) {
	if id, ok := strings.CutSuffix(path, ":batchUpdate"); ok && !strings.HasSuffix(id, "/values") && r.Method == "POST" {
		var batch sheets.BatchUpdateSpreadsheetRequest
		if !assert.NoError(f.t, json.Unmarshal(raw, &batch)) {
			http.Error(w, "invalid batch", http.StatusBadRequest)
			return
		}
		for _, request := range batch.Requests {
			f.sheetRules[id] = append(f.sheetRules[id], request.AddConditionalFormatRule.Rule)
		}
		f.writes = append(f.writes, r.Method+" "+path+" "+string(raw))
		reply(map[string]any{"spreadsheetId": id})
		return
	}

	if id, ok := strings.CutSuffix(path, "/values:batchUpdate"); ok && r.Method == "POST" {
		var batch sheets.BatchUpdateValuesRequest
		if !assert.NoError(f.t, json.Unmarshal(raw, &batch)) {
			http.Error(w, "invalid values batch", http.StatusBadRequest)
			return
		}
		for _, values := range batch.Data {
			start, _, _ := strings.Cut(values.Range, ":")
			cell := strings.IndexFunc(start, func(r rune) bool { return r >= '0' && r <= '9' })
			column := 0
			for _, c := range start[:cell] {
				column = column*26 + int(c-'A'+1)
			}
			row, err := strconv.Atoi(start[cell:])
			if !assert.NoError(f.t, err) {
				return
			}
			rows := f.sheetValues[id]
			for len(rows) < row {
				rows = append(rows, []interface{}{})
			}
			for len(rows[row-1]) < column-1+len(values.Values[0]) {
				rows[row-1] = append(rows[row-1], "")
			}
			copy(rows[row-1][column-1:], values.Values[0])
			f.sheetValues[id] = rows
		}
		f.writes = append(f.writes, r.Method+" "+path+" "+string(raw))
		reply(map[string]any{"spreadsheetId": id})
		return
	}

	id, _, values := strings.Cut(path, "/values/")
	if values {
		switch r.Method {
		case "GET":
			reply(&sheets.ValueRange{Values: f.sheetValues[id]})
			return
		case "PUT":
			var data sheets.ValueRange
			if !assert.NoError(f.t, json.Unmarshal(raw, &data)) {
				http.Error(w, "invalid values", http.StatusBadRequest)
				return
			}
			f.sheetValues[id] = data.Values
			f.writes = append(f.writes, r.Method+" "+path+" "+string(raw))
			reply(map[string]any{})
			return
		}
	}
	if file := f.files[id]; file != nil && r.Method == "GET" {
		reply(&sheets.Spreadsheet{
			SpreadsheetId: id,
			Properties:    &sheets.SpreadsheetProperties{Title: file.Name},
			Sheets:        []*sheets.Sheet{{Properties: &sheets.SheetProperties{SheetId: 42}, ConditionalFormats: f.sheetRules[id]}},
		})
		return
	}
	f.t.Errorf("unexpected Sheets request %s %s", r.Method, r.URL)
	http.NotFound(w, r)
}

func (f *testDrive) readUpload(r *http.Request, raw []byte, target any) string {
	contentType, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if contentType != "multipart/related" {
		assert.NoError(f.t, json.Unmarshal(raw, target))
		return ""
	}
	reader := multipart.NewReader(bytes.NewReader(raw), params["boundary"])
	metadata, err := reader.NextPart()
	if !assert.NoError(f.t, err) {
		return ""
	}
	assert.NoError(f.t, json.NewDecoder(metadata).Decode(target))
	media, err := reader.NextPart()
	if !assert.NoError(f.t, err) {
		return ""
	}
	content, err := io.ReadAll(media)
	assert.NoError(f.t, err)
	return string(content)
}

func driveWorkspace(t *testing.T, f *testDrive, settings string) string {
	t.Helper()
	dir := t.TempDir()
	// Sheets quota is kept in the user cache; no test shares another's.
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(dir, "cache"))
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	creds := filepath.Join(dir, "google.json")
	writeDriveJSON(t, creds, map[string]string{
		"type": "service_account", "project_id": filepath.Base(dir), "client_email": "sync@example.test",
		"private_key": string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})),
		"token_uri":   f.URL + "/token",
	})
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".grctool.yaml"), []byte(fmt.Sprintf(`
storage:
  data_dir: %s
interpolation:
  variables:
    organization:
      name: Acme
    owner: Security Team
providers:
  providers:
    - name: gdrive
      type: gdrive
      enabled: true
      settings:
        credentials_file: %s
        root_folder_id: root
        api_endpoint: %s
        scope_policies_enabled: true
        scope_controls_enabled: true
        scope_evidence_tasks_enabled: true
%s
`, filepath.Join(dir, "data"), creds, f.URL, settings)), 0o600))
	return dir
}

func writeDriveJSON(t *testing.T, path string, value any) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	body, err := json.Marshal(value)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, body, 0o600))
}

func writeDrivePolicy(t *testing.T, dir string, policy domain.Policy) string {
	t.Helper()
	path := filepath.Join(dir, "data", "docs", "policies", "json", policy.ReferenceID+"_"+policy.ID+"_Policy.json")
	// A sync names the file after the policy; edit that file, not a second one.
	stored, err := filepath.Glob(strings.TrimSuffix(path, "Policy.json") + "*.json")
	require.NoError(t, err)
	if len(stored) == 1 {
		writeDriveJSON(t, stored[0], policy)
		return path
	}
	writeDriveJSON(t, path, policy)
	return path
}

func readDrivePolicy(t *testing.T, path string) domain.Policy {
	t.Helper()
	var policy domain.Policy
	matches, err := filepath.Glob(strings.TrimSuffix(path, "Policy.json") + "*.json")
	require.NoError(t, err)
	require.Len(t, matches, 1)
	body, err := os.ReadFile(matches[0])
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(body, &policy))
	return policy
}

func syncDrive(t *testing.T, dir string, extra ...string) string {
	t.Helper()
	out, err := RunFunctional(t, dir, append([]string{"sync", "provider", "gdrive"}, extra...)...)
	require.NoError(t, err, "%s", out)
	return out
}

// failDrive runs a sync that must fail.
func failDrive(t *testing.T, dir string, extra ...string) string {
	t.Helper()
	out, err := RunFunctional(t, dir, append([]string{"sync", "provider", "gdrive"}, extra...)...)
	require.Error(t, err, "%s", out)
	return out
}

func TestDrivePublishTwiceRendersTemplatesAndSendsNoSecondWrite(t *testing.T) {
	f := newTestDrive(t)
	f.throttleAt = time.Unix(1, 0)
	dir := driveWorkspace(t, f, "        auditor_folder: true")
	path := writeDrivePolicy(t, dir, domain.Policy{ID: "local-1", ReferenceID: "POL-0001", Name: "Policy", Content: "# {{organization.name}}\n\nOwner is [owner]"})
	syncDrive(t, dir, "--direction", "outbound")
	writes := strings.Join(f.takeWrites(), "\n")
	assert.Equal(t, 2, strings.Count(writes, "# Acme\n\nOwner is Security Team"), "publish the policy and its auditor copy")
	assert.NotContains(t, writes, "{{organization.name}}")
	assert.NotContains(t, writes, "[owner]")
	assert.Contains(t, readDrivePolicy(t, path).Content, "{{organization.name}}")
	assert.GreaterOrEqual(t, f.retryWait, time.Second, "Retry-After must delay the actual upload retry")
	syncDrive(t, dir, "--direction", "outbound")
	assert.Empty(t, f.takeWrites(), "unchanged policy and auditor copy must send no writes")
}

func TestDrivePublishesFrameworkColumnsAndStatusRulesOnce(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	path := filepath.Join(dir, "data", "docs", "controls", "json", "C1_ctl-1_MFA.json")
	writeDriveJSON(t, path, domain.Control{ID: "ctl-1", ReferenceID: "C1", Name: "MFA", Status: "implemented",
		FrameworkCodes: []domain.FrameworkCode{{Framework: "SOC2", Code: "CC6.1"}, {Framework: "ISO27001", Code: "A.5.15"}},
	})
	syncDrive(t, dir, "--direction", "outbound")
	require.NotEmpty(t, f.takeWrites())
	syncDrive(t, dir, "--direction", "outbound")
	assert.Empty(t, f.takeWrites())

	f.mu.Lock()
	defer f.mu.Unlock()
	require.Len(t, f.sheetValues, 1)
	for id, rows := range f.sheetValues {
		require.Len(t, rows, 2)
		require.GreaterOrEqual(t, len(rows[0]), 2)
		assert.Equal(t, []interface{}{"Framework: ISO27001", "Framework: SOC2"}, rows[0][len(rows[0])-2:])
		assert.Equal(t, []interface{}{"A.5.15", "CC6.1"}, rows[1][len(rows[1])-2:])
		require.Len(t, f.sheetRules[id], 3)
		for _, rule := range f.sheetRules[id] {
			assert.EqualValues(t, 2, rule.Ranges[0].StartColumnIndex)
			assert.EqualValues(t, 3, rule.Ranges[0].EndColumnIndex)
		}
	}
}

func TestDriveUnknownTemplateVariableStopsPublication(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	writeDrivePolicy(t, dir, domain.Policy{ID: "local-1", ReferenceID: "POL-0001", Name: "Policy", Content: "# {{missing.variable}}"})
	out, err := RunFunctional(t, dir, "sync", "provider", "gdrive")
	require.Error(t, err, "%s", out)
	assert.Contains(t, out, "missing variable: missing.variable")
	assert.Empty(t, f.takeWrites())
}

func TestDriveAuditorExclusionsNeverSendPolicyContent(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "        auditor_folder: true\n        auditor_exclude_statuses: draft\n        auditor_exclude_tags: sensitive")
	writeDrivePolicy(t, dir, domain.Policy{ID: "local-1", ReferenceID: "POL-0001", Name: "Policy", Content: "# Public text"})
	writeDrivePolicy(t, dir, domain.Policy{ID: "local-2", ReferenceID: "POL-0002", Name: "Policy", Content: "private draft sentence", LifecycleState: "draft"})
	writeDrivePolicy(t, dir, domain.Policy{ID: "local-3", ReferenceID: "POL-0003", Name: "Policy", Content: "private sensitive sentence", Tags: []domain.Tag{{Name: "Sensitive"}}})
	out := syncDrive(t, dir)
	assert.Contains(t, out, "2 excluded")
	f.mu.Lock()
	defer f.mu.Unlock()
	requests := strings.Join(f.requests, "\n")
	assert.Contains(t, requests, "# Public text")
	assert.NotContains(t, requests, "private draft sentence")
	assert.NotContains(t, requests, "private sensitive sentence")
}

func TestDriveWithdrawsExcludedAuditorCopyBeforeSharing(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "        auditor_folder: true")
	policy := domain.Policy{ID: "local-1", ReferenceID: "POL-0001", Name: "Policy", Content: "# Previously published"}
	writeDrivePolicy(t, dir, policy)
	syncDrive(t, dir)
	f.takeWrites()

	configPath := filepath.Join(dir, ".grctool.yaml")
	body, err := os.ReadFile(configPath)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(configPath, append(body, []byte("        auditor_exclude_tags: sensitive\n        auditor_emails: auditor@example.test\n")...), 0o600))
	path := filepath.Join(dir, "data", "docs", "policies", "json", "POL-0001_local-1_Policy.json")
	policy = readDrivePolicy(t, path)
	policy.Tags = []domain.Tag{{Name: "sensitive"}}
	policy.Content = "# Now confidential"
	writeDrivePolicy(t, dir, policy)

	syncDrive(t, dir)
	writes := f.takeWrites()
	require.Len(t, writes, 2)
	assert.Contains(t, writes[0], `"trashed":true`)
	assert.Contains(t, writes[1], "/permissions")
	assert.NotContains(t, strings.Join(writes, "\n"), "Now confidential")
}

func TestDriveScopeChangesAreAuditedOnce(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	syncDrive(t, dir)
	path := filepath.Join(dir, ".grctool.yaml")
	body, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, append(body, []byte("        scope_policies_tags_exclude: sensitive\n")...), 0o600))
	syncDrive(t, dir, "--dry-run")
	syncDrive(t, dir)
	syncDrive(t, dir)
	files, err := filepath.Glob(filepath.Join(dir, "data", ".audit", "sync", "*.yaml"))
	require.NoError(t, err)
	var all string
	for _, file := range files {
		data, err := os.ReadFile(file)
		require.NoError(t, err)
		all += string(data)
	}
	assert.Equal(t, 2, strings.Count(all, "operation: scope_changed"))
	assert.Contains(t, all, "sensitive")
}

func TestDriveDailyQuotaPersistsAcrossCLIInvocations(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(dir, "cache"))
	cache, err := os.UserCacheDir()
	require.NoError(t, err)
	syncDrive(t, dir)

	files, err := filepath.Glob(filepath.Join(cache, "grctool", "gdrive", "quota-*.json"))
	require.NoError(t, err)
	require.Len(t, files, 1)
	path := files[0]
	require.NoError(t, filelock.With(path+".lock", filelock.DefaultTimeout, func() error {
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var quota map[string]any
		if err := json.Unmarshal(body, &quota); err != nil {
			return err
		}
		assert.Equal(t, float64(1), quota["drive"])
		quota["drive"] = 11999
		writeDriveJSON(t, path, quota)
		return nil
	}))

	syncDrive(t, dir)
	out, err := RunFunctional(t, dir, "sync", "provider", "gdrive")
	require.Error(t, err)
	assert.Contains(t, out, "12000 requests per UTC day")
	f.mu.Lock()
	defer f.mu.Unlock()
	assert.Len(t, f.requests, 2, "over-quota request must never reach Drive")
}

func TestDriveDetectsRevisionChangesWithTimestampFallback(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	path := writeDrivePolicy(t, dir, domain.Policy{ID: "local-1", ReferenceID: "POL-0001", Name: "Policy", Content: "# Original"})
	syncDrive(t, dir, "--direction", "outbound")
	id := readDrivePolicy(t, path).ExternalIDs["gdrive"]
	f.mu.Lock()
	original := f.files[id].Modified
	f.mu.Unlock()
	f.setContent(id, original, original, "# Revision-only change")
	acceptDrive(t, dir)
	assert.Equal(t, "# Revision-only change", readDrivePolicy(t, path).Content)
	assert.Equal(t, "2", readDrivePolicy(t, path).SyncMetadata.RemoteVersion["gdrive"])

	f.mu.Lock()
	f.revisionUnavailable = true
	f.mu.Unlock()
	f.setContent(id, original.Add(time.Second), original.Add(time.Second), "# Timestamp fallback")
	acceptDrive(t, dir)
	assert.Equal(t, "# Timestamp fallback", readDrivePolicy(t, path).Content)
}

func TestDriveConcurrentEditUsesConflictPolicy(t *testing.T) {
	f := newTestDrive(t)
	dir := driveWorkspace(t, f, "")
	path := writeDrivePolicy(t, dir, domain.Policy{ID: "local-1", ReferenceID: "POL-0001", Name: "Policy", Content: "# Original"})
	syncDrive(t, dir, "--direction", "outbound")
	policy := readDrivePolicy(t, path)
	id := policy.ExternalIDs["gdrive"]
	f.takeWrites()
	policy.Content = "# My local edit"
	writeDrivePolicy(t, dir, policy)
	now := time.Now().UTC()
	f.setContent(id, now, now, "# Their remote edit")
	out := syncDrive(t, dir)
	assert.Contains(t, out, "needs a decision")
	assert.Contains(t, out, "My local edit")
	assert.Contains(t, out, "Their remote edit")
	assert.Equal(t, policy.Content, readDrivePolicy(t, path).Content)
	assert.Empty(t, f.takeWrites())
	out = syncDrive(t, dir, "--conflict-policy", "remote_wins")
	assert.Equal(t, policy.Content, readDrivePolicy(t, path).Content)
	syncDrive(t, dir, "--accept", acceptArg(t, out))
	assert.Equal(t, "# Their remote edit", readDrivePolicy(t, path).Content)
	assert.Empty(t, f.takeWrites())
}

func TestDriveUpgradeDistinguishesEditedAndUntouchedPolicies(t *testing.T) {
	for _, edited := range []bool{false, true} {
		t.Run(fmt.Sprintf("edited=%t", edited), func(t *testing.T) {
			f := newTestDrive(t)
			dir := driveWorkspace(t, f, "")
			old := time.Now().UTC().Add(-time.Hour)
			f.setContent("legacy", old, old, "# Original")
			now := time.Now().UTC()
			f.setContent("legacy", old, now, "# Remote edit")
			local := "# Original"
			if edited {
				// Editing the old JSON by hand need not change updated_at.
				local = "# Local edit"
			}
			// 7f36e12 stored the file ID and modification-time fingerprint,
			// with neither a revision ID nor a last synced copy.
			legacyHash := fmt.Sprintf("%x", sha256.Sum256([]byte("legacy\n"+old.Format(time.RFC3339Nano))))
			path := writeDrivePolicy(t, dir, domain.Policy{ID: "local-1", ReferenceID: "POL-0001", Name: "Policy",
				Content: local, ExternalIDs: map[string]string{"gdrive": "legacy"}, SyncMetadata: &domain.SyncMetadata{
					LastSyncTime: map[string]time.Time{"gdrive": old.Add(time.Minute)},
					ContentHash:  map[string]string{"gdrive": legacyHash},
				}})
			out := acceptDrive(t, dir)
			if edited {
				assert.Contains(t, out, "needs a decision")
				assert.Equal(t, local, readDrivePolicy(t, path).Content)
			} else {
				assert.NotContains(t, out, "needs a decision")
				assert.Equal(t, "# Remote edit", readDrivePolicy(t, path).Content)
			}
			assert.Empty(t, f.takeWrites())
		})
	}
}

// The settings shown in the help must be settings the program reads: with
// them in place only the policies its include filter names are published.
func TestDriveHelpExampleSettingsAreRead(t *testing.T) {
	f := newTestDrive(t)
	help, err := RunFunctional(t, driveWorkspace(t, f, ""), "sync", "provider", "--help")
	require.NoError(t, err, "%s", help)
	_, block, found := strings.Cut(help, "        settings:\n")
	require.True(t, found, "no settings example in the help")
	block, _, _ = strings.Cut(block, "\n\n")
	// The workspace already sets its own folder, credentials and switches.
	own := []string{"root_folder_id", "credentials_file", "scope_controls_enabled", "scope_evidence_tasks_enabled"}
	var example []string
	for _, line := range strings.Split(block, "\n") {
		key, _, _ := strings.Cut(strings.TrimSpace(line), ":")
		if !slices.Contains(own, key) {
			example = append(example, "        "+strings.TrimSpace(line))
		}
	}
	assert.Contains(t, block, "credentials_file:")

	dir := driveWorkspace(t, f, strings.Join(example, "\n"))
	writeDrivePolicy(t, dir, domain.Policy{ID: "local-1", ReferenceID: "POL-0001", Name: "Included policy", Content: "one"})
	writeDrivePolicy(t, dir, domain.Policy{ID: "local-2", ReferenceID: "POL-0101", Name: "Other policy", Content: "two"})
	syncDrive(t, dir, "--direction", "outbound")
	writes := strings.Join(f.takeWrites(), "\n")
	assert.Contains(t, writes, "Included policy")
	assert.NotContains(t, writes, "Other policy")
}
