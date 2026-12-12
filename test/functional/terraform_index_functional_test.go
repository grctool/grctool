// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every terraform-index subcommand works in a configured workspace.
func TestTerraformIndex_AllSubcommands(t *testing.T) {
	dir := providerFreeWorkspace(t)
	write := func(name, body string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600))
	}
	write("terraform/main.tf", "resource \"aws_kms_key\" \"logs\" {\n  enable_key_rotation = true\n}\n")
	write("extra/more.tf", "resource \"aws_s3_bucket\" \"audit\" {\n  bucket = \"audit\"\n}\n")
	config, err := os.ReadFile(filepath.Join(dir, ".grctool.yaml"))
	require.NoError(t, err)
	write(".grctool.yaml", string(config)+"evidence:\n  tools:\n    terraform:\n      enabled: true\n      scan_paths: [\"terraform\"]\n")

	assert.Contains(t, mustRun(t, dir, "terraform-index", "status"), "No index found")
	out := mustRun(t, dir, "terraform-index", "build")
	assert.Contains(t, out, "Total Resources: 1")
	assert.FileExists(t, filepath.Join(dir, ".cache", "terraform", "index.json.gz"))
	assert.Contains(t, mustRun(t, dir, "terraform-index", "status"), "Index exists")
	assert.Contains(t, mustRun(t, dir, "terraform-index", "query", "--resource-type", "aws_kms_key"), "Found 1 resources")
	assert.Contains(t, mustRun(t, dir, "terraform-index", "validate"), "validation passed")
	assert.Contains(t, mustRun(t, dir, "terraform-index", "clear", "--yes"), "cleared")
	assert.Contains(t, mustRun(t, dir, "terraform-index", "status"), "No index found")

	copyPath := filepath.Join(dir, "copy.json.gz")
	out = mustRun(t, dir, "terraform-index", "build", "--paths", "extra", "--output", copyPath)
	assert.Contains(t, out, "Total Resources: 2")
	assert.FileExists(t, copyPath)
}
