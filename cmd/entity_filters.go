// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"fmt"
	"strings"
)

// indexListTypes are accepted values for `grctool index list --type`.
var indexListTypes = []string{"policies", "controls", "evidence-tasks"}

// masterIndexProviders are accepted values for `grctool index list --provider`.
var masterIndexProviders = []string{"tugboat", "accountablehq", "gdrive"}

// syncStatusTypes are accepted values for `grctool sync status --type`.
var syncStatusTypes = []string{"policy", "control", "evidence_task"}

func validateIndexListType(entityType string) error {
	if entityType == "" {
		return nil
	}
	for _, valid := range indexListTypes {
		if entityType == valid {
			return nil
		}
	}
	return fmt.Errorf("invalid --type %q: must be one of %s", entityType, strings.Join(indexListTypes, ", "))
}

func validateMasterIndexProvider(provider string) error {
	if provider == "" {
		return nil
	}
	for _, valid := range masterIndexProviders {
		if provider == valid {
			return nil
		}
	}
	return fmt.Errorf("invalid --provider %q: must be one of %s", provider, strings.Join(masterIndexProviders, ", "))
}

func validateSyncStatusType(entityType string) error {
	if entityType == "" {
		return nil
	}
	for _, valid := range syncStatusTypes {
		if entityType == valid {
			return nil
		}
	}
	return fmt.Errorf("invalid --type %q: must be one of %s", entityType, strings.Join(syncStatusTypes, ", "))
}

// entityTypePluralLabel returns a human label with correct pluralization.
func entityTypePluralLabel(entityType string) string {
	switch entityType {
	case "policy":
		return "Policies"
	case "control":
		return "Controls"
	case "evidence_task":
		return "Evidence tasks"
	default:
		return entityType
	}
}
