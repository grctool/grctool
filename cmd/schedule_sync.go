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
	"fmt"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/providers"
	"github.com/grctool/grctool/internal/scheduler"
	"github.com/grctool/grctool/internal/storage"
	syncpkg "github.com/grctool/grctool/internal/sync"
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

		var all []scheduler.ProviderSyncResult
		for _, name := range names {
			policy, polErr := conflictPolicyForProvider(cfg, name)
			if polErr != nil {
				return all, polErr
			}
			orch := syncpkg.NewSyncOrchestrator(registry, store, policy, log)
			attachNativeIdentity(orch, cfg, log)
			orch.SetAuditTrail(syncAuditTrail(cfg))
			if scheduleName != "" {
				orch.SetActor("schedule:" + scheduleName)
			}
			result, syncErr := orch.SyncProvider(ctx, name, since)
			if result != nil {
				all = append(all, toProviderSyncResults([]*syncpkg.OrchestratorResult{result})...)
			}
			if syncErr != nil {
				return all, syncErr
			}
		}
		return all, nil
	}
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
		})
	}
	return converted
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
