// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"fmt"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/logger"
)

// LedgerBinder allocates native references for provider sync. Every bind opens
// the Allocator (cross-process lock, ledgers, entity files), allocates, saves
// the ledger and releases the lock, so a reference it issues is already on disk
// in the ledger before the caller writes the entity file.
//
// Policies, Controls and Tasks are the registries as of the last bind.
type LedgerBinder struct {
	Policies *PolicyRegistry
	Controls *ControlRegistry
	Tasks    *EvidenceTaskRegistry

	dataDir string
	scan    Scanner
	log     logger.Logger
}

// LoadLedgerBinder loads the three ledgers rooted at dataDir. A missing file
// is not fatal: the ledger starts empty and is created on first save. Without a
// scanner, only ledger rows protect references; production callers use
// LoadLedgerBinderWithScanner.
func LoadLedgerBinder(dataDir string, log logger.Logger) (*LedgerBinder, error) {
	return LoadLedgerBinderWithScanner(dataDir, log, nil)
}

// LoadLedgerBinderWithScanner is LoadLedgerBinder with entity files as a second
// source of held references.
func LoadLedgerBinderWithScanner(dataDir string, log logger.Logger, scan Scanner) (*LedgerBinder, error) {
	a, err := OpenAllocator(dataDir, scan, log)
	if err != nil {
		return nil, err
	}
	defer a.Close()
	return &LedgerBinder{Policies: a.Policies, Controls: a.Controls, Tasks: a.Tasks, dataDir: dataDir, scan: scan, log: log}, nil
}

func (b *LedgerBinder) with(fn func(a *Allocator) error) error {
	a, err := OpenAllocator(b.dataDir, b.scan, b.log)
	if err != nil {
		return err
	}
	defer a.Close()
	for _, w := range a.Warnings {
		if b.log != nil {
			b.log.Warn(w)
		}
	}
	err = fn(a)
	if saveErr := a.Save(); saveErr != nil {
		return saveErr
	}
	b.Policies, b.Controls, b.Tasks = a.Policies, a.Controls, a.Tasks
	return err
}

// BindBatch runs work under one lock. work reserves references with bind, calls
// save, and writes the records only after that: a reference is on disk in the
// ledger before any file carries it. The entity files are read once for all.
func (b *LedgerBinder) BindBatch(work func(bind func(entity any) error, save func() error) error) error {
	return b.with(func(a *Allocator) error {
		return work(func(entity any) (err error) {
			switch e := entity.(type) {
			case *domain.Policy:
				e.ReferenceID, err = a.Policies.RegisterPolicyChecked(e)
			case *domain.Control:
				e.ReferenceID, err = a.Controls.RegisterControlChecked(e)
			case *domain.EvidenceTask:
				e.ReferenceID, err = a.Tasks.RegisterTaskChecked(e)
			default:
				err = fmt.Errorf("unknown entity %T", entity)
			}
			return err
		}, a.Save)
	})
}

// BindPolicy assigns the authoritative native reference and persists the ledger.
func (b *LedgerBinder) BindPolicy(policy *domain.Policy) error {
	if b == nil {
		return fmt.Errorf("policy ledger is not configured")
	}
	return b.with(func(a *Allocator) error {
		ref, err := a.Policies.RegisterPolicyChecked(policy)
		policy.ReferenceID = ref
		return err
	})
}

// BindControl assigns the authoritative native reference and persists the ledger.
func (b *LedgerBinder) BindControl(control *domain.Control) error {
	if b == nil {
		return fmt.Errorf("control ledger is not configured")
	}
	return b.with(func(a *Allocator) error {
		ref, err := a.Controls.RegisterControlChecked(control)
		control.ReferenceID = ref
		return err
	})
}

// BindEvidenceTask assigns the authoritative native reference and persists the ledger.
func (b *LedgerBinder) BindEvidenceTask(task *domain.EvidenceTask) error {
	if b == nil {
		return fmt.Errorf("evidence-task ledger is not configured")
	}
	return b.with(func(a *Allocator) error {
		ref, err := a.Tasks.RegisterTaskChecked(task)
		task.ReferenceID = ref
		return err
	})
}
