// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/filelock"
	"github.com/grctool/grctool/internal/logger"
)

// Kind names an entity type for scanning.
type Kind string

const (
	KindPolicy       Kind = "policy"
	KindControl      Kind = "control"
	KindEvidenceTask Kind = "evidence_task"
)

// FileClaim is what one entity file says about its own identity, taken from the
// file without requiring it to parse as a full entity.
type FileClaim struct {
	Path      string
	EntityID  string // "id" in the file; empty when the file has none
	Reference string // "reference_id" in the file; empty when it has none
	// NameReference is the reference the file name carries: the part before the
	// first underscore, or the whole stem when there is none ("POL-0001.json").
	NameReference string
	Name          string
	Framework     string
	Status        string
	// Unreadable is true when the file is not valid JSON at all.
	Unreadable bool
}

// Scanner lists the identity claims of every entity file of a kind.
type Scanner interface {
	ScanFileClaims(kind Kind) ([]FileClaim, error)
}

// Allocator is the single place references are issued from. Opening it takes
// the cross-process lock, loads the three ledgers, and then makes every
// reference that a ledger row or an entity file already holds unavailable:
// retired rows, files with no id, files that do not parse, and references that
// appear only in a file name. Nothing issued afterwards can repeat one of them.
//
// The lock stays held until Close, so callers keep it across load, allocate,
// save and the entity write. The kernel drops it if the process dies.
type Allocator struct {
	Policies *PolicyRegistry
	Controls *ControlRegistry
	Tasks    *EvidenceTaskRegistry

	// Warnings describes entity files whose claim was rejected, and files that
	// could not be read. The files are never changed.
	Warnings []string

	lock *filelock.Lock
}

// LockPath is the allocator lock file under dataDir.
func LockPath(dataDir string) string {
	return filepath.Join(dataDir, "docs", ".allocator.lock")
}

// OpenAllocator locks the data directory and prepares the ledgers. scan may be
// nil, in which case only ledger rows protect references.
func OpenAllocator(dataDir string, scan Scanner, log logger.Logger) (*Allocator, error) {
	if dataDir == "" {
		return nil, fmt.Errorf("data directory is required to allocate native IDs")
	}
	lock, err := filelock.Acquire(LockPath(dataDir), 30*time.Second)
	if err != nil {
		return nil, err
	}
	a := &Allocator{lock: lock}
	if err := a.load(dataDir, scan, log); err != nil {
		_ = lock.Release()
		return nil, err
	}
	return a, nil
}

func (a *Allocator) load(dataDir string, scan Scanner, log logger.Logger) error {
	a.Policies = NewPolicyRegistry(dataDir)
	a.Controls = NewControlRegistry(dataDir)
	a.Tasks = NewEvidenceTaskRegistry(dataDir)
	if log != nil {
		a.Policies.SetLogger(log)
		a.Controls.SetLogger(log)
		a.Tasks.SetLogger(log)
	}
	// A ledger that cannot be read stops the allocation. Guessing would reissue.
	if err := a.Policies.LoadRegistry(); err != nil {
		return fmt.Errorf("policy ledger: %w", err)
	}
	if err := a.Controls.LoadRegistry(); err != nil {
		return fmt.Errorf("control ledger: %w", err)
	}
	if err := a.Tasks.LoadRegistry(); err != nil {
		return fmt.Errorf("evidence task ledger: %w", err)
	}
	if scan == nil {
		return nil
	}
	for _, kind := range []Kind{KindPolicy, KindControl, KindEvidenceTask} {
		claims, err := scan.ScanFileClaims(kind)
		if err != nil {
			return fmt.Errorf("scan %s files: %w", kind, err)
		}
		a.bindClaims(kind, claims)
	}
	return nil
}

func (a *Allocator) ledger(kind Kind) *referenceLedger {
	switch kind {
	case KindPolicy:
		return a.Policies.ledger
	case KindControl:
		return a.Controls.ledger
	default:
		return a.Tasks.ledger
	}
}

// bindClaims binds files that have an id and a reference to the ledger, then
// reserves every other reference the files name.
func (a *Allocator) bindClaims(kind Kind, claims []FileClaim) {
	l := a.ledger(kind)
	for _, c := range claims {
		if c.Unreadable {
			a.Warnings = append(a.Warnings, fmt.Sprintf("%s is not valid JSON; its name keeps %s reserved. Fix or remove the file", c.Path, orNone(c.NameReference)))
			continue
		}
		err := l.bindExisting(c.EntityID, c.Reference, entityInfo{Name: c.Name, Framework: c.Framework, Status: c.Status})
		if conflict, ok := err.(*ReferenceConflict); ok {
			a.Warnings = append(a.Warnings, rejectedClaim(kind, c, conflict))
		}
	}
	var held []string
	for _, c := range claims {
		held = append(held, c.Reference, c.NameReference)
	}
	l.reserve(held)
}

func rejectedClaim(kind Kind, c FileClaim, conflict *ReferenceConflict) string {
	if conflict.Reason == ReasonRebindEntity {
		return fmt.Sprintf("%s: the ledger has reference %s for %s id %q, but the file says %s. The claim was rejected and the file was not changed; correct the file's reference_id to %s",
			c.Path, conflict.ExistingReference, kind, c.EntityID, c.Reference, conflict.ExistingReference)
	}
	return fmt.Sprintf("%s: %s %q claims %s, which %s already holds. The claim was rejected and the file was not changed; give this file a reference_id that is not in use",
		c.Path, kind, c.EntityID, c.Reference, conflict.HolderTaskID)
}

func orNone(s string) string {
	if strings.TrimSpace(s) == "" {
		return "no reference"
	}
	return s
}

// Save writes every ledger that changed.
func (a *Allocator) Save() error {
	for _, l := range []*referenceLedger{a.Policies.ledger, a.Controls.ledger, a.Tasks.ledger} {
		if err := l.saveIfDirty(); err != nil {
			return err
		}
	}
	return nil
}

// Close releases the lock. It does not save.
func (a *Allocator) Close() error {
	if a == nil {
		return nil
	}
	return a.lock.Release()
}

// LedgerSnapshot is the bytes of the three ledger files as they were, so a
// caller whose later write fails can put them back. A nil entry means the file
// did not exist.
type LedgerSnapshot map[string][]byte

// Snapshot reads the ledger files from disk. The lock is held, so nobody else
// changes them between Snapshot and Restore.
func (a *Allocator) Snapshot() (LedgerSnapshot, error) {
	snap := LedgerSnapshot{}
	for _, l := range []*referenceLedger{a.Policies.ledger, a.Controls.ledger, a.Tasks.ledger} {
		data, err := os.ReadFile(l.filePath)
		switch {
		case err == nil:
			snap[l.filePath] = data
		case os.IsNotExist(err):
			snap[l.filePath] = nil
		default:
			return nil, fmt.Errorf("read ledger %s: %w", l.filePath, err)
		}
	}
	return snap, nil
}

// Restore writes every ledger file back to what Snapshot read. It tries all of
// them and reports each one it could not restore.
func (a *Allocator) Restore(snap LedgerSnapshot) error {
	paths := map[string]bool{a.Policies.ledger.filePath: true, a.Controls.ledger.filePath: true, a.Tasks.ledger.filePath: true}
	var failed []string
	for path, data := range snap {
		if !paths[path] {
			failed = append(failed, fmt.Sprintf("%s: unexpected ledger path", path))
			continue
		}
		var err error
		if data == nil {
			if err = os.Remove(path); os.IsNotExist(err) {
				err = nil
			}
		} else if cur, rerr := os.ReadFile(path); rerr != nil || !bytes.Equal(cur, data) { // #nosec G304 -- The path must equal one of this allocator's three fixed registry paths above.
			err = config.WriteNewFile(path, data, 0o600)
		}
		if err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", path, err))
		}
	}
	if len(failed) > 0 {
		sort.Strings(failed)
		return fmt.Errorf("could not restore ledger: %s", strings.Join(failed, "; "))
	}
	return nil
}
