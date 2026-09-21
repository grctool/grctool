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

// policyRegistryComponent is the logging component name for the policy registry.
const policyRegistryComponent = "policy-registry"

// policyReferencePattern matches a well-formed policy native reference (P36,
// P1000). Both master-derived and auto-allocated policy references share it.
var policyReferencePattern = regexp.MustCompile(`^P\d+$`)

// firstAutoPolicyRefNum is the first auto-allocated policy reference number.
// Auto-allocation starts at P1000 so it can never collide with the low
// master-policy-derived references (P1..P999).
const firstAutoPolicyRefNum = 1000

// policyLedgerSpec is the policy reference vocabulary (P<n>).
var policyLedgerSpec = ledgerSpec{
	component:    policyRegistryComponent,
	fileName:     "policy_registry.csv",
	entityColumn: "policy_id",
	firstRefNum:  firstAutoPolicyRefNum,
	format:       func(num int) string { return fmt.Sprintf("P%d", num) },
	valid:        policyReferencePattern.MatchString,
	allocNumber:  policyReferenceNumber,
	sortNumber:   policyReferenceNumber,
}

// PolicyRegistry manages the mapping between provider-native policy IDs and
// their GRCTool-native reference codes (P36, P1000).
//
// Allocation is append-only, exactly as for evidence tasks: a policy reference
// is allocated once, stays bound to the policy it was allocated for, and is
// never reused or moved to a different policy. Attempts to rebind an allocated
// reference are rejected, logged, and recorded via Conflicts.
//
// All exported methods are safe for concurrent use.
type PolicyRegistry struct {
	ledger *referenceLedger
}

// NewPolicyRegistry creates a new policy reference registry rooted at dataDir.
func NewPolicyRegistry(dataDir string) *PolicyRegistry {
	return &PolicyRegistry{
		ledger: newReferenceLedger(dataDir, policyLedgerSpec),
	}
}

// SetLogger installs an explicit logger for reassignment reporting. When unset,
// the registry falls back to the global logger.
func (r *PolicyRegistry) SetLogger(log logger.Logger) {
	r.ledger.setLogger(log)
}

// LoadRegistry loads the persisted allocation ledger. Rows that would reassign
// an already-allocated reference are rejected: the first binding wins and the
// offending row is recorded as a conflict.
func (r *PolicyRegistry) LoadRegistry() error {
	return r.ledger.load()
}

// SaveRegistry persists the allocation ledger, retired references included.
func (r *PolicyRegistry) SaveRegistry() error {
	return r.ledger.save()
}

// RegisterPolicy registers a policy and returns its authoritative native
// reference. Rejected reassignment attempts are reported through Conflicts;
// callers that need to react to them should use RegisterPolicyChecked.
func (r *PolicyRegistry) RegisterPolicy(policy *domain.Policy) string {
	reference, _ := r.RegisterPolicyChecked(policy)
	return reference
}

// RegisterPolicyChecked behaves like RegisterPolicy but also reports rejected
// native reference reassignment attempts. The returned reference is always the
// authoritative one for the policy, even when an error is returned; the error
// wraps ErrReferenceReassignment and is a *ReferenceConflict.
func (r *PolicyRegistry) RegisterPolicyChecked(policy *domain.Policy) (string, error) {
	return r.ledger.register(policy.ID, policy.ReferenceID, entityInfo{
		Name:      policy.Name,
		Framework: policy.Framework,
		Status:    policy.Status,
	})
}

// Conflicts returns the rejected reassignment attempts, in detection order.
func (r *PolicyRegistry) Conflicts() []ReferenceConflict {
	return r.ledger.conflictList()
}

// GetReference returns the native reference allocated to a policy ID.
func (r *PolicyRegistry) GetReference(policyID string) (string, bool) {
	return r.ledger.reference(policyID)
}

// GetPolicyID returns the policy a live native reference is bound to.
func (r *PolicyRegistry) GetPolicyID(reference string) (string, bool) {
	return r.ledger.entityID(reference)
}

// IsReferenceAllocated reports whether a native reference has ever been
// allocated, including references retired by RemovePolicy - both in this
// process and in an earlier one, since retirement is persisted.
func (r *PolicyRegistry) IsReferenceAllocated(reference string) bool {
	return r.ledger.isAllocated(reference)
}

// GetEntry returns a copy of the ledger entry for a policy ID.
func (r *PolicyRegistry) GetEntry(policyID string) (*LedgerEntry, bool) {
	return r.ledger.entry(policyID)
}

// GetAllEntries returns copies of all ledger entries sorted by reference number.
func (r *PolicyRegistry) GetAllEntries() []*LedgerEntry {
	return r.ledger.allEntries()
}

// UpdatePolicyInfo updates the mutable metadata of a known policy.
// The native reference is immutable and is never changed here.
func (r *PolicyRegistry) UpdatePolicyInfo(policy *domain.Policy) {
	r.ledger.updateInfo(policy.ID, entityInfo{
		Name:      policy.Name,
		Framework: policy.Framework,
		Status:    policy.Status,
	})
}

// RemovePolicy removes a policy from the registry (use with caution).
// The native reference it held is retired, not freed. The retirement is
// persisted by SaveRegistry and replayed by LoadRegistry, so it outlives the
// process; only the original owner can reclaim the reference.
func (r *PolicyRegistry) RemovePolicy(policyID string) bool {
	return r.ledger.remove(policyID)
}

// GetStats returns registry statistics.
func (r *PolicyRegistry) GetStats() map[string]interface{} {
	return r.ledger.stats()
}

// InitializeFromPolicies seeds the registry from existing policies, in a
// deterministic order.
func (r *PolicyRegistry) InitializeFromPolicies(policies []domain.Policy) {
	policiesCopy := make([]domain.Policy, len(policies))
	copy(policiesCopy, policies)

	sort.Slice(policiesCopy, func(i, j int) bool {
		numI, errI := strconv.Atoi(policiesCopy[i].ID)
		numJ, errJ := strconv.Atoi(policiesCopy[j].ID)
		if errI == nil && errJ == nil {
			return numI < numJ
		}
		return policiesCopy[i].ID < policiesCopy[j].ID
	})

	for i := range policiesCopy {
		_, _ = r.RegisterPolicyChecked(&policiesCopy[i])
	}
}

// policyReferenceNumber extracts the numeric part of a policy reference such as
// "P36", or 0 for anything that is not a policy reference.
func policyReferenceNumber(reference string) int {
	if !policyReferencePattern.MatchString(reference) {
		return 0
	}
	return trailingNumber(reference)
}

// Compile-time assertion that the registry satisfies the domain-side ledger
// contract used by PolicyReferenceProcessor.
var _ domain.PolicyReferenceLedger = (*PolicyRegistry)(nil)
