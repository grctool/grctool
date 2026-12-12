// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package sync

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/filelock"
	"github.com/grctool/grctool/internal/interfaces"
	"github.com/grctool/grctool/internal/naming"
)

// EntityState is what the engine remembers about one entity of one provider.
type EntityState struct {
	// Fields is the last synced copy: the fields the provider carries, as they
	// stood locally after the last successful import or export. It is how a
	// local edit is detected and how an export knows what changed.
	Fields map[string]string `json:"fields,omitempty"`
	// Remote holds the provider's text of those fields it keeps in another form
	// than Fields. Local edits are judged against Fields, remote ones against
	// this laid over Fields.
	Remote map[string]string `json:"remote,omitempty"`
	// Pending is a remote change that was seen and not applied. It is examined
	// again on the next run, because change detection will not report it twice.
	Pending *PendingChange `json:"pending,omitempty"`
	// RemoteHash is the content hash the remote record had at the last sync.
	// It keeps a record deleted locally from being imported again while the
	// remote one is unchanged.
	RemoteHash string `json:"remote_hash,omitempty"`
	// Creating records a create that was sent for a local entity and whose
	// record ID is not yet stored on it. It is kept under createKey.
	Creating *CreateIntent `json:"creating,omitempty"`
	// Imported names the local record an import created for this remote one, and
	// ImportedAt says when.
	Imported   string    `json:"imported,omitempty"`
	ImportedAt time.Time `json:"imported_at,omitzero"`
}

// remoteFields is the last synced copy of the remote record.
func (s *EntityState) remoteFields() map[string]string {
	if s.Fields == nil {
		return nil
	}
	out := maps.Clone(s.Fields)
	maps.Copy(out, s.Remote)
	return out
}

// setCopy stores what each side was seen to hold.
func (s *EntityState) setCopy(local, remote map[string]string) {
	s.Fields, s.Remote = local, nil
	for _, name := range ChangedFields(local, remote) {
		if s.Remote == nil {
			s.Remote = map[string]string{}
		}
		s.Remote[name] = remote[name]
	}
}

// CreateIntent keeps a local entity from being created again without the
// operator's word: a create was sent and its answer was lost, or, with
// Unlinked, the operator removed its link.
type CreateIntent struct {
	At       time.Time         `json:"at"`
	Fields   map[string]string `json:"fields,omitempty"`
	Unlinked bool              `json:"unlinked,omitempty"`
	// CopyOf names the record an unlinked entity was imported from, when
	// another entity is now linked to it.
	CopyOf string `json:"copy_of,omitempty"`
}

// PendingChange is a remote change that still has to be applied or decided.
type PendingChange struct {
	Change interfaces.ChangeEntry `json:"change"`
}

type providerState struct {
	Entities map[string]*EntityState `json:"entities"`
}

// StateStore persists EntityState per provider under <data_dir>/.sync/state.
type StateStore struct {
	dir     string
	dataDir string
}

// NewStateStore returns the store under dataDir.
func NewStateStore(dataDir string) *StateStore {
	return &StateStore{dir: filepath.Join(dataDir, ".sync", "state"), dataDir: dataDir}
}

var unsafeFileChars = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

func (s *StateStore) path(provider string) string {
	return filepath.Join(s.dir, unsafeFileChars.ReplaceAllString(provider, "_")+".json")
}

func stateKey(entityType, externalID string) string { return entityType + "/" + externalID }

const createPrefix = "create/"

// createKey is the state key of a create intent: local entities have no remote
// ID yet, so it is kept under the local one.
func createKey(entityType, localID string) string { return createPrefix + entityType + "/" + localID }

// Load reads a provider's state. A missing file is empty state; an unreadable
// one is an error, because treating it as empty would forget conflicts.
func (s *StateStore) Load(provider string) (map[string]*EntityState, error) {
	path := s.path(provider)
	if err := naming.CheckDataPath(s.dataDir, path); err != nil {
		return nil, err
	}
	data, err := naming.ReadRegularFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]*EntityState{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading sync state: %w", err)
	}
	var state providerState
	err = json.Unmarshal(data, &state)
	damaged := err != nil || state.Entities == nil
	for _, entity := range state.Entities {
		damaged = damaged || entity == nil
	}
	if damaged {
		return nil, fmt.Errorf("sync state file %s is corrupt and was not modified. It holds the creates whose answer "+
			"was lost, which could then be sent twice. Restore it from a backup, or else, in this order: "+
			"(1) move the file aside; (2) in %s, find the records made from local records that have no external_ids.%s; "+
			"(3) link every one of them with `grctool sync provider %s --direction inbound --link REFERENCE=REMOTE_ID`; "+
			"(4) only then run a normal sync. A backup older than a lost create needs the same steps",
			s.path(provider), provider, provider, provider)
	}
	return state.Entities, nil
}

// Update changes one entity's state under the file lock.
func (s *StateStore) Update(provider, key string, fn func(*EntityState)) error {
	return s.UpdateAll(provider, map[string]func(*EntityState){key: fn})
}

// UpdateAll changes the state of several entities in one write.
func (s *StateStore) UpdateAll(provider string, changes map[string]func(*EntityState)) error {
	path := s.path(provider)
	if err := naming.CheckDataPath(s.dataDir, path+".lock"); err != nil {
		return err
	}
	return filelock.With(path+".lock", filelock.DefaultTimeout, func() error {
		entities, err := s.Load(provider)
		if err != nil {
			return err
		}
		for key, fn := range changes {
			entity := entities[key]
			if entity == nil {
				entity = &EntityState{}
			}
			fn(entity)
			if entity.Fields == nil && entity.Pending == nil && entity.RemoteHash == "" && entity.Creating == nil &&
				entity.Imported == "" {
				delete(entities, key)
			} else {
				entities[key] = entity
			}
		}
		return writeJSONAtomic(path, providerState{Entities: entities})
	})
}

func writeJSONAtomic(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding sync state: %w", err)
	}
	if err := config.WriteNewFile(path, data, 0o600); err != nil {
		return fmt.Errorf("writing sync state: %w", err)
	}
	return nil
}
