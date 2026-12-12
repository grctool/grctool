// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestUpdateConfigCollectorURL_ConcurrentEditsPreserveComments(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".grctool.yaml")
	const original = `# workspace settings
storage:
  data_dir: '${WORKSPACE_DIR}' # set by the user
tugboat:
  # Collector URLs from the dashboard.
  collector_urls:
    et-0001: "old" # primary collector
`
	require.NoError(t, os.WriteFile(path, []byte(original), 0600))
	edit := map[string]string{"ET-0001": "new-first", "ET-0002": "new-second"}
	start := make(chan struct{})
	results := make(chan error, len(edit))
	for ref, value := range edit {
		go func() {
			<-start
			results <- updateConfigCollectorURL(path, ref, value)
		}()
	}
	close(start)
	for range edit {
		require.NoError(t, <-results)
	}
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	for _, comment := range []string{"# workspace settings", "# set by the user", "# Collector URLs from the dashboard.", "# primary collector"} {
		require.Contains(t, string(data), comment)
	}
	var stored struct {
		Tugboat struct {
			CollectorURLs map[string]string `yaml:"collector_urls"`
		}
		Storage struct {
			DataDir string `yaml:"data_dir"`
		}
	}
	require.NoError(t, yaml.Unmarshal(data, &stored))
	require.Equal(t, edit, stored.Tugboat.CollectorURLs)
	require.Equal(t, "${WORKSPACE_DIR}", stored.Storage.DataDir)
}

func TestValidateCollectorURL(t *testing.T) {
	tests := []struct {
		name    string
		url     string
		wantErr bool
	}{
		{
			name:    "Valid URL",
			url:     "https://openapi.tugboatlogic.com/api/v0/evidence/collector/805/",
			wantErr: false,
		},
		{
			name:    "Valid URL with different collector ID",
			url:     "https://openapi.tugboatlogic.com/api/v0/evidence/collector/123456/",
			wantErr: false,
		},
		{
			name:    "Missing trailing slash",
			url:     "https://openapi.tugboatlogic.com/api/v0/evidence/collector/805",
			wantErr: true,
		},
		{
			name:    "HTTP not HTTPS",
			url:     "http://openapi.tugboatlogic.com/api/v0/evidence/collector/805/",
			wantErr: true,
		},
		{
			name:    "Wrong domain",
			url:     "https://example.com/api/v0/evidence/collector/805/",
			wantErr: true,
		},
		{
			name:    "Invalid collector ID (non-numeric)",
			url:     "https://openapi.tugboatlogic.com/api/v0/evidence/collector/abc/",
			wantErr: true,
		},
		{
			name:    "Wrong API path",
			url:     "https://openapi.tugboatlogic.com/api/v1/evidence/collector/805/",
			wantErr: true,
		},
		{
			name:    "Missing collector ID",
			url:     "https://openapi.tugboatlogic.com/api/v0/evidence/collector/",
			wantErr: true,
		},
		{
			name:    "Empty URL",
			url:     "",
			wantErr: true,
		},
		{
			name:    "Invalid URL format",
			url:     "not-a-url",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateCollectorURL(tt.url)
			if (err != nil) != tt.wantErr {
				t.Errorf("validateCollectorURL() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestValidateCollectorURL_ErrorMessages(t *testing.T) {
	tests := []struct {
		name           string
		url            string
		wantErrContain string
	}{
		{
			name:           "HTTP shows scheme error",
			url:            "http://openapi.tugboatlogic.com/api/v0/evidence/collector/805/",
			wantErrContain: "must use HTTPS",
		},
		{
			name:           "Wrong domain shows pattern error",
			url:            "https://example.com/api/v0/evidence/collector/805/",
			wantErrContain: "does not match",
		},
		{
			name:           "Missing slash shows pattern error",
			url:            "https://openapi.tugboatlogic.com/api/v0/evidence/collector/805",
			wantErrContain: "does not match",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateCollectorURL(tt.url)
			if err == nil {
				t.Errorf("validateCollectorURL() expected error containing %q, got nil", tt.wantErrContain)
				return
			}
			if !containsString(err.Error(), tt.wantErrContain) {
				t.Errorf("validateCollectorURL() error = %v, want error containing %q", err, tt.wantErrContain)
			}
		})
	}
}

// Helper function to check if string contains substring
func containsString(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(substr) == 0 || stringContains(s, substr))
}

func stringContains(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
