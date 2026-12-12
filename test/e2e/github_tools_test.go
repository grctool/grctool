// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build e2e

package e2e

import (
	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/tools"
	"github.com/grctool/grctool/internal/tools/github"
)

// githubTool returns the registered GitHub tool with this name.
func githubTool(cfg *config.Config, log logger.Logger, name string) tools.Tool {
	for _, tool := range github.Tools(github.NewClient(cfg, log)) {
		if tool.Name() == name {
			return tool
		}
	}
	panic("no GitHub tool " + name)
}
