// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"fmt"
	"path/filepath"
)

// StoragePathWarnings reports settings that do not select a directory.
func StoragePathWarnings(storage StorageConfig) []string {
	paths := storage.Paths
	var warnings []string
	for _, path := range []struct {
		key        string
		configured string
		actual     string
	}{
		{"evidence", paths.Evidence, "evidence"},
		{"prompts", paths.Prompts, "prompts"},
		{"cache", paths.Cache, ".cache"},
	} {
		if path.configured != "" && path.configured != path.actual {
			actual := filepath.Join(storage.DataDir, path.actual)
			warnings = append(warnings, fmt.Sprintf(
				"storage.paths.%s is ignored; grctool uses %q. You can link that whole folder to another location.", path.key, actual))
		}
	}

	defaults := (StoragePaths{}).WithDefaults()
	for _, path := range []struct {
		key        string
		configured string
		defaultVal string
	}{
		{"prompt_cache", paths.PromptCache, defaults.PromptCache},
		{"summary_cache", paths.SummaryCache, defaults.SummaryCache},
		{"tool_cache", paths.ToolCache, defaults.ToolCache},
		{"relationship_cache", paths.RelationshipCache, defaults.RelationshipCache},
		{"validation_cache", paths.ValidationCache, defaults.ValidationCache},
	} {
		if path.configured != "" && path.configured != path.defaultVal {
			warnings = append(warnings, fmt.Sprintf(
				"storage.paths.%s is ignored; grctool has no separate folder for it. You can link the workspace cache folder %q.",
				path.key, filepath.Join(storage.DataDir, ".cache")))
		}
	}
	return warnings
}
