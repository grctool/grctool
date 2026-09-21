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

package lifecycle

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"gopkg.in/yaml.v3"
)

// auditPeriodStateFile is the name of the audit period state file written into
// the state directory (`<data_dir>/.state/`), alongside the scheduler's own
// `schedule_state.yaml`.
const auditPeriodStateFile = "audit_period_state.yaml"

// AuditPeriodState is the persisted collection of audit periods. Multiple
// periods may be active at once (e.g., SOC 2 annual + ISO 27001 surveillance).
type AuditPeriodState struct {
	Periods   map[string]*AuditPeriod `json:"periods" yaml:"periods"`
	UpdatedAt time.Time               `json:"updated_at" yaml:"updated_at"`
}

// PeriodStore persists audit period lifecycle state to the state directory
// using atomic writes (write temp, then rename) to prevent corruption.
type PeriodStore struct {
	stateDir string
}

// NewPeriodStore creates a store rooted at the given state directory.
func NewPeriodStore(stateDir string) *PeriodStore {
	return &PeriodStore{stateDir: stateDir}
}

// statePath returns the full path to the audit period state file.
func (s *PeriodStore) statePath() string {
	return filepath.Join(s.stateDir, auditPeriodStateFile)
}

// Load reads persisted audit period state from disk. A missing state file
// yields an empty state rather than an error.
func (s *PeriodStore) Load() (*AuditPeriodState, error) {
	state := &AuditPeriodState{Periods: make(map[string]*AuditPeriod)}

	data, err := os.ReadFile(s.statePath())
	if err != nil {
		if os.IsNotExist(err) {
			return state, nil
		}
		return nil, fmt.Errorf("reading audit period state file: %w", err)
	}

	if err := yaml.Unmarshal(data, state); err != nil {
		return nil, fmt.Errorf("parsing audit period state file: %w", err)
	}
	if state.Periods == nil {
		state.Periods = make(map[string]*AuditPeriod)
	}

	return state, nil
}

// Save writes audit period state to disk, creating the state directory if
// needed and writing atomically.
func (s *PeriodStore) Save(state *AuditPeriodState) error {
	if state == nil {
		return fmt.Errorf("cannot save nil audit period state")
	}
	if err := os.MkdirAll(s.stateDir, 0o755); err != nil {
		return fmt.Errorf("creating state directory: %w", err)
	}

	data, err := yaml.Marshal(state)
	if err != nil {
		return fmt.Errorf("marshaling audit period state: %w", err)
	}

	tmp := s.statePath() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("writing temp audit period state file: %w", err)
	}
	if err := os.Rename(tmp, s.statePath()); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("renaming audit period state file: %w", err)
	}

	return nil
}

// Get returns the named period, or nil if it is not persisted.
func (s *PeriodStore) Get(name string) (*AuditPeriod, error) {
	state, err := s.Load()
	if err != nil {
		return nil, err
	}
	return state.Periods[name], nil
}

// List returns all persisted periods sorted by name for stable output.
func (s *PeriodStore) List() ([]*AuditPeriod, error) {
	state, err := s.Load()
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(state.Periods))
	for name := range state.Periods {
		names = append(names, name)
	}
	sort.Strings(names)

	periods := make([]*AuditPeriod, 0, len(names))
	for _, name := range names {
		periods = append(periods, state.Periods[name])
	}
	return periods, nil
}

// Upsert stores (or replaces) a period after validating it.
func (s *PeriodStore) Upsert(p *AuditPeriod, now time.Time) error {
	if err := p.Validate(); err != nil {
		return err
	}

	state, err := s.Load()
	if err != nil {
		return err
	}
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = now
	}
	state.Periods[p.Name] = p
	state.UpdatedAt = now
	return s.Save(state)
}

// Transition applies a validated state change to the named period and persists
// the result. It returns an error if the period is unknown or the transition is
// not permitted by the audit period state machine.
func (s *PeriodStore) Transition(name string, to State, at time.Time, reason string) (*AuditPeriod, error) {
	state, err := s.Load()
	if err != nil {
		return nil, err
	}

	p, ok := state.Periods[name]
	if !ok {
		return nil, fmt.Errorf("audit period %q not found", name)
	}
	if err := p.Transition(to, at, reason); err != nil {
		return nil, err
	}

	state.UpdatedAt = at
	if err := s.Save(state); err != nil {
		return nil, err
	}
	return p, nil
}

// Active returns the periods that are currently accepting scheduled evidence
// collection at time t.
func (s *PeriodStore) Active(t time.Time) ([]*AuditPeriod, error) {
	periods, err := s.List()
	if err != nil {
		return nil, err
	}

	var active []*AuditPeriod
	for _, p := range periods {
		if p.IsCollecting(t) {
			active = append(active, p)
		}
	}
	return active, nil
}
