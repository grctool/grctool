// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// toolResult returns what a tool wrote into its envelope.
func toolResult(t *testing.T, stdout string) string {
	t.Helper()
	var envelope struct {
		Result string `json:"result"`
		Data   struct {
			Result string `json:"result"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &envelope), "%s", stdout)
	return envelope.Result + envelope.Data.Result
}

func addFile(t *testing.T, dir, path, content string) {
	t.Helper()
	path = filepath.Join(dir, path)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func atmosWorkspace(t *testing.T) string {
	t.Helper()
	dir := toolWorkspace(t)
	config, err := os.ReadFile(filepath.Join(dir, ".grctool.yaml"))
	require.NoError(t, err)
	addFile(t, dir, ".grctool.yaml", string(config)+"\nevidence:\n  tools:\n    terraform:\n      enabled: true\n      scan_paths: ["+filepath.Join(dir, "atmos")+"]\n")
	stack := func(stage, size string) string {
		return `import: [catalog/vpc]
vars: {stage: ` + stage + `}
terraform:
  backend_type: s3
  backend:
    s3: {bucket: state, encrypt: true}
components:
  terraform:
    orders-db:
      metadata: {component: database}
      vars: {size: ` + size + `, db_password: hunter-` + stage + `}
`
	}
	addFile(t, dir, "atmos/stacks/orgs/acme/dev/us-east-1.yaml", stack("dev", "small"))
	addFile(t, dir, "atmos/stacks/orgs/acme/prod/us-east-1.yaml", stack("prod", "large")+"    cache:\n      vars: {nodes: 3}\n")
	addFile(t, dir, "atmos/stacks/catalog/vpc.yaml", "components:\n  terraform:\n    vpc: {vars: {cidr: 10.0.0.0/8}}\n")
	addFile(t, dir, "atmos/components/terraform/database/main.tf", "resource \"aws_db_instance\" \"orders\" {\n  storage_encrypted = false\n}\n")
	return dir
}

func TestAtmosStackAnalyzer_ReportsTheStacks(t *testing.T) {
	dir := atmosWorkspace(t)
	result := toolResult(t, mustRun(t, dir, "tool", "atmos-stack-analyzer"))
	assertNone(t, result, "hunter-", "compliance_coverage")
	var analysis struct {
		FilesRead int      `json:"files_read"`
		NotRead   []string `json:"not_read"`
		Notes     []string `json:"notes"`
		Stacks    []struct {
			Name     string         `json:"stack_name"`
			Env      string         `json:"environment"`
			Vars     map[string]any `json:"variables"`
			Findings []struct{ Title, Resource string }
		} `json:"stacks"`
		Drift []struct{ Description string } `json:"drift_issues"`
	}
	require.NoError(t, json.Unmarshal([]byte(result), &analysis), "%s", result)
	require.Len(t, analysis.Stacks, 3)
	assert.Equal(t, 3, analysis.FilesRead)
	assert.Equal(t, "small", analysis.Stacks[0].Vars["size"])
	assertAll(t, strings.Join(analysis.NotRead, "\n"), "no Terraform code found for component cache")
	assertAll(t, strings.Join(analysis.Notes, "\n"), "Imports are not followed", "What is deployed was not read")
	var differences []string
	for _, drift := range analysis.Drift {
		differences = append(differences, drift.Description)
	}
	assertAll(t, strings.Join(differences, "\n"), "cache is in prod but not in dev", `Variable size is "small" in dev and "large" in prod`, "Variable db_password is")

	summary := toolResult(t, mustRun(t, dir, "tool", "atmos-stack-analyzer", "security", "--security-focus", "encryption"))
	assertAll(t, summary, "aws_db_instance.orders", "storage_encrypted = false", "Data is not encrypted at rest")
	assertNone(t, summary, "Variable holds a secret", "S3 bucket may not")
	all := toolResult(t, mustRun(t, dir, "tool", "atmos-stack-analyzer", "security"))
	assertAll(t, all, "Variable holds a secret", "vars.db_password")
	assertNone(t, all, "hunter-")

	one := toolResult(t, mustRun(t, dir, "tool", "atmos-stack-analyzer", "drift", "--environments", "prod"))
	assertAll(t, one, "**Stacks:** 2", "Nothing was compared")
	assertNone(t, one, "small", "No difference")
	none := toolResult(t, mustRun(t, dir, "tool", "atmos-stack-analyzer", "--output-format", "summary_markdown", "--stack-names", "absent"))
	assertAll(t, none, "None of the 3 stacks matches the selection.")
	assertNone(t, none, "found nothing")

	table := toolResult(t, mustRun(t, dir, "tool", "atmos-stack-analyzer", "compliance", "--compliance-frameworks", "SOC2,ISO27001"))
	assertAll(t, table, "orders-db,dev,database", "CC6.8", "no mapping", "NOT READ")
	assertNone(t, table, "Compliance Score")
}

func TestAtmosStackAnalyzer_WithoutStacksIsNoEvidence(t *testing.T) {
	dir := toolWorkspace(t)
	stdout, stderr, code := runGrctool(t, dir, "tool", "atmos-stack-analyzer", "drift")
	require.NotEqual(t, 0, code)
	assertAll(t, stdout+stderr, "no Atmos stack found")
}

func TestEvidenceTaskList_FiltersByDueDate(t *testing.T) {
	dir := toolWorkspace(t)
	assert.Contains(t, mustRun(t, dir, "tool", "evidence-task-list"), "ET-0202")
	soon := mustRun(t, dir, "tool", "evidence-task-list", "--due-soon")
	assertAll(t, soon, "ET-0201")
	assertNone(t, soon, "ET-0202")
	late := mustRun(t, dir, "tool", "evidence-task-list", "--overdue")
	assertAll(t, late, "ET-0202")
	assertNone(t, late, "ET-0201")
	limited := mustRun(t, dir, "tool", "evidence-task-list", "--limit", "1")
	assertAll(t, limited, "matching_tasks")
	assert.NotEqual(t, strings.Contains(limited, "ET-0201"), strings.Contains(limited, "ET-0202"))
}

func TestNameGenerator_NamesStoredRecords(t *testing.T) {
	dir := toolWorkspace(t)
	mustRun(t, dir, "policy", "add", "--name", "Backup and Recovery")
	assertAll(t, strings.ToLower(mustRun(t, dir, "tool", "name-generator", "--document-type", "control", "--reference-id", "CC6.1")), "logical", "access")
	assertAll(t, strings.ToLower(mustRun(t, dir, "tool", "name-generator", "--document-type", "policy", "--batch-mode")), "pol-0001", "backup")
	assertAll(t, mustRun(t, dir, "tool", "name-generator", "--document-type", "evidence", "--batch-mode"), "ET-0201", "ET-0202")
	_, _, code := runGrctool(t, dir, "tool", "name-generator", "--document-type", "control", "--reference-id", "CC9.9")
	assert.NotEqual(t, 0, code)
}

func TestSummaries_ComeFromTheStoredRecords(t *testing.T) {
	dir := toolWorkspace(t)
	control := toolResult(t, mustRun(t, dir, "tool", "control-summary-generator", "--task-ref", "ET-0201", "--control-id", "CC6.1"))
	assertAll(t, control, "Logical access to production systems", "Access is reviewed each quarter")
	addFile(t, dir, "policy.json", `{"name":"Access Policy","description":"Who may enter","content":"# Access\n\nOnly staff may enter.\n\n- Badges are returned on the last day"}`)
	mustRun(t, dir, "policy", "import", filepath.Join(dir, "policy.json"))
	policy := toolResult(t, mustRun(t, dir, "tool", "policy-summary-generator", "--task-ref", "ET-0201", "--policy-id", "POL-0001"))
	assertAll(t, policy, "Access Policy", "Badges are returned on the last day")
}

func TestEvidenceGenerator_NamesWhatGaveNoEvidence(t *testing.T) {
	dir := toolWorkspace(t)
	config, err := os.ReadFile(filepath.Join(dir, ".grctool.yaml"))
	require.NoError(t, err)
	addFile(t, dir, ".grctool.yaml", string(config)+"\nevidence:\n  tools:\n    terraform:\n      enabled: true\n      scan_paths: ["+filepath.Join(dir, "code")+"]\n")
	stdout, stderr, code := runGrctool(t, dir, "tool-management", "evidence-generator", "--task-ref", "ET-0201", "--tools", "terraform,no-such-tool")
	assert.NotEqual(t, 0, code)
	assertAll(t, stdout+stderr, "aws_kms_key", "not_collected", "no-such-tool")

	stdout, stderr, code = runGrctool(t, dir, "tool-management", "evidence-generator", "--task-ref", "ET-0201", "--tools", "no-such-tool")
	assert.NotEqual(t, 0, code)
	assertNone(t, stdout, `"success": true`)
	assertAll(t, stdout+stderr, "no-such-tool")
}

func TestEvidenceValidator_ReadsTheFilesOfTheTask(t *testing.T) {
	dir := toolWorkspace(t)
	stdout, stderr, code := runGrctool(t, dir, "tool-management", "evidence-validator", "--task-ref", "ET-0201")
	assert.False(t, code == 0 && strings.Contains(stdout, `"success": true`) && !strings.Contains(stdout, "no evidence"), "%s%s", stdout, stderr)

	mustRun(t, dir, "tool", "evidence-writer", "--task-ref", "ET-0201", "--title", "Members", "--controls", "CC6.1", "--content", "# Members\n\nTODO list the members")
	checked, stderr, _ := runGrctool(t, dir, "tool-management", "evidence-validator", "--task-ref", "ET-0201")
	assertAll(t, checked+stderr, "members.md", "TODO")
}

func TestTugboatSyncTool_StoresTheRecords(t *testing.T) {
	f, dir := newDownloadFixture(t)
	empty := `{"results":[],"num_pages":1}`
	f.setBody("/api/policy/", `{"results":[{"id":7001,"name":"Access Policy","summary":"Who may enter"}],"num_pages":1}`)
	f.setBody("/api/org_control/", empty)
	f.setBody("/api/org_evidence/", empty)
	started := time.Now()
	stdout := mustRun(t, dir, "tool-management", "tugboat-sync", "--resources", "policies")
	assertAll(t, stdout, `"success": true`)
	assert.Contains(t, mustRun(t, dir, "policy", "list"), "Access Policy")
	assert.Zero(t, f.hits["/api/org_control/"], "only policies were asked for")
	assert.Less(t, time.Since(started), time.Minute)

	f.mu.Lock()
	f.paths["/api/policy/"] = func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", http.StatusForbidden) }
	f.mu.Unlock()
	stdout, _, code := runGrctool(t, dir, "tool-management", "tugboat-sync", "--resources", "policies")
	assert.NotEqual(t, 0, code)
	assertNone(t, stdout, `"success": true`)
}

func TestGrctoolRun_FailsWithTheCommand(t *testing.T) {
	dir := toolWorkspace(t)
	assertAll(t, mustRun(t, dir, "tool-management", "grctool-run", "--command", "evidence", "--args", "list"), "ET-0201")
	stdout, _, code := runGrctool(t, dir, "tool-management", "grctool-run", "--command", "evidence", "--args", "view,ET-9999")
	assert.NotEqual(t, 0, code)
	assertNone(t, stdout, `"success": true`)
}
