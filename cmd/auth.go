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

package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/auth"
	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/tools"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"gopkg.in/yaml.v3"
)

// authCmd represents the auth command
var authCmd = &cobra.Command{
	Use:   "auth",
	Short: "Manage Tugboat Logic authentication",
	Long: `Manage authentication with Tugboat Logic.

This command provides subcommands for handling authentication,
including automated browser-based login.`,
}

// loginCmd represents the auth login command
var loginCmd = &cobra.Command{
	Use:   "login",
	Short: "Authenticate with Tugboat Logic via Safari",
	Long: `Authenticate with Tugboat Logic using Safari browser (macOS only).

This command will:
1. Open Safari to the Tugboat Logic login page
2. Wait for you to complete the login process (supports Touch ID, Face ID, 1Password)
3. Automatically extract authentication cookies using AppleScript
4. Save the credentials to your configuration file

Requirements:
- macOS only (Safari automation uses AppleScript)
- Enable "Allow JavaScript from Apple Events" in Safari Developer settings for automatic extraction

Example:
  grctool auth login
  grctool auth login --timeout 10m
  grctool auth login --skip-validation`,
	RunE: runLogin,
}

// logoutCmd represents the auth logout command
var logoutCmd = &cobra.Command{
	Use:   "logout",
	Short: "Remove stored Tugboat Logic credentials",
	Long: `Remove stored Tugboat Logic credentials from the configuration file.

This will clear the stored authentication cookies and tokens, including any
bearer tokens cached by the auth providers under the configured auth cache
directory.`,
	RunE: runLogout,
}

// statusCmd represents the auth status command
var statusCmd = &cobra.Command{
	Use:   "status",
	Short: "Check authentication status for all providers",
	Long: `Check authentication status for all configured providers.

Displays token presence, validity, and expiration for each provider
(Tugboat, GitHub, etc.) when shared auth providers are initialized.
Falls back to Tugboat-only status check otherwise.`,
	RunE: runAuthStatus,
}

var (
	authTimeout time.Duration
	saveToFile  string
)

func init() {
	rootCmd.AddCommand(authCmd)
	authCmd.AddCommand(loginCmd)
	authCmd.AddCommand(logoutCmd)
	authCmd.AddCommand(statusCmd)

	// Login command flags
	loginCmd.Flags().DurationVar(&authTimeout, "timeout", 5*time.Minute, "Authentication timeout")
	loginCmd.Flags().StringVar(&saveToFile, "save-to", "", "Save credentials to specific file (default: current config)")
	loginCmd.Flags().Bool("skip-validation", false, "Save credentials even if credential validation fails (not recommended)")
}

func runLogin(cmd *cobra.Command, args []string) error {
	// Load configuration to get base URL
	cfg, err := loadConfigForAuth()
	if err != nil {
		return fmt.Errorf("failed to load configuration: %w", err)
	}
	// The loader fills a default base URL. Login is allowed when the file
	// itself has a base URL, or a real org_id that can use that default.
	if eligibilityErr := cfg.AllowAuthLogin(authBaseURLConfigured()); eligibilityErr != nil {
		return eligibilityErr
	}

	// Create browser auth handler (Safari only)
	browserAuth := auth.NewBrowserAuth(cfg.Tugboat.BaseURL)
	browserAuth.Timeout = authTimeout

	cmd.PrintErrln("🚀 Starting Safari authentication flow...")
	cmd.PrintErrf("⏱️  Timeout: %v\n\n", authTimeout)

	// Perform browser authentication
	ctx := context.Background()
	creds, err := browserAuth.Login(ctx)
	if err != nil {
		return fmt.Errorf("authentication failed: %w", err)
	}

	cmd.Println("\n✅ Authentication successful!")
	cmd.PrintErrln("🔍 Validating credentials...")

	skipValidation, _ := cmd.Flags().GetBool("skip-validation")
	return finalizeLogin(ctx, cmd, cfg, creds, loginCompletion{
		validate:       auth.ValidateCredentials,
		save:           saveCredentials,
		configPath:     getConfigPath,
		skipValidation: skipValidation,
	})
}

// loginCompletion holds the operations used to finish an interactive login:
// validating the captured credentials, saving them, and locating the config
// file. Injecting them keeps the post-capture flow testable.
type loginCompletion struct {
	validate       func(ctx context.Context, baseURL string, creds *auth.AuthCredentials) error
	save           func(cfg *config.Config, creds *auth.AuthCredentials) error
	configPath     func() string
	skipValidation bool
}

// finalizeLogin validates the captured credentials and saves them once they
// are known good. Any validation failure aborts the login before anything is
// written; only an operator who explicitly passed --skip-validation accepts
// unvalidated credentials, downgrading the failure to a warning.
func finalizeLogin(ctx context.Context, cmd *cobra.Command, cfg *config.Config, creds *auth.AuthCredentials, comp loginCompletion) error {
	// Validate the captured credentials
	if err := comp.validate(ctx, cfg.Tugboat.BaseURL, creds); err != nil {
		if !comp.skipValidation {
			// Check if this is a bearer token issue vs other validation issues
			if strings.Contains(err.Error(), "credentials are invalid or expired") && creds.BearerToken == "" {
				cmd.PrintErrf("❌ Authentication failed: No valid bearer token found in cookies\n")
				cmd.PrintErrf("💡 This often happens on the first login attempt after token expiry\n")
				cmd.PrintErrf("🔄 Try running 'grctool auth login' again - it usually works on the second attempt\n")
				cmd.PrintErrf("📋 If the problem persists:\n")
				cmd.PrintErrf("   1. Refresh the Tugboat Logic page in Safari\n")
				cmd.PrintErrf("   2. Log out and log back in to Tugboat Logic\n")
				cmd.PrintErrf("   3. Clear Safari cookies for tugboatlogic.com and try again\n")
				return fmt.Errorf("authentication failed due to missing bearer token")
			}
			// Never persist credentials that failed validation; re-run the
			// login or use --skip-validation to accept them deliberately.
			cmd.PrintErrln("💡 Nothing was saved. Run 'grctool auth login' again, or add --skip-validation to save anyway")
			return fmt.Errorf("credential validation failed: %w", err)
		}
		// Explicit opt-in: warn about the failure but still save.
		cmd.PrintErrf("⚠️  Warning: %v\n", err)
		cmd.PrintErrln("💡 Credentials saved anyway - try 'grctool sync' to verify they work")
	} else {
		cmd.Println("✅ Credentials validated successfully!")
	}

	// Save credentials to configuration
	if err := comp.save(cfg, creds); err != nil {
		return fmt.Errorf("failed to save credentials: %w", err)
	}

	cmd.Printf("\n🔐 Credentials saved to: %s\n", comp.configPath())
	if creds.OrgID != "" {
		cmd.Printf("🏢 Organization ID: %s\n", creds.OrgID)
	}
	cmd.Printf("⏰ Session expires: %s\n", creds.ExpiresAt.Format(time.RFC3339))
	cmd.Println("\n✨ You can now use 'grctool sync' without manual authentication!")

	return nil
}

func runLogout(cmd *cobra.Command, args []string) error {
	configPath := getConfigPath()

	// Load current configuration
	data, err := os.ReadFile(configPath) // #nosec G304 -- The operator selects the config file or uses the fixed .grctool.yaml filename.
	if err != nil {
		if os.IsNotExist(err) {
			cmd.Println("No configuration file found. Nothing to logout from.")
			clearProviderAuthCaches(cmd, configPath, nil)
			return nil
		}
		return fmt.Errorf("failed to read config file: %w", err)
	}

	// Parse YAML
	var configData map[string]interface{}
	if unmarshalErr := yaml.Unmarshal(data, &configData); unmarshalErr != nil {
		return fmt.Errorf("failed to parse config file: %w", config.SafeReadError(configPath))
	}

	removed, leftover := stripStoredCredentials(configData)
	if leftover > 0 {
		return fmt.Errorf("logout left %d stored credential field(s) in %s; they were not removed", leftover, configPath)
	}

	if removed > 0 {
		updatedData, err := yaml.Marshal(configData)
		if err != nil {
			return fmt.Errorf("failed to marshal config: %w", err)
		}
		if err := writeSecureConfig(configPath, updatedData); err != nil {
			return err
		}
		cmd.Println("✅ Logged out successfully!")
		cmd.Printf("🔒 Credentials removed from: %s\n", configPath)
	} else {
		cmd.Println("No stored credentials were found.")
		cmd.Printf("Nothing was removed from: %s\n", configPath)
	}

	clearProviderAuthCaches(cmd, configPath, configData)
	return nil
}

// getSharedAuthProviders is indirected through a variable so tests can pin
// the direct-removal fallback regardless of global registry state.
var getSharedAuthProviders = tools.GetSharedAuthProviders

// providerAuthCacheFiles are the token cache files written by the auth
// providers next to the configured auth cache directory.
var providerAuthCacheFiles = []string{"tugboat_auth.json", "github_auth.json"}

// clearProviderAuthCaches removes cached bearer tokens written by the auth
// providers, so logging out invalidates sessions stored outside the config
// file. Missing cache files are normal and are skipped silently.
func clearProviderAuthCaches(cmd *cobra.Command, configPath string, configData map[string]interface{}) {
	log := logger.WithComponent("auth-logout")

	if shared := getSharedAuthProviders(); shared != nil {
		failed := false
		for _, provider := range []auth.AuthProvider{shared.Tugboat, shared.GitHub} {
			if provider == nil {
				continue
			}
			if err := provider.ClearAuth(); err != nil {
				failed = true
				cmd.PrintErrf("⚠️  %v\n", err)
				log.Warn("Failed to clear provider auth cache",
					logger.Operation("clear_auth_caches"),
					logger.Field{Key: "provider", Value: provider.Name()},
					logger.Error(err))
			}
		}
		if !failed {
			cmd.Println("🧹 Provider auth caches cleared.")
		}
		return
	}

	dir := authCacheDir(configPath, configData)
	var removed []string
	for _, name := range providerAuthCacheFiles {
		path := filepath.Join(dir, name)
		switch err := os.Remove(path); {
		case err == nil:
			removed = append(removed, name)
		case !os.IsNotExist(err):
			log.Warn("Failed to remove provider auth cache file",
				logger.Operation("clear_auth_caches"),
				logger.Field{Key: "path", Value: path},
				logger.Error(err))
			cmd.PrintErrf("⚠️  Failed to remove auth cache file %s: %v\n", path, err)
		}
	}
	if len(removed) > 0 {
		cmd.Printf("🧹 Cached auth tokens removed: %s\n", strings.Join(removed, ", "))
	} else {
		cmd.Println("No cached auth tokens found.")
	}
}

// authCacheDir resolves the directory holding cached provider token files.
// It mirrors the defaults applied during config validation: auth.cache_dir
// falls back to <storage.cache_dir>/auth and storage.cache_dir to ./.cache,
// with relative paths resolved against the config file location.
func authCacheDir(configPath string, configData map[string]interface{}) string {
	dir := ""
	base := ""
	if configData != nil {
		if authSection, ok := configData["auth"].(map[string]interface{}); ok {
			dir, _ = authSection["cache_dir"].(string)
		}
		if storage, ok := configData["storage"].(map[string]interface{}); ok {
			base, _ = storage["cache_dir"].(string)
		}
	}
	if dir = strings.TrimSpace(dir); dir == "" {
		if base = strings.TrimSpace(base); base == "" {
			base = "./.cache"
		}
		dir = filepath.Join(base, "auth")
	}
	if filepath.IsAbs(dir) {
		return dir
	}
	if _, err := os.Stat(configPath); err == nil {
		return filepath.Join(filepath.Dir(configPath), dir)
	}
	return dir
}

// credentialFields are removed by logout. auth_expires is cleared with the
// session material the previous logout already deleted.
var credentialFields = []string{
	"cookie_header", "bearer_token", "auth_expires", "api_key", "password", "token",
}

// stripStoredCredentials deletes credential fields from the top-level tugboat
// block and from every providers.providers settings map. leftover is the
// number of those fields still present after the attempt.
func stripStoredCredentials(configData map[string]interface{}) (removed, leftover int) {
	if configData == nil {
		return 0, 0
	}
	if tugboat, ok := configData["tugboat"].(map[string]interface{}); ok {
		removed += deleteCredentialFields(tugboat)
	}
	if authTugboat := authTugboatSection(configData); authTugboat != nil {
		removed += deleteCredentialFields(authTugboat)
	}
	if providers, ok := configData["providers"].(map[string]interface{}); ok {
		if list, ok := providers["providers"].([]interface{}); ok {
			for _, item := range list {
				entry, ok := item.(map[string]interface{})
				if !ok {
					continue
				}
				settings, ok := entry["settings"].(map[string]interface{})
				if !ok {
					if _, exists := entry["settings"]; exists {
						leftover++
					}
					continue
				}
				removed += deleteCredentialFields(settings)
			}
		}
	}
	leftover += countCredentialFields(configData)
	return removed, leftover
}

// authTugboatSection returns the auth.tugboat mapping, or nil.
func authTugboatSection(configData map[string]interface{}) map[string]interface{} {
	authSection, _ := configData["auth"].(map[string]interface{})
	section, _ := authSection["tugboat"].(map[string]interface{})
	return section
}

func deleteCredentialFields(section map[string]interface{}) int {
	n := 0
	for _, key := range credentialFields {
		if _, ok := section[key]; ok {
			delete(section, key)
			n++
		}
	}
	return n
}

func countCredentialFields(configData map[string]interface{}) int {
	n := 0
	if authTugboat := authTugboatSection(configData); authTugboat != nil {
		for _, key := range credentialFields {
			if _, ok := authTugboat[key]; ok {
				n++
			}
		}
	}
	if tugboat, ok := configData["tugboat"].(map[string]interface{}); ok {
		for _, key := range credentialFields {
			if _, ok := tugboat[key]; ok {
				n++
			}
		}
	}
	providers, _ := configData["providers"].(map[string]interface{})
	list, _ := providers["providers"].([]interface{})
	for _, item := range list {
		entry, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		settings, ok := entry["settings"].(map[string]interface{})
		if !ok {
			continue
		}
		for _, key := range credentialFields {
			if _, ok := settings[key]; ok {
				n++
			}
		}
	}
	return n
}

func writeSecureConfig(path string, data []byte) error {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("failed to locate config file: %w", err)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("failed to create config directory: %w", err)
	}
	if err := config.WritePrivateFile(path, data); err != nil {
		return fmt.Errorf("failed to write config file: %w", err)
	}
	return nil
}

func runAuthStatus(cmd *cobra.Command, args []string) error {
	logger.Trace("starting auth status check")

	ctx := context.Background()

	// Try shared auth providers first (available after tool registry init)
	if shared := tools.GetSharedAuthProviders(); shared != nil {
		return runAuthStatusFromProviders(cmd, ctx, shared)
	}

	// Fallback: direct config check for Tugboat (pre-init or standalone use)
	return runAuthStatusLegacy(cmd, ctx)
}

// runAuthStatusFromProviders reports auth status for all shared providers.
func runAuthStatusFromProviders(cmd *cobra.Command, ctx context.Context, shared *tools.SharedAuthProviders) error {
	cmd.Println("Authentication Status")
	cmd.Println(strings.Repeat("-", 40))

	providers := []auth.AuthProvider{shared.Tugboat, shared.GitHub}
	anyAuthenticated := false

	for _, p := range providers {
		status := p.GetStatus(ctx)
		printProviderStatus(cmd, status)
		if status.Authenticated {
			anyAuthenticated = true
		}
	}

	if !anyAuthenticated {
		cmd.Println("\nRun 'grctool auth login' to authenticate with Tugboat Logic")
	}

	return nil
}

// authStateLabel is the word auth status prints for a provider.
// It is a word, not a bracket mark: "[x]" reads as a checked box.
func authStateLabel(status *auth.AuthStatus) string {
	if status == nil {
		return "not authenticated"
	}
	if status.Authenticated {
		return "authenticated"
	}
	if status.ExpiresAt != nil && !status.ExpiresAt.After(time.Now()) {
		return "expired"
	}
	if strings.Contains(strings.ToLower(status.Error), "expir") {
		return "expired"
	}
	// A token that was never checked is not expired. Expired means a
	// validation or an expiry time said so.
	if status.TokenPresent && !status.TokenValid && status.LastValidated != nil {
		return "expired"
	}
	if status.TokenPresent && !status.TokenValid {
		return "not validated"
	}
	return "not authenticated"
}

// printProviderStatus formats a single provider's auth status.
func printProviderStatus(cmd *cobra.Command, status *auth.AuthStatus) {
	cmd.Printf("\n%s  %s\n", authStateLabel(status), status.Provider)

	if status.TokenPresent {
		cmd.Printf("  Token: present")
		if status.TokenValid {
			cmd.Printf(" (valid)")
		}
		cmd.Println()
	} else {
		cmd.Println("  Token: not configured")
	}

	if status.Source != "" {
		cmd.Printf("  Source: %s\n", status.Source)
	}

	if status.Error != "" {
		cmd.Printf("  Error: %s\n", status.Error)
	}

	if status.ExpiresAt != nil {
		cmd.Printf("  Expires: %s\n", status.ExpiresAt.Format(time.RFC3339))
	}
}

// runAuthStatusLegacy is the original Tugboat-only status check,
// used when shared auth providers are not initialized.
func runAuthStatusLegacy(cmd *cobra.Command, ctx context.Context) error {
	cfg, err := loadConfigForAuth()
	if err != nil {
		logger.Debug("failed to load config", logger.Error(err))
		return fmt.Errorf("failed to load configuration: %w", err)
	}

	if cfg.Tugboat.CookieHeader == "" {
		cmd.Println("Not authenticated")
		cmd.Println("Run 'grctool auth login' to authenticate")
		return nil
	}

	cmd.PrintErrln("Checking authentication status...")

	creds := &auth.AuthCredentials{
		CookieHeader: cfg.Tugboat.CookieHeader,
		BearerToken:  cfg.Tugboat.BearerToken,
	}

	if err := auth.ValidateCredentials(ctx, cfg.Tugboat.BaseURL, creds); err != nil {
		cmd.Println("Authentication invalid or expired")
		cmd.Printf("Error: %v\n", err)
		cmd.Println("\nRun 'grctool auth login' to re-authenticate")
		return nil
	}

	cmd.Println("Authenticated successfully!")
	cmd.Printf("Connected to: %s\n", cfg.Tugboat.BaseURL)

	if cfg.Tugboat.BearerToken != "" {
		cmd.Println("Bearer token: Present")
	}

	return nil
}

// loadConfigForAuth loads minimal config needed for authentication
func loadConfigForAuth() (*config.Config, error) {
	// Try to load existing config
	cfg := &config.Config{}

	// Set defaults. A non-empty TUGBOAT_BASE_URL or TUGBOAT_ORG_ID overrides them.
	viper.SetDefault("tugboat.base_url", "https://app.tugboatlogic.com")
	config.BindDocumentedEnv()

	// Read config file if it exists
	configPath := getConfigPath()
	if _, err := os.Stat(configPath); err == nil {
		viper.SetConfigFile(configPath)
		if err := viper.ReadInConfig(); err != nil {
			return nil, fmt.Errorf("failed to read config file: %w", err)
		}
	}

	// Unmarshal into config struct
	if err := viper.Unmarshal(cfg); err != nil {
		return nil, fmt.Errorf("failed to unmarshal config: %w", err)
	}

	// Ensure we have a base URL
	if cfg.Tugboat.BaseURL == "" {
		cfg.Tugboat.BaseURL = "https://app.tugboatlogic.com"
	}

	return cfg, nil
}

// saveCredentials saves authentication credentials to the config file
func saveCredentials(cfg *config.Config, creds *auth.AuthCredentials) error {
	configPath := getConfigPath()
	if saveToFile != "" {
		configPath = saveToFile
	}

	// Update config with new credentials
	cfg.Tugboat.AuthMode = "browser"
	cfg.Tugboat.CookieHeader = creds.CookieHeader
	cfg.Tugboat.BearerToken = creds.BearerToken

	// Load existing config file to preserve other settings
	var configData map[string]interface{}

	if data, err := os.ReadFile(configPath); err == nil { // #nosec G304 -- This is the user's requested configuration or credentials output file.
		if unmarshalErr := yaml.Unmarshal(data, &configData); unmarshalErr != nil {
			return fmt.Errorf("failed to parse existing config: %w", config.SafeReadError(configPath))
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("failed to read config file: %w", err)
	}
	if configData == nil {
		configData = make(map[string]interface{})
	}

	// Update tugboat section
	if _, ok := configData["tugboat"]; !ok {
		configData["tugboat"] = make(map[string]interface{})
	}

	tugboat, ok := configData["tugboat"].(map[string]interface{})
	if !ok {
		return config.ValueError("tugboat", "a mapping")
	}
	tugboat["auth_mode"] = "browser"
	tugboat["cookie_header"] = creds.CookieHeader
	if creds.BearerToken != "" {
		tugboat["bearer_token"] = creds.BearerToken
	} else {
		// The client prefers bearer_token, so an older one would override this login.
		delete(tugboat, "bearer_token")
	}
	tugboat["auth_expires"] = creds.ExpiresAt.Format(time.RFC3339)

	// config adopts auth.tugboat.bearer_token when the top-level one is empty,
	// so an older one there would override this login too.
	if authSection, ok := configData["auth"].(map[string]interface{}); ok {
		if authTugboat, ok := authSection["tugboat"].(map[string]interface{}); ok {
			delete(authTugboat, "bearer_token")
		}
	}

	// Save org_id if extracted from API
	if creds.OrgID != "" {
		tugboat["org_id"] = creds.OrgID
	}

	// Keep a base URL that came only from the environment out of the file.
	if _, ok := tugboat["base_url"]; !ok && !valueFromEnv("TUGBOAT_BASE_URL", cfg.Tugboat.BaseURL) {
		tugboat["base_url"] = cfg.Tugboat.BaseURL
	}

	data, err := yaml.Marshal(configData)
	if err != nil {
		return fmt.Errorf("failed to marshal config: %w", err)
	}
	if err := writeSecureConfig(configPath, data); err != nil {
		return err
	}
	return nil
}

// authBaseURLConfigured reports a base URL from the file or from
// TUGBOAT_BASE_URL. The default injected by loadConfigForAuth does not count.
func authBaseURLConfigured() bool {
	if v, ok := os.LookupEnv("TUGBOAT_BASE_URL"); ok && v != "" {
		return true
	}
	return viper.InConfig("tugboat.base_url")
}

// valueFromEnv reports that value is the non-empty environment variable.
func valueFromEnv(name, value string) bool {
	envValue, ok := os.LookupEnv(name)
	return ok && envValue != "" && envValue == value
}

// getConfigPath returns the path to the config file
func getConfigPath() string {
	if cfgFile != "" {
		return cfgFile
	}
	return ".grctool.yaml"
}
