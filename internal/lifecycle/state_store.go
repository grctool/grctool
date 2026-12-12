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
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/filelock"

	"gopkg.in/yaml.v3"
)

// entityStateFile is the file under the state directory (`<data_dir>/.state/`)
// that holds the lifecycle state of policies, controls and evidence tasks.
const entityStateFile = "lifecycle_state.yaml"

// StateChange is one recorded transition.
type StateChange struct {
	From   State     `json:"from" yaml:"from"`
	To     State     `json:"to" yaml:"to"`
	At     time.Time `json:"at" yaml:"at"`
	Reason string    `json:"reason,omitempty" yaml:"reason,omitempty"`
}

// EntityRecord is the stored lifecycle state of one entity.
type EntityRecord struct {
	State     State         `json:"state" yaml:"state"`
	UpdatedAt time.Time     `json:"updated_at" yaml:"updated_at"`
	History   []StateChange `json:"history,omitempty" yaml:"history,omitempty"`
	// ApprovedVersion counts the approvals of a policy. Each transition to
	// approved makes the next version. It is not the provider's version text.
	ApprovedVersion int `json:"approved_version,omitempty" yaml:"approved_version,omitempty"`
}

// EntityStateFile is the persisted content of lifecycle_state.yaml:
// entity type -> entity key -> record.
type EntityStateFile struct {
	Entities  map[EntityType]map[string]*EntityRecord `json:"entities" yaml:"entities"`
	UpdatedAt time.Time                               `json:"updated_at" yaml:"updated_at"`
}

// EntityKey is the key an entity's state is stored under: its ID, or its
// reference when it has no ID.
func EntityKey(id, ref string) string {
	if id != "" {
		return id
	}
	return ref
}

// Record returns the stored record for an entity, or nil.
func (f *EntityStateFile) Record(t EntityType, key string) *EntityRecord {
	if f == nil {
		return nil
	}
	return f.Entities[t][key]
}

// Effective returns the state of an entity. The state file wins. If the entity
// has no record there, legacy (the lifecycle_state field in the entity's own
// JSON, written by earlier versions) is used, and failing that the machine's
// initial state.
func (f *EntityStateFile) Effective(t EntityType, key, legacy string, sm *StateMachine) State {
	if r := f.Record(t, key); r != nil && r.State != "" {
		return r.State
	}
	if legacy != "" {
		return State(legacy)
	}
	return sm.Initial
}

// EverReached reports whether the entity's recorded history shows it entered
// or left the given state and has not since been moved to one of the "undo" states.
func (f *EntityStateFile) EverReached(t EntityType, key string, state State, undo ...State) bool {
	r := f.Record(t, key)
	if r == nil {
		return false
	}
	reached := false
	for _, c := range r.History {
		// Leaving a state proves the entity was in it, even when the entry
		// was never recorded (state set in the entity's own JSON).
		if c.From == state {
			reached = true
		}
		if c.To == state {
			reached = true
			continue
		}
		for _, u := range undo {
			if c.To == u {
				reached = false
			}
		}
	}
	return reached
}

// LastReached returns when the entity was last recorded to enter a state, or
// the zero time.
func (f *EntityStateFile) LastReached(t EntityType, key string, state State) time.Time {
	var last time.Time
	if r := f.Record(t, key); r != nil {
		for _, c := range r.History {
			if c.To == state && c.At.After(last) {
				last = c.At
			}
		}
	}
	return last
}

// EntityStateStore persists policy, control and evidence-task lifecycle state.
// Writes are atomic (temp file in the same directory, then rename) and all
// timestamps are UTC.
type EntityStateStore struct {
	stateDir string
}

// NewEntityStateStore creates a store rooted at the given state directory.
func NewEntityStateStore(stateDir string) *EntityStateStore {
	return &EntityStateStore{stateDir: stateDir}
}

// Dir returns the state directory.
func (s *EntityStateStore) Dir() string { return s.stateDir }

// Path returns the state file path.
func (s *EntityStateStore) Path() string {
	return filepath.Join(s.stateDir, entityStateFile)
}

// lockPath is the lock file held across load, validate and save, so
// concurrent grctool processes cannot lose each other's updates.
func (s *EntityStateStore) lockPath() string { return s.Path() + ".lock" }

// Load reads the state file. A missing file is an empty state. An unreadable
// or corrupt file is an error naming the file; it is never treated as empty,
// so a later write cannot overwrite it.
func (s *EntityStateStore) Load() (*EntityStateFile, error) {
	f := &EntityStateFile{}
	data, err := os.ReadFile(s.Path())
	if err != nil {
		if os.IsNotExist(err) {
			f.Entities = map[EntityType]map[string]*EntityRecord{}
			return f, nil
		}
		return nil, fmt.Errorf("reading lifecycle state file %s: %w", s.Path(), err)
	}
	// An existing file that is empty (for example truncated by a crash) or has
	// no entities key is corrupt, not "no state": the next write would
	// otherwise replace whatever it used to hold.
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("lifecycle state file %s is corrupt: it is empty (restore it or remove it; it was not modified)", s.Path())
	}
	if err := yaml.Unmarshal(data, f); err != nil {
		return nil, fmt.Errorf("lifecycle state file %s is corrupt (fix or remove it; it was not modified): %w", s.Path(), err)
	}
	if f.Entities == nil {
		return nil, fmt.Errorf("lifecycle state file %s is corrupt: it has no entities key (restore it or remove it; it was not modified)", s.Path())
	}
	for t, m := range f.Entities {
		for k, r := range m {
			if r == nil || r.State == "" {
				return nil, fmt.Errorf("lifecycle state file %s is corrupt: %s %q has no state (fix or remove it; it was not modified)", s.Path(), t, k)
			}
		}
	}
	return f, nil
}

func (s *EntityStateStore) save(f *EntityStateFile) error {
	if err := os.MkdirAll(s.stateDir, 0o700); err != nil {
		return fmt.Errorf("creating state directory: %w", err)
	}
	data, err := yaml.Marshal(f)
	if err != nil {
		return fmt.Errorf("marshaling lifecycle state: %w", err)
	}
	return atomicWriteFile(s.Path(), data)
}

// Transition validates from -> to against sm, records it with a UTC timestamp
// and reason, and persists it. legacy is the entity's own JSON lifecycle_state
// and only matters when the file has no record for the entity. It returns the
// state the entity was in.
func (s *EntityStateStore) Transition(sm *StateMachine, key, legacy string, to State, reason string, at time.Time) (_ State, resultErr error) {
	lock, err := filelock.Acquire(s.lockPath(), filelock.DefaultTimeout)
	if err != nil {
		return "", err
	}
	defer lock.ReleaseInto(&resultErr)

	f, err := s.Load()
	if err != nil {
		return "", err
	}
	from := f.Effective(sm.EntityType, key, legacy, sm)
	if !sm.CanTransition(from, to) {
		return from, fmt.Errorf("cannot transition %s %s from %q to %q (valid transitions: %s)",
			sm.EntityType, key, from, to, joinStateList(sm.ValidTransitionsFrom(from)))
	}
	at = at.UTC()
	if f.Entities[sm.EntityType] == nil {
		f.Entities[sm.EntityType] = map[string]*EntityRecord{}
	}
	r := f.Entities[sm.EntityType][key]
	if r == nil {
		r = &EntityRecord{}
		f.Entities[sm.EntityType][key] = r
	}
	if sm.EntityType == EntityPolicy && to == PolicyApproved {
		if r.ApprovedVersion == 0 {
			// Approvals recorded before versions were counted.
			for _, c := range r.History {
				if c.To == to {
					r.ApprovedVersion++
				}
			}
		}
		r.ApprovedVersion++
	}
	r.State = to
	r.UpdatedAt = at
	r.History = append(r.History, StateChange{From: from, To: to, At: at, Reason: reason})
	f.UpdatedAt = at
	if err := s.save(f); err != nil {
		return from, err
	}
	return from, nil
}

func joinStateList(states []State) string {
	out := ""
	for i, s := range states {
		if i > 0 {
			out += ", "
		}
		out += string(s)
	}
	return out
}

// atomicWriteFile writes data to path through a uniquely named temp file in
// the same directory followed by a rename.
func atomicWriteFile(path string, data []byte) error {
	return config.WriteNewFile(path, data, 0o600)
}
