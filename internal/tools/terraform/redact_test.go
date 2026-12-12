// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package terraform

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRedactLine(t *testing.T) {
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
		`  credentials {`:                          `  credentials {`,
	} {
		assert.Equal(t, want, redactLine(line))
	}
}
