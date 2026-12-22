// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package providers

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/interfaces"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/testhelpers"
)

func testLogger(t *testing.T) logger.Logger {
	t.Helper()
	log, err := logger.NewTestLogger()
	require.NoError(t, err)
	return log
}

// stubFactory creates a StubDataProvider with the given name.
func stubFactory(pc config.ProviderConfig, log logger.Logger) (interfaces.DataProvider, error) {
	return testhelpers.NewStubDataProvider(pc.Name), nil
}

// errorFactory always returns an error.
func errorFactory(pc config.ProviderConfig, log logger.Logger) (interfaces.DataProvider, error) {
	return nil, fmt.Errorf("factory error for %s", pc.Name)
}

func TestInitFromConfig_EnabledProvider(t *testing.T) {
	log := testLogger(t)

	// Save and restore global factories
	saved := factories
	factories = map[string]ProviderFactoryFunc{"stub": stubFactory}
	defer func() { factories = saved }()

	cfg := config.ProvidersConfig{
		Providers: []config.ProviderConfig{
			{Name: "my-stub", Type: "stub", Enabled: true},
		},
	}
	reg := NewProviderRegistry()

	count, errs := InitFromConfig(cfg, reg, log)
	assert.Equal(t, 1, count)
	assert.Empty(t, errs)
	assert.True(t, reg.Has("my-stub"))
}

func TestInitFromConfig_DisabledProvider(t *testing.T) {
	log := testLogger(t)

	saved := factories
	factories = map[string]ProviderFactoryFunc{"stub": stubFactory}
	defer func() { factories = saved }()

	cfg := config.ProvidersConfig{
		Providers: []config.ProviderConfig{
			{Name: "disabled-one", Type: "stub", Enabled: false},
		},
	}
	reg := NewProviderRegistry()

	count, errs := InitFromConfig(cfg, reg, log)
	assert.Equal(t, 0, count)
	assert.Empty(t, errs)
	assert.False(t, reg.Has("disabled-one"))
}

func TestInitFromConfig_UnknownType(t *testing.T) {
	log := testLogger(t)

	saved := factories
	factories = map[string]ProviderFactoryFunc{}
	defer func() { factories = saved }()

	cfg := config.ProvidersConfig{
		Providers: []config.ProviderConfig{
			{Name: "mystery", Type: "unknown-type", Enabled: true},
		},
	}
	reg := NewProviderRegistry()

	count, errs := InitFromConfig(cfg, reg, log)
	assert.Equal(t, 0, count)
	require.Len(t, errs, 1)
	assert.Contains(t, errs[0].Error(), "no factory registered")
	assert.Contains(t, errs[0].Error(), "unknown-type")
}

func TestInitFromConfig_FactoryError(t *testing.T) {
	log := testLogger(t)

	saved := factories
	factories = map[string]ProviderFactoryFunc{"broken": errorFactory}
	defer func() { factories = saved }()

	cfg := config.ProvidersConfig{
		Providers: []config.ProviderConfig{
			{Name: "broken-provider", Type: "broken", Enabled: true},
		},
	}
	reg := NewProviderRegistry()

	count, errs := InitFromConfig(cfg, reg, log)
	assert.Equal(t, 0, count)
	require.Len(t, errs, 1)
	assert.Contains(t, errs[0].Error(), "factory error")
}

func TestInitFromConfig_DuplicateName(t *testing.T) {
	log := testLogger(t)

	saved := factories
	factories = map[string]ProviderFactoryFunc{"stub": stubFactory}
	defer func() { factories = saved }()

	cfg := config.ProvidersConfig{
		Providers: []config.ProviderConfig{
			{Name: "dup", Type: "stub", Enabled: true},
			{Name: "dup", Type: "stub", Enabled: true},
		},
	}
	reg := NewProviderRegistry()

	count, errs := InitFromConfig(cfg, reg, log)
	assert.Equal(t, 1, count) // first succeeds
	require.Len(t, errs, 1)   // second fails
	assert.Contains(t, errs[0].Error(), "already registered")
}

func TestInitFromConfig_MixedProviders(t *testing.T) {
	// Not parallel — mutates global factories map
	log := testLogger(t)

	saved := factories
	factories = map[string]ProviderFactoryFunc{
		"good":   stubFactory,
		"broken": errorFactory,
	}
	defer func() { factories = saved }()

	cfg := config.ProvidersConfig{
		Providers: []config.ProviderConfig{
			{Name: "p1", Type: "good", Enabled: true},
			{Name: "p2", Type: "broken", Enabled: true},
			{Name: "p3", Type: "good", Enabled: false},
			{Name: "p4", Type: "unknown", Enabled: true},
			{Name: "p5", Type: "good", Enabled: true},
		},
	}
	reg := NewProviderRegistry()

	count, errs := InitFromConfig(cfg, reg, log)
	assert.Equal(t, 2, count) // p1 and p5
	assert.Len(t, errs, 2)    // p2 (factory error) + p4 (unknown type)
	assert.True(t, reg.Has("p1"))
	assert.False(t, reg.Has("p2"))
	assert.False(t, reg.Has("p3"))
	assert.False(t, reg.Has("p4"))
	assert.True(t, reg.Has("p5"))
}

func TestInitFromConfig_EmptyConfig(t *testing.T) {
	t.Parallel()
	log := testLogger(t)

	reg := NewProviderRegistry()
	count, errs := InitFromConfig(config.ProvidersConfig{}, reg, log)
	assert.Equal(t, 0, count)
	assert.Empty(t, errs)
}

func TestRegisterFactory(t *testing.T) {
	saved := factories
	factories = map[string]ProviderFactoryFunc{}
	defer func() { factories = saved }()

	RegisterFactory("test-type", stubFactory)
	types := RegisteredFactoryTypes()
	assert.Contains(t, types, "test-type")
}

func TestGlobalRegistry_BeforeInit(t *testing.T) {
	saved := globalRegistry
	globalRegistry = nil
	defer func() { globalRegistry = saved }()

	assert.Nil(t, GlobalRegistry())
}

func TestEffectiveProviders_ImplicitTugboatCarriesSettings(t *testing.T) {
	t.Parallel()
	app := &config.Config{
		Tugboat: config.TugboatConfig{
			BaseURL:      "https://example.invalid",
			OrgID:        "42",
			Timeout:      30 * time.Second,
			RateLimit:    10,
			AuthMode:     "browser",
			CookieHeader: "session=not-a-secret",
			BearerToken:  "not-a-secret",
			Username:     "user",
			Password:     "not-a-secret",
		},
	}

	got := EffectiveProviders(app)
	require.Len(t, got, 1)
	assert.Equal(t, "tugboat", got[0].Name)
	assert.Equal(t, "tugboat", got[0].Type)
	assert.True(t, got[0].Enabled)
	assert.Equal(t, "https://example.invalid", got[0].Settings["base_url"])
	assert.Equal(t, "42", got[0].Settings["org_id"])
	assert.Equal(t, "30s", got[0].Settings["timeout"])
	assert.Equal(t, "10", got[0].Settings["rate_limit"])
	assert.Equal(t, "browser", got[0].Settings["auth_mode"])
	assert.Equal(t, "session=not-a-secret", got[0].Settings["cookie_header"])
	assert.Equal(t, "not-a-secret", got[0].Settings["bearer_token"])
	assert.Equal(t, "user", got[0].Settings["username"])
	assert.Equal(t, "not-a-secret", got[0].Settings["password"])
}

func TestEffectiveProviders_PlaceholderOrgOmitted(t *testing.T) {
	t.Parallel()
	app := &config.Config{
		Tugboat: config.TugboatConfig{
			BaseURL: "https://example.invalid",
			OrgID:   config.TugboatOrgPlaceholder,
		},
	}
	got := EffectiveProviders(app)
	require.Len(t, got, 1)
	assert.Equal(t, "tugboat", got[0].Type)
	_, hasOrg := got[0].Settings["org_id"]
	assert.False(t, hasOrg, "YOUR_ORG_ID counts as unset")
}

func TestEffectiveProviders_BaseURLOnly(t *testing.T) {
	t.Parallel()
	app := &config.Config{
		Tugboat: config.TugboatConfig{BaseURL: "https://example.invalid"},
	}
	got := EffectiveProviders(app)
	require.Len(t, got, 1)
	assert.Equal(t, "https://example.invalid", got[0].Settings["base_url"])
	_, hasOrg := got[0].Settings["org_id"]
	assert.False(t, hasOrg)
}

func TestEffectiveProviders_ExplicitListUnchanged(t *testing.T) {
	t.Parallel()
	explicit := config.ProviderConfig{Name: "custom", Type: "tugboat", Enabled: true}
	app := &config.Config{
		Tugboat: config.TugboatConfig{BaseURL: "https://example.invalid", OrgID: "1"},
		Providers: config.ProvidersConfig{
			Providers: []config.ProviderConfig{explicit},
		},
	}
	got := EffectiveProviders(app)
	require.Len(t, got, 1)
	assert.Equal(t, explicit, got[0])
}

func TestEffectiveProviders_TugboatStaysBesideOthers(t *testing.T) {
	t.Parallel()
	app := &config.Config{
		Tugboat:   config.TugboatConfig{BaseURL: "https://example.invalid"},
		Providers: config.ProvidersConfig{Providers: []config.ProviderConfig{{Name: "accountablehq", Type: "accountablehq", Enabled: true}}},
	}
	got := EffectiveProviders(app)
	require.Len(t, got, 2)
	assert.Equal(t, "accountablehq", got[0].Name)
	assert.Equal(t, "tugboat", got[1].Name)
	assert.Len(t, app.Providers.Providers, 1, "the configuration is not changed")
	app.Tugboat.BaseURL = ""
	assert.Len(t, EffectiveProviders(app), 1)
}

func TestInitGlobalRegistry_Empty(t *testing.T) {
	log := testLogger(t)
	saved := globalRegistry
	defer func() { globalRegistry = saved }()

	reg := InitGlobalRegistry(config.ProvidersConfig{}, log)
	require.NotNil(t, reg)
	assert.Equal(t, 0, reg.Count())
	assert.Same(t, reg, GlobalRegistry())
}

func TestInitGlobalRegistry_WithProviders(t *testing.T) {
	log := testLogger(t)

	savedReg := globalRegistry
	savedFactories := factories
	factories = map[string]ProviderFactoryFunc{"stub": stubFactory}
	defer func() {
		globalRegistry = savedReg
		factories = savedFactories
	}()

	cfg := config.ProvidersConfig{
		Providers: []config.ProviderConfig{
			{Name: "alpha", Type: "stub", Enabled: true},
			{Name: "beta", Type: "stub", Enabled: true},
			{Name: "gamma", Type: "stub", Enabled: false},
		},
	}

	reg := InitGlobalRegistry(cfg, log)
	require.NotNil(t, reg)
	assert.Equal(t, 2, reg.Count())
	assert.True(t, reg.Has("alpha"))
	assert.True(t, reg.Has("beta"))
	assert.False(t, reg.Has("gamma"))
	assert.Same(t, reg, GlobalRegistry())
}
