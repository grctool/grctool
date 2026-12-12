// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package register

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/providers"
)

func testLogger(t *testing.T) logger.Logger {
	t.Helper()
	log, err := logger.NewTestLogger()
	require.NoError(t, err)
	return log
}

func TestNewTugboat_MissingSettings(t *testing.T) {
	log := testLogger(t)
	_, err := newTugboat(config.ProviderConfig{Name: "tb", Type: "tugboat", Enabled: true}, log)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "no factory registered")
	assert.Contains(t, err.Error(), "base_url")
	assert.NotPanics(t, func() {
		_, _ = newTugboat(config.ProviderConfig{Name: "tb", Type: "tugboat", Enabled: true}, log)
	})
}

func TestNewTugboat_ConstructsWithoutNetwork(t *testing.T) {
	log := testLogger(t)
	pc := config.ProviderConfig{
		Name: "tb",
		Type: "tugboat",
		Settings: map[string]string{
			"base_url": "https://example.invalid",
			"org_id":   "42",
			"timeout":  "1s",
		},
	}
	provider, err := newTugboat(pc, log)
	require.NoError(t, err)
	require.NotNil(t, provider)
	assert.Equal(t, "tugboat", provider.Name())
}

func TestNewTugboat_OrgIDOptionalAndTypeKeyed(t *testing.T) {
	log := testLogger(t)
	provider, err := newTugboat(config.ProviderConfig{
		Name: "east",
		Type: "tugboat",
		Settings: map[string]string{
			"base_url": "https://example.invalid",
			"org_id":   config.TugboatOrgPlaceholder,
		},
	}, log)
	require.NoError(t, err)
	assert.Equal(t, "tugboat", provider.Name())
}

func TestNewTugboat_ImplicitConfigSettings(t *testing.T) {
	log := testLogger(t)
	entries := providers.EffectiveProviders(&config.Config{
		Tugboat: config.TugboatConfig{
			BaseURL: "https://example.invalid",
			OrgID:   "7",
			Timeout: time.Second,
		},
	})
	require.Len(t, entries, 1)
	provider, err := newTugboat(entries[0], log)
	require.NoError(t, err)
	assert.Equal(t, "tugboat", provider.Name())
}

func TestNewAccountableHQ_MissingAndSecret(t *testing.T) {
	log := testLogger(t)
	_, err := newAccountableHQ(config.ProviderConfig{Name: "ahq", Type: "accountablehq", Enabled: true}, log)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "base_url")
	assert.NotContains(t, err.Error(), "no factory registered")

	const secret = "super-secret-value"
	t.Setenv("ACCOUNTABLEHQ_API_KEY", secret)
	_, err = newAccountableHQ(config.ProviderConfig{
		Name: "ahq",
		Type: "accountablehq",
		Settings: map[string]string{
			"base_url": "https://example.invalid",
			"api_key":  "${ACCOUNTABLEHQ_API_KEY}",
			"timeout":  "nope",
		},
	}, log)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), secret)
	assert.Contains(t, err.Error(), "timeout")
}

func TestNewAccountableHQ_ConstructsWithoutNetwork(t *testing.T) {
	log := testLogger(t)
	provider, err := newAccountableHQ(config.ProviderConfig{
		Name: "ahq",
		Type: "accountablehq",
		Settings: map[string]string{
			"base_url": "https://example.invalid",
			"api_key":  "test-key",
		},
	}, log)
	require.NoError(t, err)
	require.NotNil(t, provider)
	assert.Equal(t, "accountablehq", provider.Name())
}

func TestNewGDrive_MissingSettingsDoNotTouchNetwork(t *testing.T) {
	log := testLogger(t)
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "")
	_, err := newGDrive(config.ProviderConfig{Name: "gd", Type: "gdrive", Enabled: true}, log)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "no factory registered")
	assert.Contains(t, err.Error(), "credentials_file")
	assert.NotContains(t, strings.ToLower(err.Error()), "secret")
}

func TestSettingIntAndBoolRejectGarbage(t *testing.T) {
	pc := config.ProviderConfig{
		Name: "tb",
		Type: "tugboat",
		Settings: map[string]string{
			"rate_limit": "-3",
		},
	}
	_, err := settingInt(pc, "rate_limit")
	require.Error(t, err)

	pc.Settings["log_api_requests"] = "maybe"
	_, err = settingBool(pc, "log_api_requests")
	require.Error(t, err)
}
