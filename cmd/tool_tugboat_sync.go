// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"fmt"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/services"
	"github.com/grctool/grctool/internal/storage"
	"github.com/grctool/grctool/internal/tools"
	"github.com/grctool/grctool/internal/tugboat"
	"github.com/grctool/grctool/internal/vcr"
)

func init() { tools.SyncTugboat = syncForTool }

// syncForTool runs the sync service for the tugboat-sync tool. It does not
// download submitted files; only a full "grctool sync" does.
func syncForTool(ctx context.Context, cfg *config.Config, log logger.Logger, request tools.TugboatSyncRequest) (*tools.TugboatSyncResult, error) {
	if err := cfg.RequireTugboatOrg("tool-management tugboat-sync"); err != nil {
		return nil, err
	}
	client := tugboat.NewClient(&cfg.Tugboat, vcr.FromEnvironment())
	defer client.Close()
	if err := client.TestConnection(ctx); err != nil {
		return nil, fmt.Errorf("connection test failed: %w", err)
	}
	store, err := storage.NewStorage(cfg.Storage)
	if err != nil {
		return nil, fmt.Errorf("failed to open the data directory: %w", err)
	}
	options := services.SyncOptions{OrgID: cfg.Tugboat.OrgID, Policies: request.Policies, Controls: request.Controls, Evidence: request.EvidenceTasks}
	synced, err := services.NewSyncService(client, store, cfg, log).SyncAll(ctx, options)
	if err != nil {
		return nil, err
	}
	result := &tools.TugboatSyncResult{Errors: synced.Errors, Notes: synced.Notes}
	if request.Policies {
		result.Policies = &tools.TugboatSyncCounts{Total: synced.Policies.Total, Synced: synced.Policies.Synced, Errors: synced.Policies.Errors}
	}
	if request.Controls {
		result.Controls = &tools.TugboatSyncCounts{Total: synced.Controls.Total, Synced: synced.Controls.Synced, Errors: synced.Controls.Errors}
	}
	if request.EvidenceTasks {
		result.EvidenceTasks = &tools.TugboatSyncCounts{Total: synced.EvidenceTasks.Total, Synced: synced.EvidenceTasks.Synced, Errors: synced.EvidenceTasks.Errors}
	}
	// Submitted files are not part of this sync, so it does not count as a full one.
	if err := store.SetSyncTime("partial_sync", time.Now()); err != nil {
		result.Notes = append(result.Notes, "the time of this sync was not saved: "+err.Error())
	}
	return result, nil
}
