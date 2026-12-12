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

package cmd

import (
	"fmt"
	"strings"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/providers"
	syncpkg "github.com/grctool/grctool/internal/sync"
)

// defaultConflictPolicy is used when neither the caller nor the provider's
// settings choose one. It never overwrites either side: conflicts are recorded
// and left for a human (FEAT-001 US-003, FEAT-002 US-3). An unattended sync
// runs under the same default as an operator-run one, so the setting that
// decides whether data is silently overwritten has exactly one default.
const defaultConflictPolicy = syncpkg.ConflictPolicyManual

// resolveConflictPolicy is the single resolver for a provider's conflict
// policy, shared by every sync entry point (`grctool sync provider` and
// scheduled provider sync). Precedence is: explicit override (the
// --conflict-policy flag), then the provider's `conflict_policy` setting, then
// the manual default.
//
// hasConfig reports whether pc came from a real config entry; without it an
// empty ProviderConfig would be indistinguishable from an unset setting, and
// the caller could not tell "no such provider" from "provider with no policy".
func resolveConflictPolicy(override string, pc config.ProviderConfig, hasConfig bool) (syncpkg.ConflictPolicy, error) {
	value := strings.TrimSpace(override)
	if value == "" && hasConfig {
		value = strings.TrimSpace(providers.Setting(pc, "conflict_policy", ""))
	}
	if value == "" {
		return defaultConflictPolicy, nil
	}

	policy := syncpkg.ConflictPolicy(strings.ToLower(value))
	switch policy {
	case syncpkg.ConflictPolicyManual,
		syncpkg.ConflictPolicyLocalWins,
		syncpkg.ConflictPolicyRemoteWins,
		syncpkg.ConflictPolicyNewestWins:
		return policy, nil
	default:
		return defaultConflictPolicy, fmt.Errorf(
			"invalid conflict policy %q: set conflict_policy (or --conflict-policy) to manual, local_wins, remote_wins, or newest_wins",
			value)
	}
}

// conflictPolicyForProvider resolves the conflict policy for a named provider.
// It is the entry point for scheduled sync, which has no flag to override with,
// so a scheduled sync and a manual one can never disagree about what
// `conflict_policy` means.
func conflictPolicyForProvider(cfg *config.Config, providerName string) (syncpkg.ConflictPolicy, error) {
	policy, _, err := syncConflictPolicies(cfg, "", providerName)
	if err != nil {
		return defaultConflictPolicy, fmt.Errorf("provider %q: %w", providerName, err)
	}
	return policy, nil
}

// syncConflictPolicies resolves the conflict policies of one provider's sync.
// A policy document's own setting beats the provider's, which beats
// sync.conflict_policy, which beats the manual default. An explicit override
// (--conflict-policy) beats them all.
func syncConflictPolicies(cfg *config.Config, override, providerName string) (syncpkg.ConflictPolicy, map[string]syncpkg.ConflictPolicy, error) {
	pc, ok := providerConfigFor(cfg, providerName)
	value := strings.TrimSpace(override)
	if value == "" && (!ok || strings.TrimSpace(providers.Setting(pc, "conflict_policy", "")) == "") && cfg != nil {
		value = cfg.Sync.ConflictPolicy
	}
	policy, err := resolveConflictPolicy(value, pc, ok)
	if err != nil || cfg == nil || strings.TrimSpace(override) != "" {
		return policy, nil, err
	}
	documents := make(map[string]syncpkg.ConflictPolicy, len(cfg.Sync.PolicyConflictPolicies))
	for key, raw := range cfg.Sync.PolicyConflictPolicies {
		documentPolicy, err := resolveConflictPolicy(raw, config.ProviderConfig{}, false)
		if err != nil {
			return policy, nil, fmt.Errorf("sync.policy_conflict_policies[%s]: %w", key, err)
		}
		documents[key] = documentPolicy
	}
	return policy, documents, nil
}
