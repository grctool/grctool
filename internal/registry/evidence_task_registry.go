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

package registry

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/logger"
)

// evidenceTaskRegistryComponent is the logging component name for the
// evidence-task registry.
const evidenceTaskRegistryComponent = "evidence-task-registry"

// evidenceTaskReferencePattern matches a well-formed evidence task native
// reference: ET-0001 and the older ET1 spelling.
var evidenceTaskReferencePattern = regexp.MustCompile(`(?i)^ET-?\d+$`)

// evidenceTaskLedgerSpec is the evidence task reference vocabulary (ET-NNNN).
var evidenceTaskLedgerSpec = ledgerSpec{
	component:    evidenceTaskRegistryComponent,
	fileName:     "evidence_task_registry.csv",
	entityColumn: "task_id",
	firstRefNum:  1,
	format:       func(num int) string { return fmt.Sprintf("ET-%04d", num) },
	valid:        evidenceTaskReferencePattern.MatchString,
	allocNumber:  evidenceTaskReferenceNumber,
	sortNumber:   evidenceTaskReferenceNumber,
}

// RegistryEntry represents a single entry in the evidence task registry.
type RegistryEntry struct {
	TaskID    string `json:"task_id"`
	Reference string `json:"reference"`
	Name      string `json:"name"`
	Framework string `json:"framework"`
	Status    string `json:"status"`
}

// EvidenceTaskRegistry manages the mapping between evidence task IDs and their
// reference codes (ET-0001).
//
// Allocation is append-only: a reference is allocated once, stays bound to the
// task it was allocated for, and is never reused or moved. Attempts to rebind
// an allocated reference are rejected and recorded via Conflicts. Removing a
// task retires its reference rather than freeing it.
type EvidenceTaskRegistry struct {
	ledger *referenceLedger
}

// NewEvidenceTaskRegistry creates a new evidence task registry
func NewEvidenceTaskRegistry(dataDir string) *EvidenceTaskRegistry {
	return &EvidenceTaskRegistry{ledger: newReferenceLedger(dataDir, evidenceTaskLedgerSpec)}
}

// SetLogger installs an explicit logger for reassignment reporting.
func (r *EvidenceTaskRegistry) SetLogger(log logger.Logger) {
	if r != nil {
		r.ledger.setLogger(log)
	}
}

// LoadRegistry loads the registry from the CSV file
func (r *EvidenceTaskRegistry) LoadRegistry() error {
	return r.ledger.load()
}

// SaveRegistry saves the registry to the CSV file
func (r *EvidenceTaskRegistry) SaveRegistry() error {
	return r.ledger.save()
}

func taskInfo(task *domain.EvidenceTask) entityInfo {
	return entityInfo{Name: task.Name, Framework: task.Framework, Status: task.Status}
}

// RegisterTask registers a new evidence task or updates an existing one. The
// reference is always allocated by the ledger; any ReferenceID already on the
// task is ignored. Use BindExisting for tasks that arrive with a reference.
func (r *EvidenceTaskRegistry) RegisterTask(task *domain.EvidenceTask) string {
	reference, _ := r.ledger.register(task.ID, "", taskInfo(task))
	return reference
}

// RegisterTaskChecked behaves like RegisterTask and also reports a rejected
// reassignment.
func (r *EvidenceTaskRegistry) RegisterTaskChecked(task *domain.EvidenceTask) (string, error) {
	return r.ledger.register(task.ID, "", taskInfo(task))
}

// BindExisting records the references that tasks already carry (for example
// from files on disk, hand-placed or synced earlier) so that no later
// allocation can return one of them. A task whose reference is already held by
// another task is not bound: the claim is rejected, the clash is returned, and
// the task's file is left as it is. Tasks without a reference are left alone.
func (r *EvidenceTaskRegistry) BindExisting(tasks []domain.EvidenceTask) []ReferenceConflict {
	var conflicts []ReferenceConflict
	for i := range tasks {
		task := &tasks[i]
		if task.ID == "" || task.ReferenceID == "" {
			continue
		}
		if err := r.ledger.bindExisting(task.ID, task.ReferenceID, taskInfo(task)); err != nil {
			if c, ok := err.(*ReferenceConflict); ok {
				conflicts = append(conflicts, *c)
			}
		}
	}
	return conflicts
}

// ReserveReferences marks references as taken without binding them to a task.
// It is used for files that exist on disk but cannot be parsed: their names
// still say which reference they hold.
func (r *EvidenceTaskRegistry) ReserveReferences(references []string) {
	r.ledger.reserve(references)
}

// Conflicts returns the rejected reassignment attempts, in detection order.
func (r *EvidenceTaskRegistry) Conflicts() []ReferenceConflict {
	return r.ledger.conflictList()
}

// IsReferenceAllocated reports whether a reference has ever been allocated,
// including retired and reserved ones.
func (r *EvidenceTaskRegistry) IsReferenceAllocated(reference string) bool {
	return r.ledger.isAllocated(reference)
}

// GetReference returns the reference for a given task ID
func (r *EvidenceTaskRegistry) GetReference(taskID string) (string, bool) {
	return r.ledger.reference(taskID)
}

// GetTaskID returns the task ID for a given reference
func (r *EvidenceTaskRegistry) GetTaskID(reference string) (string, bool) {
	return r.ledger.entityID(reference)
}

func toRegistryEntry(e *LedgerEntry) *RegistryEntry {
	return &RegistryEntry{TaskID: e.EntityID, Reference: e.Reference, Name: e.Name, Framework: e.Framework, Status: e.Status}
}

// GetEntry returns the full registry entry for a given task ID
func (r *EvidenceTaskRegistry) GetEntry(taskID string) (*RegistryEntry, bool) {
	entry, ok := r.ledger.entry(taskID)
	if !ok {
		return nil, false
	}
	return toRegistryEntry(entry), true
}

// GetAllEntries returns all registry entries sorted by reference number
func (r *EvidenceTaskRegistry) GetAllEntries() []*RegistryEntry {
	var out []*RegistryEntry
	for _, e := range r.ledger.allEntries() {
		out = append(out, toRegistryEntry(e))
	}
	return out
}

// UpdateTaskInfo updates the task information in the registry
func (r *EvidenceTaskRegistry) UpdateTaskInfo(task *domain.EvidenceTask) {
	r.ledger.updateInfo(task.ID, taskInfo(task))
}

// RemoveTask removes a task from the registry. Its reference is retired, not
// freed.
func (r *EvidenceTaskRegistry) RemoveTask(taskID string) bool {
	return r.ledger.remove(taskID)
}

// GetStats returns registry statistics
func (r *EvidenceTaskRegistry) GetStats() map[string]interface{} {
	stats := r.ledger.stats()
	stats["highest_task_id"] = r.ledger.highestEntityID()
	return stats
}

// InitializeFromTasks creates initial registry from existing evidence tasks
func (r *EvidenceTaskRegistry) InitializeFromTasks(tasks []domain.EvidenceTask) {
	// Sort tasks by ID to ensure consistent assignment
	tasksCopy := make([]domain.EvidenceTask, len(tasks))
	copy(tasksCopy, tasks)

	sort.Slice(tasksCopy, func(i, j int) bool {
		numI, errI := strconv.Atoi(tasksCopy[i].ID)
		numJ, errJ := strconv.Atoi(tasksCopy[j].ID)
		if errI == nil && errJ == nil {
			return numI < numJ
		}
		return tasksCopy[i].ID < tasksCopy[j].ID
	})

	for i := range tasksCopy {
		r.RegisterTask(&tasksCopy[i])
	}
}

// evidenceTaskReferenceNumber extracts the numeric part of a reference like
// "ET-0123" or "ET123", or 0 for anything else.
func evidenceTaskReferenceNumber(reference string) int {
	if !evidenceTaskReferencePattern.MatchString(reference) {
		return 0
	}
	return trailingNumber(reference)
}
