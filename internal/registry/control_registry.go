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
	"strings"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/logger"
)

// controlRegistryComponent is the logging component name for the control registry.
const controlRegistryComponent = "control-registry"

// controlReferencePattern matches a well-formed control native reference: the
// framework-derived prefixes carried in control names (AC1, AA2, CSM15) and the
// C<n> references GRCTool allocates for controls that have none.
var controlReferencePattern = regexp.MustCompile(`(?i)^[A-Z]{1,4}[-.]?\d+(\.\d+)*(\(\d+\))?$`)

// allocatedControlReferencePattern matches only the references this registry
// allocates itself (C1, C42), so that framework-derived references such as AC1
// never advance the C<n> allocation counter.
var allocatedControlReferencePattern = regexp.MustCompile(`(?i)^C\d+$`)

// controlLedgerSpec is the control reference vocabulary (C<n>).
var controlLedgerSpec = ledgerSpec{
	component:    controlRegistryComponent,
	fileName:     "control_registry.csv",
	entityColumn: "control_id",
	firstRefNum:  1,
	format:       func(num int) string { return fmt.Sprintf("C%d", num) },
	valid:        controlReferencePattern.MatchString,
	allocNumber:  allocatedControlReferenceNumber,
	sortNumber:   trailingNumber,
}

// ControlRegistry manages the mapping between provider-native control IDs and
// their GRCTool-native reference codes (AC1, OM2, C7).
//
// Allocation is append-only, exactly as for evidence tasks: a control reference
// is allocated once, stays bound to the control it was allocated for, and is
// never reused or moved to a different control. Attempts to rebind an allocated
// reference are rejected, logged, and recorded via Conflicts.
//
// All exported methods are safe for concurrent use.
type ControlRegistry struct {
	ledger *referenceLedger
}

// NewControlRegistry creates a new control reference registry rooted at dataDir.
func NewControlRegistry(dataDir string) *ControlRegistry {
	return &ControlRegistry{
		ledger: newReferenceLedger(dataDir, controlLedgerSpec),
	}
}

// SetLogger installs an explicit logger for reassignment reporting. When unset,
// the registry falls back to the global logger.
func (r *ControlRegistry) SetLogger(log logger.Logger) {
	r.ledger.setLogger(log)
}

// LoadRegistry loads the persisted allocation ledger. Rows that would reassign
// an already-allocated reference are rejected: the first binding wins and the
// offending row is recorded as a conflict.
func (r *ControlRegistry) LoadRegistry() error {
	return r.ledger.load()
}

// SaveRegistry persists the allocation ledger, retired references included.
func (r *ControlRegistry) SaveRegistry() error {
	return r.ledger.save()
}

// RegisterControl registers a control and returns its authoritative native
// reference. Rejected reassignment attempts are reported through Conflicts;
// callers that need to react to them should use RegisterControlChecked.
func (r *ControlRegistry) RegisterControl(control *domain.Control) string {
	reference, _ := r.RegisterControlChecked(control)
	return reference
}

// RegisterControlChecked behaves like RegisterControl but also reports rejected
// native reference reassignment attempts. The returned reference is always the
// authoritative one for the control, even when an error is returned; the error
// wraps ErrReferenceReassignment and is a *ReferenceConflict.
func (r *ControlRegistry) RegisterControlChecked(control *domain.Control) (string, error) {
	return r.ledger.register(control.ID, control.ReferenceID, entityInfo{
		Name:      control.Name,
		Framework: control.Framework,
		Status:    control.Status,
	})
}

// Conflicts returns the rejected reassignment attempts, in detection order.
func (r *ControlRegistry) Conflicts() []ReferenceConflict {
	return r.ledger.conflictList()
}

// GetReference returns the native reference allocated to a control ID.
func (r *ControlRegistry) GetReference(controlID string) (string, bool) {
	return r.ledger.reference(controlID)
}

// GetControlID returns the control a live native reference is bound to.
func (r *ControlRegistry) GetControlID(reference string) (string, bool) {
	return r.ledger.entityID(reference)
}

// IsReferenceAllocated reports whether a native reference has ever been
// allocated, including references retired by RemoveControl - both in this
// process and in an earlier one, since retirement is persisted.
func (r *ControlRegistry) IsReferenceAllocated(reference string) bool {
	return r.ledger.isAllocated(reference)
}

// GetEntry returns a copy of the ledger entry for a control ID.
func (r *ControlRegistry) GetEntry(controlID string) (*LedgerEntry, bool) {
	return r.ledger.entry(controlID)
}

// GetAllEntries returns copies of all ledger entries sorted by reference number.
func (r *ControlRegistry) GetAllEntries() []*LedgerEntry {
	return r.ledger.allEntries()
}

// UpdateControlInfo updates the mutable metadata of a known control.
// The native reference is immutable and is never changed here.
func (r *ControlRegistry) UpdateControlInfo(control *domain.Control) {
	r.ledger.updateInfo(control.ID, entityInfo{
		Name:      control.Name,
		Framework: control.Framework,
		Status:    control.Status,
	})
}

// RemoveControl removes a control from the registry (use with caution).
// The native reference it held is retired, not freed. The retirement is
// persisted by SaveRegistry and replayed by LoadRegistry, so it outlives the
// process; only the original owner can reclaim the reference.
func (r *ControlRegistry) RemoveControl(controlID string) bool {
	return r.ledger.remove(controlID)
}

// GetStats returns registry statistics.
func (r *ControlRegistry) GetStats() map[string]interface{} {
	return r.ledger.stats()
}

// InitializeFromControls seeds the registry from existing controls, in a
// deterministic order.
func (r *ControlRegistry) InitializeFromControls(controls []domain.Control) {
	controlsCopy := make([]domain.Control, len(controls))
	copy(controlsCopy, controls)

	sort.Slice(controlsCopy, func(i, j int) bool {
		numI, errI := strconv.Atoi(controlsCopy[i].ID)
		numJ, errJ := strconv.Atoi(controlsCopy[j].ID)
		if errI == nil && errJ == nil {
			return numI < numJ
		}
		return controlsCopy[i].ID < controlsCopy[j].ID
	})

	for i := range controlsCopy {
		_, _ = r.RegisterControlChecked(&controlsCopy[i])
	}
}

// BindExisting records the references that controls already carry (from files
// on disk), so no later allocation returns one. A claim held by another control
// is returned as a conflict; malformed claims are ignored.
func (r *ControlRegistry) BindExisting(controls []domain.Control) []ReferenceConflict {
	var conflicts []ReferenceConflict
	for i := range controls {
		c := &controls[i]
		err := r.ledger.bindExisting(c.ID, c.ReferenceID, entityInfo{Name: c.Name, Framework: c.Framework, Status: c.Status})
		if rc, ok := err.(*ReferenceConflict); ok {
			conflicts = append(conflicts, *rc)
		}
	}
	return conflicts
}

// ReserveReferences marks references as taken without binding them, for files
// that exist but cannot be parsed.
func (r *ControlRegistry) ReserveReferences(references []string) {
	r.ledger.reserve(references)
}

// ValidControlReference reports whether reference is a well-formed control reference
// (a framework code such as CC6.1, CC-06.1, AC1 or SO-19).
func ValidControlReference(reference string) bool {
	return controlReferencePattern.MatchString(reference)
}

// CheckNativeControlReference says whether a person may claim reference for a
// new control. It must be a framework code (CC6.1, AC1, A.5.1, AC-2(1)). The C<n>
// series is refused because provider sync issues it.
func CheckNativeControlReference(reference string) error {
	reference = strings.TrimSpace(reference)
	if !controlReferencePattern.MatchString(reference) {
		return fmt.Errorf("reference %q is not a framework code; use one like CC6.1, CC-06.1, AC1, A.5.1 or AC-2(1)", reference)
	}
	if syncSeriesPattern.MatchString(reference) {
		return fmt.Errorf("reference %q is in the C<n> series, which provider sync issues; use a framework code like CC6.1", reference)
	}
	return nil
}

var syncSeriesPattern = regexp.MustCompile(`(?i)^C[-.]?\d+$`)

// allocatedControlReferenceNumber extracts the numeric part of a C<n> reference
// allocated by this registry, or 0 for any other reference.
func allocatedControlReferenceNumber(reference string) int {
	if !allocatedControlReferencePattern.MatchString(reference) {
		return 0
	}
	return trailingNumber(reference)
}

// Compile-time assertion that the registry satisfies the domain-side ledger
// contract used by ControlReferenceProcessor.
var _ domain.ControlReferenceLedger = (*ControlRegistry)(nil)
