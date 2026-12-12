// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/grctool/grctool/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRenderCommandTree_ListsRegisteredCommands(t *testing.T) {
	tree := renderCommandTree(rootCmd)
	require.NotEmpty(t, tree)
	assert.Contains(t, tree, "`grctool config init`")
	assert.Contains(t, tree, "`grctool config show`")
	assert.Contains(t, tree, "`grctool tool terraform-scanner`")
	assert.Contains(t, tree, "`grctool auth status`")
	assert.NotContains(t, tree, "terraform-security-indexer")
	assert.NotContains(t, tree, "terraform-atmos-analyzer")
}

func TestWriteMergedClaudeMd_AppendsMarkedBlockToUnmarkedNotes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "CLAUDE.md")
	original := "USER NOTES KEEP ME\n"
	require.NoError(t, os.WriteFile(path, []byte(original), 0o644))
	cfg := &config.Config{Storage: config.StorageConfig{DataDir: "./data"}}

	note, err := writeMergedClaudeMd(path, cfg)
	require.NoError(t, err)
	assert.Empty(t, note)
	text, readErr := os.ReadFile(path)
	require.NoError(t, readErr)
	body := string(text)
	assert.True(t, strings.HasPrefix(body, original))
	assert.Equal(t, 1, strings.Count(body, claudeMdStartMarker))
	assert.Equal(t, 1, strings.Count(body, claudeMdEndMarker))
	assert.Contains(t, body, "USER NOTES KEEP ME")
}

func TestWriteMergedClaudeMd_ReplacesOneMarkerPair(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "CLAUDE.md")
	cfg := &config.Config{Storage: config.StorageConfig{DataDir: "./data"}}
	original := "BEFORE\n" + claudeMdStartMarker + "\nold\n" + claudeMdEndMarker + "\nAFTER\n"
	require.NoError(t, os.WriteFile(path, []byte(original), 0o644))

	note, err := writeMergedClaudeMd(path, cfg)
	require.NoError(t, err)
	assert.Empty(t, note)
	text, readErr := os.ReadFile(path)
	require.NoError(t, readErr)
	body := string(text)
	assert.True(t, strings.HasPrefix(body, "BEFORE\n"))
	assert.True(t, strings.HasSuffix(body, "AFTER\n"))
	assert.Equal(t, 1, strings.Count(body, claudeMdStartMarker))
	assert.Equal(t, 1, strings.Count(body, claudeMdEndMarker))
	assert.NotContains(t, body, "old\n")
}

func TestWriteMergedClaudeMd_RejectsAmbiguousMarkers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "CLAUDE.md")
	cfg := &config.Config{Storage: config.StorageConfig{DataDir: "./data"}}
	original := "before\n" + claudeMdStartMarker + "\nold\nAFTER-KEEP\n"
	require.NoError(t, os.WriteFile(path, []byte(original), 0o644))

	_, err := writeMergedClaudeMd(path, cfg)
	require.Error(t, err)
	text, readErr := os.ReadFile(path)
	require.NoError(t, readErr)
	assert.Equal(t, original, string(text))
	assert.Contains(t, string(text), "AFTER-KEEP")
}

func TestWriteMergedClaudeMd_BacksUpLegacyGuide(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "CLAUDE.md")
	cfg := &config.Config{Storage: config.StorageConfig{DataDir: "./data"}}
	var b strings.Builder
	for _, heading := range legacyGuideHeadings {
		b.WriteString(heading)
		b.WriteString("\nbody\n")
	}
	b.WriteString("USER ADDITION STAYS IN THE BACKUP\n")
	original := b.String()
	require.NoError(t, os.WriteFile(path, []byte(original), 0o644))

	note, err := writeMergedClaudeMd(path, cfg)
	require.NoError(t, err)
	assert.Contains(t, note, path+".bak")
	backup, readErr := os.ReadFile(path + ".bak")
	require.NoError(t, readErr)
	assert.Equal(t, original, string(backup))
	text, readErr := os.ReadFile(path)
	require.NoError(t, readErr)
	assert.Contains(t, string(text), claudeMdStartMarker)
	assert.NotContains(t, string(text), "USER ADDITION STAYS IN THE BACKUP")
}

func TestWriteMergedClaudeMd_RefusesSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "outside.md")
	original := "ONLY USER\n"
	require.NoError(t, os.WriteFile(target, []byte(original), 0o644))
	path := filepath.Join(dir, "CLAUDE.md")
	require.NoError(t, os.Symlink(target, path))
	cfg := &config.Config{Storage: config.StorageConfig{DataDir: "./data"}}

	_, err := writeMergedClaudeMd(path, cfg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "symbolic link")
	body, readErr := os.ReadFile(target)
	require.NoError(t, readErr)
	assert.Equal(t, original, string(body))
	info, statErr := os.Lstat(path)
	require.NoError(t, statErr)
	assert.NotEqual(t, 0, info.Mode()&os.ModeSymlink)
}

func TestWriteMergedClaudeMd_BacksUpOlderGeneratedGuides(t *testing.T) {
	for _, name := range []string{"claude-v0.0.5.md", "claude-7f36e12.md"} {
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("..", "test", "functional", "testdata", name))
			require.NoError(t, err)
			for _, addition := range []string{"", "\nUSER ADDITION STAYS IN THE BACKUP\n"} {
				dir := t.TempDir()
				path := filepath.Join(dir, "CLAUDE.md")
				original := string(raw) + addition
				require.NoError(t, os.WriteFile(path, []byte(original), 0o644))
				cfg := &config.Config{Storage: config.StorageConfig{DataDir: "./data"}}

				note, err := writeMergedClaudeMd(path, cfg)
				require.NoError(t, err)
				assert.Contains(t, note, path+".bak")
				backup, readErr := os.ReadFile(path + ".bak")
				require.NoError(t, readErr)
				assert.Equal(t, original, string(backup))
				text, readErr := os.ReadFile(path)
				require.NoError(t, readErr)
				assert.Contains(t, string(text), claudeMdStartMarker)
				assert.NotContains(t, string(text), "USER ADDITION STAYS IN THE BACKUP")
				assert.Equal(t, 1, strings.Count(string(text), "PROJECT OVERVIEW"))
			}
		})
	}
}
