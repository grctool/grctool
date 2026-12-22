// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package providers

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/interfaces"
	"github.com/grctool/grctool/internal/logger"
)

// ProviderFactoryFunc creates a DataProvider from a ProviderConfig.
// Each provider type (tugboat, accountablehq, gdrive) registers a factory.
type ProviderFactoryFunc func(pc config.ProviderConfig, log logger.Logger) (interfaces.DataProvider, error)

// factories maps provider type names to their factory functions.
var factories = map[string]ProviderFactoryFunc{}

// globalRegistry is the application-wide provider registry, populated
// during startup via InitGlobalRegistry. Access via GlobalRegistry().
var globalRegistry *ProviderRegistry

// GlobalRegistry returns the application-wide provider registry.
// Returns nil if InitGlobalRegistry has not been called.
func GlobalRegistry() *ProviderRegistry {
	return globalRegistry
}

// InitGlobalRegistry creates the global provider registry, registers
// providers from config, and returns the registry. Subsequent calls
// to GlobalRegistry() return this instance.
func InitGlobalRegistry(cfg config.ProvidersConfig, log logger.Logger) *ProviderRegistry {
	globalRegistry = NewProviderRegistry()
	count, errs := InitFromConfig(cfg, globalRegistry, log)
	if len(errs) > 0 {
		log.Warn("Some providers failed to initialize",
			logger.Field{Key: "registered", Value: count},
			logger.Field{Key: "errors", Value: len(errs)})
	} else if count > 0 {
		log.Info("Provider registry initialized from config",
			logger.Field{Key: "registered", Value: count})
	}
	return globalRegistry
}

// RegisterFactory registers a factory function for a provider type.
// Production startup calls register.Install before InitGlobalRegistry.
func RegisterFactory(typeName string, factory ProviderFactoryFunc) {
	factories[typeName] = factory
}

// RegisteredFactoryTypes returns the names of all registered factory types.
func RegisteredFactoryTypes() []string {
	types := make([]string, 0, len(factories))
	for t := range factories {
		types = append(types, t)
	}
	return types
}

// InitFromConfig reads the providers section of the config and registers
// enabled providers in the given registry. Providers whose type has no
// registered factory are skipped with a warning.
//
// Returns the number of providers registered and any errors encountered.
func InitFromConfig(cfg config.ProvidersConfig, registry *ProviderRegistry, log logger.Logger) (int, []error) {
	var errs []error
	registered := 0

	for _, pc := range cfg.Providers {
		if !pc.Enabled {
			log.Debug("Skipping disabled provider",
				logger.Field{Key: "name", Value: pc.Name},
				logger.Field{Key: "type", Value: pc.Type})
			continue
		}

		factory, ok := factories[pc.Type]
		if !ok {
			err := fmt.Errorf("no factory registered for provider type %q (provider %q)", pc.Type, pc.Name)
			log.Warn("Skipping unknown provider type", logger.Error(err))
			errs = append(errs, err)
			continue
		}

		provider, err := factory(pc, log)
		if err != nil {
			err = fmt.Errorf("failed to create provider %q (type %q): %w", pc.Name, pc.Type, err)
			log.Error("Provider creation failed", logger.Error(err))
			errs = append(errs, err)
			continue
		}

		if err := registry.Register(provider); err != nil {
			err = fmt.Errorf("failed to register provider %q: %w", pc.Name, err)
			log.Error("Provider registration failed", logger.Error(err))
			errs = append(errs, err)
			continue
		}

		log.Info("Registered provider from config",
			logger.Field{Key: "name", Value: pc.Name},
			logger.Field{Key: "type", Value: pc.Type})
		registered++
	}

	return registered, errs
}

// EffectiveProviders returns the provider entries to register for an
// application config. When Tugboat Logic is configured in the top-level tugboat
// block, the only place for it, an implicit entry for it comes after the ones
// listed. Without it, enabling another provider would take Tugboat away from
// the commands that look it up, such as evidence download.
// Connection fields from the legacy tugboat block are copied into settings
// so the tugboat factory can build a client. Secret values are not logged.
func EffectiveProviders(app *config.Config) []config.ProviderConfig {
	if app == nil {
		return nil
	}
	listed := app.Providers.Providers
	if !app.LegacyTugboatConfigured() || slices.ContainsFunc(listed, func(pc config.ProviderConfig) bool {
		return strings.EqualFold(strings.TrimSpace(pc.Type), "tugboat") || strings.EqualFold(strings.TrimSpace(pc.Name), "tugboat")
	}) {
		return listed
	}
	return append(slices.Clone(listed), implicitTugboat(app.Tugboat))
}

func implicitTugboat(tb config.TugboatConfig) config.ProviderConfig {
	settings := map[string]string{}
	set := func(key, value string) {
		if value != "" {
			settings[key] = value
		}
	}
	set("base_url", tb.BaseURL)
	if !config.IsPlaceholderOrgID(tb.OrgID) {
		set("org_id", tb.OrgID)
	}
	if tb.Timeout > 0 {
		set("timeout", tb.Timeout.String())
	}
	if tb.RateLimit > 0 {
		set("rate_limit", strconv.Itoa(tb.RateLimit))
	}
	set("auth_mode", tb.AuthMode)
	set("cookie_header", tb.CookieHeader)
	set("bearer_token", tb.BearerToken)
	set("username", tb.Username)
	set("password", tb.Password)
	if tb.LogAPIRequests {
		set("log_api_requests", "true")
	}
	if tb.LogAPIResponses {
		set("log_api_responses", "true")
	}
	return config.ProviderConfig{
		Name:     "tugboat",
		Type:     "tugboat",
		Enabled:  true,
		Settings: settings,
	}
}

// Setting returns the named provider setting, expanding a ${ENV_VAR}
// reference against the environment. Returns fallback when the setting is
// absent or expands to empty.
func Setting(pc config.ProviderConfig, key, fallback string) string {
	raw, ok := pc.Settings[key]
	if !ok {
		return fallback
	}
	if v := expandEnvRef(raw); v != "" {
		return v
	}
	return fallback
}

func expandEnvRef(value string) string {
	if strings.HasPrefix(value, "${") && strings.HasSuffix(value, "}") {
		return os.Getenv(strings.TrimSuffix(strings.TrimPrefix(value, "${"), "}"))
	}
	return value
}
