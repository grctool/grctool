// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// loadBearerTestConfig reads the given YAML body through viper and applies
// environment substitution without running full validation, mirroring the
// LoadWithoutValidation path used by Load.
func loadBearerTestConfig(t *testing.T, body string) *Config {
	t.Helper()
	viper.Reset()
	t.Cleanup(viper.Reset)
	dir := t.TempDir()
	path := filepath.Join(dir, ".grctool.yaml")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	viper.SetConfigFile(path)
	require.NoError(t, viper.ReadInConfig())

	cfg, err := LoadWithoutValidation()
	require.NoError(t, err)
	return cfg
}

// TestProcessEnvVars_TugboatBearerTokenPlaceholder verifies that
// tugboat.bearer_token expands ${VAR} like cookie_header, and clears rather
// than leaking the literal placeholder when the variable is unset.
func TestProcessEnvVars_TugboatBearerTokenPlaceholder(t *testing.T) {
	const envVar = "GRCTOOL_TEST_TUGBOAT_BEARER"

	tests := map[string]struct {
		yamlBearer string
		envValue   string // "" means leave unset
		want       string
	}{
		"placeholder expands from environment": {
			yamlBearer: "${" + envVar + "}",
			envValue:   "tok-from-env",
			want:       "tok-from-env",
		},
		"unset variable clears instead of leaking literal": {
			yamlBearer: "${" + envVar + "}",
			want:       "",
		},
		"literal value passes through unchanged": {
			yamlBearer: "tok-literal",
			want:       "tok-literal",
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if tt.envValue != "" {
				t.Setenv(envVar, tt.envValue)
			} else {
				os.Unsetenv(envVar)
			}
			cfg := loadBearerTestConfig(t, "tugboat:\n  bearer_token: \""+tt.yamlBearer+"\"\n")
			assert.Equal(t, tt.want, cfg.Tugboat.BearerToken)
		})
	}
}

// TestProcessEnvVars_AuthBearerTokenCopy verifies that a non-empty
// auth.tugboat.bearer_token is copied onto Tugboat.BearerToken when the
// top-level value is empty, so consumers reading Tugboat.BearerToken see it.
func TestProcessEnvVars_AuthBearerTokenCopy(t *testing.T) {
	tests := map[string]struct {
		topLevel  string
		authLevel string
		wantTop   string
		wantAuth  string
	}{
		"auth token copied to top level when top level empty": {
			authLevel: "tok-from-auth",
			wantTop:   "tok-from-auth",
			wantAuth:  "tok-from-auth",
		},
		"top level wins when both set": {
			topLevel:  "tok-top",
			authLevel: "tok-from-auth",
			wantTop:   "tok-top",
			wantAuth:  "tok-from-auth",
		},
		"neither set leaves both empty": {
			wantTop:  "",
			wantAuth: "",
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			body := "tugboat:\n  base_url: https://example.test\n"
			if tt.topLevel != "" {
				body += "  bearer_token: \"" + tt.topLevel + "\"\n"
			}
			if tt.authLevel != "" {
				body += "auth:\n  tugboat:\n    bearer_token: \"" + tt.authLevel + "\"\n"
			}
			cfg := loadBearerTestConfig(t, body)
			assert.Equal(t, tt.wantTop, cfg.Tugboat.BearerToken)
			assert.Equal(t, tt.wantAuth, cfg.Auth.Tugboat.BearerToken)
		})
	}
}
