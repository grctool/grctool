// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package terraform

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func scanText(t *testing.T, code string) ([]string, map[string]interface{}, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "main.tf")
	require.NoError(t, os.WriteFile(path, []byte(code), 0o600))
	found, err := newTestAnalyzer(t).scanBlocks(path, "resource", nil)
	var names []string
	settings := map[string]interface{}{}
	for _, one := range found {
		names = append(names, one.ResourceName)
		settings = one.Configuration
	}
	return names, settings, err
}

func TestScanBlocks_KeepsTheFormOfValues(t *testing.T) {
	_, got, err := scanText(t, `resource "aws_x" "a" {
  name    = "web#1" # the name
  enabled = true    // on
  port    = 443     /* https */
  subnets = [var.a, "b"]
  policy  = jsonencode({
    Action = "*"
    odd-key = 1
  })
  tags = { team = "ops", env = "prod" }
  ingress { cidr_blocks = ["0.0.0.0/0"] }
  script = <<-EOT
    other=1
    access granted
  EOT
  ref = "${var.a}-x"
}
`)
	require.NoError(t, err)
	content := got["_content"].(string)
	assert.Contains(t, content, `name    = "web#1" # the name`)
	assert.True(t, strings.HasSuffix(content, "x\"\n}\n"), content)
	delete(got, "_content")
	assert.Equal(t, map[string]interface{}{
		"resource_reference": "aws_x.a", "name": "web#1", "enabled": "true", "port": "443", "subnets": `[var.a, "b"]`,
		"policy": "jsonencode({", "Action": "*", "tags": `{ team = "ops", env = "prod" }`, "cidr_blocks": `["0.0.0.0/0"]`,
		"script": "<<-EOT", "ref": "${var.a}-x", "security_config": "policy  = jsonencode({\naccess granted",
	}, got)
}

func TestScanBlocks_ReadsOnlyWholeBlocks(t *testing.T) {
	for code, want := range map[string]string{
		"/*\nresource \"a\" \"old\" { name = \"x\" }\n*/\nresource \"a\" \"two\" { name = \"b\" }\n":                          "two",
		"# resource \"a\" \"old\" {\nresource \"a\" \"one\" { name = \"}\" } # {\nresource \"a\" \"two\" { name = \"b{\" }\n": "one two",
		"resource \"a\" \"one\" {\n  x = <<X\nresource \"a\" \"no\" {\n}\nX\n}\n":                                             "one",
		"resource \"a\" \"one\"\n{\n}\n":                                                            " | Invalid block definition",
		"resource \"a\" \"one\" { name = }\n":                                                       " | line 1: Invalid expression",
		"resource \"a\" \"one\" {}\nresource \"a\" {\n}\n":                                          "one | line 2: a resource block needs 2 names and has 1",
		"resource \"a\" \"one\" {}\nresource \"a\" \"b\" {\n x = = 1\n}\nresource \"a\" \"c\" {}\n": "one | line 3: ",
		"resource \"a\" \"one\" {}\nresource \"a\" \"b\" {\n":                                       "one | the block that starts at line 2 has no end",
	} {
		names, _, err := scanText(t, code)
		names = []string{strings.Join(names, " ")}
		wantNames, problem, broken := strings.Cut(want, " | ")
		assert.Equal(t, wantNames, names[0], code)
		if broken {
			assert.ErrorContains(t, err, problem, code)
		} else {
			assert.NoError(t, err, code)
		}
	}
}

// Each value that starts with canary is a secret. Each with keep is not.
func TestClean_TakesOutSecretsAsAWhole(t *testing.T) {
	const code = `resource "aws_x" "a" {
  secret_string = <<DATA
canary-a
  canary-b
DATA
  password = join("", [
    "canary-c",
    "canary-d",
  ])
  db_password     = var.x == "keep-1" ? "canary-e" : var.y
  client_secret   = "${var.keep_2}:canary-f"
  admin_password  = 12345678
  api_key         = base64encode("canary-g")
  token           = "canary-h" # keep-3
  access_token    = lookup(var.keep_4, "keep-5", "canary-i")
  private_key     = file("keep-6.pem")
  user_password   = jsondecode(data.x.keep_7.secret_string)["keep-8"]
  root_password   = random_password.keep_9[0].result
  password_wo     = "${var.keep_10}"
  secrets         = [{ name = "keep-11", valueFrom = "arn:keep-12" }, { name = "B", value = "canary-j" }]
  credentials     = { provider = "keep-13", admin = "canary-k", password = { old = "canary-l" } }
  env = jsonencode([
    { name = "DB_PASSWORD", kind = "keep-14", value = "canary-m" },
    { name = "LEVEL", value = "keep-15" },
  ])
  environment {
    value = "canary-n"
    type  = "keep-16"
    name  = "API_TOKEN"
  }
  definitions = <<JSON
[{"name": "SESSION_SECRET", "type": "keep-17", "value": "canary-o"}, {"secrets": {"db": "canary-p"}}]
JSON
  manifest = <<YAML
env:
  - name: DB_PASSWORD
    value: canary-q
  - name: MODE
    value: keep-18
YAML
  # password = "canary-r"
  /* token: canary-s */
}
`
	file := parseSource([]byte(code), "main.tf")
	require.NoError(t, file.problem())
	out := file.clean(0, len(code))
	assert.NotContains(t, out, "canary")
	assert.NotContains(t, out, "12345678")
	// 1, 2, 4 and 5 are inside a value that goes as a whole.
	for _, i := range []int{3, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18} {
		assert.Regexp(t, `keep[-_]`+strconv.Itoa(i)+`\b`, out)
	}
	assert.Equal(t, strings.Count(code, "\n"), strings.Count(out, "\n"), out)

	config := file.readBody(file.blocks[0].Body)
	text := ""
	for _, key := range sortedKeys(config) {
		text += key + "=" + fmt.Sprint(config[key]) + "\n"
	}
	assert.NotContains(t, text, "canary", text)
	assert.NotContains(t, text, "12345678")
}

func TestHarmless(t *testing.T) {
	for _, keep := range []string{
		`http_tokens = "required"`, `http_tokens = "optional" # why`, `token_validity = 3600`, `access_token = "hours"`, `access_token_validity = "60"`,
		`token_ttl = "15m"`, `refresh_token_rotation = "enabled"`, `secret_rotation_days = "90"`, `password_reset_required = true`,
		`get_password_data = false`, `max_session_token = 5`, `api_key_source = "HEADER"`, `password_minimum_age = "1"`, `secret_rotation_interval = "P30D"`,
		`http_put_response_hop_limit = 2`, `password_encryption = "scram-sha-256"`, `secret_kms_key_id = "alias/x"`, `token = null`,
	} {
		assert.Equal(t, keep, redactText(keep))
		name, value, _ := strings.Cut(keep, " = ")
		file := parseSource([]byte("locals {\n  "+keep+"\n}\n"), "x.tf")
		assert.Contains(t, file.clean(0, len(file.text)), keep)
		assert.NotEqual(t, redacted, redact(name, strings.Trim(strings.TrimSuffix(value, " # why"), `"`)))
	}
	for _, secret := range []string{
		`password = "required"`, `password = 123456`, `db_password = "15m"`, `secret = "enabled"`, `api_key = "123456"`, `token = "8472839402"`,
		`http_tokens = "hunter2"`, `token_ttl = "hunter2"`, `user_password = "12345678"`, `secret_key_rotation = "abcdef"`, `max_password = "777777"`,
	} {
		file := parseSource([]byte("locals {\n  "+secret+"\n}\n"), "x.tf")
		assert.Contains(t, file.clean(0, len(file.text)), redacted, secret)
		assert.Contains(t, redactText(secret), redacted, secret)
		name, value, _ := strings.Cut(secret, " = ")
		assert.Equal(t, redacted, redact(name, strings.Trim(value, `"`)), secret)
	}
	assert.Equal(t, redacted, redact("password", 123456))
	assert.Equal(t, 3600, redact("token_validity", 3600))
}
