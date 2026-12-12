// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The tests in this file hold the findings of the review of the v0.1.0
// candidate. The number in a comment is that of the finding.

// 10: a secret in a heredoc or over several lines stays out of every copy.
func TestTerraform_TakesOutSecretsOverSeveralLines(t *testing.T) {
	f := newTerraformFixture(t, "code", map[string]string{"main.tf": `
resource "aws_secretsmanager_secret_version" "sample" {
  secret_id     = aws_secretsmanager_secret.sample.id
  secret_string = <<DATA
canary-heredoc
DATA
}

resource "aws_db_instance" "orders" {
  password = join("-", [
    "canary-list",
    var.suffix,
  ])
  username = "orders_admin"
}

resource "aws_ecs_task_definition" "app" {
  container_definitions = jsonencode([{ environment = [
    { name = "DB_PASSWORD", type = "x", value = "canary-pair" },
    { name = "LEVEL", value = "debug" },
  ] }])
}
`})
	out := f.evidence("terraform-scanner")
	assertNone(t, out, "canary-")
	var report struct {
		Results []struct {
			Name   string            `json:"resource_name"`
			Start  int               `json:"line_start"`
			End    int               `json:"line_end"`
			Config map[string]string `json:"configuration"`
		} `json:"results"`
		Types map[string][]struct {
			Config map[string]string `json:"configuration"`
		} `json:"resource_types"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &report))
	require.Len(t, report.Results, 3)
	for _, one := range report.Results {
		content := one.Config["_content"]
		assert.Equal(t, one.End-one.Start+1, strings.Count(content, "\n"), "the source keeps its lines: %s", content)
		assert.Contains(t, content, "(redacted)")
	}
	stored := report.Types["aws_secretsmanager_secret_version"]
	require.Len(t, stored, 1)
	assertAll(t, stored[0].Config["_content"], "secret_id     = aws_secretsmanager_secret.sample.id", "secret_string = (redacted)")
	assertAll(t, out, "orders_admin", "debug")
	for _, format := range []string{"csv", "markdown"} {
		assertNone(t, f.evidence("terraform-scanner", "--output-format", format), "canary-")
	}
	parsed := f.evidence("terraform-hcl-parser", "--scan-paths", filepath.Join(f.dir, "code"), "--output-format", "detailed")
	assertNone(t, parsed, "canary-")
	assertAll(t, parsed, "secret_string holds a secret", "password holds a secret")
}

// 11: a setting that only sounds like a secret stays, and is no finding.
func TestTerraform_KeepsHarmlessSettings(t *testing.T) {
	const code = `
resource "aws_instance" "vm" {
  metadata_options {
    http_tokens                 = "required"
    http_put_response_hop_limit = 2
  }
}

resource "aws_cognito_user_pool_client" "web" {
  access_token_validity = 60
  token_validity_units {
    access_token = "minutes"
  }
}
`
	f := newTerraformFixture(t, "code", map[string]string{
		"main.tf": code, "components/terraform/vm/main.tf": code,
		"stacks/prod.yaml": "components:\n  terraform:\n    vm:\n      backend_type: s3\n      backend: {s3: {encrypt: true}}\n      vars: {http_tokens: optional, token_ttl: 3600, db_password: 12345678}\n",
	})
	out := f.evidence("terraform-scanner", "--pattern", "required")
	assertAll(t, out, `"http_tokens": "required"`, `"http_put_response_hop_limit": "2"`)
	assertNone(t, out, "(redacted)", "No Terraform resources found")
	parsed := f.evidence("terraform-hcl-parser", "--scan-paths", filepath.Join(f.dir, "code", "main.tf"), "--output-format", "detailed")
	assertAll(t, parsed, `"http_tokens": "required"`, `"access_token": "minutes"`, `"access_token_validity": 60`, `"security_findings": []`)
	assertNone(t, parsed, "(redacted)")
	stacks := f.evidence("atmos-stack-analyzer")
	assertAll(t, stacks, `"http_tokens": "optional"`, `"token_ttl": 3600`, `"db_password": "(redacted)"`, "vars.db_password holds a secret")
	assertNone(t, stacks, "12345678", "http_tokens holds a secret", "token_ttl holds a secret")
}

// 12: a finding follows what the block does.
func TestTerraformHCLParser_FollowsTheMeaningOfABlock(t *testing.T) {
	firewall := func(name, body string) string {
		return "resource \"google_compute_firewall\" \"" + name + "\" {\n  source_ranges = [\"0.0.0.0/0\"]\n" + body + "\n}\n"
	}
	listener := func(name, protocol, redirect string) string {
		return "resource \"aws_lb_listener\" \"" + name + "\" {\n  protocol = " + protocol + "\n  default_action {\n    type = \"redirect\"\n    redirect {\n      " + redirect + "\n    }\n  }\n}\n"
	}
	const allow = "  allow { protocol = \"all\" }\n"
	f := newTerraformFixture(t, "code", map[string]string{
		"firewall.tf": firewall("denies", "  deny { protocol = \"all\" }") + firewall("off", allow+"  disabled = true") +
			firewall("out", allow+"  direction = \"EGRESS\"") + firewall("opens", allow+"  disabled = false") + firewall("maybe", allow+"  disabled = var.off"),
		"listener.tf": listener("secure", `"HTTP"`, `protocol = "HTTPS"`) + listener("plain", `"HTTP"`, `protocol = "HTTP"`) +
			listener("same", `"HTTP"`, `port = "8080"`) + listener("asks", `"HTTP"`, `protocol = var.to`) + listener("tls", `"HTTPS"`, `protocol = "HTTP"`),
		"none.tf": "resource \"aws_security_group\" \"unmade\" {\n  count = 0\n  ingress { cidr_blocks = [\"0.0.0.0/0\"] }\n}\n",
	})
	out := f.evidence("terraform-hcl-parser", "--scan-paths", filepath.Join(f.dir, "code"), "--output-format", "detailed")
	var report struct {
		Findings []struct {
			Resource struct {
				Name string `json:"name"`
			} `json:"resource"`
			Severity string `json:"severity"`
		} `json:"security_findings"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &report))
	found := map[string]string{}
	for _, one := range report.Findings {
		found[one.Resource.Name] = one.Severity
	}
	assert.Equal(t, map[string]string{"opens": "high", "maybe": "info", "plain": "medium", "same": "medium", "asks": "info"}, found, "%s", out)
	summary := f.evidence("terraform-hcl-parser", "security", filepath.Join(f.dir, "code"))
	assertAll(t, summary, "disabled = var.off", "it redirects to the protocol HTTP", "it redirects to the protocol var.to", "Not decided: Listener accepts plain HTTP")
}

// 13: redundancy needs more than one instance, not only more than one place.
func TestTerraformHCLParser_CountsInstances(t *testing.T) {
	group := func(name, sizes string) string {
		return "resource \"aws_autoscaling_group\" \"" + name + "\" {\n  vpc_zone_identifier = [\"subnet-a\", \"subnet-b\"]\n" + sizes + "\n}\n"
	}
	cluster := func(name, instances string) string {
		return "resource \"aws_rds_cluster\" \"" + name + "\" {\n  availability_zones = [\"a\", \"b\"]\n}\n" +
			"resource \"aws_rds_cluster_instance\" \"" + name + "\" {\n  cluster_identifier = aws_rds_cluster." + name + ".id\n" + instances + "\n}\n"
	}
	cache := func(name, nodes string) string {
		return "resource \"aws_elasticache_replication_group\" \"" + name + "\" {\n  automatic_failover_enabled = true\n" + nodes + "\n}\n"
	}
	f := newTerraformFixture(t, "code", map[string]string{"main.tf": group("only", "  max_size = 4\n  min_size = 1\n  desired_capacity = 1") +
		group("pair", "  max_size = 4\n  min_size = 2") + group("shrinks", "  max_size = 4\n  min_size = 1\n  desired_capacity = 3") + group("asks", "  max_size = 4\n  min_size = var.size") +
		cluster("one", "") + cluster("two", "  count = 2") + cache("copy", "  num_cache_clusters = 2") + cache("alone", "  num_cache_clusters = 1") + cache("unsaid", "")})
	out := f.evidence("terraform-hcl-parser", "topology", filepath.Join(f.dir, "code"))
	assertAll(t, out,
		"| aws_autoscaling_group.only | single | desired_capacity = 1, min_size = 1, max_size = 4; vpc_zone_identifier lists 2 |",
		"| aws_autoscaling_group.pair | redundant | min_size = 2, max_size = 4; vpc_zone_identifier lists 2 |",
		"| aws_autoscaling_group.shrinks | not decided |", "| aws_autoscaling_group.asks | not decided |",
		"| aws_rds_cluster.one | single | the code has 1 instance of this cluster; availability_zones lists 2 |",
		"| aws_rds_cluster.two | redundant | the code has 2 instances",
		"| aws_elasticache_replication_group.copy | redundant |", "| aws_elasticache_replication_group.alone | single |", "| aws_elasticache_replication_group.unsaid | not decided |")
}

// 17: comments and broken blocks are no infrastructure.
func TestTerraformScanner_ReadsCodeNotText(t *testing.T) {
	f := newTerraformFixture(t, "code", map[string]string{
		"bad.tf":    "/*\nresource \"aws_iam_role\" \"unused\" { name = \"old\" }\n*/\nresource \"aws_iam_user\" \"two\" { name = \"bob\" }\n",
		"braces.tf": "resource \"aws_iam_role\" \"first\" { name = \"a}\" } # {\nresource \"aws_iam_role\" \"second\" { name = \"{b\" }\n",
	})
	out := f.evidence("terraform-scanner", "--output-format", "markdown")
	assertAll(t, out, "Total Resources: 3", "### two", "### first", "### second", "- **name:** `a}`")
	assertNone(t, out, "### unused", "NOT READ")

	broken := filepath.Join(f.dir, "code", "broken.tf")
	require.NoError(t, os.WriteFile(broken, []byte("resource \"aws_iam_role\" \"one\" { name = }\n"), 0o600))
	for _, format := range []string{"json", "csv", "markdown"} {
		out = f.evidence("terraform-scanner", "--output-format", format)
		assertAll(t, out, "NOT READ: ", "broken.tf: line 1: Invalid expression", "nothing from there on was read", "second")
	}
	assertNone(t, out, "### one")
	parsed := f.evidence("terraform-hcl-parser", "analyze", filepath.Join(f.dir, "code"))
	assertAll(t, parsed, "broken.tf:1: Invalid expression", "**Total Resources:** 3")

	for _, name := range []string{"bad.tf", "braces.tf"} {
		require.NoError(t, os.Remove(filepath.Join(f.dir, "code", name)))
	}
	out, err := f.run("terraform-scanner")
	require.Error(t, err, "%s", out)
	assertAll(t, out, "no Terraform file could be read", "broken.tf: line 1")
}

// v010Workspace has the task ET-0001, scan path code, the repository
// acme/app, and the task mapped to tools in a schedule.
func v010Workspace(t *testing.T, f *githubFixture, tools string) (run func(args ...string) (string, int), window string) {
	t.Helper()
	write := func(name, content string) {
		path := filepath.Join(f.dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	}
	write(".grctool.yaml", `
storage: {data_dir: "`+filepath.Join(f.dir, "data")+`"}
evidence:
  tools:
    github: {enabled: true, repository: acme/app, rate_limit: 60000}
    terraform: {enabled: true, scan_paths: ["`+filepath.Join(f.dir, "code")+`"], include_patterns: ["*.tf"]}
schedules:
  schedules:
    - {name: test, cron: "0 0 1 1 *", enabled: true}
  task_mappings:
    - {task_ref: ET-0001, tools: [`+tools+`], schedule: test}
`)
	write("data/docs/evidence_tasks/json/ET-0001_31.json", `{"id":"31","reference_id":"ET-0001","name":"Review","description":"Review access","collection_interval":"quarter"}`)
	run = func(args ...string) (string, int) {
		t.Helper()
		cmd := evidenceDownloadCommand(t, f.dir)
		cmd.Args = append([]string{cmd.Args[0], "--config", filepath.Join(f.dir, ".grctool.yaml"), "--log-level", "error"}, args...)
		cmd.Env = append(cmd.Env, "GRCTOOL_GITHUB_API_URL="+f.url, "GITHUB_TOKEN="+fakeGitHubToken, "PATH="+f.dir)
		out, _ := cmd.CombinedOutput()
		return string(out), cmd.ProcessState.ExitCode()
	}
	return run, filepath.Join(f.dir, "data", "evidence", "ET-0001", currentQuarter())
}

// 1: a run in which a source failed leaves no file that counts as evidence.
func TestEvidenceGenerator_FailureLeavesNoEvidence(t *testing.T) {
	for _, tools := range []string{"terraform-scanner", "evidence-task-list,terraform-scanner"} {
		for _, format := range []string{"markdown", "csv", "json"} {
			run, window := v010Workspace(t, newGitHubFixture(t), tools)
			out, code := run("tool-management", "evidence-generator", "--task-ref", "ET-0001", "--tools", tools, "--format", format, "--output-dir", window)
			assert.Equal(t, 1, code, "%s", out)
			assertAll(t, out, "terraform-scanner: tool execution failed", "no Terraform file could be read")
			if strings.Contains(tools, ",") {
				assertAll(t, out, `"success": false`, "Generated 1 source(s)", "1 source(s) were not collected")
				assertNone(t, out, "output_path")
			}
			assert.NoDirExists(t, window)
			out, code = run("evidence", "evaluate", "ET-0001", "--window", currentQuarter())
			assert.Equal(t, 1, code, "%s", out)
			assertAll(t, out, "there is no evidence in window")
			out, code = run("evidence", "update", "--task", "ET-0001")
			assert.Equal(t, 1, code, "%s", out)
			assertAll(t, out, "failed", "no Terraform file could be read")
			assertNone(t, out, "skipped", "captured")
			assert.NoDirExists(t, window)
		}
	}
	// With every source there, the file is written and counts.
	f := newGitHubFixture(t)
	run, window := v010Workspace(t, f, "evidence-task-list")
	out, code := run("tool-management", "evidence-generator", "--task-ref", "ET-0001", "--tools", "evidence-task-list", "--output-dir", window)
	require.Equal(t, 0, code, "%s", out)
	files, err := os.ReadDir(window)
	require.NoError(t, err)
	require.Len(t, files, 1)
	out, code = run("evidence", "update", "--task", "ET-0001")
	assert.Equal(t, 0, code, "%s", out)
	assertAll(t, out, "evaluated")
}

// 1: files that earlier versions wrote after a failure are not accepted, also
// when their evaluation was stored as a pass.
func TestEvidence_RejectsStoredFailedCollections(t *testing.T) {
	const failure = "Tool terraform-scanner failed: tool execution failed: no such file"
	source := func(resource string) string {
		return `{"type":"terraform-scanner","resource":"` + resource + `","content":"","metadata":{"error":"no such file","success":false}}`
	}
	answer := `{"success":false,"not_collected":["x"],"content":"` + strings.Repeat("text ", 300) + `","synthesis":"s","sources":[` + source("NOT COLLECTED. "+failure) + `]}`
	wrapped, err := json.Marshal(map[string]any{"success": false, "result": answer})
	require.NoError(t, err)
	filler := strings.Repeat("The report names who has access to the review. ", 60)
	for name, content := range map[string]string{
		"review.md":              "# Evidence for Task 31\n\n**Generated:** 2026-10-02 10:11:12\n\n" + filler + "\n\n### 1. Terraform-Scanner\n\n**Resource:** NOT COLLECTED. " + failure + "\n\n",
		"review_v005.md":         "# Evidence for Task 31\n\n**Generated:** 2026-10-02 10:11:12\n\n" + filler + "\n\n### 2. Terraform\n\n**Resource:** " + failure + "\n\n",
		"review.csv":             "Source,Type,Description,Content,Metadata\n1,docs,\"" + filler + "\",\"x\",\"{}\"\n2,terraform-scanner,\"NOT COLLECTED. " + failure + "\",\"\",\"{}\"\n",
		"review.json":            `{"task_id":"31","synthesis":"` + filler + `","sources":[` + source(failure) + `]}`,
		"evidence-generator.txt": answer,
		"printed.json":           string(wrapped),
	} {
		t.Run(name, func(t *testing.T) {
			run, window := v010Workspace(t, newGitHubFixture(t), "evidence-task-list")
			require.NoError(t, os.MkdirAll(window, 0o755))
			path := filepath.Join(window, name)
			require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
			records := filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(window))), "docs", "evidence_collections.json")
			require.NoError(t, os.WriteFile(records, fmt.Appendf(nil,
				`{"records":[{"task_ref":"ET-0001","window":%q,"tools":["evidence-generator"],"score":71.5,"pass":true,"evaluated":true}]}`, currentQuarter()), 0o600))

			out, code := run("evidence", "review", "ET-0001", "--window", currentQuarter())
			require.Equal(t, 0, code, "%s", out)
			assertAll(t, out, "this file is not complete evidence", "OUT OF DATE: a file in this window holds no evidence")
			out, _ = run("tool-management", "evidence-validator", "--task-ref", "ET-0001")
			assertAll(t, out, "this file is not complete evidence", "status: failed")
			out, code = run("evidence", "update", "--task", "ET-0001")
			assert.Equal(t, 1, code, "%s", out)
			assertAll(t, out, "failed", name+": this file is not complete evidence")
			assertNone(t, out, "skipped")
			out, _ = run("evidence", "evaluate", "ET-0001", "--window", currentQuarter())
			assertAll(t, out, "(FAIL)", "this file is not complete evidence")
			// The new evaluation does not make it pass either.
			out, code = run("evidence", "update", "--task", "ET-0001")
			assert.Equal(t, 1, code, "%s", out)
		})
	}
}

// 2: a generator that lost a source fails the schedule and the update.
func TestEvidenceGenerator_PartialRunFails(t *testing.T) {
	f := newGitHubFixture(t)
	f.gets["/repos/acme/app"] = refuse{403, "Refused"}
	run, window := v010Workspace(t, f, "evidence-generator")
	require.NoError(t, os.MkdirAll(filepath.Join(f.dir, "code"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, "code", "main.tf"), []byte("resource \"aws_iam_role\" \"role\" { name = \"role\" }\n"), 0o600))

	out, code := run("schedule", "run", "test", "--force")
	assert.Equal(t, 1, code, "%s", out)
	assertAll(t, out, "FAILED", "tools returned no evidence", "403: Refused", "Failed: 1")
	assertNone(t, out, "Task status ET-0001: ok")
	out, code = run("evidence", "update", "--task", "ET-0001")
	assert.Equal(t, 1, code, "%s", out)
	assertAll(t, out, "failed", "403: Refused")
	assertNone(t, out, "captured")
	assert.NoDirExists(t, window)
	out, code = run("tool-management", "evidence-generator", "--task-ref", "ET-0001", "--tools", "terraform,github")
	assert.Equal(t, 1, code, "%s", out)
	assertAll(t, out, `"success": false`, "not_collected", "aws_iam_role", "403: Refused")
}

// facts runs a tool command and returns its report and its metadata.
func (f *githubFixture) facts(args ...string) (string, map[string]any) {
	f.t.Helper()
	cmd := evidenceDownloadCommand(f.t, f.dir)
	cmd.Args = append([]string{cmd.Args[0], "--config", filepath.Join(f.dir, ".grctool.yaml"), "tool"}, args...)
	cmd.Args = append(cmd.Args, "--repository", "acme/app")
	if args[0] != "github-security-features" { // it has no cache
		cmd.Args = append(cmd.Args, "--use-cache=false")
	}
	cmd.Env = append(cmd.Env, "GRCTOOL_GITHUB_API_URL="+f.url, "GITHUB_TOKEN="+fakeGitHubToken, "PATH="+f.dir)
	out, err := cmd.Output()
	require.NoError(f.t, err, "%s", out)
	var envelope struct {
		Data struct {
			Source struct {
				Content  string         `json:"content"`
				Metadata map[string]any `json:"metadata"`
			} `json:"evidence_source"`
		} `json:"data"`
	}
	require.NoError(f.t, json.Unmarshal(out, &envelope), "%s", out)
	return envelope.Data.Source.Content, envelope.Data.Source.Metadata
}

// assertNull checks that the metadata names a count and leaves it open.
func assertNull(t *testing.T, facts map[string]any, keys ...string) {
	t.Helper()
	for _, key := range keys {
		value, there := facts[key]
		assert.True(t, there, key)
		assert.Nil(t, value, key)
	}
}

const acme = "/repos/acme/app"

// 3: a 404 that may mean "no access" is not a missing file.
func TestGitHub_NoAccessToFilesIsNotNoFiles(t *testing.T) {
	f := newGitHubFixture(t)
	for path := range f.gets {
		if strings.HasPrefix(path, acme+"/contents") {
			delete(f.gets, path)
		}
	}
	out, err := f.run("github-workflow-analyzer", "--repository", "acme/app")
	require.Error(t, err, "%s", out)
	assertAll(t, out, "the workflow files cannot be read, so it is not known whether there are any", "404: Not Found")
	security := f.evidence("github-security-features", "--repository", "acme/app")
	assertAll(t, security, "Security policy: not readable", "- Security policy: GitHub answered 404", "for what the token may not see")
	assertNone(t, security, "Security policy: none", "has no SECURITY.md")

	// A readable root settles it, and so does an empty repository.
	for _, root := range []any{list{}, refuse{404, "This repository is empty."}} {
		f.gets[acme+"/contents"] = root
		content, facts := f.facts("github-workflow-analyzer")
		assertAll(t, content, "The branch main has no folder .github/workflows", "Dependabot configuration: no .github/dependabot.yml")
		assert.EqualValues(t, 0, facts["workflow_count"])
		assertAll(t, f.evidence("github-security-features", "--repository", "acme/app"), "Security policy: none", "has no SECURITY.md")
	}
}

// 3: what a report says is missing is limited to the files that were read.
func TestGitHubWorkflowAnalyzer_LimitsNegativeStatements(t *testing.T) {
	f := newGitHubFixture(t)
	ci, deploy := acme+"/contents/.github/workflows/ci.yml", acme+"/contents/.github/workflows/deploy.yaml"
	scan := f.gets[ci]
	f.gets[ci] = refuse{403, "Denied"}
	content, facts := f.facts("github-workflow-analyzer")
	assertAll(t, content, "Workflow files that are not readable: .github/workflows/ci.yml",
		"No step in the 1 workflow file that was read runs a security tool that GRCTool knows. This says nothing about what was not read: .github/workflows/ci.yml.")
	assertNull(t, facts, "workflow_count", "security_scans", "deployment_jobs")

	f.gets[ci], f.gets[deploy] = scan, refuse{403, "Denied"}
	out, err := f.run("github-workflow-analyzer", "--repository", "acme/app", "--filter-workflows", "*deploy*", "--use-cache=false")
	require.Error(t, err, "%s", out)
	assertAll(t, out, "no workflow that matches the filter can be read", ".github/workflows/deploy.yaml: GitHub answered 403: Denied")
	other := f.evidence("github-workflow-analyzer", "--repository", "acme/app", "--filter-workflows", "*ship*", "--use-cache=false")
	assertAll(t, other, "No workflow that could be read matches", "may match by its name")
	assertNone(t, other, "No workflow matches.")

	f.gets[ci] = raw("jobs: [")
	f.gets[deploy] = raw("jobs:\n  a: {uses: acme/shared/.github/workflows/all.yml@main}\n  b:\n    steps:\n      - uses: ./tools/check\n      - run: trivy fs .\n        continue-on-error: ${{ inputs.soft }}\n      - run: gosec ./...\n        if: false\n")
	content, facts = f.facts("github-workflow-analyzer", "--analysis-type", "security")
	assertAll(t, content, "ci.yml could not be analyzed in full", "There may be more in what was not read: .github/workflows/ci.yml, the called workflow acme/shared/.github/workflows/all.yml@main, the local action ./tools/check.",
		"not decided, it depends on ${{ inputs.soft }}", "never runs (if: false)")
	assertNull(t, facts, "security_scans")

	f.gets[acme+"/environments"], f.gets[acme+"/branches"] = refuse{403, "Denied"}, refuse{403, "Denied"}
	out, err = f.run("github-workflow-analyzer", "--repository", "acme/app", "--analysis-type", "approval", "--use-cache=false")
	require.Error(t, err, "%s", out)
	assertAll(t, out, "no approval rule can be read")
}

// 4: a refused list has no count.
func TestGitHubPermissions_RefusedListsHaveNoCount(t *testing.T) {
	f := newGitHubFixture(t)
	_, facts := f.facts("github-permissions")
	assert.EqualValues(t, 1, facts["teams"])
	assert.EqualValues(t, 2, facts["environments"])
	for _, path := range []string{"/teams", "/environments", "/branches"} {
		f.gets[acme+path] = refuse{403, "Refused"}
	}
	content, facts := f.facts("github-permissions")
	assertNull(t, facts, "teams", "environments")
	assertAll(t, content, "Teams with access: not readable", "Deployment environments: not readable", "Protected branches: not readable")
	_, facts = f.facts("github-workflow-analyzer", "--analysis-type", "full")
	assertNull(t, facts, "environments_with_reviewers")
	for _, path := range []string{"/vulnerability-alerts", "/automated-security-fixes", "/code-scanning/alerts"} {
		f.gets[acme+path] = refuse{403, "Refused"}
	}
	content, facts = f.facts("github-security-features")
	assertAll(t, content, "Protected branches: not readable")
	assert.Equal(t, []any{"Dependabot alerts", "Dependabot security updates", "Code scanning"}, facts["not_readable_features"])
	assert.Equal(t, []any{"Secret scanning push protection"}, facts["disabled_features"])
}

// 5: a search that does not apply is no search.
func TestGitHubSearcher_NeedsOneReadableSearch(t *testing.T) {
	f := newGitHubFixture(t)
	f.gets["/search/issues is:issue"], f.gets["/search/issues is:pr"] = refuse{404, "Not Found"}, refuse{404, "Not Found"}
	out, err := f.run("github-searcher", "--query", "test", "--repository", "acme/app", "--labels", "soc2")
	require.Error(t, err, "%s", out)
	assertAll(t, out, "GitHub refused every search that applies", "404")
	_, facts := f.facts("github-searcher", "--query", "test")
	assertNull(t, facts, "issue_count", "pr_count", "total_count")
	assert.EqualValues(t, 1, facts["commit_count"])

	// GitHub answers "nothing" for what the token may not see.
	f.gets["/search/commits"] = object{"total_count": 0, "items": list{}}
	f.gets[acme+"/commits"] = refuse{403, "Denied"}
	out, err = f.run("github-searcher", "--query", "test", "--repository", "acme/app", "--search-type", "commit", "--use-cache=false")
	require.Error(t, err, "%s", out)
	assertAll(t, out, "403: Denied")
	f.gets[acme+"/commits"] = list{}
	assertAll(t, f.evidence("github-searcher", "--query", "test", "--repository", "acme/app", "--search-type", "commit", "--use-cache=false"), "Commits: 0 found, 0 shown", "Nothing matches.")
}

// 6: only workflow files that pass the filters are counted.
func TestGitHubSearcher_CountsOnlyWorkflows(t *testing.T) {
	f := newGitHubFixture(t)
	file := func(name string) object {
		return object{"path": ".github/workflows/" + name, "html_url": "https://github.example/" + name}
	}
	f.gets["/search/code"] = object{"total_count": 3, "items": list{file("ci.yml"), file("README.md"), file("NOTES.txt")}}
	args := []string{"github-searcher", "--search-type", "workflow", "--query", "access", "--limit", "1"}
	content, facts := f.facts(append(args, "--since", "2026-01-01")...)
	assertAll(t, content, "Workflow files: 1 found, 1 shown")
	assert.EqualValues(t, 1, facts["workflow_found"])
	assertAll(t, f.evidence(append(args, "--since", "2026-02-01", "--repository", "acme/app")...), "Workflow files: 0 found, 0 shown")

	f.gets["/search/code"] = object{"total_count": 9, "incomplete_results": true, "items": list{file("ci.yml"), file("b.yaml"), file("README.md")}}
	content, facts = f.facts(args...)
	assertAll(t, content, "Workflow files: at least 2 found, 1 shown", "GitHub counts 9 files of any kind and returned 3")
	assertNull(t, facts, "workflow_found")
}

// 7: without all the rules a pull request is not said to comply.
func TestGitHubReviewAnalyzer_UnreadRulesGiveNoVerdict(t *testing.T) {
	f := newGitHubFixture(t)
	f.gets[acme+"/rules/branches/main"] = refuse{403, "Denied"}
	content, facts := f.facts("github-review-analyzer")
	assertAll(t, content, "| #1 | Add the export page | alice, carol | at least 2 (branch rule) | unknown, the rules of the branch are not readable in full | 1 passed |",
		"| no, changes were still asked for by carol |", "Meet the rule: 0 of 2 merged pull requests. Unknown: 1.")
	assertNull(t, facts, "merged_prs_meeting_rule")
	assert.EqualValues(t, 1, facts["merged_prs_rule_unknown"])

	f.gets[acme+"/pulls/2/reviews"] = list{}
	f.gets[acme+"/branches"] = refuse{403, "Denied"}
	content, _ = f.facts("github-review-analyzer")
	assertAll(t, content, "| at least 1 (default) | unknown,", "| no, 0 of at least 1 approvals |", "Unknown: 1.")
	assertAll(t, f.evidence("github-permissions", "--repository", "acme/app", "--use-cache=false"), "Branches: not readable")
}

// 7: an unprotected branch can still have rules.
func TestGitHubReviewAnalyzer_ReadsTheRulesOfEveryBase(t *testing.T) {
	f := newGitHubFixture(t)
	f.gets[acme+"/pulls?state=all"].(list)[0].(object)["base"] = object{"ref": "wip"}
	f.gets[acme+"/branches/wip/protection"] = refuse{404, "Branch not protected"}
	f.gets[acme+"/rules/branches/wip"] = list{object{"type": "pull_request", "ruleset_source": "acme", "parameters": object{"required_approving_review_count": 3}}}
	content, _ := f.facts("github-review-analyzer")
	assertAll(t, content, "| 3 (branch rule) | no, 2 of 3 approvals |")
}

// 8: a skipped check did not pass.
func TestGitHubReviewAnalyzer_SeparatesSkippedChecks(t *testing.T) {
	f := newGitHubFixture(t)
	run := func(name, conclusion string) object {
		return object{"name": name, "status": "completed", "conclusion": conclusion}
	}
	path := acme + "/commits/head1/check-runs"
	for want, runs := range map[string]list{
		"| yes | 1 skipped |":                           {run("unit-tests", "skipped")},
		"| yes | 1 passed; 1 skipped; 1 neutral |":      {run("a", "success"), run("b", "skipped"), run("c", "neutral")},
		"| yes | not passed: a (failure); 1 skipped |":  {run("a", "failure"), run("b", "skipped")},
		"| yes | none ran |":                            {},
		"| yes | not passed: a (timed_out); 1 passed |": {run("a", "timed_out"), run("b", "success")},
	} {
		f.gets[path] = object{"check_runs": runs}
		assertAll(t, f.evidence("github-review-analyzer", "--repository", "acme/app", "--use-cache=false"), want)
	}
	f.gets[path] = object{"check_runs": list{run("a", "success")}}
	f.gets[acme+"/commits/head1/status"] = refuse{403, "Denied"}
	assertAll(t, f.evidence("github-review-analyzer", "--repository", "acme/app", "--use-cache=false"), "| yes | 1 passed; the rest is not readable |")
}

// 9: an update rule limits who may push.
func TestGitHubPermissions_ShowsPushLimits(t *testing.T) {
	f := newGitHubFixture(t)
	rules := acme + "/rules/branches/release%2F1"
	row := func() string {
		for line := range strings.Lines(f.evidence("github-permissions", "--repository", "acme/app", "--use-cache=false")) {
			if strings.HasPrefix(line, "| release/1 |") {
				return strings.TrimSpace(line)
			}
		}
		return ""
	}
	f.gets[rules] = list{object{"type": "update", "ruleset_source": "acme"}}
	assert.Equal(t, "| release/1 | no | 0 | none | rulesets: unless on their bypass list | blocked | allowed | those on the bypass list of the ruleset (GitHub does not name them here) |", row())
	f.gets[rules] = list{object{"type": "pull_request", "ruleset_source": "acme", "parameters": object{"required_approving_review_count": 1}}}
	assertAll(t, row(), "| a pull request is required, except for those on the bypass list of the ruleset (GitHub does not name them here) |")
	f.gets[rules] = list{
		object{"type": "workflows", "ruleset_source": "acme", "parameters": object{"workflows": list{object{"path": ".github/workflows/scan.yml"}}}},
		object{"type": "code_scanning", "ruleset_source": "acme", "parameters": object{"code_scanning_tools": list{object{"tool": "CodeQL"}}}},
	}
	assertAll(t, row(), "| code scanning by CodeQL, workflow .github/workflows/scan.yml |", "| no limit |")
	f.gets[rules] = list{}
	assertAll(t, row(), "| allowed | allowed | no limit |")
	f.gets[acme+"/branches/release%2F1/protection"] = object{"lock_branch": object{"enabled": true}}
	assertAll(t, row(), "| nobody, the branch is locked |")

	reviews := object{"required_approving_review_count": 1}
	f.gets[acme+"/branches/release%2F1/protection"] = object{"required_pull_request_reviews": reviews, "enforce_admins": object{"enabled": true}}
	assertAll(t, row(), "| nobody, a pull request is required |")
	reviews["bypass_pull_request_allowances"] = object{"users": list{object{"login": "release-bot"}}, "teams": list{}, "apps": list{}}
	assertAll(t, row(), "| a pull request is required, except for release-bot |")
	f.gets[acme+"/branches/release%2F1/protection"] = object{"required_pull_request_reviews": reviews}
	assertAll(t, row(), "| a pull request is required, except for release-bot, administrators |")
}

// Schedule and update give a searching tool the name of the task, as
// evidence generate does.
func TestSearchTools_GetTheTaskNameAsQuery(t *testing.T) {
	for _, tool := range []string{"github-searcher", "github-enhanced"} {
		f := newGitHubFixture(t)
		run, window := v010Workspace(t, f, tool)
		out, code := run("schedule", "run", "test", "--force")
		require.Equal(t, 0, code, "%s", out)
		assertAll(t, out, tool+": ok")
		assertAll(t, f.requested(), "repo%3Aacme%2Fapp+Review+is%3Aissue")
		out, code = run("evidence", "update", "--task", "ET-0001")
		require.Equal(t, 0, code, "%s", out)
		files, err := filepath.Glob(filepath.Join(window, tool+"*"))
		require.NoError(t, err)
		require.Len(t, files, 1)
		text, err := os.ReadFile(files[0])
		require.NoError(t, err)
		assertAll(t, string(text), "Query: Review", "Review access quarterly")
		records, err := os.ReadFile(filepath.Join(f.dir, "data", "docs", "evidence_collections.json"))
		require.NoError(t, err)
		assertAll(t, string(records), `"query": "Review"`)
	}
}

// A scheduled HCL scan reads the configured paths.
func TestSchedule_RunsTheHCLParser(t *testing.T) {
	f := newGitHubFixture(t)
	run, _ := v010Workspace(t, f, "terraform-hcl-parser, terraform-security-analyzer")
	require.NoError(t, os.MkdirAll(filepath.Join(f.dir, "code"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, "code", "main.tf"), []byte("resource \"aws_iam_role\" \"role\" { name = \"role\" }\n"), 0o600))
	out, code := run("schedule", "run", "test", "--force")
	require.Equal(t, 0, code, "%s", out)
	assertAll(t, out, "terraform-hcl-parser: ok", "terraform-security-analyzer: ok")
}

func TestHelp_MarksRequiredScanPaths(t *testing.T) {
	run, _ := v010Workspace(t, newGitHubFixture(t), "evidence-task-list")
	out, code := run("tool", "terraform-hcl-parser", "--help")
	require.Equal(t, 0, code, "%s", out)
	assert.Regexp(t, `--scan-paths strings +.*\(required\)`, out)
	out, code = run("tool", "terraform-hcl-parser")
	assert.Equal(t, 1, code, "%s", out)
	assertAll(t, out, `required flag(s) "scan-paths" not set`)
}

// What follows holds the findings of the recheck.

// A person's report can quote a failed collection.
func TestEvidence_KeepsAReportThatQuotesAFailure(t *testing.T) {
	run, window := v010Workspace(t, newGitHubFixture(t), "evidence-task-list")
	require.NoError(t, os.MkdirAll(window, 0o755))
	report := "# Evidence for Task ET-0001\n\n## Review of October failures\n\nThe tool logged:\n\n```\n**Resource:** Tool terraform-scanner failed: no folder\n```\n\nAlice checked the corrected list. All 45 accounts are approved.\n"
	require.NoError(t, os.WriteFile(filepath.Join(window, "report.md"), []byte(report), 0o600))
	out, code := run("evidence", "review", "ET-0001", "--window", currentQuarter())
	require.Equal(t, 0, code, "%s", out)
	assertNone(t, out, "not complete evidence")
	out, _ = run("evidence", "evaluate", "ET-0001", "--window", currentQuarter())
	assertNone(t, out, "not complete evidence")
}

// The rules of a branch that is gone are not known.
func TestGitHubReviewAnalyzer_MissingBaseGivesNoVerdict(t *testing.T) {
	f := newGitHubFixture(t)
	f.gets["/repos/acme/app"].(object)["default_branch"] = "release/1"
	f.gets[acme+"/branches"] = list{object{"name": "release/1", "protected": true}}
	content, facts := f.facts("github-review-analyzer")
	assertAll(t, content, "| at least 1 (default) | unknown, the branch main is no longer there, nor are its rules |", "Meet the rule: 0 of 2")
	assertNull(t, facts, "merged_prs_meeting_rule")
}

func TestTerraform_KnowsWhereSecretsAreStored(t *testing.T) {
	f := newTerraformFixture(t, "code", map[string]string{"main.tf": `
resource "aws_secretsmanager_secret_version" "file" {
  secret_string = templatefile("${path.module}/app.tftpl", { auth = "canary-template" })
}
resource "aws_secretsmanager_secret_version" "api" {
  secret_string = jsonencode({ key = "canary-key" })
}
resource "aws_secretsmanager_secret_version" "reference" {
  secret_string = jsonencode({ key = var.kept_reference })
}
resource "aws_ssm_parameter" "app" {
  name  = "/prod/auth"
  type  = "SecureString"
  value = "canary-parameter"
}
resource "aws_ssm_parameter" "level" {
  name  = "/prod/level"
  type  = "String"
  value = "kept-level"
}
resource "azurerm_key_vault_secret" "db" {
  name  = "kept-vault-name"
  value = "canary-vault"
}
resource "kubernetes_secret" "app" {
  data = { user = "canary-data" }
}
resource "aws_elasticache_replication_group" "cache" {
  auth_token                 = var.auth_token
  auth_token_update_strategy = "ROTATE"
}
`})
	parsed := f.evidence("terraform-hcl-parser", "--scan-paths", filepath.Join(f.dir, "code"), "--output-format", "detailed")
	for _, out := range []string{f.evidence("terraform-scanner"), parsed, f.evidence("terraform-scanner", "--output-format", "csv")} {
		assertNone(t, out, "canary-")
		assertAll(t, out, "var.kept_reference", "kept-level", "kept-vault-name", "ROTATE")
	}
	assertNone(t, parsed, "auth_token_update_strategy holds a secret")
	assertAll(t, f.evidence("terraform-scanner", "--pattern", "ROTATE"), "aws_elasticache_replication_group")
}
