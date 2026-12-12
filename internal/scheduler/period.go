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
	"fmt"
	"sort"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/lifecycle"
)

// periodDateLayouts are the accepted forms for audit period boundaries in
// configuration: a bare date (interpreted as UTC midnight) or full RFC3339.
var periodDateLayouts = []string{
	time.RFC3339,
	"2006-01-02T15:04:05",
	"2006-01-02",
}

// ParsePeriodTime parses an audit period boundary from configuration.
func ParsePeriodTime(value string) (time.Time, error) {
	for _, layout := range periodDateLayouts {
		if t, err := time.Parse(layout, value); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid audit period time %q (want YYYY-MM-DD or RFC3339)", value)
}

// AuditPeriodsFromConfig converts configured audit periods into lifecycle
// audit periods. Periods with an empty state default to the state machine's
// initial state. Each period is validated before being returned.
func AuditPeriodsFromConfig(cfgs []config.AuditPeriodConfig) ([]*lifecycle.AuditPeriod, error) {
	if len(cfgs) == 0 {
		return nil, nil
	}

	sm := lifecycle.NewAuditPeriodStateMachine()
	periods := make([]*lifecycle.AuditPeriod, 0, len(cfgs))

	for _, c := range cfgs {
		start, err := ParsePeriodTime(c.Start)
		if err != nil {
			return nil, fmt.Errorf("audit period %q start: %w", c.Name, err)
		}
		// A bare end date means "through the end of that day".
		end, err := ParsePeriodTime(c.End)
		if err != nil {
			return nil, fmt.Errorf("audit period %q end: %w", c.Name, err)
		}
		if len(c.End) == len("2006-01-02") {
			end = end.Add(24*time.Hour - time.Nanosecond)
		}

		state := sm.Initial
		if c.State != "" {
			state = lifecycle.State(c.State)
		}

		p := &lifecycle.AuditPeriod{
			Name:      c.Name,
			Framework: c.Framework,
			Start:     start,
			End:       end,
			State:     state,
			Tasks:     c.Tasks,
		}
		if err := p.Validate(); err != nil {
			return nil, err
		}
		periods = append(periods, p)
	}

	return periods, nil
}

// SetAuditPeriods binds audit periods to the scheduler. Schedules that name an
// audit period (via `audit_period` in config) then have their cadence gated and
// anchored by that period's boundaries and lifecycle state.
func (s *Scheduler) SetAuditPeriods(periods []*lifecycle.AuditPeriod) {
	s.periods = make(map[string]*lifecycle.AuditPeriod, len(periods))
	for _, p := range periods {
		if p == nil || p.Name == "" {
			continue
		}
		s.periods[p.Name] = p
	}
}

// AuditPeriod returns the bound audit period with the given name, or nil.
func (s *Scheduler) AuditPeriod(name string) *lifecycle.AuditPeriod {
	if name == "" || s.periods == nil {
		return nil
	}
	return s.periods[name]
}

// periodFor returns the audit period a schedule is bound to, or nil when the
// schedule is not period-bound.
func (s *Scheduler) periodFor(sched Schedule) *lifecycle.AuditPeriod {
	return s.AuditPeriod(sched.AuditPeriod)
}

// AnchorLastRun applies the audit period boundary to a schedule's last-run time.
// Cadence restarts at each period boundary: a run that happened before the
// period opened does not count against the cadence inside the period, so the
// period start becomes the effective anchor.
func AnchorLastRun(lastRun time.Time, p *lifecycle.AuditPeriod) time.Time {
	if p == nil {
		return lastRun
	}
	if lastRun.IsZero() || lastRun.Before(p.Start) {
		return p.Start
	}
	return lastRun
}

// NextDueInPeriod computes the next scheduled occurrence of cronExpr strictly
// after `after`, clamped to the audit period window. It reports ok=false when
// the next occurrence would fall past the period end (nothing more is due in
// this period). With a nil period it behaves like NextRun.
func NextDueInPeriod(cronExpr string, after time.Time, p *lifecycle.AuditPeriod) (time.Time, bool, error) {
	anchor := AnchorLastRun(after, p)

	next, err := NextRun(cronExpr, anchor)
	if err != nil {
		return time.Time{}, false, err
	}
	if p == nil {
		return next, true, nil
	}
	if next.After(p.End) {
		return time.Time{}, false, nil
	}
	return next, true, nil
}

// IsDueInPeriod reports whether a period-bound schedule is due at `now`.
//
// Period boundaries drive the cadence:
//   - the period must be in a collection state and `now` must fall inside the
//     period window (see lifecycle.AuditPeriod.IsCollecting);
//   - the cadence anchor is the later of the schedule's last run and the period
//     start, so each new period restarts the cadence;
//   - a schedule that has never run inside an open period is immediately due.
//
// With a nil period this degrades to the plain cron evaluation in IsDue.
func IsDueInPeriod(cronExpr string, lastRun, now time.Time, p *lifecycle.AuditPeriod) (bool, error) {
	if p == nil {
		return IsDue(cronExpr, lastRun, now)
	}
	if !p.IsCollecting(now) {
		return false, nil
	}

	anchor := AnchorLastRun(lastRun, p)
	if anchor.Equal(p.Start) && (lastRun.IsZero() || lastRun.Before(p.Start)) {
		// First evaluation inside this period: the boundary itself makes the
		// schedule due, so collection starts as soon as the window opens.
		return true, nil
	}

	next, err := NextRun(cronExpr, anchor)
	if err != nil {
		return false, err
	}
	if next.After(p.End) {
		return false, nil
	}
	return !next.After(now), nil
}

// PeriodDeadline returns the date by which evidence for a period-bound schedule
// must be collected: the earlier of the next cron occurrence and the period end.
// It returns nil when the schedule is not period-bound or nothing further is due.
func PeriodDeadline(cronExpr string, lastRun time.Time, p *lifecycle.AuditPeriod) (*time.Time, error) {
	if p == nil {
		return nil, nil
	}

	next, ok, err := NextDueInPeriod(cronExpr, lastRun, p)
	if err != nil {
		return nil, err
	}
	if !ok {
		// Nothing more fires inside the window; the period end is the deadline.
		end := p.End
		return &end, nil
	}
	if next.After(p.End) {
		end := p.End
		return &end, nil
	}
	return &next, nil
}

// TasksInPeriod returns the evidence task refs in scope for the named period.
func (s *Scheduler) TasksInPeriod(name string) []string {
	p := s.AuditPeriod(name)
	if p == nil {
		return nil
	}
	return p.Tasks
}

// ActivePeriods returns bound audit periods that are accepting scheduled
// collection at time t.
func (s *Scheduler) ActivePeriods(t time.Time) []*lifecycle.AuditPeriod {
	var active []*lifecycle.AuditPeriod
	for _, p := range s.periods {
		if p.IsCollecting(t) {
			active = append(active, p)
		}
	}
	sort.Slice(active, func(i, j int) bool { return active[i].Name < active[j].Name })
	return active
}

// LoadAuditPeriods reconciles configured audit periods with persisted lifecycle
// state and returns the merged set. The observation window, framework, and
// in-scope tasks are owned by configuration; the current lifecycle state and
// transition history are owned by the state store, so a period that has been
// advanced (e.g., planning -> fieldwork) keeps its state across runs. Periods
// declared in config but not yet persisted are written to the store so their
// state survives the next invocation.
func LoadAuditPeriods(cfgs []config.AuditPeriodConfig, stateDir string, now time.Time) ([]*lifecycle.AuditPeriod, error) {
	periods, err := AuditPeriodsFromConfig(cfgs)
	if err != nil {
		return nil, err
	}
	if len(periods) == 0 {
		return nil, nil
	}

	store := lifecycle.NewPeriodStore(stateDir)
	sm := lifecycle.NewAuditPeriodStateMachine()
	err = store.Update(func(state *lifecycle.AuditPeriodState) error {
		for _, p := range periods {
			if stored, ok := state.Periods[p.Name]; ok && sm.IsValidState(stored.State) {
				p.State = stored.State
				p.History = stored.History
				p.UpdatedAt = stored.UpdatedAt
			} else {
				p.UpdatedAt = now
			}
			state.Periods[p.Name] = p
		}
		state.UpdatedAt = now
		return nil
	})
	if err != nil {
		return nil, err
	}

	return periods, nil
}
