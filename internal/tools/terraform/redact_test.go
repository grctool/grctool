// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package terraform

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRedactText(t *testing.T) {
	for line, want := range map[string]string{
		`  password = "hunter2"`:                   `  password = "(redacted)"`,
		`  api_tokens = ["one", "two"]`:            `  api_tokens = (redacted)`,
		`DB_PASSWORD=hunter2`:                      `DB_PASSWORD=(redacted)`,
		`export DB_PASSWORD=hunter2`:               `export DB_PASSWORD=(redacted)`,
		`  password = calm.river`:                  `  password = (redacted)`,
		`  tags = { api_token = "hunter2" }`:       `  tags = { api_token = "(redacted)" }`,
		`  password = var.db_password`:             `  password = var.db_password`,
		`  password = random_password.main.result`: `  password = random_password.main.result`,
		`  password = "${var.db_password}"`:        `  password = "${var.db_password}"`,
		`  secret_arn = "arn:aws:x"`:               `  secret_arn = "arn:aws:x"`,
		`  storage_encrypted = true`:               `  storage_encrypted = true`,
		`  user = "AKIAIOSFODNN7EXAMPLE"`:          `  user = "(redacted)"`,
		`  KEY = "sk_live_abcdefgh1"`:              `  KEY = "(redacted)"`,
		`curl -H "Authorization: Bearer abc" x`:    `curl -H "Authorization: Bearer (redacted)" x`,
		`  url = "postgres://u:p4ss@h:5432/db"`:    `  url = "postgres://u:(redacted)@h:5432/db"`,
		`  url = "postgres://u:${var.pw}@h/db"`:    `  url = "postgres://u:${var.pw}@h/db"`,
		`  url = "https://h:8080/a@b"`:             `  url = "https://h:8080/a@b"`,
		`docker run -e DB_PASSWORD=x1 app`:         `docker run -e DB_PASSWORD=(redacted) app`,
		`  password=var.db_password`:               `  password=var.db_password`,
		`  { name = "API_TOKEN", value = "abc" }`:  `  { name = "API_TOKEN", value = "(redacted)" }`,
		`  { name = "LEVEL", value = "debug" }`:    `  { name = "LEVEL", value = "debug" }`,
		`  credentials {`:                          `  credentials {`,
	} {
		assert.Equal(t, want, redactText(line))
	}
}

func TestRedactText_SpansLines(t *testing.T) {
	key := "a = <<EOT\n-----BEGIN RSA PRIVATE KEY-----\nMIIabc\nMIIdef\n-----END RSA PRIVATE KEY-----\nEOT\nexport DB_PASSWORD=x1\n"
	assert.Equal(t, "a = <<EOT\n(redacted)\n\n\n\nEOT\nexport DB_PASSWORD=(redacted)\n", redactText(key))
	assert.Equal(t, "name  = \"DB_PASSWORD\"\nvalue = \"(redacted)\"", redactText("name  = \"DB_PASSWORD\"\nvalue = \"x1\""))
	assert.Equal(t, map[string]interface{}{"name": "DB_PASSWORD", "value": redacted},
		redact("environment", map[string]interface{}{"name": "DB_PASSWORD", "value": "x1"}))
}
