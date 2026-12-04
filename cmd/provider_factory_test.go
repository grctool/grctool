// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/providers"
)

// TestInitFromConfig_StartupFactories does not register factories itself.
// cmd imports internal/providers/register, whose init installs the three
// production factories before any test runs.
func TestInitFromConfig_StartupFactories(t *testing.T) {
	log, err := logger.NewTestLogger()
	require.NoError(t, err)
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "")

	for _, typ := range []string{"tugboat", "accountablehq", "gdrive"} {
		assert.Contains(t, providers.RegisteredFactoryTypes(), typ)
	}

	cfg := config.ProvidersConfig{
		Providers: []config.ProviderConfig{
			{Name: "tb", Type: "tugboat", Enabled: true},
			{Name: "ahq", Type: "accountablehq", Enabled: true},
			{Name: "gd", Type: "gdrive", Enabled: true},
		},
	}
	reg := providers.NewProviderRegistry()
	_, errs := providers.InitFromConfig(cfg, reg, log)
	require.NotEmpty(t, errs)
	for _, err := range errs {
		assert.NotContains(t, err.Error(), "no factory registered")
		assert.True(t,
			strings.Contains(err.Error(), "tugboat") ||
				strings.Contains(err.Error(), "accountablehq") ||
				strings.Contains(err.Error(), "gdrive"),
			"unexpected error: %v", err)
	}
	seen := map[string]bool{}
	for _, err := range errs {
		switch {
		case strings.Contains(err.Error(), "tugboat"):
			seen["tugboat"] = true
		case strings.Contains(err.Error(), "accountablehq"):
			seen["accountablehq"] = true
		case strings.Contains(err.Error(), "gdrive"):
			seen["gdrive"] = true
		}
	}
	assert.Equal(t, map[string]bool{"tugboat": true, "accountablehq": true, "gdrive": true}, seen)
}
