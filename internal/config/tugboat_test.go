// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConfig_Validate_StorageOnly(t *testing.T) {
	t.Parallel()
	cfg := &Config{
		Storage: StorageConfig{DataDir: "/tmp/grctool-data"},
	}
	require.NoError(t, cfg.Validate())
}

func TestConfig_Validate_TugboatRequiredWhenLegacyBlockSet(t *testing.T) {
	t.Parallel()
	cfg := &Config{
		Tugboat: TugboatConfig{
			OrgID: "real-org",
		},
	}
	err := cfg.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "tugboat.base_url is required")
}

func TestLegacyTugboatConfigured_BaseURLWithoutOrg(t *testing.T) {
	t.Parallel()
	cfg := &Config{
		Tugboat: TugboatConfig{
			BaseURL: "https://api.example.com",
			OrgID:   TugboatOrgPlaceholder,
		},
	}
	assert.True(t, cfg.LegacyTugboatConfigured())
	assert.True(t, cfg.TugboatConfigured())
	assert.True(t, IsPlaceholderOrgID(cfg.Tugboat.OrgID))
	err := cfg.RequireTugboatOrg("sync")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "org_id")
}

func TestValidate_DuplicateProviderType(t *testing.T) {
	t.Parallel()
	cfg := &Config{
		Providers: ProvidersConfig{Providers: []ProviderConfig{
			{Name: "Ops", Type: "gdrive", Enabled: true, Settings: map[string]string{"credentials_file": "a.json", "root_folder_id": "1"}},
			{Name: "ops", Type: "gdrive", Enabled: true, Settings: map[string]string{"credentials_file": "b.json", "root_folder_id": "2"}},
		}},
	}
	err := cfg.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "multiple instances of provider type")
	assert.Contains(t, err.Error(), "not supported yet")
}

func TestValidate_ExplicitTugboatProviderRejected(t *testing.T) {
	t.Parallel()
	cfg := &Config{
		Providers: ProvidersConfig{Providers: []ProviderConfig{
			{Name: "east", Type: "tugboat", Enabled: true, Settings: map[string]string{
				"base_url": "https://example.invalid",
				"org_id":   "1",
			}},
		}},
	}
	err := cfg.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "top-level tugboat block")
}

func TestProviderSettingErrors_EnabledAccountableHQMissingAPIKey(t *testing.T) {
	t.Parallel()
	cfg := &Config{
		Providers: ProvidersConfig{Providers: []ProviderConfig{
			{Name: "ahq", Type: "accountablehq", Enabled: true, Settings: map[string]string{
				"base_url": "https://example.invalid",
			}},
		}},
	}
	require.NoError(t, cfg.Validate())
	errs := cfg.ProviderSettingErrors()
	require.NotEmpty(t, errs)
	assert.Contains(t, errs[0], "api_key")
}

func TestAllowAuthLogin_BaseURLOnly(t *testing.T) {
	t.Parallel()
	cfg := &Config{Tugboat: TugboatConfig{BaseURL: "https://example.invalid"}}
	require.NoError(t, cfg.AllowAuthLogin(true))
	require.NoError(t, cfg.RequireTugboat("auth login"))

	empty := &Config{}
	err := empty.AllowAuthLogin(false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not configured")

	orgOnly := &Config{Tugboat: TugboatConfig{OrgID: "real-org"}}
	require.NoError(t, orgOnly.AllowAuthLogin(false))
}

func TestValidate_PlaceholderOrgAloneIsIgnored(t *testing.T) {
	t.Parallel()
	cfg := &Config{Tugboat: TugboatConfig{OrgID: TugboatOrgPlaceholder}}
	require.NoError(t, cfg.Validate())
	assert.False(t, cfg.TugboatConfigured())
}

func TestRequireTugboat_NotConfigured(t *testing.T) {
	t.Parallel()
	cfg := &Config{Storage: StorageConfig{DataDir: "."}}
	err := cfg.RequireTugboat("sync")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not configured")
}
