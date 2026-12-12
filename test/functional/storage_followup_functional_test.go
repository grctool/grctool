// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestStorageFollowup_LinkedTopLevelFolders(t *testing.T) {
	for _, name := range []string{"data", "data/evidence", "data/docs"} {
		t.Run(name, func(t *testing.T) {
			dir, window := layoutWorkspace(t)
			link := filepath.Join(dir, name)
			other := filepath.Join(t.TempDir(), "linked")
			require.NoError(t, os.MkdirAll(link, 0o700))
			require.NoError(t, os.Rename(link, other))
			require.NoError(t, os.Symlink(other, link))
			mustRun(t, dir, "tool", "evidence-writer", "--task-ref", "ET-0001", "--title", "Review notes", "--content", "# Reviewed")
			mustRun(t, dir, "evidence", "update", "--period", "now", "--task", "ET-0001")
			mustRun(t, dir, "evidence", "review", "ET-0001")
			mustRun(t, dir, "evidence", "package", "--period", "now", "--output", "evidence.zip")
			mustRun(t, dir, "sync", "validate")
			written, err := filepath.Glob(filepath.Join(dir, "data", "evidence", "ET-0001", window, "01_*.md"))
			require.NoError(t, err)
			require.Len(t, written, 1)
		})
	}
}
