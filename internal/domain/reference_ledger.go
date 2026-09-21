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

package domain

// PolicyReferenceLedger is the persistent, append-only allocation ledger a
// PolicyReferenceProcessor consults so that native policy references survive
// across runs instead of being recomputed from scratch on every sync.
//
// It is implemented by registry.PolicyRegistry. The interface lives here so the
// domain layer stays free of a dependency on the registry package.
type PolicyReferenceLedger interface {
	// GetReference returns the native reference already allocated to a policy
	// ID, if any.
	GetReference(policyID string) (string, bool)

	// IsReferenceAllocated reports whether a native reference has ever been
	// allocated, including references retired with their policy. Candidate
	// references that report true must never be handed to another policy.
	IsReferenceAllocated(reference string) bool

	// RegisterPolicyChecked records the policy's allocation and returns the
	// authoritative native reference for it. The returned reference is always
	// authoritative, including when a reassignment attempt is rejected and an
	// error is returned.
	RegisterPolicyChecked(policy *Policy) (string, error)
}

// ControlReferenceLedger is the persistent, append-only allocation ledger a
// ControlReferenceProcessor consults so that native control references survive
// across runs instead of being recomputed from scratch on every sync.
//
// It is implemented by registry.ControlRegistry.
type ControlReferenceLedger interface {
	// GetReference returns the native reference already allocated to a control
	// ID, if any.
	GetReference(controlID string) (string, bool)

	// IsReferenceAllocated reports whether a native reference has ever been
	// allocated, including references retired with their control. Candidate
	// references that report true must never be handed to another control.
	IsReferenceAllocated(reference string) bool

	// RegisterControlChecked records the control's allocation and returns the
	// authoritative native reference for it. The returned reference is always
	// authoritative, including when a reassignment attempt is rejected and an
	// error is returned.
	RegisterControlChecked(control *Control) (string, error)
}

// referenceClaim is the native reference a reference processor believes an
// entity should get, before the ledger has its say.
type referenceClaim struct {
	// reference is the claimed native reference, or "" when the entity needs a
	// fresh allocation.
	reference string

	// derived reports whether the claim was computed by the processor (from a
	// master policy ID or a prefixed control name) rather than carried by the
	// entity itself. A derived claim that collides with an existing allocation
	// is simply passed over; a carried claim is sent to the ledger so the
	// attempted reassignment is rejected and recorded rather than hidden.
	derived bool
}
