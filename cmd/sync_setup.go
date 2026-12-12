// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/filelock"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/naming"
	"github.com/grctool/grctool/internal/registry"
	"github.com/grctool/grctool/internal/scheduler"
	"github.com/grctool/grctool/internal/storage"
	syncengine "github.com/grctool/grctool/internal/sync"
	"github.com/spf13/cobra"
)

// syncDataLockTimeout matches the wait of other commands that rewrite entities.
const syncDataLockTimeout = 30 * time.Second

// configureSyncOrchestrator wires what every provider sync needs, manual or
// scheduled: native references, the audit trail, the last synced copies, the
// data lock and the per-document conflict policies.
func configureSyncOrchestrator(orch *syncengine.SyncOrchestrator, cfg *config.Config, dataDir string, log logger.Logger, documents map[string]syncengine.ConflictPolicy) {
	attachNativeIdentity(orch, cfg, log)
	// A manual sync mutates the same compliance record a scheduled one does, so
	// both leave the same evidence.
	orch.SetAuditTrail(syncAuditTrail(cfg))
	orch.SetStateStore(syncengine.NewStateStore(dataDir))
	orch.SetDataLock(func(fn func() error) error {
		return filelock.With(registry.LockPath(dataDir), syncDataLockTimeout, fn)
	})
	orch.SetDocumentPolicies(documents)
}

// syncDataDir is where the sync keeps its own files. A loaded config always
// names a data directory; the store's directory covers a config built in code.
func syncDataDir(cfg *config.Config, store *storage.Storage) string {
	if cfg.Storage.DataDir != "" {
		return cfg.Storage.DataDir
	}
	return store.GetBaseDir()
}

// syncLockPath is the lock that keeps one provider from syncing twice at once.
// It is not the data lock: it is held across provider calls.
func syncLockPath(dataDir, provider string) string {
	name := strings.NewReplacer("/", "_", `\`, "_").Replace(strings.ToLower(provider))
	return filepath.Join(dataDir, ".locks", "sync-"+name+".lock")
}

// lockProviderSync takes a provider's sync lock without waiting.
func lockProviderSync(dataDir, provider string) (*filelock.Lock, error) {
	path := syncLockPath(dataDir, provider)
	if err := naming.CheckDataPath(dataDir, path); err != nil {
		return nil, err
	}
	lock, err := filelock.Acquire(path, 0)
	if errors.Is(err, filelock.ErrTimeout) {
		return nil, fmt.Errorf("%w: %q is being synced by another process (lock %s); run this again when it has finished",
			syncengine.ErrSyncRunning, provider, path)
	}
	return lock, err
}

// alertSyncFailure raises the configured alert if a provider sync failed.
func alertSyncFailure(ctx context.Context, cfg *config.Config, provider string, result *syncengine.OrchestratorResult, err error) {
	failure, failed := syncengine.NewFailure(provider, result, err)
	if !failed {
		return
	}
	syncengine.Alerter{
		Log:        logger.WithComponent("sync-alert"),
		WebhookURL: cfg.Sync.Alerts.WebhookURL,
		Timeout:    cfg.Sync.Alerts.WebhookTimeout,
	}.Alert(ctx, failure)
}

// printNextScheduledSyncs lists when each enabled provider sync schedule is
// next due (FEAT-001 US-005). grctool runs no daemon: a due schedule runs on
// the next `grctool schedule run`.
func printNextScheduledSyncs(cmd *cobra.Command, now time.Time) {
	sched, err := loadScheduler()
	if err != nil {
		cmd.Printf("Next scheduled sync: unavailable (%v)\n", err)
		return
	}
	state, err := sched.GetStatus()
	if err != nil {
		cmd.Printf("Next scheduled sync: unavailable (%v)\n", err)
		return
	}
	cfg, err := config.Load()
	if err != nil {
		cmd.Printf("Next scheduled sync: unavailable (%v)\n", err)
		return
	}
	var lines []string
	for _, s := range sched.ProviderSyncSchedules() {
		if !s.Enabled || !syncsProvider(cfg, s) {
			continue
		}
		var lastRun time.Time
		if ss := state.Schedules[s.Name]; ss != nil {
			lastRun = ss.LastRun
		}
		provider := s.SyncProviderName()
		if provider == "" {
			provider = "all providers"
		}
		lines = append(lines, fmt.Sprintf("  %s (%s): %s", s.Name, provider, nextSyncDescription(sched, s, lastRun, now)))
	}
	if len(lines) == 0 {
		cmd.Println("Next scheduled sync: none configured")
		return
	}
	cmd.Println("Next scheduled sync (runs with `grctool schedule run`):")
	for _, line := range lines {
		cmd.Println(line)
	}
}

func nextSyncDescription(sched *scheduler.Scheduler, s scheduler.Schedule, lastRun, now time.Time) string {
	switch scheduler.NormalizeTrigger(s.Trigger) {
	case scheduler.TriggerEvent:
		return "on event " + s.Event
	case scheduler.TriggerManual:
		return "only when run by name"
	}
	period := sched.AuditPeriod(s.AuditPeriod)
	due, err := scheduler.IsDueInPeriod(s.Cron, lastRun, now, period)
	switch {
	case err != nil:
		return "invalid cron expression"
	case due:
		return "due now"
	case period != nil && !period.IsCollecting(now):
		return fmt.Sprintf("not due: audit period %s is not collecting", period.Name)
	}
	next, ok, err := scheduler.NextDueInPeriod(s.Cron, lastRun, period)
	if err != nil || !ok {
		return "nothing further in audit period " + s.AuditPeriod
	}
	return next.Format(time.RFC3339)
}
