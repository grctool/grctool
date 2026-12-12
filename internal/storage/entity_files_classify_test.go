// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClassifyEntityFiles_NamesMissingExtraAndCorrupt(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStorage(config.StorageConfig{DataDir: dir})
	require.NoError(t, err)
	require.NoError(t, store.SavePolicy(&domain.Policy{
		ID: "p1", ReferenceID: "POL-1", Name: "Named", Description: "d",
		ExternalIDs: map[string]string{"tugboat": "99"},
	}))
	require.NoError(t, store.SavePolicy(&domain.Policy{
		ID: "p2", ReferenceID: "POL-2", Name: "Local", Description: "d",
	}))

	jsonDir := filepath.Join(dir, "docs", "policies", "json")
	entries, err := os.ReadDir(jsonDir)
	require.NoError(t, err)
	stems := map[string]struct{}{}
	for _, ent := range entries {
		if strings.HasSuffix(ent.Name(), ".json") {
			stems[strings.TrimSuffix(ent.Name(), ".json")] = struct{}{}
		}
	}
	require.Len(t, stems, 2)
	require.NoError(t, os.WriteFile(filepath.Join(jsonDir, "bad.json"), []byte("{"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(jsonDir, "notes.txt"), []byte("x"), 0644))
	mdDir := filepath.Join(dir, "docs", "policies", "markdown")
	require.NoError(t, os.MkdirAll(mdDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(mdDir, "orphan.md"), []byte("# orphan"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(mdDir, "bad.md"), []byte("# corrupt twin"), 0644))

	report, err := store.ClassifyEntityFiles()
	require.NoError(t, err)

	var synced, local string
	for stem := range stems {
		switch {
		case strings.Contains(stem, "POL-1"):
			synced = stem
		case strings.Contains(stem, "POL-2"):
			local = stem
		}
	}
	require.NotEmpty(t, synced)
	require.NotEmpty(t, local)
	assert.NotContains(t, report.Missing, filepath.Join(mdDir, synced+".md"))
	assert.NotContains(t, report.Missing, filepath.Join(mdDir, local+".md"))
	assert.NotContains(t, report.MarkdownUnverified, filepath.Join(mdDir, synced+".md"))
	assert.NotContains(t, report.MarkdownUnverified, filepath.Join(mdDir, local+".md"))
	assert.Empty(t, report.MarkdownUnverified)
	assert.NotContains(t, report.Extra, filepath.Join(mdDir, "bad.md"))
	assert.Contains(t, report.Extra, filepath.Join(jsonDir, "notes.txt"))
	assert.Contains(t, report.Extra, filepath.Join(mdDir, "orphan.md"))
	assert.Contains(t, report.Corrupt, filepath.Join(jsonDir, "bad.json"))
	assert.Empty(t, report.Missing)
}

func TestClassifyEntityFiles_EmptyMarkdownDirIsNotAllMissing(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStorage(config.StorageConfig{DataDir: dir})
	require.NoError(t, err)
	require.NoError(t, store.SavePolicy(&domain.Policy{ID: "p1", Name: "Named", Description: "d"}))

	report, err := store.ClassifyEntityFiles()
	require.NoError(t, err)
	assert.Empty(t, report.Missing)
	assert.Empty(t, report.Extra)
	assert.Empty(t, report.Corrupt)
	assert.Empty(t, report.MarkdownUnverified)
}

func TestClassifyEntityFiles_MissingMarkdownOnlyWhenSiblingHasIt(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStorage(config.StorageConfig{DataDir: dir})
	require.NoError(t, err)
	require.NoError(t, store.SavePolicy(&domain.Policy{
		ID: "with-md", ReferenceID: "POL-1", Name: "Has markdown", Description: "d",
		ExternalIDs: map[string]string{"tugboat": "1"},
	}))
	require.NoError(t, store.SavePolicy(&domain.Policy{
		ID: "no-md", ReferenceID: "POL-2", Name: "Needs markdown", Description: "d",
		ExternalIDs: map[string]string{"tugboat": "2"},
	}))
	require.NoError(t, store.SavePolicy(&domain.Policy{
		ID: "local", ReferenceID: "POL-3", Name: "Local", Description: "d",
	}))

	jsonDir := filepath.Join(dir, "docs", "policies", "json")
	entries, err := os.ReadDir(jsonDir)
	require.NoError(t, err)
	var withMD, withoutMD, local string
	for _, ent := range entries {
		stem := strings.TrimSuffix(ent.Name(), ".json")
		switch {
		case strings.Contains(stem, "POL-1"):
			withMD = stem
		case strings.Contains(stem, "POL-2"):
			withoutMD = stem
		case strings.Contains(stem, "POL-3"):
			local = stem
		}
	}
	require.NotEmpty(t, withMD)
	require.NotEmpty(t, withoutMD)
	require.NotEmpty(t, local)
	mdDir := filepath.Join(dir, "docs", "policies", "markdown")
	require.NoError(t, os.MkdirAll(mdDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(mdDir, withMD+".md"), []byte("# synced\n"), 0o644))

	report, err := store.ClassifyEntityFiles()
	require.NoError(t, err)
	assert.Contains(t, report.MarkdownUnverified, filepath.Join(mdDir, withoutMD+".md"))
	assert.NotContains(t, report.MarkdownUnverified, filepath.Join(mdDir, withMD+".md"))
	assert.NotContains(t, report.MarkdownUnverified, filepath.Join(mdDir, local+".md"))
	assert.Empty(t, report.Missing)
	assert.Empty(t, report.Corrupt)
}

func TestClassifyEntityFiles_IgnoresFinderMetadata(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStorage(config.StorageConfig{DataDir: dir})
	require.NoError(t, err)
	require.NoError(t, store.SavePolicy(&domain.Policy{
		ID: "p1", ReferenceID: "POL-1", Name: "Named", Description: "d",
	}))
	jsonDir := filepath.Join(dir, "docs", "policies", "json")
	mdDir := filepath.Join(dir, "docs", "policies", "markdown")
	require.NoError(t, os.MkdirAll(mdDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(jsonDir, ".DS_Store"), []byte("finder"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(jsonDir, "._POL-1_p1_Named.json"), []byte("not json"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(mdDir, ".DS_Store"), []byte("finder"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(mdDir, "._notes.md"), []byte("twin"), 0o644))

	var warned strings.Builder
	previous := WarningWriter
	WarningWriter = &warned
	t.Cleanup(func() { WarningWriter = previous })

	policies, err := store.GetAllPolicies()
	require.NoError(t, err)
	assert.Len(t, policies, 1)
	report, err := store.ClassifyEntityFiles()
	require.NoError(t, err)
	assert.Empty(t, report.Missing)
	assert.Empty(t, report.Extra)
	assert.Empty(t, report.Corrupt)
	assert.Empty(t, report.MarkdownUnverified)
	assert.NotContains(t, warned.String(), "cannot read entity file")
}

func TestClassifyEntityFiles_TypedCorruptRegistryAndDanglingLink(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStorage(config.StorageConfig{DataDir: dir})
	require.NoError(t, err)

	jsonDir := filepath.Join(dir, "docs", "policies", "json")
	mdDir := filepath.Join(dir, "docs", "policies", "markdown")
	require.NoError(t, os.MkdirAll(jsonDir, 0o755))
	require.NoError(t, os.MkdirAll(mdDir, 0o755))
	typed := filepath.Join(jsonDir, "P1_one_Test.json")
	require.NoError(t, os.WriteFile(typed, []byte(`{"id":"one","name":[]}`), 0o644))
	dangling := filepath.Join(mdDir, "x.md")
	require.NoError(t, os.Symlink("missing.md", dangling))

	ledger := filepath.Join(dir, "docs", "policy_registry.csv")
	require.NoError(t, os.WriteFile(ledger, []byte("policy_id,reference,name,framework,status,retired\ngone,POL-0001,Deleted policy,SOC2,active,false\n"), 0o644))

	report, err := store.ClassifyEntityFiles()
	require.NoError(t, err)
	assert.Contains(t, report.Corrupt, typed)
	assert.Contains(t, report.Missing, dangling)
	var registryMissing bool
	for _, item := range report.Missing {
		if strings.Contains(item, "registry entry POL-0001 has no file") {
			registryMissing = true
		}
	}
	assert.True(t, registryMissing, "missing: %#v", report.Missing)
}
