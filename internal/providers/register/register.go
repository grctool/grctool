// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

// Package register installs the production factories for the configured
// provider types. cmd startup calls Install before InitGlobalRegistry.
package register

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/adapters"
	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/interfaces"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/providers"
	"github.com/grctool/grctool/internal/providers/accountablehq"
	"github.com/grctool/grctool/internal/providers/gdrive"
	tugboatprovider "github.com/grctool/grctool/internal/providers/tugboat"
	"github.com/grctool/grctool/internal/tugboat"
)

func init() {
	Install()
}

// Install registers factories for tugboat, accountablehq, and gdrive.
// Calling it more than once replaces the same three factories.
func Install() {
	providers.RegisterFactory("tugboat", newTugboat)
	providers.RegisterFactory("accountablehq", newAccountableHQ)
	providers.RegisterFactory("gdrive", newGDrive)
}

func newTugboat(pc config.ProviderConfig, log logger.Logger) (interfaces.DataProvider, error) {
	baseURL, err := requiredSetting(pc, "base_url")
	if err != nil {
		return nil, err
	}
	orgID := strings.TrimSpace(providers.Setting(pc, "org_id", ""))
	if config.IsPlaceholderOrgID(orgID) {
		orgID = ""
	}
	timeout, err := settingDuration(pc, "timeout", 30*time.Second)
	if err != nil {
		return nil, err
	}
	rateLimit, err := settingInt(pc, "rate_limit")
	if err != nil {
		return nil, err
	}
	logRequests, err := settingBool(pc, "log_api_requests")
	if err != nil {
		return nil, err
	}
	logResponses, err := settingBool(pc, "log_api_responses")
	if err != nil {
		return nil, err
	}

	client := tugboat.NewClient(&config.TugboatConfig{
		BaseURL:         baseURL,
		OrgID:           orgID,
		Timeout:         timeout,
		RateLimit:       rateLimit,
		AuthMode:        providers.Setting(pc, "auth_mode", ""),
		CookieHeader:    providers.Setting(pc, "cookie_header", ""),
		BearerToken:     providers.Setting(pc, "bearer_token", ""),
		Username:        providers.Setting(pc, "username", ""),
		Password:        providers.Setting(pc, "password", ""),
		LogAPIRequests:  logRequests,
		LogAPIResponses: logResponses,
	}, nil)
	provider := tugboatprovider.NewTugboatDataProvider(client, adapters.NewTugboatToDomain(), orgID, log)
	return provider, nil
}

func newAccountableHQ(pc config.ProviderConfig, log logger.Logger) (interfaces.DataProvider, error) {
	baseURL, err := requiredSetting(pc, "base_url")
	if err != nil {
		return nil, err
	}
	apiKey, err := requiredSetting(pc, "api_key")
	if err != nil {
		return nil, err
	}
	timeout, err := settingDuration(pc, "timeout", 30*time.Second)
	if err != nil {
		return nil, err
	}
	client := accountablehq.NewHTTPClient(accountablehq.HTTPClientConfig{
		BaseURL: baseURL,
		APIKey:  apiKey,
		Timeout: timeout,
	})
	provider := accountablehq.NewAccountableHQSyncProvider(client, log)
	return provider, nil
}

func newGDrive(pc config.ProviderConfig, log logger.Logger) (interfaces.DataProvider, error) {
	credentials := firstSetting(pc, "credentials_file", "credentials_path")
	if credentials == "" {
		credentials = strings.TrimSpace(os.Getenv("GOOGLE_APPLICATION_CREDENTIALS"))
	}
	if credentials == "" {
		return nil, fmt.Errorf("gdrive provider %q: setting %q is required", pc.Name, "credentials_file")
	}
	root := firstSetting(pc, "root_folder_id", "folder_id")
	if root == "" {
		return nil, fmt.Errorf("gdrive provider %q: setting %q is required", pc.Name, "root_folder_id")
	}

	// Missing files fail here, locally. Construction does not call Drive.
	client, err := gdrive.NewAPIClient(context.Background(), gdrive.APIClientConfig{
		CredentialsFile: credentials,
		ImpersonateUser: firstSetting(pc, "impersonate_user", "impersonate"),
		Endpoint:        providers.Setting(pc, "api_endpoint", ""),
	}, log)
	if err != nil {
		return nil, err
	}
	provider := gdrive.NewGDriveSyncProvider(client, root, log)
	scope, err := gdrive.ScopeFromSettings(pc.Settings)
	if err != nil {
		return nil, err
	}
	if err := provider.SetScope(scope); err != nil {
		return nil, err
	}
	return provider, nil
}

func requiredSetting(pc config.ProviderConfig, key string) (string, error) {
	value := strings.TrimSpace(providers.Setting(pc, key, ""))
	if value == "" {
		return "", fmt.Errorf("%s provider %q: setting %q is required", pc.Type, pc.Name, key)
	}
	return value, nil
}

func firstSetting(pc config.ProviderConfig, keys ...string) string {
	for _, key := range keys {
		if value := strings.TrimSpace(providers.Setting(pc, key, "")); value != "" {
			return value
		}
	}
	return ""
}

func settingDuration(pc config.ProviderConfig, key string, fallback time.Duration) (time.Duration, error) {
	raw := strings.TrimSpace(providers.Setting(pc, key, ""))
	if raw == "" {
		return fallback, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%s provider %q: setting %q must be a positive duration", pc.Type, pc.Name, key)
	}
	return d, nil
}

func settingInt(pc config.ProviderConfig, key string) (int, error) {
	raw := strings.TrimSpace(providers.Setting(pc, key, ""))
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%s provider %q: setting %q must be a non-negative integer", pc.Type, pc.Name, key)
	}
	return n, nil
}

func settingBool(pc config.ProviderConfig, key string) (bool, error) {
	raw := strings.TrimSpace(providers.Setting(pc, key, ""))
	if raw == "" {
		return false, nil
	}
	switch strings.ToLower(raw) {
	case "true", "yes", "1", "on":
		return true, nil
	case "false", "no", "0", "off":
		return false, nil
	default:
		return false, fmt.Errorf("%s provider %q: setting %q must be a boolean", pc.Type, pc.Name, key)
	}
}
