// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"fmt"
	"os"
	"strings"
	"time"
)

// TugboatOrgPlaceholder is the org_id value written by older init templates.
const TugboatOrgPlaceholder = "YOUR_ORG_ID"

// IsPlaceholderOrgID reports whether org_id is unset or still a template placeholder.
func IsPlaceholderOrgID(orgID string) bool {
	switch strings.TrimSpace(strings.ToUpper(orgID)) {
	case "", TugboatOrgPlaceholder, "YOUR-ORG-ID":
		return true
	default:
		return false
	}
}

// LegacyTugboatConfigured reports whether the top-level tugboat block has a
// base URL. org_id is not required; YOUR_ORG_ID still counts as unset.
func (c *Config) LegacyTugboatConfigured() bool {
	if c == nil {
		return false
	}
	return strings.TrimSpace(c.Tugboat.BaseURL) != ""
}

// HasEnabledTugboatProvider reports whether providers list includes an enabled tugboat entry.
func (c *Config) HasEnabledTugboatProvider() bool {
	if c == nil {
		return false
	}
	for _, pc := range c.Providers.Providers {
		if pc.Type == "tugboat" && pc.Enabled {
			return true
		}
	}
	return false
}

// TugboatConfigured reports whether the top-level tugboat block has a base URL.
// A providers.providers entry is not a supported Tugboat configuration.
func (c *Config) TugboatConfigured() bool {
	return c != nil && c.LegacyTugboatConfigured()
}

func (c *Config) legacyTugboatBlockTouched() bool {
	if c == nil {
		return false
	}
	tb := c.Tugboat
	if tb.BaseURL != "" || tb.OrgID != "" || tb.AuthMode != "" ||
		tb.CookieHeader != "" || tb.BearerToken != "" || tb.AuthExpires != "" ||
		tb.Username != "" || tb.Password != "" || tb.LogAPIRequests || tb.LogAPIResponses {
		return true
	}
	if tb.Timeout != 0 || tb.RateLimit != 0 {
		return true
	}
	return false
}

func (c *Config) shouldValidateTugboatBlock() bool {
	if c == nil || !c.legacyTugboatBlockTouched() {
		return false
	}
	// A placeholder org with no base URL and no other settings is an old
	// template, not a configured provider. A real base URL is validated
	// even when org_id is empty or YOUR_ORG_ID.
	if strings.TrimSpace(c.Tugboat.BaseURL) == "" && IsPlaceholderOrgID(c.Tugboat.OrgID) && !c.legacyTugboatHasOtherSettings() {
		return false
	}
	return true
}

func (c *Config) legacyTugboatHasOtherSettings() bool {
	tb := c.Tugboat
	if tb.AuthMode != "" || tb.CookieHeader != "" || tb.BearerToken != "" || tb.AuthExpires != "" ||
		tb.Username != "" || tb.Password != "" || tb.LogAPIRequests || tb.LogAPIResponses {
		return true
	}
	return tb.Timeout != 0 || tb.RateLimit != 0
}

func (c *Config) validateTugboatBlock() error {
	if strings.TrimSpace(c.Tugboat.BaseURL) == "" {
		return fmt.Errorf("tugboat.base_url is required when Tugboat is configured")
	}
	if c.Tugboat.AuthMode != "" && c.Tugboat.AuthMode != "form" && c.Tugboat.AuthMode != "browser" {
		return ValueError("tugboat.auth_mode", "form or browser")
	}
	if c.Tugboat.Timeout <= 0 {
		c.Tugboat.Timeout = 30 * time.Second
	}
	if c.Tugboat.RateLimit <= 0 {
		c.Tugboat.RateLimit = 10
	}
	return nil
}

// RequireTugboat returns an actionable error when Tugboat is not configured.
// org_id is not required here; operations that consume it call RequireTugboatOrg.
func (c *Config) RequireTugboat(action string) error {
	if c == nil {
		c = &Config{}
	}
	if err := c.validateProviderEntries(); err != nil {
		return err
	}
	if c.TugboatConfigured() {
		return nil
	}
	return fmt.Errorf("Tugboat is not configured (%s). Set tugboat.base_url in the top-level tugboat block of .grctool.yaml", action) //nolint:staticcheck // Preserve the established user-facing Tugboat error.
}

// RequireTugboatOrg returns an error when an operation needs a real org_id.
// YOUR_ORG_ID and an empty value both count as unset.
func (c *Config) RequireTugboatOrg(action string) error {
	if c == nil || IsPlaceholderOrgID(c.Tugboat.OrgID) {
		return fmt.Errorf("tugboat.org_id is required for %s; set it in the top-level tugboat block or run 'grctool auth login' to discover it", action)
	}
	return nil
}

// AllowAuthLogin reports whether auth login may start. A base URL in the
// file is enough; login can discover org_id. A real org_id with no base URL
// still uses the caller's default URL. An explicit providers.providers
// tugboat entry is rejected.
func (c *Config) AllowAuthLogin(baseURLInFile bool) error {
	if c == nil {
		c = &Config{}
	}
	if err := c.validateProviderEntries(); err != nil {
		return err
	}
	if baseURLInFile || !IsPlaceholderOrgID(c.Tugboat.OrgID) {
		return nil
	}
	return fmt.Errorf("Tugboat is not configured (auth login). Set tugboat.base_url in the top-level tugboat block of .grctool.yaml") //nolint:staticcheck // Preserve the established user-facing Tugboat error.
}

// validateProviderEntries rejects duplicate enabled types and a tugboat
// entry under providers.providers. Missing factory settings are reported
// by ProviderSettingErrors so Load can still open a partial config.
func (c *Config) validateProviderEntries() error {
	if c == nil {
		return nil
	}
	seen := map[string]string{}
	for _, pc := range c.Providers.Providers {
		if !pc.Enabled {
			continue
		}
		typ := strings.TrimSpace(pc.Type)
		key := strings.ToLower(typ)
		if key == "" {
			return fmt.Errorf("enabled provider %q is missing a type", pc.Name)
		}
		if prev, ok := seen[key]; ok {
			return fmt.Errorf("multiple instances of provider type %q are not supported yet", prev)
		}
		seen[key] = typ
	}
	for _, pc := range c.Providers.Providers {
		if !pc.Enabled {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(pc.Type), "tugboat") {
			return fmt.Errorf("a tugboat entry under providers.providers is not supported; configure Tugboat in the top-level tugboat block")
		}
	}
	return nil
}

// ProviderSettingErrors reports enabled providers that are missing the
// settings their factory requires. Duplicate types and explicit tugboat
// entries are rejected by Validate instead.
func (c *Config) ProviderSettingErrors() []string {
	if c == nil {
		return nil
	}
	var errs []string
	for _, pc := range c.Providers.Providers {
		if !pc.Enabled || strings.EqualFold(strings.TrimSpace(pc.Type), "tugboat") {
			continue
		}
		if err := validateEnabledProviderSettings(pc); err != nil {
			errs = append(errs, err.Error())
		}
	}
	return errs
}

func validateEnabledProviderSettings(pc ProviderConfig) error {
	switch strings.ToLower(strings.TrimSpace(pc.Type)) {
	case "accountablehq":
		if providerSetting(pc, "base_url") == "" {
			return fmt.Errorf("accountablehq provider %q: setting %q is required", pc.Name, "base_url")
		}
		if providerSetting(pc, "api_key") == "" {
			return fmt.Errorf("accountablehq provider %q: setting %q is required", pc.Name, "api_key")
		}
	case "gdrive":
		creds := providerSetting(pc, "credentials_file", "credentials_path")
		if creds == "" {
			creds = strings.TrimSpace(os.Getenv("GOOGLE_APPLICATION_CREDENTIALS"))
		}
		if creds == "" {
			return fmt.Errorf("gdrive provider %q: setting %q is required", pc.Name, "credentials_file")
		}
		if providerSetting(pc, "root_folder_id", "folder_id") == "" {
			return fmt.Errorf("gdrive provider %q: setting %q is required", pc.Name, "root_folder_id")
		}
	}
	return nil
}

func providerSetting(pc ProviderConfig, keys ...string) string {
	for _, key := range keys {
		if pc.Settings == nil {
			return ""
		}
		raw, ok := pc.Settings[key]
		if !ok {
			continue
		}
		raw = strings.TrimSpace(raw)
		if strings.HasPrefix(raw, "${") && strings.HasSuffix(raw, "}") {
			raw = strings.TrimSpace(os.Getenv(strings.TrimSuffix(strings.TrimPrefix(raw, "${"), "}")))
		}
		if raw != "" {
			return raw
		}
	}
	return ""
}
