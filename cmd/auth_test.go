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

//go:build !e2e

package cmd

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/auth"
	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/tools"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestAuthCommand(t *testing.T) {
	tests := []struct {
		name        string
		args        []string
		expectError bool
	}{
		{
			name:        "auth command help",
			args:        []string{"auth", "--help"},
			expectError: false,
		},
		{
			name:        "auth login help",
			args:        []string{"auth", "login", "--help"},
			expectError: false,
		},
		{
			name:        "auth logout help",
			args:        []string{"auth", "logout", "--help"},
			expectError: false,
		},
		{
			name:        "auth status help",
			args:        []string{"auth", "status", "--help"},
			expectError: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := rootCmd
			cmd.SetArgs(tt.args)

			err := cmd.Execute()
			if tt.expectError {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestAuthLogout(t *testing.T) {
	// Create a temporary directory for testing
	tmpDir := t.TempDir()
	configPath := filepath.Join(tmpDir, "test-config.yaml")

	// Create a test config file with auth data
	testConfig := map[string]interface{}{
		"tugboat": map[string]interface{}{
			"base_url":      "https://app.tugboatlogic.com",
			"org_id":        "12345",
			"cookie_header": "session=test123",
			"bearer_token":  "test-bearer",
			"auth_expires":  "2024-01-01T00:00:00Z",
		},
		"storage": map[string]interface{}{
			"data_dir": "./data",
		},
	}

	data, err := yaml.Marshal(testConfig)
	require.NoError(t, err)
	err = os.WriteFile(configPath, data, 0600)
	require.NoError(t, err)

	// Set config file path
	oldCfgFile := cfgFile
	cfgFile = configPath
	defer func() { cfgFile = oldCfgFile }()

	// Create logout command
	cmd := &cobra.Command{
		Use:  "logout",
		RunE: runLogout,
	}

	// Capture output
	output := &bytes.Buffer{}
	cmd.SetOut(output)
	cmd.SetErr(output)

	// Run logout command
	err = cmd.Execute()
	require.NoError(t, err)

	// Read the config file and check auth fields are removed
	updatedData, err := os.ReadFile(configPath)
	require.NoError(t, err)

	var updatedConfig map[string]interface{}
	err = yaml.Unmarshal(updatedData, &updatedConfig)
	require.NoError(t, err)

	tugboat := updatedConfig["tugboat"].(map[string]interface{})
	assert.NotContains(t, tugboat, "cookie_header")
	assert.NotContains(t, tugboat, "bearer_token")
	assert.NotContains(t, tugboat, "auth_expires")
	assert.Equal(t, "https://app.tugboatlogic.com", tugboat["base_url"])
}

func TestAuthStatus(t *testing.T) {
	tests := []struct {
		name           string
		configContent  map[string]interface{}
		expectedOutput string
	}{
		{
			name: "Not authenticated",
			configContent: map[string]interface{}{
				"tugboat": map[string]interface{}{
					"base_url": "https://app.tugboatlogic.com",
				},
			},
			// Output depends on whether shared providers are initialized
			// (provider path shows "Authentication Status", legacy shows "Not authenticated")
			expectedOutput: "tugboat",
		},
		{
			name: "Has credentials",
			configContent: map[string]interface{}{
				"tugboat": map[string]interface{}{
					"base_url":      "https://app.tugboatlogic.com",
					"cookie_header": "session=abc123; token=xyz789",
					"bearer_token":  "test-bearer",
				},
			},
			// Both paths mention tugboat in their output
			expectedOutput: "tugboat",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create temporary config
			tmpDir := t.TempDir()
			configPath := filepath.Join(tmpDir, "test-config.yaml")

			data, err := yaml.Marshal(tt.configContent)
			require.NoError(t, err)
			err = os.WriteFile(configPath, data, 0600)
			require.NoError(t, err)

			// Set config file path
			oldCfgFile := cfgFile
			cfgFile = configPath
			defer func() { cfgFile = oldCfgFile }()

			// Create a fresh command instance to avoid state pollution
			cmd := &cobra.Command{
				Use:   "status",
				Short: "Check authentication status",
				RunE:  runAuthStatus,
			}

			// Capture command output
			var buf bytes.Buffer
			cmd.SetOut(&buf)
			cmd.SetErr(&buf)

			// Execute the status command directly
			err = cmd.Execute()
			require.NoError(t, err)

			output := buf.String()
			assert.Contains(t, output, tt.expectedOutput)
		})
	}
}

func TestAuthStatusWithSharedProviders(t *testing.T) {
	// Create shared auth providers with a GitHub token
	log, err := logger.NewTestLogger()
	require.NoError(t, err)

	cfg := &config.Config{
		Auth: config.AuthConfig{
			GitHub:   config.GitHubAuthConfig{Token: "ghp_test123"},
			CacheDir: t.TempDir(),
		},
		Tugboat: config.TugboatConfig{
			BaseURL:     "https://test.tugboatlogic.com",
			BearerToken: "tb_test456",
		},
	}
	shared := tools.NewSharedAuthProviders(cfg, log)

	// Test the provider-based status function directly
	cmd := &cobra.Command{Use: "status"}
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)

	err = runAuthStatusFromProviders(cmd, cmd.Context(), shared)
	require.NoError(t, err)

	output := buf.String()
	assert.Contains(t, output, "Authentication Status")
	assert.Contains(t, output, "tugboat")
	assert.Contains(t, output, "github")
}

func TestPrintProviderStatus_Authenticated(t *testing.T) {
	cmd := &cobra.Command{Use: "test"}
	var buf bytes.Buffer
	cmd.SetOut(&buf)

	status := &auth.AuthStatus{
		Provider:      "github",
		Authenticated: true,
		TokenPresent:  true,
		TokenValid:    true,
		Source:        "config",
	}

	printProviderStatus(cmd, status)
	output := buf.String()
	assert.Contains(t, output, "authenticated  github")
	assert.NotContains(t, output, "[x]")
	assert.Contains(t, output, "present")
	assert.Contains(t, output, "valid")
	assert.Contains(t, output, "Source: config")
}

func TestPrintProviderStatus_NotAuthenticated(t *testing.T) {
	cmd := &cobra.Command{Use: "test"}
	var buf bytes.Buffer
	cmd.SetOut(&buf)

	status := &auth.AuthStatus{
		Provider:      "tugboat",
		Authenticated: false,
		TokenPresent:  false,
		Error:         "no token configured",
	}

	printProviderStatus(cmd, status)
	output := buf.String()
	assert.Contains(t, output, "not authenticated  tugboat")
	assert.NotContains(t, output, "[x]")
	assert.NotContains(t, output, "[ok]")
	assert.Contains(t, output, "not configured")
	assert.Contains(t, output, "Error: no token configured")
}

func TestPrintProviderStatus_ExpiredIsNotASuccessMark(t *testing.T) {
	cmd := &cobra.Command{Use: "test"}
	var buf bytes.Buffer
	cmd.SetOut(&buf)

	status := &auth.AuthStatus{
		Provider:      "tugboat",
		Authenticated: false,
		TokenPresent:  true,
		TokenValid:    false,
		Error:         "token expired",
	}

	printProviderStatus(cmd, status)
	output := buf.String()
	assert.Contains(t, output, "expired  tugboat")
	assert.NotContains(t, output, "[x]")
	assert.NotContains(t, output, "[ok]")
	assert.NotContains(t, output, "authenticated  tugboat")
}

func TestAuthStateLabel_UnvalidatedTokenIsNotExpired(t *testing.T) {
	status := &auth.AuthStatus{
		Provider:      "tugboat",
		Authenticated: false,
		TokenPresent:  true,
		TokenValid:    false,
		Source:        "api",
	}
	assert.Equal(t, "not validated", authStateLabel(status))

	cmd := &cobra.Command{Use: "test"}
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	printProviderStatus(cmd, status)
	output := buf.String()
	assert.Contains(t, output, "not validated  tugboat")
	assert.NotContains(t, output, "expired")
	assert.NotContains(t, output, "[x]")
	assert.NotContains(t, output, "[ok]")
}

func TestLoadConfigForAuth(t *testing.T) {
	tests := []struct {
		name          string
		setupConfig   bool
		configContent map[string]interface{}
		expectedURL   string
	}{
		{
			name:        "No config file",
			setupConfig: false,
			expectedURL: "https://app.tugboatlogic.com",
		},
		{
			name:        "Config with custom URL",
			setupConfig: true,
			configContent: map[string]interface{}{
				"tugboat": map[string]interface{}{
					"base_url": "https://custom.tugboatlogic.com",
				},
			},
			expectedURL: "https://custom.tugboatlogic.com",
		},
		{
			name:          "Empty config",
			setupConfig:   true,
			configContent: map[string]interface{}{},
			expectedURL:   "https://app.tugboatlogic.com",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create temporary directory
			tmpDir := t.TempDir()
			oldDir, _ := os.Getwd()
			_ = os.Chdir(tmpDir)
			defer func() { _ = os.Chdir(oldDir) }()

			if tt.setupConfig {
				data, err := yaml.Marshal(tt.configContent)
				require.NoError(t, err)
				err = os.WriteFile(".grctool.yaml", data, 0600)
				require.NoError(t, err)
			}

			// Load config
			cfg, err := loadConfigForAuth()
			require.NoError(t, err)
			assert.Equal(t, tt.expectedURL, cfg.Tugboat.BaseURL)
		})
	}
}

func TestGetConfigPath(t *testing.T) {
	tests := []struct {
		name         string
		cfgFileValue string
		expected     string
	}{
		{
			name:         "Default path",
			cfgFileValue: "",
			expected:     ".grctool.yaml",
		},
		{
			name:         "Custom path",
			cfgFileValue: "/custom/path/config.yaml",
			expected:     "/custom/path/config.yaml",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			oldCfgFile := cfgFile
			cfgFile = tt.cfgFileValue
			defer func() { cfgFile = oldCfgFile }()

			result := getConfigPath()
			assert.Equal(t, tt.expected, result)
		})
	}
}

// TestFinalizeLogin_ValidationGatesSave verifies that credentials are only
// persisted when validation succeeds, or when the operator explicitly opted
// in with skip-validation. A validation failure must never fall through to
// saving unvalidated credentials by default.
func TestFinalizeLogin_ValidationGatesSave(t *testing.T) {
	tests := map[string]struct {
		validateErr    error
		bearerToken    string
		skipValidation bool
		wantSaved      bool
		wantErrSubstr  string
	}{
		"401 unauthorized aborts before saving": {
			validateErr:   errors.New("credentials are invalid or expired"),
			bearerToken:   "tb_test_bearer",
			wantSaved:     false,
			wantErrSubstr: "credential validation failed",
		},
		"401 without bearer keeps its guidance and aborts": {
			validateErr:   errors.New("credentials are invalid or expired"),
			bearerToken:   "",
			wantSaved:     false,
			wantErrSubstr: "missing bearer token",
		},
		"403 forbidden aborts before saving": {
			validateErr:   errors.New("validation failed with status 403"),
			bearerToken:   "tb_test_bearer",
			wantSaved:     false,
			wantErrSubstr: "credential validation failed",
		},
		"500 server error aborts before saving": {
			validateErr:   errors.New("validation failed with status 500"),
			bearerToken:   "tb_test_bearer",
			wantSaved:     false,
			wantErrSubstr: "credential validation failed",
		},
		"valid credentials are saved": {
			validateErr: nil,
			bearerToken: "tb_test_bearer",
			wantSaved:   true,
		},
		"skip-validation saves despite failure with a warning": {
			validateErr:    errors.New("validation failed with status 503"),
			bearerToken:    "tb_test_bearer",
			skipValidation: true,
			wantSaved:      true,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			saved := false
			comp := loginCompletion{
				validate: func(_ context.Context, _ string, _ *auth.AuthCredentials) error {
					return tt.validateErr
				},
				save: func(_ *config.Config, _ *auth.AuthCredentials) error {
					saved = true
					return nil
				},
				configPath:     func() string { return "/tmp/grctool-test-config.yaml" },
				skipValidation: tt.skipValidation,
			}

			cmd := &cobra.Command{Use: "login"}
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&out)

			cfg := &config.Config{Tugboat: config.TugboatConfig{BaseURL: "https://app.tugboatlogic.com"}}
			creds := &auth.AuthCredentials{
				CookieHeader: "session=test123",
				BearerToken:  tt.bearerToken,
				ExpiresAt:    time.Now().Add(time.Hour),
			}

			err := finalizeLogin(context.Background(), cmd, cfg, creds, comp)

			if tt.wantErrSubstr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErrSubstr)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tt.wantSaved, saved,
				"credentials must only be saved when validation passes or skip-validation is set")

			output := out.String()
			if tt.validateErr != nil && !tt.skipValidation {
				assert.NotContains(t, output, "saved anyway",
					"the default path must not tell the operator credentials were saved anyway")
			}
			if tt.skipValidation && tt.validateErr != nil {
				assert.Contains(t, output, "Warning")
				assert.Contains(t, output, "saved anyway")
			}
		})
	}
}

// TestLoginSkipValidationFlagRegistered verifies the deliberate escape hatch
// exists on auth login and defaults to off.
func TestLoginSkipValidationFlagRegistered(t *testing.T) {
	flag := loginCmd.Flags().Lookup("skip-validation")
	require.NotNil(t, flag, "auth login must offer --skip-validation as the deliberate escape hatch")
	assert.Equal(t, "false", flag.DefValue)
}

// The client prefers bearer_token, so a login without one must drop the old one.
func TestSaveCredentials_DropsStaleBearerToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cfg.yaml")
	require.NoError(t, os.WriteFile(path, []byte("tugboat:\n  bearer_token: not-a-secret\n"), 0o600))
	old := saveToFile
	saveToFile = path
	t.Cleanup(func() { saveToFile = old })

	require.NoError(t, saveCredentials(&config.Config{}, &auth.AuthCredentials{CookieHeader: "session=new"}))

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "bearer_token")
	assert.Contains(t, string(data), "session=new")
}

// config adopts auth.tugboat.bearer_token when the top-level one is empty, so a
// new cookie-only login must clear it, and logout must remove it too.
func TestSaveCredentials_DropsStaleAuthSectionBearerToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cfg.yaml")
	require.NoError(t, os.WriteFile(path, []byte("auth:\n  tugboat:\n    bearer_token: not-a-secret\n    other: keep\n"), 0o600))
	old := saveToFile
	saveToFile = path
	t.Cleanup(func() { saveToFile = old })

	require.NoError(t, saveCredentials(&config.Config{}, &auth.AuthCredentials{CookieHeader: "session=new"}))

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "bearer_token")
	assert.Contains(t, string(data), "other: keep")
	assert.Contains(t, string(data), "session=new")
}

func TestStripStoredCredentials_CoversAuthSectionBearerToken(t *testing.T) {
	configData := map[string]interface{}{
		"auth": map[string]interface{}{"tugboat": map[string]interface{}{"bearer_token": "not-a-secret"}},
	}
	removed, leftover := stripStoredCredentials(configData)
	assert.Equal(t, 1, removed)
	assert.Equal(t, 0, leftover)
	assert.Equal(t, 0, countCredentialFields(configData))

	// A value that cannot be removed is still counted.
	assert.Equal(t, 1, countCredentialFields(map[string]interface{}{
		"auth": map[string]interface{}{"tugboat": map[string]interface{}{"bearer_token": "x"}},
	}))
}
