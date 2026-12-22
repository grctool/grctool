// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package gdrive

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/filelock"
	"github.com/grctool/grctool/internal/httpretry"
	"github.com/grctool/grctool/internal/testhelpers"
	"github.com/grctool/grctool/internal/utils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/drive/v3"
	"google.golang.org/api/option"
	"google.golang.org/api/sheets/v4"
)

func TestBatchCreates100ControlsOnStoredTab(t *testing.T) {
	var reads, writes, valuesWrites int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if req.Method == http.MethodGet {
			reads++
		} else {
			writes++
		}
		switch {
		case req.Method == http.MethodGet && req.URL.Path == "/v4/spreadsheets/stored":
			fmt.Fprint(w, `{"spreadsheetId":"stored","properties":{"title":"Renamed matrix"},"sheets":[{"properties":{"sheetId":99,"title":"Other tab"}},{"properties":{"sheetId":42,"title":"Managed tab"}}]}`)
		case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/values/"):
			assert.Contains(t, req.URL.Path, "\u0027Managed tab\u0027!")
			assert.Equal(t, "UNFORMATTED_VALUE", req.URL.Query().Get("valueRenderOption"))
			fmt.Fprint(w, "{}")
		case req.URL.Path == "/v4/spreadsheets/stored:batchUpdate":
			var batch sheets.BatchUpdateSpreadsheetRequest
			if assert.NoError(t, json.NewDecoder(req.Body).Decode(&batch)) && assert.Len(t, batch.Requests, 3) {
				assert.EqualValues(t, 42, batch.Requests[0].AddConditionalFormatRule.Rule.Ranges[0].SheetId)
			}
			fmt.Fprint(w, `{"spreadsheetId":"stored"}`)
		case req.URL.Path == "/v4/spreadsheets/stored/values:batchUpdate":
			valuesWrites++
			var batch sheets.BatchUpdateValuesRequest
			if assert.NoError(t, json.NewDecoder(req.Body).Decode(&batch)) {
				refs := make(map[string]string)
				for _, value := range batch.Data {
					assert.True(t, strings.HasPrefix(value.Range, "\u0027Managed tab\u0027!"))
					if len(value.Values[0]) == 1 && strings.HasPrefix(value.Range, "\u0027Managed tab\u0027!A") {
						refs[value.Range] = fmt.Sprint(value.Values[0][0])
					}
				}
				assert.Len(t, refs, 100)
				assert.Equal(t, "C100", refs["\u0027Managed tab\u0027!A101"])
			}
			fmt.Fprint(w, `{"spreadsheetId":"stored"}`)
		default:
			t.Errorf("unexpected request %s %s", req.Method, req.URL)
			http.NotFound(w, req)
		}
	}))
	defer server.Close()
	service, err := sheets.NewService(t.Context(), option.WithHTTPClient(server.Client()), option.WithEndpoint(server.URL+"/"))
	require.NoError(t, err)
	provider := NewGDriveSyncProvider(&APIClient{sheets: service}, "root", testhelpers.NewStubLogger())
	scope, err := ScopeFromSettings(map[string]string{"scope_controls_enabled": "true", "scope_controls_sheet_id": "stored", "scope_controls_tab_id": "42"})
	require.NoError(t, err)
	require.NoError(t, provider.SetScope(scope))
	var entities []any
	for i := 1; i <= 100; i++ {
		entities = append(entities, &domain.Control{ReferenceID: fmt.Sprintf("C%d", i), Name: "Test"})
	}
	for i, err := range provider.CreateSyncRecords(t.Context(), entities) {
		require.NoError(t, err)
		assert.Equal(t, fmt.Sprintf("stored#C%d", i+1), provider.SyncExternalID(entities[i]))
	}
	assert.Equal(t, 3, reads)
	assert.Equal(t, 2, writes)
	assert.Equal(t, 1, valuesWrites)
}

func TestMergeExportedPolicyPreservesOriginalBlocks(t *testing.T) {
	provider := NewGDriveSyncProvider(newStubDriveClient(), "root", testhelpers.NewStubLogger())
	provider.ConfigureDocuments(map[string]string{"team": "Security"}, nil)
	local := &domain.Policy{Name: "Policy [team]", Content: "\n# Policy\n\n- [team]\n- Users\n\n\nReview yearly.\n\nEscape \\_.\n\n"}
	previous := map[string]string{"title": "Policy Security", "content": "# Policy\n\n* Security\n* Users\n\nReview yearly.\n\nEscape &#95;."}
	remote := &domain.Policy{Name: previous["title"], Content: strings.Replace(previous["content"], "yearly", "quarterly", 1)}
	merged, lost, err := provider.MergeExportedPolicy(local, remote, previous)
	require.NoError(t, err)
	assert.Empty(t, lost)
	assert.Equal(t, local.Name, merged.Name)
	assert.Equal(t, strings.Replace(local.Content, "yearly", "quarterly", 1), merged.Content)

	remote.Content = strings.Replace(remote.Content, "Security", "Auditors", 1)
	_, lost, err = provider.MergeExportedPolicy(local, remote, previous)
	require.NoError(t, err)
	assert.Equal(t, []string{"team"}, lost)
}

func TestMergeExportedPolicyRejectsAmbiguousBlocks(t *testing.T) {
	provider := NewGDriveSyncProvider(newStubDriveClient(), "root", testhelpers.NewStubLogger())
	local := &domain.Policy{Content: "Repeat\n\nRepeat"}
	remote := &domain.Policy{Content: "Repeat"}
	_, _, err := provider.MergeExportedPolicy(local, remote, map[string]string{"content": local.Content})
	require.ErrorContains(t, err, "ambiguous block matches")
}

func TestPolicyWriteReceiptPrefersCurrentHeadOverRevisionListing(t *testing.T) {
	receipt := policyWrite{head: "ours", version: 42}
	assert.False(t, receipt.matches(DriveFile{HeadRevision: "other", Version: 43}, Revision{ID: "ours"}, "remote edit"))
	assert.True(t, receipt.matches(DriveFile{HeadRevision: "ours", Version: 43}, Revision{ID: "older"}, "our write"))
	assert.False(t, receipt.matches(DriveFile{Version: 43}, Revision{ID: "other"}, "remote edit"))
	assert.True(t, receipt.matches(DriveFile{Version: 42}, Revision{}, "our write"))
}

func TestControlMatrixFrameworkColumnsRoundTrip(t *testing.T) {
	b := ControlMatrixBuilder{}
	matrix := b.BuildControlMatrix([]domain.Control{
		{ReferenceID: "C1", FrameworkCodes: []domain.FrameworkCode{
			{Framework: "SOC2", Code: "CC6.1"}, {Framework: "ISO27001", Code: "A.5.15"},
			{Framework: "SOC2", Code: "CC6.2"}, {Code: "legacy"},
		}},
		{ReferenceID: "C2", FrameworkCodes: []domain.FrameworkCode{{Framework: "SOC2", Code: "CC6.3"}}},
	})
	first := len(controlMatrixHeaders) + len(controlDetailHeaders)
	assert.Equal(t, []string{"Framework: ISO27001", "Framework: SOC2"}, matrix.Headers[first:])
	assert.Equal(t, []string{"A.5.15", "CC6.1, CC6.2"}, matrix.Rows[0][first:])
	assert.Equal(t, []string{"", "CC6.3"}, matrix.Rows[1][first:])

	controls, err := b.ParseControlMatrix(matrix)
	require.NoError(t, err)
	assert.Equal(t, []domain.FrameworkCode{
		{Code: "legacy"}, {Framework: "ISO27001", Code: "A.5.15"},
		{Framework: "SOC2", Code: "CC6.1"}, {Framework: "SOC2", Code: "CC6.2"},
	}, controls[0].FrameworkCodes)
}

func TestControlMatrixStatusRulesAreAddedOnce(t *testing.T) {
	builder := ControlMatrixBuilder{}
	matrix := builder.BuildControlMatrix([]domain.Control{{ReferenceID: "C1", Status: "implemented"}})
	values := [][]interface{}{toInterfaceRow(matrix.Headers), toInterfaceRow(matrix.Rows[0])}
	var mu sync.Mutex
	custom := &sheets.ConditionalFormatRule{BooleanRule: &sheets.BooleanRule{
		Condition: &sheets.BooleanCondition{Type: "TEXT_EQ", Values: []*sheets.ConditionValue{{UserEnteredValue: "custom"}}},
	}}
	rules := []*sheets.ConditionalFormatRule{custom}
	var writes int

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/values/"):
			_ = json.NewEncoder(w).Encode(&sheets.ValueRange{Values: values})
		case r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(&sheets.Spreadsheet{SpreadsheetId: "matrix", Sheets: []*sheets.Sheet{
				{Properties: &sheets.SheetProperties{SheetId: 42}, ConditionalFormats: rules},
			}})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, ":batchUpdate"):
			writes++
			var batch sheets.BatchUpdateSpreadsheetRequest
			if assert.NoError(t, json.NewDecoder(r.Body).Decode(&batch)) {
				for _, request := range batch.Requests {
					rules = append(rules, request.AddConditionalFormatRule.Rule)
				}
			}
			_, _ = fmt.Fprint(w, `{"spreadsheetId":"matrix"}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	service, err := sheets.NewService(t.Context(), option.WithHTTPClient(server.Client()), option.WithEndpoint(server.URL+"/"))
	require.NoError(t, err)
	client := &APIClient{sheets: service}
	require.NoError(t, client.UpdateSheetData(t.Context(), "matrix", matrix))
	require.NoError(t, client.UpdateSheetData(t.Context(), "matrix", matrix))

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, rules, 4)
	assert.Equal(t, custom, rules[0])
	assert.Equal(t, 1, writes)
	for i, status := range []string{"implemented", "partially_implemented", "not_implemented"} {
		rule := rules[i+1]
		assert.Contains(t, rule.BooleanRule.Condition.Values[0].UserEnteredValue, `="`+status+`"`)
		assert.Equal(t, &sheets.GridRange{SheetId: 42, StartRowIndex: 1, StartColumnIndex: 2, EndColumnIndex: 3}, rule.Ranges[0])
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGoogleQuotaSurvivesRestartAndLimitsRollingSheetsMinute(t *testing.T) {
	path := filepath.Join(t.TempDir(), "quota.json")
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	state := quotaState{UTCDate: now.Format(time.DateOnly), Drive: driveDailyLimit - 1}
	for range sheetsMinuteLimit - 1 {
		state.SheetReads = append(state.SheetReads, now)
	}
	require.NoError(t, filelock.With(path+".lock", filelock.DefaultTimeout, func() error {
		return writeJSON(path, state)
	}))

	var sent int
	newTransport := func() quotaTransport {
		return quotaTransport{path: path, now: func() time.Time { return now },
			base: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				sent++
				return &http.Response{StatusCode: 200}, nil
			})}
	}
	request := func(q quotaTransport, endpoint string) error {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, endpoint, nil)
		require.NoError(t, err)
		retry := &httpretry.Transport{Base: q, Policy: httpretry.Policy{
			Sleep: func(context.Context, time.Duration) error {
				t.Fatal("a local quota refusal must not retry")
				return nil
			},
		}}
		_, err = (safeHTTP{base: retry}).RoundTrip(req)
		return err
	}
	driveURL := "http://127.0.0.1/drive/v3/about"
	sheetsURL := "http://127.0.0.1/v4/spreadsheets/matrix"
	first := newTransport()
	require.NoError(t, request(first, driveURL))
	require.NoError(t, request(first, sheetsURL))

	restarted := newTransport()
	require.ErrorContains(t, request(restarted, driveURL), "12000 requests per UTC day")
	now = now.Add(59 * time.Second)
	require.ErrorContains(t, request(restarted, sheetsURL), "60 requests per minute")
	now = now.Add(time.Second)
	require.NoError(t, request(restarted, sheetsURL))
	require.Error(t, request(restarted, driveURL))
	now = now.Add(24 * time.Hour)
	require.NoError(t, request(restarted, driveURL))
	assert.Equal(t, 4, sent)
}

// oversizedAnswerBytes sits just past the 64 MiB cap the client enforces.
const oversizedAnswerBytes = int64(65 << 20)

func serveOversizedAnswer(w http.ResponseWriter) {
	chunk := make([]byte, 64<<10)
	for written := int64(0); written < oversizedAnswerBytes; {
		n := min(int(oversizedAnswerBytes-written), len(chunk))
		if _, writeErr := w.Write(chunk[:n]); writeErr != nil {
			return
		}
		written += int64(n)
	}
}

func TestAPIClient_OversizedResponseRejected(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/revisions/") {
			w.Header().Set("Content-Type", "application/json")
			fixture := fmt.Sprintf(`{"exportLinks": {%q: %q}}`, mimeMarkdown, server.URL+"/download")
			if _, writeErr := w.Write([]byte(fixture)); writeErr != nil {
				t.Errorf("write revision fixture: %v", writeErr)
			}
			return
		}
		serveOversizedAnswer(w)
	}))
	defer server.Close()

	service, err := drive.NewService(context.Background(), option.WithHTTPClient(server.Client()), option.WithEndpoint(server.URL+"/"))
	require.NoError(t, err)
	endpoint, err := url.Parse(server.URL)
	require.NoError(t, err)
	client := &APIClient{drive: service, http: server.Client(), endpoint: endpoint}

	t.Run("export", func(t *testing.T) {
		content, err := client.export(context.Background(), "doc_1", mimeMarkdown)
		assert.ErrorIs(t, err, utils.ErrBodyTooLarge)
		assert.Empty(t, content)
	})

	t.Run("revisionContent", func(t *testing.T) {
		content, err := client.getRevisionContent(context.Background(), "doc_1", "rev_1")
		assert.ErrorIs(t, err, utils.ErrBodyTooLarge)
		assert.Empty(t, content)
	})
}
