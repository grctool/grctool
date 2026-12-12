// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package services

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/storage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolveSyncMetadata_ProviderSyncTimeCounts(t *testing.T) {
	dataDir := t.TempDir()
	cfg := testConfig(dataDir)
	store, err := storage.NewStorage(cfg.Storage)
	require.NoError(t, err)

	providerTime := time.Date(2026, 2, 1, 9, 0, 0, 0, time.UTC)
	require.NoError(t, store.SetSyncTime("provider_gdrive", providerTime))

	log, err := logger.NewTestLogger()
	require.NoError(t, err)
	svc := NewSyncServiceWithRegistry(nil, store, cfg, log)

	meta := svc.resolveSyncMetadata()
	assert.Equal(t, providerTime, meta.lastSync)
	assert.Equal(t, "completed", meta.status)
}

func TestResolveSyncMetadata_UnreadableFileIsUnknown(t *testing.T) {
	dataDir := t.TempDir()
	cfg := testConfig(dataDir)
	store, err := storage.NewStorage(cfg.Storage)
	require.NoError(t, err)
	require.NoError(t, store.SavePolicy(&domain.Policy{ID: "p1", Name: "P", Description: "content"}))

	paths := config.StoragePaths{}.WithDefaults().ResolveRelativeTo(dataDir)
	syncFile := filepath.Join(paths.Docs, "sync_times", "full_sync.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(syncFile), 0755))
	require.NoError(t, os.WriteFile(syncFile, []byte("{trunc"), 0644))

	log, err := logger.NewTestLogger()
	require.NoError(t, err)
	svc := NewSyncServiceWithRegistry(nil, store, cfg, log)

	summary, err := svc.GetSyncSummary(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "unknown", summary["sync_status"])
	warnings := summary["sync_warnings"].([]string)
	assert.NotEmpty(t, warnings)
}

func TestResolveSyncMetadata_FutureTimestampIsUnknown(t *testing.T) {
	dataDir := t.TempDir()
	cfg := testConfig(dataDir)
	store, err := storage.NewStorage(cfg.Storage)
	require.NoError(t, err)

	paths := config.StoragePaths{}.WithDefaults().ResolveRelativeTo(dataDir)
	syncFile := filepath.Join(paths.Docs, "sync_times", "full_sync.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(syncFile), 0755))
	require.NoError(t, os.WriteFile(syncFile, []byte(`{"last_sync":"2099-01-01T00:00:00Z"}`), 0644))

	log, err := logger.NewTestLogger()
	require.NoError(t, err)
	svc := NewSyncServiceWithRegistry(nil, store, cfg, log)

	summary, err := svc.GetSyncSummary(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "unknown", summary["sync_status"])
}

func TestResolveSyncMetadata_PartialWithoutFull(t *testing.T) {
	dataDir := t.TempDir()
	cfg := testConfig(dataDir)
	store, err := storage.NewStorage(cfg.Storage)
	require.NoError(t, err)

	partialTime := time.Date(2026, 4, 1, 9, 0, 0, 0, time.UTC)
	require.NoError(t, store.SetSyncTime("partial_sync", partialTime))

	log, err := logger.NewTestLogger()
	require.NoError(t, err)
	svc := NewSyncServiceWithRegistry(nil, store, cfg, log)

	meta := svc.resolveSyncMetadata()
	assert.Equal(t, "partial", meta.status)
}
