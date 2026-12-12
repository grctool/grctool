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

func TestSafeReadError_DoesNotQuoteTheValue(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".grctool.yaml")

	require.NoError(t, os.WriteFile(path, []byte("ZmkrTopScalar\n"), 0o600))
	err := SafeReadError(path)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "ZmkrTopScalar")
	assert.Contains(t, err.Error(), "line 1: expected a mapping")
	assert.NotContains(t, err.Error(), "yaml:")
	assert.NotContains(t, err.Error(), "unmarshal")

	require.NoError(t, os.WriteFile(path, []byte("tugboat: [ZmkrBroken\n"), 0o600))
	err = SafeReadError(path)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "ZmkrBroken")
	assert.NotContains(t, err.Error(), "yaml:")
	assert.Contains(t, err.Error(), "expected valid YAML")
}

func TestValueError_NamesTheKeyNotTheValue(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".grctool.yaml")
	body := []byte("tugboat:\n  base_url: http://127.0.0.1:1\n  auth_mode: ZmkrBadMode\nevidence:\n  generation:\n    default_format: ZmkrFmt\n  terraform:\n    atmos_path: /no/such/ZmkrAtmos\n")
	require.NoError(t, os.WriteFile(path, body, 0o600))
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.SetConfigFile(path)
	require.NoError(t, viper.ReadInConfig())

	_, err := Load()
	require.Error(t, err)
	text := err.Error()
	assert.NotContains(t, text, "ZmkrBadMode")
	assert.NotContains(t, text, "ZmkrFmt")
	assert.NotContains(t, text, "ZmkrAtmos")
	assert.NotContains(t, text, "got:")
	assert.NotContains(t, text, "yaml:")
}
