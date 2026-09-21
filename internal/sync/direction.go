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

package sync

import (
	"fmt"
	"strings"
)

// SyncDirection selects which halves of the apply phase a sync cycle runs
// (FEAT-002 US-6). It lives on the orchestrator rather than on a command,
// because the apply phase is the orchestrator's: every provider that reaches
// the cycle — Google Drive, AccountableHQ, whatever comes next — gets the same
// one-way control without reimplementing it at its own entry point, and the
// audit trail records the suppressed half from the same place it records the
// applied one.
type SyncDirection string

const (
	// SyncDirectionBidirectional pulls remote changes and pushes local
	// winners. It is the default and the historical behavior.
	SyncDirectionBidirectional SyncDirection = "bidirectional"
	// SyncDirectionInbound only imports: remote changes are applied locally
	// and nothing is written back to the provider.
	SyncDirectionInbound SyncDirection = "inbound"
	// SyncDirectionOutbound only exports: local entities are published to the
	// provider and no remote change is applied locally.
	SyncDirectionOutbound SyncDirection = "outbound"
)

// ParseSyncDirection interprets a direction from user input. An empty value
// means the default, bidirectional.
func ParseSyncDirection(raw string) (SyncDirection, error) {
	value := strings.ToLower(strings.TrimSpace(raw))
	switch SyncDirection(value) {
	case "":
		return SyncDirectionBidirectional, nil
	case SyncDirectionBidirectional, SyncDirectionInbound, SyncDirectionOutbound:
		return SyncDirection(value), nil
	default:
		return SyncDirectionBidirectional,
			fmt.Errorf("invalid sync direction %q: expected inbound, outbound, or bidirectional", raw)
	}
}

// normalize maps the zero value onto the default so that an orchestrator built
// without a direction behaves exactly as it did before directions existed.
func (d SyncDirection) normalize() SyncDirection {
	if d == "" {
		return SyncDirectionBidirectional
	}
	return d
}

// AllowsPull reports whether remote changes may be applied to local storage.
func (d SyncDirection) AllowsPull() bool {
	return d.normalize() != SyncDirectionOutbound
}

// AllowsPush reports whether local entities may be written to the provider.
func (d SyncDirection) AllowsPush() bool {
	return d.normalize() != SyncDirectionInbound
}

// String renders the direction, resolving the zero value to the default.
func (d SyncDirection) String() string {
	return string(d.normalize())
}
