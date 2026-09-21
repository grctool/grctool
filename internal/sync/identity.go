// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package sync

import "github.com/grctool/grctool/internal/domain"

// NativeIdentity allocates GRCTool-native references for entities that have
// no local record yet. Pull merges onto an existing local entity by external
// ID regardless of whether a binder is attached; the binder is only consulted
// for first-time imports so provider-native IDs do not become primary keys.
type NativeIdentity interface {
	BindPolicy(*domain.Policy) error
	BindControl(*domain.Control) error
	BindEvidenceTask(*domain.EvidenceTask) error
}
