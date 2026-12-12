// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package services

import (
	"context"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/storage"
	"github.com/grctool/grctool/internal/tugboat"
	"github.com/grctool/grctool/internal/vcr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetSyncSummary_NeverSyncedWithoutMetadata(t *testing.T) {
	dataDir := t.TempDir()
	cfg := testConfig(dataDir)
	store, err := storage.NewStorage(cfg.Storage)
	require.NoError(t, err)

	policy := &domain.Policy{ID: "local-1", Name: "Hand placed", Description: "content"}
	require.NoError(t, store.SavePolicy(policy))

	log, err := logger.NewTestLogger()
	require.NoError(t, err)

	svc := NewSyncServiceWithRegistry(nil, store, cfg, log)
	summary, err := svc.GetSyncSummary(context.Background())
	require.NoError(t, err)

	lastSync := summary["last_sync"].(time.Time)
	assert.True(t, lastSync.IsZero())
	assert.Equal(t, "never_synced", summary["sync_status"])
	assert.Equal(t, "never synced", summary["data_freshness"])
	_, hasNext := summary["next_scheduled"]
	assert.False(t, hasNext)
}

func TestGetSyncSummary_UsesStoredSyncMetadata(t *testing.T) {
	dataDir := t.TempDir()
	cfg := testConfig(dataDir)
	store, err := storage.NewStorage(cfg.Storage)
	require.NoError(t, err)

	syncedAt := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	require.NoError(t, store.SetSyncTime("full_sync", syncedAt))

	log, err := logger.NewTestLogger()
	require.NoError(t, err)
	svc := NewSyncServiceWithRegistry(nil, store, cfg, log)

	summary, err := svc.GetSyncSummary(context.Background())
	require.NoError(t, err)

	lastSync := summary["last_sync"].(time.Time)
	assert.Equal(t, syncedAt, lastSync)
	assert.Equal(t, "completed", summary["sync_status"])
}

func TestValidateSync_OfflineReportsLocalAndSkippedRemote(t *testing.T) {
	dataDir := t.TempDir()
	cfg := testConfig(dataDir)
	cfg.Tugboat = config.TugboatConfig{
		BaseURL: "http://127.0.0.1:1",
		OrgID:   "test-org",
	}
	store, err := storage.NewStorage(cfg.Storage)
	require.NoError(t, err)
	require.NoError(t, store.SavePolicy(&domain.Policy{ID: "1", Name: "P", Description: "d"}))

	log, err := logger.NewTestLogger()
	require.NoError(t, err)
	client := tugboat.NewClient(&cfg.Tugboat, vcr.FromEnvironment())
	defer client.Close()

	svc := NewSyncService(client, store, cfg, log)
	result, err := svc.ValidateSync(context.Background(), SyncOptions{})
	require.NoError(t, err)

	assert.Equal(t, "warning", result["status"])
	checks := result["checks"].(map[string]interface{})
	policyCheck := checks["policy_validation"].(map[string]interface{})
	assert.Equal(t, "skipped", policyCheck["status"])
	assert.Contains(t, policyCheck["local_message"], "1 local policy records")

	skipped := result["remote_skipped"].([]map[string]string)
	require.Len(t, skipped, 3)
	assert.Equal(t, "policy_validation", skipped[0]["check"])

	integrity := checks["data_integrity"].(map[string]interface{})
	assert.Equal(t, "valid", integrity["status"])
	assert.NotEmpty(t, integrity["message"])
}
