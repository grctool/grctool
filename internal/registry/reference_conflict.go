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
	"errors"
	"fmt"
	"time"
)

// ErrReferenceReassignment is the sentinel error reported whenever an attempt is
// made to change an already-allocated GRCTool-native reference. Native reference
// allocation is append-only: once a reference such as ET-0042 is bound to an
// entity it is never reused, reassigned, or handed to a different entity.
// Callers can test for it with errors.Is.
var ErrReferenceReassignment = errors.New("native reference reassignment rejected")

// Conflict reasons recorded on a rejected reassignment attempt.
const (
	// ReasonRebindEntity means the entity is already bound to a native
	// reference and a different one was supplied for it.
	ReasonRebindEntity = "entity already bound to a different native reference"

	// ReasonReferenceHeld means the supplied native reference is already
	// allocated to a different entity.
	ReasonReferenceHeld = "native reference already allocated to another entity"

	// ReasonMalformed means the supplied native reference is not well-formed
	// for its entity type (ET-NNNN, P<n>, or a control reference).
	ReasonMalformed = "supplied native reference is malformed"
)

// ReferenceConflict describes a rejected native reference reassignment attempt.
// It implements error and unwraps to ErrReferenceReassignment.
type ReferenceConflict struct {
	// TaskID is the provider-native ID of the entity whose registration
	// triggered the conflict: an evidence task, policy, or control ID.
	TaskID string `json:"task_id"`

	// ExistingReference is the authoritative native reference the registry
	// kept (or freshly allocated) for TaskID. It is what callers should use.
	ExistingReference string `json:"existing_reference"`

	// AttemptedReference is the native reference that was rejected.
	AttemptedReference string `json:"attempted_reference"`

	// HolderTaskID is the entity that currently owns AttemptedReference, when
	// the reference is allocated to some other entity.
	HolderTaskID string `json:"holder_task_id,omitempty"`

	// Reason is one of the Reason* constants.
	Reason string `json:"reason"`

	// DetectedAt is when the attempt was detected.
	DetectedAt time.Time `json:"detected_at"`
}

// Error implements the error interface.
func (c *ReferenceConflict) Error() string {
	msg := fmt.Sprintf("%s: entity %s keeps %s, refused %s (%s)",
		ErrReferenceReassignment, c.TaskID, c.ExistingReference, c.AttemptedReference, c.Reason)
	if c.HolderTaskID != "" {
		msg += fmt.Sprintf("; %s is held by entity %s", c.AttemptedReference, c.HolderTaskID)
	}
	return msg
}

// Unwrap allows errors.Is(err, ErrReferenceReassignment).
func (c *ReferenceConflict) Unwrap() error {
	return ErrReferenceReassignment
}
