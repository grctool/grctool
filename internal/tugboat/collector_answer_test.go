// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package tugboat

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReadCollectorAnswer(t *testing.T) {
	t.Parallel()
	for outcome, answers := range map[collectorOutcome][]string{
		collectorAccepted: {
			`200 `, `201 `, "200  \n", `200 OK`, `201 Accepted.`, `200 "OK"`,
			`200 {"success":true}`, `201 {"success":true}`, `200 {"status":"accepted"}`, `200 {"Status":"Created"}`,
			`200 {"message":"accepted"}`, `200 {"success":true,"message":"accepted job number 177"}`,
			`200 {"success":true,"error":null,"errors":[]}`, `200 {"success":true,"errors":[ ]}`, `200 {"success":true,"errors":{ }}`,
			`200 {"success":true,"error":0}`, `200 {"success":true,"error":0.0}`, `200 {"success":true,"error":false}`, `200 {"success":true,"error":"  "}`,
			`200 {"success":true,"message":"stored, 0 errors"}`, `200 {"success":true,"message":"Thanks"}`,
			`200 {"success":true,"task":{"status":"open"}}`, `200 {"success":true,"results":[{"success":"true"}]}`,
			`200 {"status":"accepted","message":"File accepted successfully. Errors: 0"}`, `200 {"success":true,"message":"errors: none"}`,
			`200 {"success":true,"message":"accepted: 1, failed: 0"}`, `200 {"status":"accepted","message":"Errors: 0 of 10"}`, `200 {"status":"accepted","message":"Errors: 0 / 10"}`,
			`200 {"status":"accepted","message":"Errors: 0 (0%)"}`, `200 {"status":"accepted","message":"Errors: 0 of 10 (0.0%)"}`,
			`200 {"success":true,"message":"0 errors. File accepted: 1 of 1"}`, `200 {"success":true,"message":"File accepted\nErrors: none\nRejected: 0"}`, `200 {"status":"accepted","message":"Errors: 0 warnings: 0"}`, `200 {"status":"accepted","message":"Errors: 0 failures: 0 rejected: 0"}`, `200 {"success":true,"message":"Stored without errors. Failures: 0."}`,
			`200 {"status":"accepted","message":"Errors: none Rejected: 0"}`, `200 {"status":"accepted","message":"Errors: 0 warnings: 0 0 failures"}`, `200 {"status":"accepted","message":"files_accepted: 1, error_count: 0"}`, `200 {"status":"accepted","message":"Rejected: 0 (0.0%). File accepted"}`, `200 {"status":"accepted","message":"Accepted: 1 Rejected: 0 Warnings: 3"}`,
			`200 {"status":"accepted","message":"Received at 10:00, job 3fa0b-0"}`, `200 {"status":"accepted","message":"Received 12/11/2026, 10 of 10 files"}`, `200 {"success":true,"message":"10/10 files accepted, 0 files rejected"}`,
			`201 {"id":7}`, `201 {}`, `201 {"id":7,"error":null,"message":""}`,
		},
		collectorRejected: {
			`400 `, `400 bad file`, `401 {"message":"who are you"}`, `409 {"status":"duplicate"}`, `422 {"success":false}`, `429 slow down`,
		},
		collectorUnknown: {
			`200 {"success":false}`, `200 {"status":"failed"}`, `200 {"error":"too big"}`, `200 {"errors":["too big"]}`, `200 {"errors":{"file":"too big"}}`,
			`200 {"error":1}`, `200 {"error":true}`, `200 {"success":false,"message":"your submitted file is too big"}`,
			`200 rejected`, `200 error: too big`, `200 {"message":"rejected"}`, `200 {"success":false,"status":"error","error":"x"}`,
			`200 {"success":false,"message":"File accepted but indexing failed"}`, `200 {"success":false,"results":[{"status":"accepted"}]}`,
			`200 {"success":`, `200 {"success"`, `200 "success`, `200 ["success"]`, `201 {"success"`,
			`200 {"success":true,"results":[{"message":"The file was rejected"}]}`, `200 {"success":true,"results":[{"status":"pending"}]}`,
			`200 {"success":true,"message":"Upload pending review"}`, `200 {"success":true,"results":[{"status":"Queued."}]}`,
			`200 {"success":true,"results":[{"status":"validation_failed"}]}`, `200 {"success":true,"results":[{"status":"pending_review"}]}`,
			`200 {"success":true,"file":{"status":"NOT-STORED"}}`, `200 {"success":true,"results":[{"status":"validationFailed"}]}`,
			`200 {"success":true,"results":[{"success":"false"}]}`, `200 {"success":true,"results":[{"success":null}]}`,
			`200 {"success":true,"results":[{"message":"validationFailed"}]}`, `200 {"success":true,"message":"validationFailed"}`,
			`200 {"success":true,"message":"Errors: 3"}`, `200 {"success":true,"message":"rejected: 0 rows accepted"}`,
			`200 {"status":"accepted","message":"Errors: 0, rejected: 2"}`, `200 {"status":"accepted","message":"Errors: 0, failures: 2"}`,
			`200 {"status":"accepted","message":"Errors: 0 rejected: 2"}`, `200 {"success":true,"message":"10 errors"}`, `200 {"success":true,"message":"Errors: 3 of 10"}`,
			`200 {"success":true,"results":[{"message":"Errors: no matching task"}]}`,
			`200 {"status":"accepted","message":"Warnings: 0 Errors: 0 of 10 Rejected: 2"}`, `200 {"status":"accepted","message":"WARNINGS: 0 ERRORS: 0 OF 10 ERRORS: 3 OF 10"}`,
			`200 {"status":"accepted","message":"Errors: 0 Failed: no space: disk full"}`, `200 {"status":"accepted","message":"Errors: no access: upload blocked"}`,
			`200 {"status":"accepted","message":"Errors: 0 of 10. Files accepted: 0 of 10."}`, `200 {"success":true,"message":"0 of 10 files accepted"}`,
			`200 {"status":"accepted","message":"Errors: 0 of 10 (20%)"}`, `200 {"success":true,"message":"Errors: 0.5%"}`, `200 {"success":true,"message":"Errors: 0 - 3"}`,
			`200 {"success":true,"message":"Errors: 0 Warnings: 0 rejected"}`, `200 {"success":true,"message":"No files were received"}`,
			`200 {"status":"accepted","message":"File0 failed"}`, `200 {"status":"accepted","message":"files_accepted: 0"}`, `200 {"status":"accepted","message":"files_received=0"}`, `200 {"status":"accepted","message":"files_accepted: none"}`, `200 {"status":"accepted","message":"accepted_count: 0"}`,
			`200 {"status":"accepted","message":"Received: 10/10,8/10 accepted"}`, `200 {"status":"accepted","message":"File 1/1 8/10 accepted"}`, `200 {"status":"accepted","message":"1 of 1 8 of 10"}`, `200 {"status":"accepted","message":"Upload timed out"}`, `200 {"status":"accepted","message":"File quarantined"}`, `200 {"status":"accepted","message":"Nothing stored"}`, `200 {"status":"accepted","message":"Rejected: 0 (0.0%). File #0 failed"}`, `200 {"status":"accepted","message":"Rejected: 0. File 0 rejected"}`,
			`200 {"status":"accepted","message":"Rejected: 0 (0.0%). Accepted 0 of 10 files"}`, `200 {"status":"accepted","message":"Accepted files: 0 of 10"}`, `200 {"status":"accepted","message":"Files accepted (0/10)"}`,
			`200 {"status":"accepted","message":"Rejected: 0. Rejections: 2"}`, `200 {"status":"accepted","message":"2 files dropped"}`, `200 {"status":"accepted","message":"Files accepted: 8 of 10"}`, `200 {"status":"accepted","message":"Files accepted (8/10)"}`,
			`200 {"status":"accepted","message":"Rejected: 0. 2 files quarantined"}`, `200 {"status":"accepted","message":"Errors: 0. Nothing kept"}`, `200 {"status":"accepted","message":"0 files stored"}`, `200 {"status":"accepted","message":"accepted:0"}`,
			`200 {"success":true,"results":[{"status":"in_progress"}]}`, `200 {"success":true,"results":[{"status":"cancelled"}]}`,
			`200 {"success":true,"results":[{"status":"HELD"}]}`, `200 {"success":true,"message":"upload in progress"}`,
			`202 `, `202 {"success":true}`, `202 {"success":false}`, `202 {"success":false,"status":"pending"}`, `202 rejected`,
			`203 {"success":true}`, `204 `, `206 {"success":true}`, `302 `, `500 {"success":false}`, `502 bad`, `503 {"success":true}`,
			`200 {"success":true,"status":"pending"}`, `200 {"success":true,"status":"failed"}`, `200 {"success":false,"status":"accepted"}`,
			`200 {"success":true,"error":"x"}`, `200 {"success":true,"errors":[0]}`, `200 {"success":true,"message":"rejected"}`,
			`200 {"success":true,"message":"the file was not stored"}`, `200 {"success":true,"message":"pending"}`,
			`200 {"success":true,"success":false}`, `200 {"success":true,"Success":false}`,
			`200 {"success":true,"results":[{"success":false}]}`, `200 {"success":true,"data":{"errors":["x"]}}`,
			`200 {"success":false,"message":"this file was already accepted"}`, `200 {"success":null}`, `200 {"success":"yes"}`,
			`200 {"message":"hello"}`, `200 {}`, `200 []`, `200 null`, `200 <html>Sign in</html>`, `200 {"success":tr`,
			`201 {"message":"rejected"}`, `201 {"message":"queued"}`, `201 {"success":false}`, `201 {"error":"x"}`, `201 rejected`,
			`201 {"id":7,"data":{"status":"pending"}}`, `201 []`, `201 hello`,
			`400 {"success":true}`, `409 {"status":"accepted"}`,
		},
	} {
		for _, answer := range answers {
			var code int
			number, body, _ := strings.Cut(answer, " ")
			_, err := fmt.Sscan(number, &code)
			require.NoError(t, err)
			assert.Equal(t, outcome, readCollectorAnswer(code, body, true).outcome(), answer)
		}
	}
	// What could not be read whole is no success and no refusal.
	for _, body := range []string{"", "OK", `{"success":false}`} {
		assert.Equal(t, collectorUnknown, readCollectorAnswer(200, body, false).outcome(), body)
	}
	assert.Equal(t, collectorRejected, readCollectorAnswer(413, "", false).outcome())
}

// The table in the spec is the one the program uses.
func TestCollectorRulesAreInTheSpec(t *testing.T) {
	t.Parallel()
	spec, err := os.ReadFile("../../docs/helix/01-frame/features/FEAT-010-evidence-submission-and-lifecycle.md")
	require.NoError(t, err)
	var table strings.Builder
	for _, rule := range collectorRules {
		fmt.Fprintf(&table, "| %s | %s |\n", rule.answer, rule.outcome)
	}
	assert.Contains(t, string(spec), table.String())
}

// Every failure in a message must show, whatever counts stand around it.
func TestReadCollectorAnswer_NoCountHidesAFailure(t *testing.T) {
	t.Parallel()
	zero := []string{"", "Errors: 0", "warnings = 0", "ERRORS: 0 of 10", "Errors: 0 / 10 (0%)", "Failures: none", "no errors", "0 failed", "Accepted: 1"}
	bad := []string{"Rejected: 2", "ERRORS: 3 OF 10", "Failed: no space: disk full", "failed", "2 rejected", "validationFailed", "Errors: 1 (10%)", "Accepted: 0", "Rejected = 10", "not stored", "pending: 1", "File0 failed", "File #0 rejected", "Accepted 0 of 10 files", "Files accepted (0/10)", "Rejections: 2", "2 files dropped", "Skipped: 2"}
	for _, between := range []string{" ", ", ", ". ", "; ", "\n", "\r\n", " | ", "\t"} {
		for _, before := range zero {
			for _, failure := range bad {
				for _, after := range zero {
					message := strings.TrimSpace(strings.Join([]string{before, failure, after}, between))
					body, err := json.Marshal(map[string]any{"status": "accepted", "message": message})
					require.NoError(t, err)
					assert.Equal(t, collectorUnknown, readCollectorAnswer(200, string(body), true).outcome(), "%q", message)
				}
			}
			for _, after := range zero {
				if between == " " || between == "\t" {
					continue // Without a mark between them some stay unknown, which is safe.
				}
				body, err := json.Marshal(map[string]any{"status": "accepted", "message": "File accepted" + between + before + between + after})
				require.NoError(t, err)
				assert.Equal(t, collectorAccepted, readCollectorAnswer(200, string(body), true).outcome(), "%s", body)
			}
		}
	}
}
