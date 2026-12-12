// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/providers"
	"github.com/grctool/grctool/internal/providers/gdrive"
	"github.com/grctool/grctool/internal/scheduler"
	"github.com/grctool/grctool/internal/storage"
	syncpkg "github.com/grctool/grctool/internal/sync"
	"github.com/spf13/cobra"
)

// newProviderSyncFunc builds the executor the scheduler calls to run provider
// synchronization. It wires the registry-driven sync orchestrator to local
// storage and to the persistent audit trail, so a scheduled sync leaves the
// same durable record as an operator-run one.
//
// The actor recorded on every audit entry names the schedule, so the trail
// distinguishes automated syncs from manual ones.
func newProviderSyncFunc(scheduleName string) scheduler.ProviderSyncFunc {
	return func(ctx context.Context, providerName string, since time.Time) ([]scheduler.ProviderSyncResult, error) {
		cfg, err := config.Load()
		if err != nil {
			return nil, fmt.Errorf("loading config: %w", err)
		}

		registry := providers.GlobalRegistry()
		if registry == nil {
			return nil, fmt.Errorf("provider registry is not initialized")
		}

		store, err := storage.NewStorage(cfg.Storage)
		if err != nil {
			return nil, fmt.Errorf("initializing storage: %w", err)
		}

		log := logger.WithComponent("sync-orchestrator")
		names := []string{providerName}
		if providerName == "" {
			names = registry.ListSyncProviders()
		}
		if len(names) == 0 {
			return nil, fmt.Errorf("no sync providers are registered")
		}

		// As with `sync provider --all`, one failure does not stop the rest.
		var all []scheduler.ProviderSyncResult
		var failures []error
		for _, name := range names {
			result, syncErr := runLockedScheduledSync(ctx, cfg, registry, store, log, scheduleName, name, since)
			alertSyncFailure(ctx, cfg, name, result, syncErr)
			if result != nil {
				all = append(all, toProviderSyncResults([]*syncpkg.OrchestratorResult{result})...)
			}
			if syncErr != nil {
				failures = append(failures, fmt.Errorf("%s: %w", name, syncErr))
			}
		}
		return all, errors.Join(failures...)
	}
}

// runLockedScheduledSync runs one provider's cycle under its sync lock.
func runLockedScheduledSync(ctx context.Context, cfg *config.Config, registry *providers.ProviderRegistry,
	store *storage.Storage, log logger.Logger, scheduleName, name string, since time.Time) (*syncpkg.OrchestratorResult, error) {
	policy, documents, err := syncConflictPolicies(cfg, "", name)
	if err != nil {
		return nil, fmt.Errorf("provider %q: %w", name, err)
	}
	lock, err := lockProviderSync(syncDataDir(cfg, store), name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = lock.Release() }()

	sp, err := registry.GetSyncProvider(name)
	if err != nil {
		return nil, err
	}
	if gp, ok := sp.(*gdrive.GDriveSyncProvider); ok {
		pc, _ := providerConfigFor(cfg, name)
		if configureErr := configureDriveSync(gp, cfg, pc, name, store); configureErr != nil {
			return nil, configureErr
		}
	}
	orch := syncpkg.NewSyncOrchestrator(registry, store, policy, log)
	configureSyncOrchestrator(orch, cfg, syncDataDir(cfg, store), log, documents)
	if scheduleName != "" {
		orch.SetActor("schedule:" + scheduleName)
	}
	started := time.Now()
	result, err := orch.SyncProvider(ctx, name, since)
	if err != nil {
		return result, err
	}
	// Where every record is compared, the time says only when each was last
	// seen; for another provider it would move what the next sync looks at.
	if _, complete := sp.(syncpkg.FieldProvider); complete && len(result.Errors) == 0 {
		if err := store.SetSyncTime(syncTimeKey(name), started); err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("failed to record sync time: %v", err))
		}
	}
	if gp, ok := sp.(*gdrive.GDriveSyncProvider); ok {
		pc, _ := providerConfigFor(cfg, name)
		auditorCfg, err := auditorConfigFromSettings(pc)
		if err != nil {
			return result, err
		}
		if auditorCfg.Enabled {
			report := &syncProviderReport{}
			req := providerSyncRequest{store: store}
			if err := refreshAuditorFolder(ctx, gp, auditorCfg, req, report); err != nil {
				return result, err
			}
			if report.Auditor != nil {
				result.Errors = append(result.Errors, report.Auditor.Errors...)
			}
		}
	}
	return result, nil
}

// toProviderSyncResults converts orchestrator results into the scheduler's
// provider-agnostic result shape.
func toProviderSyncResults(results []*syncpkg.OrchestratorResult) []scheduler.ProviderSyncResult {
	converted := make([]scheduler.ProviderSyncResult, 0, len(results))
	for _, r := range results {
		if r == nil {
			continue
		}
		converted = append(converted, scheduler.ProviderSyncResult{
			Provider:  r.Provider,
			Pulled:    r.PullCount,
			Pushed:    r.PushCount,
			Conflicts: r.ConflictCount,
			Resolved:  r.ResolvedCount,
			Manual:    r.ManualCount,
			Errors:    r.Errors,
			Duration:  r.Duration,
			Unsent:    r.UnsentCount,
			Waiting:   len(r.Waiting),
		})
	}
	return converted
}

// syncsProvider reports whether a schedule is a provider sync. It depends only
// on the configuration, never on which tasks are stored. `provider:` has also
// appeared on evidence-collection schedules, so one that a task mapping names,
// or of scope "evidence", collects evidence; so does one that names Tugboat,
// which is not a sync provider.
func syncsProvider(cfg *config.Config, sched scheduler.Schedule) bool {
	return sched.IsProviderSync() && !hasTaskMappings(cfg, sched.Name) &&
		!strings.EqualFold(sched.Scope, "evidence") && !strings.EqualFold(sched.Provider, "tugboat")
}

// namesSyncProvider reports whether a schedule's provider is a configured sync
// provider, or all of them.
func namesSyncProvider(sched scheduler.Schedule) bool {
	registry := syncProviderRegistry()
	if registry == nil || !sched.IsProviderSync() {
		return false
	}
	name := sched.SyncProviderName()
	return (name == "" && len(registry.ListSyncProviders()) > 0) || slices.Contains(registry.ListSyncProviders(), name)
}

// hasTaskMappings reports whether a task mapping, by task, tag, family or
// framework, names the schedule.
func hasTaskMappings(cfg *config.Config, schedule string) bool {
	return slices.ContainsFunc(cfg.Schedules.TaskMappings, func(m config.TaskMappingConfig) bool {
		return slices.Contains(m.ScheduleNames(), schedule)
	})
}

// scheduleAmbiguity says what is ambiguous about a schedule that names a
// provider and also reads as evidence collection, and what grctool does with
// it, or is empty.
func scheduleAmbiguity(cfg *config.Config, sched scheduler.Schedule) string {
	switch {
	case sched.IsProviderSync() && strings.EqualFold(sched.Provider, "tugboat"):
		return fmt.Sprintf("schedule %q names Tugboat, which is not a sync provider: it collects evidence; `grctool sync` downloads from Tugboat",
			sched.Name)
	case !namesSyncProvider(sched):
		return ""
	case hasTaskMappings(cfg, sched.Name):
		return fmt.Sprintf("schedule %q names sync provider %q and has task mappings: it collects evidence and does not sync the provider",
			sched.Name, sched.Provider)
	case strings.EqualFold(sched.Scope, "evidence"):
		return fmt.Sprintf("schedule %q has scope evidence and names sync provider %q: it collects evidence and does not sync the provider; "+
			"to make it a sync, remove `scope: evidence`", sched.Name, sched.Provider)
	}
	return ""
}

// printScheduleWarnings lists the ambiguous schedules of a configuration.
func printScheduleWarnings(cmd *cobra.Command, cfg *config.Config) {
	for _, sc := range cfg.Schedules.Schedules {
		sched := scheduler.Schedule{Name: sc.Name, Provider: sc.Provider, Scope: sc.Scope}
		if warning := scheduleAmbiguity(cfg, sched); warning != "" {
			cmd.PrintErrf("Warning: %s\n", warning)
		}
	}
}

// runProviderSyncSchedule runs, or with dryRun describes, a schedule that names
// a provider, and records the outcome in schedule state. It raises no post_sync
// event, so a schedule cannot trigger itself.
func runProviderSyncSchedule(cmd *cobra.Command, s *scheduler.Scheduler, sched scheduler.Schedule,
	rec scheduleRunRecord, now time.Time, dryRun, asJSON bool) scheduleRunRecord {
	out := cmd.OutOrStdout()
	if asJSON {
		out = io.Discard
	}
	if dryRun {
		rec.Result = "dry-run"
		printScheduleDryRun(out, s, sched)
		return rec
	}

	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	fmt.Fprintf(out, "Executing schedule: %s (scope: %s, provider: %s)\n", sched.Name, sched.Scope, sched.Provider)
	summary := runScheduledProviderSync(ctx, out, s, sched, newProviderSyncFunc(sched.Name))

	var markErr error
	if summary.Failed() {
		rec.Result = "failed"
		rec.Reason = strings.Join(append(summary.Errors, summary.Totals().Errors...), "; ")
		fmt.Fprintf(cmd.ErrOrStderr(), "Error: schedule %s: %s\n", sched.Name, rec.Reason)
		markErr = s.MarkFailed(sched.Name, now, rec.Reason)
	} else {
		rec.Result = "executed"
		markErr = s.MarkCompleted(sched.Name, now)
	}
	if markErr != nil {
		// Unsaved state would run or skip the schedule wrongly next time.
		rec.Result = "failed"
		reason := fmt.Sprintf("failed to save state: %v", markErr)
		rec.Reason = strings.TrimPrefix(rec.Reason+"; "+reason, "; ")
		fmt.Fprintf(cmd.ErrOrStderr(), "Error: schedule %s: %s\n", sched.Name, reason)
	}
	return rec
}

// runScheduledProviderSync executes a schedule's provider sync and prints the
// outcome. It returns the summary so the caller can record success or failure
// in schedule state.
func runScheduledProviderSync(
	ctx context.Context,
	out interface{ Write([]byte) (int, error) },
	s *scheduler.Scheduler,
	sched scheduler.Schedule,
	run scheduler.ProviderSyncFunc,
) *scheduler.ProviderSyncSummary {
	summary, err := s.RunProviderSync(ctx, sched, run)
	if err != nil {
		fmt.Fprintf(out, "  Provider sync failed: %v\n", err)
		return &scheduler.ProviderSyncSummary{
			Schedule: sched.Name,
			Provider: sched.Provider,
			Errors:   []string{err.Error()},
		}
	}

	printProviderSyncSummary(out, summary)
	return summary
}

// printProviderSyncSummary renders a scheduled sync outcome.
func printProviderSyncSummary(out interface{ Write([]byte) (int, error) }, summary *scheduler.ProviderSyncSummary) {
	if summary == nil {
		return
	}

	since := "beginning"
	if !summary.Since.IsZero() {
		since = summary.Since.Format(time.RFC3339)
	}
	fmt.Fprintf(out, "  Provider sync (since %s):\n", since)

	for _, r := range summary.Results {
		fmt.Fprintf(out, "    - %s: pulled %d, pushed %d, conflicts %d (resolved %d, manual %d) (%s)\n",
			r.Provider, r.Pulled, r.Pushed, r.Conflicts, r.Resolved, r.Manual,
			r.Duration.Round(time.Millisecond))
		if r.Waiting > 0 {
			fmt.Fprintf(out, "      %d change(s) to local policy text are waiting; grctool sync provider %s lists them\n", r.Waiting, r.Provider)
		}
		if r.Unsent > 0 {
			fmt.Fprintf(out, "      %s\n", unsentNotice(r.Unsent))
		}
		for _, e := range r.Errors {
			fmt.Fprintf(out, "      error: %s\n", e)
		}
	}

	for _, e := range summary.Errors {
		fmt.Fprintf(out, "    error: %s\n", e)
	}

	totals := summary.Totals()
	fmt.Fprintf(out, "  Sync totals: pulled %d | pushed %d | conflicts %d | manual %d | duration %s\n",
		totals.Pulled, totals.Pushed, totals.Conflicts, totals.Manual,
		summary.Duration.Round(time.Millisecond))
}
