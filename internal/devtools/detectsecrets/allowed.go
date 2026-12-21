// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package main

// madeUp lists the values in each file that look like credentials and are not.
// A value counts only in its file, and only whole.
var madeUp = map[string][]string{
	".ddx/library/mcp-servers/servers/postgres.yml":                 {"password"},
	"cmd/config_show_test.go":                                       {"DSN-PASSWORD"},
	"example_google_credentials.json":                               {"YOUR_PRIVATE_KEY_HERE"},
	"internal/devtools/detectsecrets/main_test.go":                  {"` + pass + `", "\" + pass + \"", "testing-` + `12345", "hunter2` + `hunter2", "\"+value+\"", "\"+value+\"1"},
	"internal/logger/logger_extended_test.go":                       {"s3cret-token-value-9f3a"},
	"internal/providers/factory_test.go":                            {"not-a-secret"},
	"internal/providers/register/register_test.go":                  {"super-secret-value"},
	"internal/services/templates/submission-process.tmpl":           {"your-password"},
	"internal/tools/terraform/redact_test.go":                       {"(redacted)", "p4ss", "AKIAIOSFODNN7" + "EXAMPLE", "MIIabc", "  password = var.db_password", "  password=var.db_password"},
	"internal/tools/terraform/source_test.go":                       {"canary-r", "required", "12345678"},
	"internal/tugboat/controls_test.go":                             {"tb-secret-token-9f8e7d6c5b4a3210"},
	"internal/tugboat/evidence_submission_test.go":                  {"testpass"},
	"internal/tugboat/httptest_test.go":                             {"testpass"},
	"test/fixtures/terraform/basic/encryption.tf":                   {"change-me-in-production"},
	"test/fixtures/terraform/compliance_gaps/missing_encryption.tf": {"insecure-password"},
	"test/functional/lane_c_fixes_functional_test.go":               {"DSN-PASSWORD"},
	"test/functional/terraform_tools_functional_test.go":            {"literal-pa55", "canary-1"},
	"test/functional/v010_review_functional_test.go":                {"(redacted)"},
	"test/integration/evidence_integration_test.go":                 {"securepassword"},
	"test/integration/terraform_integration_test.go":                {"password123", "securepassword"},
}
