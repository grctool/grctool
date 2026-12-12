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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/models"
)

// TugboatSyncRequest says what a sync downloads.
type TugboatSyncRequest struct {
	Policies, Controls, EvidenceTasks bool
}

// TugboatSyncCounts counts one kind of record in a sync.
type TugboatSyncCounts struct {
	Total  int `json:"total"`
	Synced int `json:"synced"`
	Errors int `json:"errors"`
}

// TugboatSyncResult is what a sync did. Nothing is counted that was not asked for.
type TugboatSyncResult struct {
	Policies      *TugboatSyncCounts `json:"policies,omitempty"`
	Controls      *TugboatSyncCounts `json:"controls,omitempty"`
	EvidenceTasks *TugboatSyncCounts `json:"evidence_tasks,omitempty"`
	Errors        []string           `json:"errors"`
	Notes         []string           `json:"notes"`
}

// SyncTugboat runs the same sync as "grctool sync". The command sets it,
// because the sync service itself uses this package.
var SyncTugboat func(ctx context.Context, cfg *config.Config, log logger.Logger, request TugboatSyncRequest) (*TugboatSyncResult, error)

// TugboatSyncWrapperTool runs a sync and returns its result as JSON.
type TugboatSyncWrapperTool struct {
	config *config.Config
	logger logger.Logger
}

// NewTugboatSyncWrapperTool creates a new tugboat sync wrapper tool
func NewTugboatSyncWrapperTool(cfg *config.Config, log logger.Logger) (*TugboatSyncWrapperTool, error) {
	return &TugboatSyncWrapperTool{config: cfg, logger: log}, nil
}

// Name returns the tool name
func (t *TugboatSyncWrapperTool) Name() string { return "tugboat-sync-wrapper" }

// Description returns the tool description
func (t *TugboatSyncWrapperTool) Description() string {
	return "Wrapper for tugboat sync with structured output and selective resource syncing"
}

// Version returns the tool version
func (t *TugboatSyncWrapperTool) Version() string { return "1.1.0" }

// Category returns the tool category
func (t *TugboatSyncWrapperTool) Category() string { return "data-management" }

// GetClaudeToolDefinition returns the tool definition for Claude
func (t *TugboatSyncWrapperTool) GetClaudeToolDefinition() models.ClaudeTool {
	return models.ClaudeTool{
		Name:        t.Name(),
		Description: t.Description(),
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"resources": map[string]interface{}{
					"type":        "array",
					"description": "What to sync. relationships come with the controls and the evidence tasks.",
					"items": map[string]interface{}{
						"type": "string",
						"enum": []string{"policies", "controls", "evidence_tasks", "relationships", "all"},
					},
					"default": []string{"policies", "controls", "evidence_tasks"},
				},
				"json_output": map[string]interface{}{"type": "boolean", "description": "Return JSON, not plain text", "default": true},
				"stats_only":  map[string]interface{}{"type": "boolean", "description": "Return only the counts", "default": false},
			},
		},
	}
}

// Execute runs the sync. A sync that is not complete is an error.
func (t *TugboatSyncWrapperTool) Execute(ctx context.Context, params map[string]interface{}) (string, *models.EvidenceSource, error) {
	resources, err := stringList(params, "resources")
	if err != nil {
		return "", nil, err
	}
	if len(resources) == 0 {
		resources = []string{"all"}
	}
	var request TugboatSyncRequest
	for _, resource := range resources {
		switch resource {
		case "policies":
			request.Policies = true
		case "controls":
			request.Controls = true
		case "evidence_tasks":
			request.EvidenceTasks = true
		case "relationships":
			request.Controls, request.EvidenceTasks = true, true
		case "all":
			request = TugboatSyncRequest{Policies: true, Controls: true, EvidenceTasks: true}
		default:
			return "", nil, fmt.Errorf("unknown resource %q: use policies, controls, evidence_tasks, relationships or all", resource)
		}
	}
	if SyncTugboat == nil {
		return "", nil, errors.New("this program cannot sync from a tool; run grctool sync")
	}
	started := time.Now()
	result, err := SyncTugboat(ctx, t.config, t.logger, request)
	if err != nil {
		return "", nil, err
	}
	if len(result.Errors) > 0 {
		return "", nil, fmt.Errorf("the sync is not complete; what could be synced is saved: %s", strings.Join(result.Errors, "; "))
	}

	total := 0
	var text strings.Builder
	statistics := map[string]interface{}{}
	for _, kind := range []struct {
		name   string
		counts *TugboatSyncCounts
	}{{"policies", result.Policies}, {"controls", result.Controls}, {"evidence_tasks", result.EvidenceTasks}} {
		if kind.counts != nil {
			total += kind.counts.Synced
			statistics[kind.name] = kind.counts
			fmt.Fprintf(&text, "%s: %d of %d synced\n", kind.name, kind.counts.Synced, kind.counts.Total)
		}
	}
	statistics["total_synced"] = total
	for _, note := range result.Notes {
		text.WriteString(note + "\n")
	}
	completed := time.Now()
	source := &models.EvidenceSource{
		Type: t.Name(), Resource: "Tugboat Logic sync of " + strings.Join(resources, ", "), Content: text.String(), ExtractedAt: completed,
		Metadata: map[string]interface{}{"resources_synced": resources, "stats": statistics, "duration_ms": completed.Sub(started).Milliseconds(), "data_source": "api"},
	}
	if asJSON, set := params["json_output"].(bool); set && !asJSON {
		return text.String(), source, nil
	}
	response := map[string]interface{}{
		"success": true, "statistics": statistics, "duration": completed.Sub(started).String(), "completed_at": completed,
	}
	if statsOnly, _ := params["stats_only"].(bool); !statsOnly {
		response["resources"], response["notes"] = resources, result.Notes
	}
	data, err := json.MarshalIndent(response, "", "  ")
	if err != nil {
		return "", nil, fmt.Errorf("failed to write the sync result: %w", err)
	}
	return string(data), source, nil
}
