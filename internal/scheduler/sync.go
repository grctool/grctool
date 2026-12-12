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

package scheduler

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// AllProviders is the schedule `provider` value that means "every registered
// sync provider" rather than one named provider.
const AllProviders = "all"

// ProviderSyncResult captures the outcome of syncing one provider.
type ProviderSyncResult struct {
	Provider  string        `json:"provider" yaml:"provider"`
	Pulled    int           `json:"pulled" yaml:"pulled"`
	Pushed    int           `json:"pushed" yaml:"pushed"`
	Conflicts int           `json:"conflicts" yaml:"conflicts"`
	Resolved  int           `json:"resolved" yaml:"resolved"`
	Manual    int           `json:"manual" yaml:"manual"`
	Errors    []string      `json:"errors,omitempty" yaml:"errors,omitempty"`
	Duration  time.Duration `json:"duration" yaml:"duration"`
	// Unsent counts linked records whose local edits the run did not send.
	Unsent int `json:"unsent_local_edits,omitempty" yaml:"unsent_local_edits,omitempty"`
	// Waiting counts changes to local policy text that nobody has accepted.
	Waiting int `json:"waiting_changes,omitempty" yaml:"waiting_changes,omitempty"`
}

// ProviderSyncSummary summarizes a scheduled sync run.
type ProviderSyncSummary struct {
	Schedule string               `json:"schedule" yaml:"schedule"`
	Provider string               `json:"provider" yaml:"provider"`
	Since    time.Time            `json:"since" yaml:"since"`
	Results  []ProviderSyncResult `json:"results" yaml:"results"`
	Errors   []string             `json:"errors,omitempty" yaml:"errors,omitempty"`
	Duration time.Duration        `json:"duration" yaml:"duration"`
}

// Failed reports whether the run produced any error, whether from the sync
// call itself or from an individual entity.
func (s *ProviderSyncSummary) Failed() bool {
	if s == nil {
		return false
	}
	if len(s.Errors) > 0 {
		return true
	}
	for _, r := range s.Results {
		if len(r.Errors) > 0 {
			return true
		}
	}
	return false
}

// Totals aggregates counts across every provider in the run.
func (s *ProviderSyncSummary) Totals() ProviderSyncResult {
	var total ProviderSyncResult
	if s == nil {
		return total
	}
	for _, r := range s.Results {
		total.Pulled += r.Pulled
		total.Pushed += r.Pushed
		total.Conflicts += r.Conflicts
		total.Resolved += r.Resolved
		total.Manual += r.Manual
		total.Errors = append(total.Errors, r.Errors...)
	}
	total.Duration = s.Duration
	return total
}

// ProviderSyncFunc runs provider synchronization. A provider name of "" or
// "all" means every registered sync provider. `since` is the change-detection
// window start derived from the schedule's cadence.
//
// The scheduler owns cadence, not sync mechanics: the executor is supplied by
// the caller (the CLI wires it to the sync orchestrator), which keeps the
// scheduler package free of provider and storage dependencies.
type ProviderSyncFunc func(ctx context.Context, provider string, since time.Time) ([]ProviderSyncResult, error)

// IsProviderSync reports whether a schedule drives provider synchronization.
// A schedule names the provider it syncs via `provider:` in configuration;
// schedules without one are evidence-collection schedules.
func (s Schedule) IsProviderSync() bool {
	return strings.TrimSpace(s.Provider) != ""
}

// SyncProviderName returns the provider a schedule syncs, normalized. An empty
// result means every registered sync provider.
func (s Schedule) SyncProviderName() string {
	name := strings.TrimSpace(s.Provider)
	if strings.EqualFold(name, AllProviders) || name == "*" {
		return ""
	}
	return name
}

// ProviderSyncSchedules returns the configured schedules that drive provider
// synchronization.
func (s *Scheduler) ProviderSyncSchedules() []Schedule {
	var out []Schedule
	for _, sched := range s.schedules {
		if sched.IsProviderSync() {
			out = append(out, sched)
		}
	}
	return out
}

// SyncSince returns the change-detection window start for a schedule: the last
// time it ran, anchored to the audit period it is bound to. A schedule that has
// never run, or whose last run failed, returns the zero time, which sync
// providers treat as "everything": a failed run must not hide what it missed.
func (s *Scheduler) SyncSince(sched Schedule) (time.Time, error) {
	state, err := s.LoadState()
	if err != nil {
		return time.Time{}, fmt.Errorf("loading state: %w", err)
	}

	lastRun := time.Time{}
	if ss, ok := state.Schedules[sched.Name]; ok && ss.LastError == "" {
		lastRun = ss.LastRun
	}

	// A period-bound schedule restarts its cadence at each period boundary, so
	// the window never reaches back past the start of the open audit period.
	if p := s.periodFor(sched); p != nil {
		return AnchorLastRun(lastRun, p), nil
	}
	return lastRun, nil
}

// RunProviderSync executes provider synchronization for a schedule. It resolves
// the sync window from schedule state, invokes the supplied sync function, and
// returns a summary; recording completion in schedule state remains the
// caller's job, as it is for evidence collection runs.
func (s *Scheduler) RunProviderSync(ctx context.Context, sched Schedule, run ProviderSyncFunc) (*ProviderSyncSummary, error) {
	if run == nil {
		return nil, fmt.Errorf("no provider sync executor configured")
	}
	if !sched.IsProviderSync() {
		return nil, fmt.Errorf("schedule %q does not name a provider to sync", sched.Name)
	}

	since, err := s.SyncSince(sched)
	if err != nil {
		return nil, err
	}

	start := time.Now()
	summary := &ProviderSyncSummary{
		Schedule: sched.Name,
		Provider: sched.Provider,
		Since:    since,
	}

	results, runErr := run(ctx, sched.SyncProviderName(), since)
	summary.Results = results
	if runErr != nil {
		// Partial results are kept: providers synced before the failure are
		// still reported, and the error is recorded alongside them.
		summary.Errors = append(summary.Errors, runErr.Error())
	}
	summary.Duration = time.Since(start)

	return summary, nil
}
