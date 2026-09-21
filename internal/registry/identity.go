// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"fmt"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/logger"
)

// LedgerBinder allocates native references through the append-only policy,
// control, and evidence-task ledgers and persists each allocation. It is the
// production NativeIdentity for provider sync.
type LedgerBinder struct {
	Policies *PolicyRegistry
	Controls *ControlRegistry
	Tasks    *EvidenceTaskRegistry
}

// LoadLedgerBinder loads the three ledgers rooted at dataDir. A missing file
// is not fatal: the ledger starts empty and is created on first save.
func LoadLedgerBinder(dataDir string, log logger.Logger) (*LedgerBinder, error) {
	if dataDir == "" {
		return nil, fmt.Errorf("data directory is required to allocate native IDs")
	}
	policies := NewPolicyRegistry(dataDir)
	if log != nil {
		policies.SetLogger(log)
	}
	if err := policies.LoadRegistry(); err != nil && log != nil {
		log.Warn("failed to load policy registry", logger.Error(err))
	}
	controls := NewControlRegistry(dataDir)
	if log != nil {
		controls.SetLogger(log)
	}
	if err := controls.LoadRegistry(); err != nil && log != nil {
		log.Warn("failed to load control registry", logger.Error(err))
	}
	tasks := NewEvidenceTaskRegistry(dataDir)
	if log != nil {
		tasks.SetLogger(log)
	}
	if err := tasks.LoadRegistry(); err != nil && log != nil {
		log.Warn("failed to load evidence task registry", logger.Error(err))
	}
	return &LedgerBinder{Policies: policies, Controls: controls, Tasks: tasks}, nil
}

// BindPolicy assigns the authoritative native reference and persists the ledger.
func (b *LedgerBinder) BindPolicy(policy *domain.Policy) error {
	if b == nil || b.Policies == nil {
		return fmt.Errorf("policy ledger is not configured")
	}
	ref, err := b.Policies.RegisterPolicyChecked(policy)
	policy.ReferenceID = ref
	if saveErr := b.Policies.SaveRegistry(); saveErr != nil {
		return saveErr
	}
	return err
}

// BindControl assigns the authoritative native reference and persists the ledger.
func (b *LedgerBinder) BindControl(control *domain.Control) error {
	if b == nil || b.Controls == nil {
		return fmt.Errorf("control ledger is not configured")
	}
	ref, err := b.Controls.RegisterControlChecked(control)
	control.ReferenceID = ref
	if saveErr := b.Controls.SaveRegistry(); saveErr != nil {
		return saveErr
	}
	return err
}

// BindEvidenceTask assigns the authoritative native reference and persists the ledger.
func (b *LedgerBinder) BindEvidenceTask(task *domain.EvidenceTask) error {
	if b == nil || b.Tasks == nil {
		return fmt.Errorf("evidence-task ledger is not configured")
	}
	ref, err := b.Tasks.RegisterTaskChecked(task)
	task.ReferenceID = ref
	if saveErr := b.Tasks.SaveRegistry(); saveErr != nil {
		return saveErr
	}
	return err
}
