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

// terraformFixture is a workspace with Terraform code below code/. Run runs a
// tool command and returns the evidence, or the output of a failure.
type terraformFixture struct {
	t   *testing.T
	dir string
}

func newTerraformFixture(t *testing.T, scanPath string, files map[string]string) *terraformFixture {
	t.Helper()
	f := &terraformFixture{t: t, dir: t.TempDir()}
	for name, content := range files {
		path := filepath.Join(f.dir, "code", name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	}
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, ".grctool.yaml"), fmt.Appendf(nil, `
storage:
  data_dir: data
evidence:
  tools:
    terraform:
      enabled: true
      scan_paths: [%q]
      include_patterns: ["*.tf"]
`, scanPath), 0o600))
	return f
}

func (f *terraformFixture) run(args ...string) (string, error) {
	f.t.Helper()
	cmd := evidenceDownloadCommand(f.t, f.dir)
	cmd.Args = append([]string{cmd.Args[0], "--config", filepath.Join(f.dir, ".grctool.yaml"), "tool"}, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return string(out) + stderr.String(), err
	}
	var envelope struct {
		OK   bool `json:"ok"`
		Data struct {
			Result string `json:"result"`
		} `json:"data"`
	}
	require.NoError(f.t, json.Unmarshal(out, &envelope), "%s", out)
	require.True(f.t, envelope.OK)
	return envelope.Data.Result, nil
}

func (f *terraformFixture) evidence(args ...string) string {
	f.t.Helper()
	out, err := f.run(args...)
	require.NoError(f.t, err, "%s", out)
	return out
}

var scannerCode = map[string]string{
	"iam.tf":          "resource \"aws_iam_role\" \"deployer\" {\n  name = \"deployer\"\n}\nresource \"aws_iam_user\" \"one_line\" { name = \"x\" }\n",
	"deep/kms.tf":     "resource \"aws_kms_key\" \"backup\" {\n  enable_key_rotation = true\n}\n\nresource \"aws_db_instance\" \"orders\" {\n  storage_encrypted = true\n}\n",
	"deep/net.tf":     "resource \"aws_security_group\" \"web\" {\n  ingress {\n    cidr_blocks = [\"10.0.0.0/8\"]\n  }\n}\n",
	".terraform/x.tf": "resource \"aws_kms_key\" \"downloaded\" {\n}\n",
}

func TestTerraformScanner_AppliesEverySelection(t *testing.T) {
	// The scan path is a pattern, as the default one is.
	for _, scanPath := range []string{"code", "code/**/*.tf"} {
		f := newTerraformFixture(t, scanPath, scannerCode)
		names := func(args ...string) string {
			t.Helper()
			var report struct {
				Results []struct {
					Type  string `json:"resource_type"`
					Name  string `json:"resource_name"`
					Start int    `json:"line_start"`
					End   int    `json:"line_end"`
				} `json:"results"`
			}
			require.NoError(t, json.Unmarshal([]byte(f.evidence(append([]string{"terraform-scanner"}, args...)...)), &report))
			var list []string
			for _, r := range report.Results {
				list = append(list, fmt.Sprintf("%s.%s:%d-%d", r.Type, r.Name, r.Start, r.End))
			}
			return strings.Join(list, " ")
		}
		const role, user, kms, db, group = "aws_iam_role.deployer:1-3", "aws_iam_user.one_line:4-4", "aws_kms_key.backup:1-3", "aws_db_instance.orders:5-7", "aws_security_group.web:1-5"
		assert.Equal(t, strings.Join([]string{db, role, user, kms, group}, " "), names())
		assert.Equal(t, role+" "+kms, names("--resource-types", "aws_iam_role,aws_kms_key"))
		assert.Equal(t, role+" "+user, names("--resource-types", "aws_iam_*"))
		assert.Equal(t, db+" "+kms, names("--pattern", "ENCRYPT|kms"))
		assert.Equal(t, group, names("--pattern", `10\.0\.0\.0/8`))
		assert.Equal(t, db+" "+kms, names("--control-hint", "cc6.8"))
		assert.Equal(t, kms, names("--control-hint", "CC6.8", "--pattern", "rotation"))
		assert.Equal(t, db+" "+role, names("--max-results", "2"))
		assert.Equal(t, "", names("--resource-types", "aws_iam_role", "--pattern", "kms"))
	}
}

func TestTerraformScanner_SaysWhatIsMissing(t *testing.T) {
	f := newTerraformFixture(t, "code", scannerCode)
	for _, format := range []string{"json", "csv", "markdown"} {
		none := f.evidence("terraform-scanner", "--pattern", "nothing-like-this", "--output-format", format)
		assertAll(t, none, "No Terraform resources found matching the criteria.", "Files read: 3", "pattern: nothing-like-this")
		assertNone(t, none, "deployer")
		assertAll(t, f.evidence("terraform-scanner", "--max-results", "1", "--output-format", format), "INCOMPLETE: 1 of 5 matches are shown")
	}
	assertAll(t, f.evidence("terraform-scanner", "--output-format", "markdown", "--use-cache=false"), "lines 5-7", "storage_encrypted")

	// A file that cannot be read in full is named next to the results.
	require.NoError(t, os.WriteFile(filepath.Join(f.dir, "code", "broken.tf"), []byte("resource \"aws_vpc\" \"open\" {\n"), 0o600))
	assertAll(t, f.evidence("terraform-scanner", "--output-format", "csv"), "# NOT READ: ", "broken.tf: the block that starts at line 1 has no end", "deployer")

	for want, args := range map[string][]string{
		"not a regular expression": {"--pattern", "["},
		"max-results":              {"--max-results", "0"},
		"1000":                     {"--max-results", "1001"},
		"output":                   {"--output-format", "xml"},
	} {
		out, err := f.run(append([]string{"terraform-scanner"}, args...)...)
		require.Error(t, err, "%s", out)
		assert.Contains(t, strings.ReplaceAll(out, "_", "-"), want)
	}
	out, err := newTerraformFixture(t, "elsewhere", scannerCode).run("terraform-scanner")
	require.Error(t, err, "%s", out)
	assertAll(t, out, "no Terraform file could be read", "elsewhere")
}

const riskyCode = `
variable "open_to" { default = "10.0.0.0/8" }
variable "db_password" { default = "variable-pa55" }

resource "aws_security_group" "web" {
  name = "web"
  ingress {
    from_port   = 22
    to_port     = 22
    cidr_blocks = ["0.0.0.0/0"]
  }
  egress {
    from_port   = 0
    to_port     = 0
    cidr_blocks = ["0.0.0.0/0"]
  }
}

resource "aws_security_group" "office" {
  ingress {
    cidr_blocks = [var.open_to]
  }
}

resource "aws_db_instance" "orders" {
  storage_encrypted      = false
  multi_az               = false
  password               = "literal-pa55"
  vpc_security_group_ids = [aws_security_group.web.id]
}

resource "aws_db_instance" "safe" {
  storage_encrypted       = true
  multi_az                = true
  backup_retention_period = 7
  password                = var.db_password
  depends_on              = [module.network]
}

resource "aws_iam_policy" "admin" {
  policy = jsonencode({ Statement = [{ Effect = "Allow", Action = "*", Resource = "*" }] })
}

data "aws_iam_policy_document" "reader" {
  statement {
    actions   = ["s3:GetObject"]
    resources = ["*"]
  }
}

module "network" {
  source = "./network"
}

import {
  to = aws_db_instance.safe
  id = "x"
}
`

func TestTerraformHCLParser_FindsWhatTheCodeSays(t *testing.T) {
	f := newTerraformFixture(t, "code", map[string]string{"main.tf": riskyCode})
	code := filepath.Join(f.dir, "code")

	security := f.evidence("terraform-hcl-parser", "security", code)
	assertAll(t, security,
		"[high] Inbound traffic is open to every address", "cidr_blocks has 0.0.0.0/0 for ports 22 to 22", "main.tf:5",
		"Not decided: Inbound traffic is open to every address", "var.open_to",
		"[high] Data is not encrypted at rest", "storage_encrypted = false",
		"[high] Policy allows every action", "aws_iam_policy.admin",
		"[high] Secret is written in the code", "password holds a secret", "## Checks")
	assertNone(t, security, "pa55", "aws_db_instance.safe", "aws_iam_policy_document.reader", "for ports 0", "No security findings detected")

	network := f.evidence("terraform-hcl-parser", "security", "--controls", "CC6.6", code)
	assertAll(t, network, "Inbound traffic is open")
	assertNone(t, network, "Policy allows every action", "not encrypted")

	topology := f.evidence("terraform-hcl-parser", "topology", code)
	assertAll(t, topology,
		"| aws_db_instance.orders | single | multi_az = false |", "| aws_db_instance.safe | redundant | multi_az = true |",
		"| aws_db_instance.orders | aws_security_group.web | vpc_security_group_ids |",
		"| aws_db_instance.safe | module.network | depends_on |")

	summary := f.evidence("terraform-hcl-parser", "analyze", code)
	assertAll(t, summary, "**Total Resources:** 5", "**Module Calls:** 1", "| aws_db_instance | 2 |", "## High Availability", "## Security Findings")
	detailed := f.evidence("terraform-hcl-parser", "--scan-paths", filepath.Join(code, "**", "*.tf"), "--output-format", "detailed", "--include-modules=false", "--analyze-security=false", "--analyze-ha=false")
	assertAll(t, detailed, `"from_port": 22`, `"aws_iam_policy_document"`, `"not_read": []`, "(redacted)")
	assertNone(t, detailed, "pa55", "ha_analysis", `"source": "./network"`, `"checks"`)
	require.True(t, json.Valid([]byte(detailed)))
}

func TestTerraformHCLParser_SaysWhatItCouldNotRead(t *testing.T) {
	f := newTerraformFixture(t, "code", map[string]string{"main.tf": riskyCode, "broken.tf": "resource \"aws_vpc\" \"x\" {\n  cidr = = 1\n}\n"})
	code := filepath.Join(f.dir, "code")
	for _, args := range [][]string{{"validate", code}, {"security", code}, {"analyze", code}, {"topology", code}} {
		assertAll(t, f.evidence(append([]string{"terraform-hcl-parser"}, args...)...), "broken.tf:2: ")
	}
	for want, path := range map[string]string{"no such file": filepath.Join(code, "missing"), "no .tf file found": t.TempDir()} {
		out, err := f.run("terraform-hcl-parser", "validate", path)
		require.Error(t, err, "%s", out)
		assert.Contains(t, out, want)
	}
}

// Evidence goes to auditors, so a secret in the code must not go with it.
func TestTerraformScanner_LeavesSecretsOut(t *testing.T) {
	f := newTerraformFixture(t, "code", map[string]string{"main.tf": `
resource "aws_db_instance" "orders" {
  username     = "orders_admin"
  password     = "canary-1"
  policy_token = "canary-2"
  api_keys     = ["canary-3"]
  tags         = { access_key = "canary-4" }
  master_password = var.db_password
  user_data = <<-X
    export DB_PASSWORD=canary-5
  X
}
`})
	for _, format := range []string{"csv", "markdown"} {
		out := f.evidence("terraform-scanner", "--output-format", format, "--use-cache=false")
		assertAll(t, out, "orders_admin", "(redacted)", "var.db_password")
		assertNone(t, out, "canary-")
	}
}

func TestTerraformScanner_FailsWithoutTerraformFiles(t *testing.T) {
	f := newTerraformFixture(t, "code", map[string]string{"notes.txt": "nothing here"})
	out, err := f.run("terraform-scanner")
	require.Error(t, err, "%s", out)
	assert.Contains(t, out, "no Terraform file found in")
}
