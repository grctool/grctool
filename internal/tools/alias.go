// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package tools

import (
	"context"

	"github.com/grctool/grctool/internal/models"
)

// aliasedTool registers an existing tool under another name and category.
// terraform-scanner is the command name; the implementation remains the
// terraform analyzer.
type aliasedTool struct {
	inner       Tool
	name        string
	description string
	category    string
}

func (a *aliasedTool) Name() string { return a.name }

func (a *aliasedTool) Description() string {
	if a.description != "" {
		return a.description
	}
	return a.inner.Description()
}

func (a *aliasedTool) Execute(ctx context.Context, params map[string]interface{}) (string, *models.EvidenceSource, error) {
	return a.inner.Execute(ctx, params)
}

func (a *aliasedTool) GetClaudeToolDefinition() models.ClaudeTool {
	def := a.inner.GetClaudeToolDefinition()
	def.Name = a.name
	if a.description != "" {
		def.Description = a.description
	}
	return def
}

func (a *aliasedTool) Category() string { return a.category }

func (a *aliasedTool) Version() string { return "1.0.0" }
