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

package tools

import (
	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/templates"
	"github.com/grctool/grctool/internal/tools/github"
)

// sharedAuth holds the shared auth providers created during initialization.
// Exported via GetSharedAuthProviders for use by cmd/auth.go and other callers.
var sharedAuth *SharedAuthProviders

// GetSharedAuthProviders returns the shared auth providers created during
// tool registry initialization. Returns nil if InitializeToolRegistry has
// not been called yet.
func GetSharedAuthProviders() *SharedAuthProviders {
	return sharedAuth
}

// InitializeToolRegistry registers all available tools with the global registry.
// Safe to call multiple times — resets the registry before re-registering.
func InitializeToolRegistry(cfg *config.Config, log logger.Logger) error {
	// Reset the global registry so repeated calls (e.g., from cobra.OnInitialize
	// in test suites) don't produce "already registered" errors.
	GlobalRegistry.Reset()

	// Create shared auth providers once, reuse across all tools
	sharedAuth = NewSharedAuthProviders(cfg, log)
	log.Debug("Created shared auth providers",
		logger.Field{Key: "github_auth", Value: sharedAuth.GitHub.Name()},
		logger.Field{Key: "tugboat_auth", Value: sharedAuth.Tugboat.Name()})

	// Initialize singleton template manager
	if _, err := templates.GetSingleton(log); err != nil {
		log.Error("Failed to initialize singleton template manager", logger.Field{Key: "error", Value: err})
		return err
	}

	// Register existing tools (original implementations)
	if terraformTool := NewTerraformTool(cfg, log); terraformTool != nil {
		if err := RegisterTool(terraformTool); err != nil {
			log.Error("Failed to register terraform tool", logger.Field{Key: "error", Value: err})
		}
		// The CLI command is terraform-scanner. Register that name so
		// `tool --help` and the registry agree.
		scanner := &aliasedTool{
			inner:       terraformTool,
			name:        "terraform-scanner",
			description: "Enhanced Terraform configuration scanner with filtering and pattern matching",
			category:    "terraform",
		}
		if err := RegisterTool(scanner); err != nil {
			log.Error("Failed to register terraform-scanner", logger.Field{Key: "error", Value: err})
		}
	}

	// The GitHub tools share one client.
	for _, tool := range github.Tools(github.NewClient(cfg, log)) {
		if err := RegisterTool(tool); err != nil {
			log.Error("Failed to register GitHub tool", logger.String("tool", tool.Name()), logger.Field{Key: "error", Value: err})
		}
	}

	// Register evidence analysis tools
	if evidenceTaskDetailsTool := NewEvidenceTaskDetailsTool(cfg, log); evidenceTaskDetailsTool != nil {
		if err := RegisterTool(evidenceTaskDetailsTool); err != nil {
			log.Error("Failed to register evidence task details tool", logger.Field{Key: "error", Value: err})
		} else {
			log.Debug("Registered evidence task details tool")
		}
	}

	if evidenceTaskListTool := NewEvidenceTaskListTool(cfg, log); evidenceTaskListTool != nil {
		if err := RegisterTool(evidenceTaskListTool); err != nil {
			log.Error("Failed to register evidence task list tool", logger.Field{Key: "error", Value: err})
		} else {
			log.Debug("Registered evidence task list tool")
		}
	}

	if evidenceRelationshipsTool := NewEvidenceRelationshipsTool(cfg, log); evidenceRelationshipsTool != nil {
		if err := RegisterTool(evidenceRelationshipsTool); err != nil {
			log.Error("Failed to register evidence relationships tool", logger.Field{Key: "error", Value: err})
		} else {
			log.Debug("Registered evidence relationships tool")
		}
	}

	if promptAssemblerTool := NewPromptAssemblerTool(cfg, log); promptAssemblerTool != nil {
		if err := RegisterTool(promptAssemblerTool); err != nil {
			log.Error("Failed to register prompt assembler tool", logger.Field{Key: "error", Value: err})
		} else {
			log.Debug("Registered prompt assembler tool")
		}
	}

	if policySummaryTool := NewPolicySummaryGeneratorTool(cfg, log); policySummaryTool != nil {
		if err := RegisterTool(policySummaryTool); err != nil {
			log.Error("Failed to register policy summary generator tool", logger.Field{Key: "error", Value: err})
		} else {
			log.Debug("Registered policy summary generator tool")
		}
	}

	if controlSummaryTool := NewControlSummaryGeneratorTool(cfg, log); controlSummaryTool != nil {
		if err := RegisterTool(controlSummaryTool); err != nil {
			log.Error("Failed to register control summary generator tool", logger.Field{Key: "error", Value: err})
		} else {
			log.Debug("Registered control summary generator tool")
		}
	}

	// Register enhanced data source tools
	if terraformHCLTool := NewTerraformHCLParserAdapter(cfg, log); terraformHCLTool != nil {
		if err := RegisterTool(terraformHCLTool); err != nil {
			log.Error("Failed to register terraform HCL parser tool", logger.Field{Key: "error", Value: err})
		} else {
			log.Debug("Registered terraform HCL parser tool")
		}
		// Schedules and commands from before v0.1.0 use this name.
		if err := RegisterTool(&aliasedTool{inner: terraformHCLTool, name: "terraform-security-analyzer", category: "infrastructure"}); err != nil {
			log.Error("Failed to register terraform security analyzer tool", logger.Field{Key: "error", Value: err})
		}
	}

	if terraformSnippetsTool := NewTerraformSnippetsAdapter(cfg, log); terraformSnippetsTool != nil {
		if err := RegisterTool(terraformSnippetsTool); err != nil {
			log.Error("Failed to register terraform snippets tool", logger.Field{Key: "error", Value: err})
		} else {
			log.Debug("Registered terraform snippets tool")
		}
	}

	if terraformAtmosTool := NewTerraformAtmosAdapter(cfg, log); terraformAtmosTool != nil {
		if err := RegisterTool(terraformAtmosTool); err != nil {
			log.Error("Failed to register terraform atmos analyzer tool", logger.Field{Key: "error", Value: err})
		} else {
			log.Debug("Registered terraform atmos analyzer tool")
		}
	}

	// Register Infrastructure Compliance Monitoring tools
	if terraformSecurityIndexerTool := NewTerraformSecurityIndexerAdapter(cfg, log); terraformSecurityIndexerTool != nil {
		if err := RegisterTool(terraformSecurityIndexerTool); err != nil {
			log.Error("Failed to register terraform security indexer tool", logger.Field{Key: "error", Value: err})
		} else {
			log.Debug("Registered terraform security indexer tool")
		}
	}

	if terraformQueryInterfaceTool := NewTerraformQueryInterfaceAdapter(cfg, log); terraformQueryInterfaceTool != nil {
		if err := RegisterTool(terraformQueryInterfaceTool); err != nil {
			log.Error("Failed to register terraform query interface tool", logger.Field{Key: "error", Value: err})
		} else {
			log.Debug("Registered terraform query interface tool")
		}
	}

	if docsReaderTool := NewDocsReaderTool(cfg, log); docsReaderTool != nil {
		if err := RegisterTool(docsReaderTool); err != nil {
			log.Error("Failed to register docs reader tool", logger.Field{Key: "error", Value: err})
		} else {
			log.Debug("Registered docs reader tool")
		}
	}

	// Register evidence generation and management tools
	if evidenceGeneratorTool, err := NewEvidenceGeneratorTool(cfg, log); err != nil {
		log.Error("Failed to create evidence generator tool", logger.Field{Key: "error", Value: err})
	} else if err := RegisterTool(evidenceGeneratorTool); err != nil {
		log.Error("Failed to register evidence generator tool", logger.Field{Key: "error", Value: err})
	} else {
		log.Debug("Registered evidence generator tool")
	}

	if evidenceValidatorTool, err := NewEvidenceValidatorTool(cfg, log); err != nil {
		log.Error("Failed to create evidence validator tool", logger.Field{Key: "error", Value: err})
	} else if err := RegisterTool(evidenceValidatorTool); err != nil {
		log.Error("Failed to register evidence validator tool", logger.Field{Key: "error", Value: err})
	} else {
		log.Debug("Registered evidence validator tool")
	}

	if tugboatSyncTool, err := NewTugboatSyncWrapperTool(cfg, log); err != nil {
		log.Error("Failed to create tugboat sync wrapper tool", logger.Field{Key: "error", Value: err})
	} else if err := RegisterTool(tugboatSyncTool); err != nil {
		log.Error("Failed to register tugboat sync wrapper tool", logger.Field{Key: "error", Value: err})
	} else {
		log.Debug("Registered tugboat sync wrapper tool")
	}

	if storageReadTool := NewStorageReadTool(cfg, log); storageReadTool != nil {
		if err := RegisterTool(storageReadTool); err != nil {
			log.Error("Failed to register storage read tool", logger.Field{Key: "error", Value: err})
		} else {
			log.Debug("Registered storage read tool")
		}
	}

	if storageWriteTool := NewStorageWriteTool(cfg, log); storageWriteTool != nil {
		if err := RegisterTool(storageWriteTool); err != nil {
			log.Error("Failed to register storage write tool", logger.Field{Key: "error", Value: err})
		} else {
			log.Debug("Registered storage write tool")
		}
	}

	if grctoolRunTool := NewGrctoolRunTool(cfg, log); grctoolRunTool != nil {
		if err := RegisterTool(grctoolRunTool); err != nil {
			log.Error("Failed to register grctool run tool", logger.Field{Key: "error", Value: err})
		} else {
			log.Debug("Registered grctool run tool")
		}
	}

	// Register Google Workspace evidence collection tool
	if googleWorkspaceTool := NewGoogleWorkspaceTool(cfg, log); googleWorkspaceTool != nil {
		if err := RegisterTool(googleWorkspaceTool); err != nil {
			log.Error("Failed to register google workspace tool", logger.Field{Key: "error", Value: err})
		} else {
			log.Debug("Registered google workspace tool")
		}
	}

	// Register name generator tool
	if nameGeneratorTool := NewNameGeneratorTool(cfg, log); nameGeneratorTool != nil {
		if err := RegisterTool(nameGeneratorTool); err != nil {
			log.Error("Failed to register name generator tool", logger.Field{Key: "error", Value: err})
		} else {
			log.Debug("Registered name generator tool")
		}
	}

	// Register evidence writer tool
	if evidenceWriterTool := NewEvidenceWriterTool(cfg, log); evidenceWriterTool != nil {
		if err := RegisterTool(evidenceWriterTool); err != nil {
			log.Error("Failed to register evidence writer tool", logger.Field{Key: "error", Value: err})
		} else {
			log.Debug("Registered evidence writer tool")
		}
	}

	log.Info("Tool registry initialization completed",
		logger.Field{Key: "total_tools", Value: GlobalRegistry.Count()})

	return nil
}
