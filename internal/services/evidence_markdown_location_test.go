// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package services

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/grctool/grctool/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEvidenceMarkdownKeepsPreviouslyWrittenLocation(t *testing.T) {
	ws := t.TempDir()
	dataDir := filepath.Join(ws, "data")
	oldDir := filepath.Join(ws, "docs", "evidence_tasks", "markdown")
	require.NoError(t, os.MkdirAll(oldDir, 0o755))
	oldFile := filepath.Join(oldDir, "task.md")
	require.NoError(t, os.WriteFile(oldFile, []byte("# old\n"), 0o644))

	cfg := &config.Config{}
	cfg.Storage.DataDir = dataDir
	ds := NewDocumentService(cfg)

	assert.Equal(t, oldFile, ds.GetDocumentPath(EvidenceTaskDocument, "task.md"))
	require.NoError(t, ds.GenerateDocument(EvidenceTaskDocument, "task.md", "# updated\n"))
	dup := filepath.Join(dataDir, "docs", "evidence_tasks", "markdown", "task.md")
	_, err := os.Stat(dup)
	assert.True(t, os.IsNotExist(err))
	body, err := os.ReadFile(oldFile)
	require.NoError(t, err)
	assert.Contains(t, string(body), "updated")

	require.NoError(t, os.MkdirAll(filepath.Dir(dup), 0o755))
	require.NoError(t, os.WriteFile(dup, []byte("# duplicate\n"), 0o644))
	warning := captureStderr(t, func() {
		require.NoError(t, ds.GenerateDocument(EvidenceTaskDocument, "task.md", "# once\n"))
	})
	kept, err := os.ReadFile(dup)
	require.NoError(t, err)
	assert.Equal(t, "# duplicate\n", string(kept))
	body, err = os.ReadFile(oldFile)
	require.NoError(t, err)
	assert.Contains(t, string(body), "once")
	assert.NotContains(t, string(body), "duplicate")
	assert.Contains(t, warning, dup)
	assert.Contains(t, warning, oldFile)

	require.NoError(t, os.WriteFile(dup, body, 0o644))
	warning = captureStderr(t, func() {
		require.NoError(t, ds.GenerateDocument(EvidenceTaskDocument, "task.md", "# once\n"))
	})
	_, err = os.Stat(dup)
	assert.True(t, os.IsNotExist(err))
	assert.NotContains(t, warning, "left")

	// A copy that still matches the file about to be replaced is the old text.
	previous, err := os.ReadFile(oldFile)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(dup, previous, 0o644))
	require.NoError(t, ds.GenerateDocument(EvidenceTaskDocument, "task.md", "# replaced\n"))
	_, err = os.Stat(dup)
	assert.True(t, os.IsNotExist(err))
	body, err = os.ReadFile(oldFile)
	require.NoError(t, err)
	assert.Contains(t, string(body), "replaced")

	require.NoError(t, ds.GenerateDocument(EvidenceTaskDocument, "fresh.md", "# fresh\n"))
	_, err = os.Stat(filepath.Join(dataDir, "docs", "evidence_tasks", "markdown", "fresh.md"))
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(oldDir, "fresh.md"))
	assert.True(t, os.IsNotExist(err))

	require.NoError(t, ds.GenerateDocument(PolicyDocument, "pol.md", "# pol\n"))
	_, err = os.Stat(filepath.Join(dataDir, "docs", "policies", "markdown", "pol.md"))
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(ws, "docs", "policies", "markdown", "pol.md"))
	assert.True(t, os.IsNotExist(err))

	abs := filepath.Join(ws, "custom-md")
	cfg.Storage.Paths.EvidenceTasksMarkdown = abs
	ds = NewDocumentService(cfg)
	require.NoError(t, ds.GenerateDocument(EvidenceTaskDocument, "abs.md", "# abs\n"))
	_, err = os.Stat(filepath.Join(abs, "abs.md"))
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(oldDir, "abs.md"))
	assert.True(t, os.IsNotExist(err))
	_, err = os.Stat(filepath.Join(dataDir, "docs", "evidence_tasks", "markdown", "abs.md"))
	assert.True(t, os.IsNotExist(err))
}

func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stderr
	reader, writer, err := os.Pipe()
	require.NoError(t, err)
	os.Stderr = writer
	fn()
	require.NoError(t, writer.Close())
	os.Stderr = old
	var buf bytes.Buffer
	_, err = io.Copy(&buf, reader)
	require.NoError(t, err)
	return buf.String()
}
