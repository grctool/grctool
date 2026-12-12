// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const ahqKey = "test-api-key-7731"

// fakeAHQ serves AccountableHQ records from memory on 127.0.0.1.
type fakeAHQ struct {
	*httptest.Server
	mu       sync.Mutex
	policies map[string]map[string]any
	controls map[string]map[string]any
	tasks    map[string]map[string]any
	refuse   map[string]int // "METHOD id" answered with a status
	writes   []string       // "METHOD path body"
	throttle int            // answer this many requests with 429
	status   int            // when set, answer every API request with it
	gate     chan struct{}
	entered  chan struct{}
	created  int
	replace  bool // PUT drops every field not sent
	// noPaging returns every record whatever page is asked for.
	noPaging bool
	pageSize int // when set, list at most this many records a page
	// intercept sees each API request first, without the lock held. A non-zero
	// status is the answer.
	intercept func(method, collection, id string, fields map[string]any) (int, string)
	hooks     []string // webhook bodies
}

func newFakeAHQ(t *testing.T) *fakeAHQ {
	t.Helper()
	f := &fakeAHQ{policies: map[string]map[string]any{}, controls: map[string]map[string]any{},
		tasks: map[string]map[string]any{}}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeAHQ) put(id string, fields map[string]any) {
	f.putIn(f.policies, id, fields)
}

func (f *fakeAHQ) putIn(records map[string]map[string]any, id string, fields map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	policy := records[id]
	if policy == nil {
		policy = map[string]any{"id": id, "version": 0, "created_at": "2025-01-01T00:00:00Z"}
		records[id] = policy
	}
	for k, v := range fields {
		policy[k] = v
	}
	version, _ := policy["version"].(int)
	policy["version"] = version + 1
	if _, given := fields["updated_at"]; !given {
		policy["updated_at"] = time.Now().UTC().Format(time.RFC3339Nano)
	}
}

func (f *fakeAHQ) get(id, field string) any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.policies[id][field]
}

// takeWrites returns the writes received since the last call.
func (f *fakeAHQ) takeWrites() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	writes := f.writes
	f.writes = nil
	return writes
}

func (f *fakeAHQ) webhooks() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.hooks...)
}

func (f *fakeAHQ) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	reply := func(data any) { _ = json.NewEncoder(w).Encode(map[string]any{"data": data}) }

	if r.URL.Path == "/hook" {
		f.mu.Lock()
		f.hooks = append(f.hooks, string(body))
		f.mu.Unlock()
		w.WriteHeader(http.StatusInternalServerError) // a broken receiver
		return
	}

	f.mu.Lock()
	gate, entered := f.gate, f.entered
	f.mu.Unlock()
	if gate != nil {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-gate
	}

	f.mu.Lock()
	throttled := f.throttle > 0
	if throttled {
		f.throttle--
	}
	status := f.status
	f.mu.Unlock()
	switch {
	case throttled:
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
		return
	case status != 0:
		w.WriteHeader(status)
		_, _ = io.WriteString(w, "refused "+r.Header.Get("Authorization"))
		return
	}

	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/") // api v1 collection [id]
	if len(parts) < 3 {
		reply([]any{})
		return
	}
	records := map[string]map[string]map[string]any{
		"policies": f.policies, "controls": f.controls, "evidence_tasks": f.tasks}[parts[2]]
	id := ""
	if len(parts) > 3 {
		id = parts[3]
	}
	var fields map[string]any
	_ = json.Unmarshal(body, &fields)
	f.mu.Lock()
	intercept := f.intercept
	if r.Method != http.MethodGet {
		f.writes = append(f.writes, r.Method+" "+r.URL.Path+" "+string(body))
	}
	f.mu.Unlock()
	if intercept != nil {
		if status, answer := intercept(r.Method, parts[2], id, fields); status != 0 {
			w.WriteHeader(status)
			_, _ = io.WriteString(w, answer)
			return
		}
	}
	if r.Method != http.MethodGet {
		f.mu.Lock()
		refused := f.refuse[r.Method+" "+id]
		if refused == 0 && r.Method == http.MethodPost {
			f.created++
			id = fmt.Sprintf("created-%d", f.created)
		}
		if refused == 0 && r.Method == http.MethodPut && f.replace {
			delete(records, id)
		}
		f.mu.Unlock()
		if refused != 0 {
			w.WriteHeader(refused)
			return
		}
		delete(fields, "id")
		delete(fields, "version")
		f.putIn(records, id, fields)
		reply(map[string]any{"id": id})
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if id != "" {
		if records[id] == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		reply(records[id])
		return
	}
	ids := make([]string, 0, len(records))
	for k := range records {
		ids = append(ids, k)
	}
	sort.Strings(ids)
	list := []any{}
	for _, k := range ids {
		list = append(list, records[k])
	}
	if f.pageSize > 0 {
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		from := min(max(page-1, 0)*f.pageSize, len(list))
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": list[from:min(from+f.pageSize, len(list))],
			"meta": map[string]int{"page": page, "per_page": f.pageSize, "total": len(list)},
		})
		return
	}
	if r.URL.Query().Get("page") > "1" && !f.noPaging {
		list = []any{}
	}
	reply(list)
}

// ahqWorkspace writes a config for the fake; extra is appended to it.
func ahqWorkspace(t *testing.T, f *fakeAHQ, providerSettings, extra string) string {
	t.Helper()
	dir := t.TempDir()
	body := "storage:\n  data_dir: \"" + filepath.Join(dir, "data") + "\"\n" +
		"providers:\n  providers:\n    - name: accountablehq\n      type: accountablehq\n      enabled: true\n" +
		"      settings:\n        base_url: \"" + f.URL + "\"\n        api_key: \"" + ahqKey + "\"\n" +
		providerSettings + extra
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "data"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".grctool.yaml"), []byte(body), 0o600))
	return dir
}

func ahqSync(t *testing.T, dir string, args ...string) (string, string, int) {
	t.Helper()
	return runGrctool(t, dir, append([]string{"sync", "provider", "accountablehq"}, args...)...)
}

func mustAHQSync(t *testing.T, dir string, args ...string) string {
	t.Helper()
	stdout, stderr, code := ahqSync(t, dir, args...)
	require.Equal(t, 0, code, "sync failed: %s %s", stdout, stderr)
	assert.NotContains(t, stdout, "error:", stderr)
	return stdout + stderr
}

// grc runs the binary and returns everything it printed: the sync commands
// write their reports, JSON included, through cobra's default writer (stderr).
func grc(t *testing.T, dir string, args ...string) (string, int) {
	t.Helper()
	stdout, stderr, code := runGrctool(t, dir, args...)
	return stdout + stderr, code
}

// jsonList decodes the indented JSON array inside command output.
func jsonList(t *testing.T, out string, into any) {
	t.Helper()
	start := strings.Index(out, "[\n")
	require.GreaterOrEqual(t, start, 0, out)
	require.NoError(t, json.NewDecoder(strings.NewReader(out[start:])).Decode(into), out)
}

// localPolicy finds the stored file of the policy imported from externalID.
func localPolicy(t *testing.T, dir, externalID string) (string, map[string]any) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "data", "docs", "policies", "json", "*.json"))
	require.NoError(t, err)
	for _, file := range files {
		data, err := os.ReadFile(file)
		require.NoError(t, err)
		var policy map[string]any
		require.NoError(t, json.Unmarshal(data, &policy))
		if ids, ok := policy["external_ids"].(map[string]any); ok && ids["accountablehq"] == externalID {
			return file, policy
		}
	}
	t.Fatalf("no local policy for %s in %v", externalID, files)
	return "", nil
}

// editLocal changes fields of a stored policy as a local edit would.
func editLocal(t *testing.T, dir, externalID string, fields map[string]any) {
	t.Helper()
	file, policy := localPolicy(t, dir, externalID)
	for k, v := range fields {
		policy[k] = v
	}
	policy["updated_at"] = time.Now().UTC().Format(time.RFC3339Nano)
	data, err := json.MarshalIndent(policy, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(file, data, 0o600))
}

func syncMeta(t *testing.T, dir, externalID, key string) any {
	t.Helper()
	_, policy := localPolicy(t, dir, externalID)
	meta, ok := policy["sync_metadata"].(map[string]any)
	require.True(t, ok)
	values, _ := meta[key].(map[string]any)
	return values["accountablehq"]
}

func TestAHQSync_ImportKeepsMetadataAndRemoteVersion(t *testing.T) {
	f := newFakeAHQ(t)
	f.put("pol-1", map[string]any{"title": "Access", "content": "a", "status": "active",
		"owner": "ciso@example.test", "approval_status": "approved",
		"approved_at": "2026-02-03T00:00:00Z", "updated_at": "2026-03-01T10:00:00Z"})
	dir := ahqWorkspace(t, f, "", "")

	mustAHQSync(t, dir)

	_, policy := localPolicy(t, dir, "pol-1")
	assert.Equal(t, "Access", policy["name"])
	assert.Equal(t, "ciso@example.test", policy["owner"])
	assert.Equal(t, "approved", policy["approval_status"])
	assert.EqualValues(t, 1, policy["version_num"])
	assert.Equal(t, "2026-02-03T00:00:00Z", policy["last_approved_date"])
	assert.Equal(t, "2026-03-01T10:00:00Z", policy["updated_at"])
	assert.Equal(t, "1", syncMeta(t, dir, "pol-1", "remote_version"))
	assert.Equal(t, "2026-03-01T10:00:00Z", syncMeta(t, dir, "pol-1", "remote_modified"))
}

func TestAHQSync_ExportSendsOnlyChangedFields(t *testing.T) {
	f := newFakeAHQ(t)
	f.put("pol-1", map[string]any{"title": "Access", "content": "old", "status": "active", "owner": "ciso"})
	dir := ahqWorkspace(t, f, "", "")
	mustAHQSync(t, dir)

	// Nothing changed: nothing is sent.
	out := mustAHQSync(t, dir, "--direction", "outbound")
	assert.Empty(t, f.takeWrites())
	assert.Contains(t, out, "Unchanged, nothing sent: 1")

	editLocal(t, dir, "pol-1", map[string]any{"content": "new text"})
	mustAHQSync(t, dir, "--direction", "outbound")
	assert.Equal(t, []string{`PATCH /api/v1/policies/pol-1 {"content":"new text"}`}, f.takeWrites())
	// The version and time AccountableHQ answered with are recorded.
	assert.Equal(t, "2", syncMeta(t, dir, "pol-1", "remote_version"))
	assert.Equal(t, f.get("pol-1", "updated_at"), syncMeta(t, dir, "pol-1", "remote_modified"))

	// The export is not read back as a remote change.
	out = mustAHQSync(t, dir)
	assert.Contains(t, out, "Pulled: 0  Pushed: 0  Conflicts: 0")

	// A remote change the run can see is compared, whatever --since says: with
	// both sides changed nothing is sent, and neither change is lost.
	f.put("pol-1", map[string]any{"title": "Access v2"})
	editLocal(t, dir, "pol-1", map[string]any{"status": "review"})
	out = mustAHQSync(t, dir, "--direction", "outbound", "--since", "2099-01-01T00:00:00Z")
	assert.Contains(t, out, "manual 1")
	assert.Empty(t, f.takeWrites())
	assert.Equal(t, "Access v2", f.get("pol-1", "title"))
	_, policy := localPolicy(t, dir, "pol-1")
	assert.Equal(t, "review", policy["status"])
	mustAHQSync(t, dir, "--conflict-policy", "remote_wins")
	_, policy = localPolicy(t, dir, "pol-1")
	assert.Equal(t, "Access v2", policy["name"])
}

func TestAHQSync_UnknownLastSyncedCopyIsRebuiltWithoutRewriting(t *testing.T) {
	f := newFakeAHQ(t)
	f.put("pol-1", map[string]any{"title": "Access", "content": "text", "status": "active"})
	dir := ahqWorkspace(t, f, "", "")
	mustAHQSync(t, dir)
	require.NoError(t, os.RemoveAll(filepath.Join(dir, "data", ".sync")))

	// The record holds what is here: nothing is written over it.
	mustAHQSync(t, dir, "--direction", "outbound")
	assert.Empty(t, f.takeWrites())

	// With the copy lost and a local edit, only the edited field goes.
	require.NoError(t, os.RemoveAll(filepath.Join(dir, "data", ".sync")))
	editLocal(t, dir, "pol-1", map[string]any{"content": "edited"})
	mustAHQSync(t, dir, "--direction", "outbound")
	assert.Equal(t, []string{`PATCH /api/v1/policies/pol-1 {"content":"edited"}`}, f.takeWrites())
}

func TestAHQSync_ManualConflictShowsBothVersionsUntilSettled(t *testing.T) {
	f := newFakeAHQ(t)
	f.put("pol-1", map[string]any{"title": "Access", "content": "intro\nshared line\nend", "status": "active"})
	dir := ahqWorkspace(t, f, "", "")
	mustAHQSync(t, dir)

	editLocal(t, dir, "pol-1", map[string]any{"content": "intro\nlocal line\nend"})
	f.put("pol-1", map[string]any{"content": "intro\nremote line\x1b[2J\nend"})

	out := mustAHQSync(t, dir)
	assert.Contains(t, out, "manual 1")
	assert.Contains(t, out, "Conflict: policy POL-")
	assert.Contains(t, out, "-local line")
	assert.Contains(t, out, "+remote line[2J")
	assert.NotContains(t, out, "\x1b", "remote control characters must not reach the terminal")
	assert.Empty(t, f.takeWrites())
	_, policy := localPolicy(t, dir, "pol-1")
	assert.Equal(t, "intro\nlocal line\nend", policy["content"])

	// It stays reported, though the remote record has not changed since.
	stdout, stderr, code := ahqSync(t, dir, "--json", "--direction", "outbound")
	require.Equal(t, 0, code, stderr)
	printed := stdout + stderr
	var reports []struct {
		Result struct {
			ManualConflicts []struct {
				ExternalID string `json:"external_id"`
				Fields     []struct {
					Field, Local, Remote string
					Diff                 []string
				} `json:"fields"`
			} `json:"manual_conflicts"`
		} `json:"result"`
	}
	jsonList(t, printed, &reports)
	require.Len(t, reports, 1)
	require.Len(t, reports[0].Result.ManualConflicts, 1)
	conflict := reports[0].Result.ManualConflicts[0]
	assert.Equal(t, "pol-1", conflict.ExternalID)
	require.Len(t, conflict.Fields, 1)
	assert.Equal(t, "content", conflict.Fields[0].Field)
	assert.Equal(t, "intro\nlocal line\nend", conflict.Fields[0].Local)
	assert.Contains(t, conflict.Fields[0].Remote, "remote line")
	assert.Contains(t, conflict.Fields[0].Diff, "-local line")
	assert.Empty(t, f.takeWrites(), "an outbound run must not overwrite a manual conflict")

	status, code := grc(t, dir, "sync", "status", "--conflicts")
	require.Equal(t, 0, code, status)
	assert.Contains(t, status, "accountablehq: both_modified")

	mustAHQSync(t, dir, "--conflict-policy", "local_wins")
	writes := f.takeWrites()
	require.Len(t, writes, 1)
	assert.Contains(t, writes[0], `PATCH /api/v1/policies/pol-1 {"content":"intro\nlocal line\nend"}`)
	status, _ = grc(t, dir, "sync", "status", "--conflicts")
	assert.Contains(t, status, "No entities with conflicts found.")
}

func TestAHQSync_ConflictPolicyPerDocumentThenProviderThenGlobal(t *testing.T) {
	f := newFakeAHQ(t)
	f.put("pol-1", map[string]any{"title": "One", "content": "base"})
	f.put("pol-2", map[string]any{"title": "Two", "content": "base"})
	dir := ahqWorkspace(t, f, "", "")
	mustAHQSync(t, dir)
	_, one := localPolicy(t, dir, "pol-1")
	ref, ok := one["reference_id"].(string)
	require.True(t, ok)

	config := func(providerSettings, extra string) {
		data, err := os.ReadFile(filepath.Join(ahqWorkspace(t, f, providerSettings, extra), ".grctool.yaml"))
		require.NoError(t, err)
		text := string(data)
		start := strings.Index(text, "data_dir: \"") + len("data_dir: \"")
		end := start + strings.Index(text[start:], "\"")
		text = text[:start] + filepath.Join(dir, "data") + text[end:]
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".grctool.yaml"), []byte(text), 0o600))
	}
	diverge := func() {
		for _, id := range []string{"pol-1", "pol-2"} {
			editLocal(t, dir, id, map[string]any{"content": "local " + time.Now().String()})
			f.put(id, map[string]any{"content": "remote " + time.Now().String()})
		}
		f.takeWrites()
	}
	side := func(id string) string {
		_, policy := localPolicy(t, dir, id)
		local, remote := policy["content"].(string), f.get(id, "content").(string)
		if local != remote {
			return "unresolved"
		}
		return strings.Fields(local)[0]
	}

	// Global only.
	config("", "sync:\n  conflict_policy: remote_wins\n")
	diverge()
	mustAHQSync(t, dir)
	assert.Equal(t, "remote", side("pol-1"))
	assert.Equal(t, "remote", side("pol-2"))

	// The provider beats global; a document beats the provider.
	config("        conflict_policy: local_wins\n",
		"sync:\n  conflict_policy: manual\n  policy_conflict_policies:\n    "+ref+": remote_wins\n")
	diverge()
	mustAHQSync(t, dir)
	assert.Equal(t, "remote", side("pol-1"))
	assert.Equal(t, "local", side("pol-2"))

	config("", "sync:\n  policy_conflict_policies:\n    "+ref+": nonsense\n")
	stdout, stderr, code := ahqSync(t, dir)
	assert.NotEqual(t, 0, code)
	assert.Contains(t, stdout+stderr, "invalid conflict policy")
}

func TestAHQSync_AuditTrailNamesFieldsDecisionAndOperator(t *testing.T) {
	t.Setenv("GRCTOOL_ACTOR", "auditor-test-operator")
	f := newFakeAHQ(t)
	f.put("pol-1", map[string]any{"title": "Access", "content": "first body", "status": "draft"})
	dir := ahqWorkspace(t, f, "", "")
	mustAHQSync(t, dir)

	secret := "db password: hunter2-zzz"
	editLocal(t, dir, "pol-1", map[string]any{"content": secret, "status": "active"})
	mustAHQSync(t, dir, "--direction", "outbound", "--since", "2099-01-01T00:00:00Z")

	editLocal(t, dir, "pol-1", map[string]any{"content": "local body"})
	f.put("pol-1", map[string]any{"content": "remote body"})
	mustAHQSync(t, dir, "--conflict-policy", "remote_wins")

	stdout, stderr, code := runGrctool(t, dir, "sync", "audit-log", "--json", "--limit", "0")
	require.Equal(t, 0, code, stderr)
	var entries []struct {
		Operation, Direction, Operator, Resolution string
		EntityID                                   string `json:"entity_id"`
		Timestamp                                  time.Time
		Changes                                    []struct{ Field, Before, After string }
	}
	jsonList(t, stdout, &entries)

	found := map[string]bool{}
	for _, e := range entries {
		assert.Equal(t, "auditor-test-operator", e.Operator)
		assert.False(t, e.Timestamp.IsZero())
		switch e.Operation {
		case "pull":
			assert.Equal(t, "inbound", e.Direction)
		case "push":
			assert.Equal(t, "outbound", e.Direction)
		}
		for _, c := range e.Changes {
			if c.Field == "content" {
				assert.Empty(t, c.Before+c.After, "content is named, not copied")
				found[e.Operation+" content"] = true
			}
			if c.Field == "status" && e.Operation == "push" {
				found["push status "+c.Before+">"+c.After] = true
			}
		}
		if e.Operation == "conflict_resolved" {
			found[e.Resolution] = true
		}
	}
	for _, want := range []string{"pull content", "push content", "push status draft>active",
		"conflict_resolved content", "remote_wins:remote_wins"} {
		assert.True(t, found[want], "missing %q in %v", want, found)
	}

	files, err := filepath.Glob(filepath.Join(dir, "data", ".audit", "sync", "*.yaml"))
	require.NoError(t, err)
	assert.Len(t, files, 3, "each run keeps its own record, even within one second")
	for _, file := range files {
		data, err := os.ReadFile(file)
		require.NoError(t, err)
		for _, leaked := range []string{"hunter2", ahqKey, "first body", "remote body"} {
			assert.NotContains(t, string(data), leaked)
		}
	}

	text, _, _ := runGrctool(t, dir, "sync", "audit-log", "--operation", "push")
	assert.Contains(t, text, "fields: content,status")
}

func TestAHQSync_WaitsOutRateLimit(t *testing.T) {
	f := newFakeAHQ(t)
	f.put("pol-1", map[string]any{"title": "Access"})
	f.throttle = 2
	dir := ahqWorkspace(t, f, "", "")

	start := time.Now()
	out := mustAHQSync(t, dir)
	assert.Contains(t, out, "Pulled: 1")
	assert.GreaterOrEqual(t, time.Since(start), 2*time.Second, "Retry-After: 1 was answered twice")
}

func TestAHQSync_FailureAlertsLogAndWebhook(t *testing.T) {
	f := newFakeAHQ(t)
	f.put("pol-1", map[string]any{"title": "Confidential title", "content": "confidential body"})
	f.status = http.StatusUnauthorized

	// The webhook is off unless configured.
	dir := ahqWorkspace(t, f, "", "")
	_, stderr, code := ahqSync(t, dir)
	assert.NotEqual(t, 0, code)
	assert.Contains(t, stderr, "ALERT: provider sync failed")
	assert.Empty(t, f.webhooks())

	dir = ahqWorkspace(t, f, "", "sync:\n  alerts:\n    webhook_url: \""+f.URL+"/hook\"\n    webhook_timeout: 2s\n")
	stdout, stderr, code := ahqSync(t, dir)
	assert.NotEqual(t, 0, code)
	assert.Contains(t, stdout+stderr, "401")
	require.Len(t, f.webhooks(), 1)
	assert.JSONEq(t, `{"event":"sync_failed","provider":"accountablehq","error_class":"auth",
		"counts":{"pulled":0,"pushed":0,"conflicts":0,"manual":0,"errors":1}}`, f.webhooks()[0])
	assert.Contains(t, stderr, "webhook was not delivered")

	// A successful sync alerts nobody, whatever state the receiver is in.
	f.mu.Lock()
	f.status = 0
	f.mu.Unlock()
	mustAHQSync(t, dir)
	assert.Len(t, f.webhooks(), 1)
}

func TestAHQSync_SecondSyncOfAProviderExitsAtOnce(t *testing.T) {
	f := newFakeAHQ(t)
	f.put("pol-1", map[string]any{"title": "Access"})
	f.gate, f.entered = make(chan struct{}), make(chan struct{}, 1)
	dir := ahqWorkspace(t, f, "", "")
	release := sync.OnceFunc(func() { close(f.gate) })
	defer release()

	first := make(chan int, 1)
	go func() {
		_, _, code := ahqSync(t, dir)
		first <- code
	}()
	select {
	case <-f.entered:
	case <-time.After(30 * time.Second):
		t.Fatal("first sync never reached the provider")
	}

	stdout, stderr, code := ahqSync(t, dir)
	assert.NotEqual(t, 0, code)
	assert.Contains(t, stdout+stderr, "already running")
	// The data lock is not held by the running sync.
	_, stderr, code = runGrctool(t, dir, "request", "add", "--period", "2026-Q4", "--statement", "s")
	assert.NotContains(t, stderr, "timed out waiting for lock", "exit %d", code)

	release()
	assert.Equal(t, 0, <-first)
	mustAHQSync(t, dir)
}

func TestAHQSync_StatusShowsNextScheduledSync(t *testing.T) {
	f := newFakeAHQ(t)
	f.put("pol-1", map[string]any{"title": "Access"})
	dir := ahqWorkspace(t, f, "", "")
	out, code := grc(t, dir, "sync", "status")
	require.Equal(t, 0, code, out)
	assert.Contains(t, out, "Next scheduled sync: none configured")

	dir = ahqWorkspace(t, f, "",
		"schedules:\n  schedules:\n    - {name: ahq-daily, cron: \"0 2 * * *\", enabled: true, provider: accountablehq}\n")
	out, _ = grc(t, dir, "sync", "status")
	assert.Contains(t, out, "ahq-daily (accountablehq): due now")

	out, code = grc(t, dir, "schedule", "run", "ahq-daily")
	require.Equal(t, 0, code, out)

	stdout, _ := grc(t, dir, "sync", "status")
	assert.Contains(t, stdout, "sync=accountablehq:"+time.Now().Format("2006-01-02"), "last sync time")
	line := stdout[strings.Index(stdout, "ahq-daily (accountablehq): ")+len("ahq-daily (accountablehq): "):]
	next, err := time.Parse(time.RFC3339, strings.TrimSpace(strings.SplitN(line, "\n", 2)[0]))
	require.NoError(t, err, stdout)
	assert.True(t, next.After(time.Now()))
	assert.Equal(t, 2, next.Hour())

}

func TestAHQSync_ScheduleRunSyncsTheProvider(t *testing.T) {
	f := newFakeAHQ(t)
	f.put("pol-1", map[string]any{"title": "Access", "content": "text"})
	extra := "schedules:\n  schedules:\n    - {name: ahq-daily, cron: \"0 2 * * *\", enabled: true, provider: accountablehq}\n" +
		"sync:\n  alerts:\n    webhook_url: \"" + f.URL + "/hook\"\n"
	dir := ahqWorkspace(t, f, "", extra)
	policies := filepath.Join(dir, "data", "docs", "policies", "json", "*.json")

	out, code := grc(t, dir, "schedule", "run", "--dry-run")
	require.Equal(t, 0, code, out)
	assert.Contains(t, out, "Would sync accountablehq for changes since the beginning")
	files, err := filepath.Glob(policies)
	require.NoError(t, err)
	assert.Empty(t, files)

	// A failed sync fails the schedule, with the same alert.
	f.mu.Lock()
	f.status = http.StatusUnauthorized
	f.mu.Unlock()
	out, code = grc(t, dir, "schedule", "run")
	assert.NotEqual(t, 0, code, out)
	assert.Contains(t, out, "ALERT: provider sync failed")
	require.Len(t, f.webhooks(), 1)
	assert.Contains(t, f.webhooks()[0], `"error_class":"auth"`)

	// The next run looks at everything again, not only since the failure.
	f.mu.Lock()
	f.status = 0
	f.mu.Unlock()
	out, code = grc(t, dir, "schedule", "run", "ahq-daily", "--force")
	require.Equal(t, 0, code, out)
	assert.Contains(t, out, "Provider sync (since beginning)")
	assert.Contains(t, out, "pulled 1")
	_, policy := localPolicy(t, dir, "pol-1")
	assert.Equal(t, "Access", policy["name"])
	assert.FileExists(t, filepath.Join(dir, "data", ".sync", "state", "accountablehq.json"))
	assert.Len(t, f.webhooks(), 1)

	out, _ = grc(t, dir, "sync", "audit-log", "--json")
	assert.Contains(t, out, "schedule:ahq-daily")
}

func TestAHQSync_ProviderSyncRaisesPostSyncOnce(t *testing.T) {
	f := newFakeAHQ(t)
	f.put("pol-1", map[string]any{"title": "Access"})
	// The listener itself syncs the provider: that sync must not raise the event.
	dir := ahqWorkspace(t, f, "",
		"schedules:\n  schedules:\n    - {name: after-sync, trigger: event, event: post_sync, enabled: true, provider: accountablehq}\n")
	ran := func(out string) int { return strings.Count(out, "Executing schedule: after-sync") }

	out := mustAHQSync(t, dir, "--dry-run")
	assert.Equal(t, 0, ran(out), out)

	out = mustAHQSync(t, dir)
	assert.Equal(t, 1, ran(out), out)

	out, code := grc(t, dir, "schedule", "run", "after-sync")
	require.Equal(t, 0, code, out)
	assert.Equal(t, 1, ran(out), out)

	f.mu.Lock()
	f.status = http.StatusUnauthorized
	f.mu.Unlock()
	out, code = grc(t, dir, "sync", "provider", "accountablehq")
	assert.NotEqual(t, 0, code)
	assert.Equal(t, 0, ran(out), out)
}

// upgradeWorkspace is a data directory written by the 7f36e12 release after it
// pulled pol-1, ctl-1 and et-1 (test/functional/testdata), and a fake that
// still holds those records, now reporting the fields that release ignored.
func upgradeWorkspace(t *testing.T) (*fakeAHQ, string) {
	t.Helper()
	f := newFakeAHQ(t)
	const modified = "2026-03-01T10:00:00Z"
	f.policies["pol-1"] = map[string]any{"id": "pol-1", "title": "Access", "content": "intro\nshared line\nend",
		"status": "active", "category": "security", "owner": "ciso", "version": 3,
		"created_at": "2025-01-01T00:00:00Z", "updated_at": modified}
	f.controls["ctl-1"] = map[string]any{"id": "ctl-1", "name": "MFA", "description": "MFA is required",
		"status": "implemented", "category": "access", "framework": "SOC2", "updated_at": modified}
	f.tasks["et-1"] = map[string]any{"id": "et-1", "title": "User list", "description": "Export users",
		"status": "pending", "category": "Process", "created_at": "2025-01-01T00:00:00Z", "updated_at": modified}
	dir := ahqWorkspace(t, f, "", "")
	require.NoError(t, os.CopyFS(filepath.Join(dir, "data"), os.DirFS(filepath.Join("testdata", "ahq_upgrade_7f36e12"))))
	return f, dir
}

func (f *fakeAHQ) change(records map[string]map[string]any, id, field, value string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	records[id][field] = value
	records[id]["updated_at"] = time.Now().UTC().Format(time.RFC3339Nano)
}

// entity reads the one stored file of a kind.
func entity(t *testing.T, dir, kind string) (string, map[string]any) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "data", "docs", kind, "json", "*.json"))
	require.NoError(t, err)
	require.Len(t, files, 1)
	data, err := os.ReadFile(files[0])
	require.NoError(t, err)
	var record map[string]any
	require.NoError(t, json.Unmarshal(data, &record))
	return files[0], record
}

// handEdit changes one value of a stored file and nothing else.
func handEdit(t *testing.T, dir, kind, field, value string) {
	t.Helper()
	file, record := entity(t, dir, kind)
	record[field] = value
	data, err := json.MarshalIndent(record, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(file, data, 0o600))
}

func TestAHQUpgrade_LocalEditIsNotOverwritten(t *testing.T) {
	f, dir := upgradeWorkspace(t)
	editLocal(t, dir, "pol-1", map[string]any{"content": "intro\nlocal line\nend"})
	f.change(f.policies, "pol-1", "content", "intro\nremote line\nend")
	// Controls carry no edit time, and a hand edit need not move one.
	handEdit(t, dir, "controls", "description", "MFA is required for admins")
	f.change(f.controls, "ctl-1", "description", "MFA everywhere")
	handEdit(t, dir, "evidence_tasks", "description", "Export admins")
	f.change(f.tasks, "et-1", "description", "Export everyone")

	out := mustAHQSync(t, dir)

	assert.Contains(t, out, "Conflicts: 3 (resolved 0, manual 3)")
	assert.Contains(t, out, "-local line")
	assert.Contains(t, out, "+remote line")
	_, policy := entity(t, dir, "policies")
	assert.Equal(t, "intro\nlocal line\nend", policy["content"])
	_, control := entity(t, dir, "controls")
	assert.Equal(t, "MFA is required for admins", control["description"])
	_, task := entity(t, dir, "evidence_tasks")
	assert.Equal(t, "Export admins", task["description"])
	assert.Empty(t, f.takeWrites())

	// Still a conflict on the next run, and the normal policy settles it.
	assert.Contains(t, mustAHQSync(t, dir), "manual 3")
	mustAHQSync(t, dir, "--conflict-policy", "local_wins")
	writes := strings.Join(f.takeWrites(), "\n")
	assert.Contains(t, writes, `PATCH /api/v1/policies/pol-1 {"content":"intro\nlocal line\nend"}`)
	assert.NotContains(t, writes, "owner", "an owner the old release never stored is not an edit")
	assert.Contains(t, mustAHQSync(t, dir), "Conflicts: 0")
}

func TestAHQUpgrade_WithoutLocalEditsHasNoConflicts(t *testing.T) {
	for name, tc := range map[string]struct {
		change bool
		args   []string
	}{
		"remote unchanged": {},
		// Every record listed again, now with fields the old release ignored.
		"remote unchanged, all listed": {args: []string{"--since", "2000-01-01T00:00:00Z"}},
		"remote changed":               {change: true},
	} {
		t.Run(name, func(t *testing.T) {
			f, dir := upgradeWorkspace(t)
			if tc.change {
				f.change(f.policies, "pol-1", "content", "new remote text")
				f.change(f.controls, "ctl-1", "description", "MFA everywhere")
				f.change(f.tasks, "et-1", "description", "Export everyone")
			}

			out := mustAHQSync(t, dir, tc.args...)

			assert.Contains(t, out, "Conflicts: 0")
			assert.Empty(t, f.takeWrites())
			_, policy := entity(t, dir, "policies")
			_, control := entity(t, dir, "controls")
			if tc.change {
				assert.Equal(t, "new remote text", policy["content"])
				assert.Equal(t, "MFA everywhere", control["description"])
				assert.Equal(t, "ciso", policy["owner"])
			} else {
				assert.Equal(t, "intro\nshared line\nend", policy["content"])
			}
		})
	}
}

func TestAHQUpgrade_LocalOnlyEditIsKeptWithoutConflictAndExportedAlone(t *testing.T) {
	f, dir := upgradeWorkspace(t)
	editLocal(t, dir, "pol-1", map[string]any{"content": "local only"})

	out := mustAHQSync(t, dir, "--conflict-policy", "remote_wins", "--since", "2000-01-01T00:00:00Z")
	assert.Contains(t, out, "Conflicts: 0")
	_, policy := entity(t, dir, "policies")
	assert.Equal(t, "local only", policy["content"], "the remote record did not change")

	mustAHQSync(t, dir, "--direction", "outbound")
	var policyWrites []string
	for _, write := range f.takeWrites() {
		if strings.Contains(write, "/policies/") {
			policyWrites = append(policyWrites, write)
		}
	}
	assert.Equal(t, []string{`PATCH /api/v1/policies/pol-1 {"content":"local only"}`}, policyWrites)
}

// A record the old release only exported has no stored hash. An edit time is no
// proof that the local copy is unedited, since a hand edit need not move it.
func TestAHQUpgrade_WithoutStoredHashADifferenceIsAConflict(t *testing.T) {
	for name, edited := range map[string]bool{"not edited": false, "edited": true} {
		t.Run(name, func(t *testing.T) {
			f, dir := upgradeWorkspace(t)
			file, policy := entity(t, dir, "policies")
			delete(policy["sync_metadata"].(map[string]any), "content_hash")
			data, err := json.Marshal(policy)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(file, data, 0o600))
			want := "intro\nshared line\nend"
			if edited {
				handEdit(t, dir, "policies", "content", "local text")
				want = "local text"
			}
			f.change(f.policies, "pol-1", "content", "remote text")

			out := mustAHQSync(t, dir)

			_, policy = entity(t, dir, "policies")
			assert.Contains(t, out, "manual 1")
			assert.Equal(t, want, policy["content"])
			assert.Empty(t, f.takeWrites())
		})
	}
}

func TestAHQSync_FailedEntityExitsNonzeroAfterTheFullReport(t *testing.T) {
	f := newFakeAHQ(t)
	f.put("pol-1", map[string]any{"title": "One", "content": "a"})
	f.put("pol-2", map[string]any{"title": "Two", "content": "a"})
	dir := ahqWorkspace(t, f, "", "")
	mustAHQSync(t, dir)
	editLocal(t, dir, "pol-1", map[string]any{"content": "b"})
	editLocal(t, dir, "pol-2", map[string]any{"content": "b"})
	f.refuse = map[string]int{"PATCH pol-1": http.StatusUnprocessableEntity}

	out, code := grc(t, dir, "sync", "provider", "accountablehq", "--direction", "outbound")
	assert.NotEqual(t, 0, code, out)
	assert.Contains(t, out, "Pushed: 1", "the other policy is still exported")
	assert.Contains(t, out, "error: publish policy")

	out, code = grc(t, dir, "sync", "provider", "accountablehq", "--direction", "outbound", "--json")
	assert.NotEqual(t, 0, code, out)
	var reports []struct {
		Result struct{ Errors []string } `json:"result"`
	}
	jsonList(t, out, &reports)
	require.Len(t, reports, 1)
	assert.Len(t, reports[0].Result.Errors, 1)

	// A manual conflict alone is not a failure.
	f.refuse = nil
	f.put("pol-1", map[string]any{"content": "remote"})
	out, code = grc(t, dir, "sync", "provider", "accountablehq")
	assert.Equal(t, 0, code, out)
	assert.Contains(t, out, "manual 1")
}

func TestAHQSync_ServerWithoutPatch(t *testing.T) {
	for _, status := range []int{http.StatusMethodNotAllowed, http.StatusNotImplemented} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			f := newFakeAHQ(t)
			f.put("pol-1", map[string]any{"title": "Access", "content": "a", "status": "draft"})
			dir := ahqWorkspace(t, f, "", "")
			mustAHQSync(t, dir)
			f.refuse = map[string]int{"PATCH pol-1": status}

			// Remote unchanged: the full record goes by PUT, and says so.
			editLocal(t, dir, "pol-1", map[string]any{"content": "b"})
			out := mustAHQSync(t, dir, "--direction", "outbound")
			assert.Contains(t, out, "partial update refused: full record sent")
			writes := f.takeWrites()
			require.Len(t, writes, 2)
			assert.True(t, strings.HasPrefix(writes[1], "PUT /api/v1/policies/pol-1 "), writes[1])
			assert.Contains(t, writes[1], `"content":"b"`)
			assert.Contains(t, writes[1], `"title":"Access"`)

			// Remote changed in a field that is not being sent, after it was
			// compared: a conflict, not an overwrite.
			editLocal(t, dir, "pol-1", map[string]any{"status": "active"})
			f.intercept = func(method, _, _ string, _ map[string]any) (int, string) {
				if method == http.MethodPatch {
					f.put("pol-1", map[string]any{"title": "Access v2"})
				}
				return 0, ""
			}
			out = mustAHQSync(t, dir, "--direction", "outbound")
			f.intercept = nil
			assert.Contains(t, out, "manual 1")
			assert.Contains(t, out, "remote record changed after it was compared")
			assert.Equal(t, "Access v2", f.get("pol-1", "title"))
			assert.Equal(t, "draft", f.get("pol-1", "status"))
			for _, write := range f.takeWrites() {
				assert.True(t, strings.HasPrefix(write, "PATCH "), write)
			}

			// An explicit decision for the local copy is carried out.
			mustAHQSync(t, dir, "--conflict-policy", "local_wins")
			assert.Equal(t, "active", f.get("pol-1", "status"))
		})
	}
}
