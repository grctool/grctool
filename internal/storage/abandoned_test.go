// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grctool/grctool/internal/domain"
)

func TestSavingRemovesOnlyWhatAnEndedCommandLeft(t *testing.T) {
	store, dir := awkwardStore(t)
	folder := filepath.Join(dir, "docs", "controls", "json")
	old := time.Now().Add(-2 * time.Hour)
	place := func(name string, changed time.Time) string {
		path := filepath.Join(folder, name)
		require.NoError(t, os.WriteFile(path, []byte("{"), 0o600))
		require.NoError(t, os.Chtimes(path, changed, changed))
		return path
	}
	leftover := place("AC1_2_B.json.123456.tmp", old)
	kept := []string{
		place("AC1_2_B.json.654321.tmp", time.Now().Add(-30*time.Minute)),
		place("mine.tmp", old), place("notes.json.bak.tmp", old), place("AC1_2_B.json.1.tmp.txt", old), place("broken.json", old),
	}
	target := place("target.txt", old)
	linked := filepath.Join(folder, "link.json.1.tmp")
	require.NoError(t, os.Symlink(target, linked))
	require.NoError(t, os.Mkdir(filepath.Join(folder, "folder.json.1.tmp"), 0o700))
	other := filepath.Join(dir, "docs", "policies", "json", "A.json.1.tmp")
	require.NoError(t, os.WriteFile(other, nil, 0o600))
	require.NoError(t, os.Chtimes(other, old, old))

	_, err := store.GetAllControls()
	require.NoError(t, err)
	assert.FileExists(t, leftover, "reading removes nothing")
	require.NoError(t, store.SaveControl(&domain.Control{ID: "2", ReferenceID: "AC1", Name: "B"}))

	assert.NoFileExists(t, leftover)
	for _, path := range append(kept, target, linked, other) {
		assert.FileExists(t, path)
	}
	assert.DirExists(t, filepath.Join(folder, "folder.json.1.tmp"))
}
