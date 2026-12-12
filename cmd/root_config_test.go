// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInitConfig_MalformedFileIsAnError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.yaml")
	require.NoError(t, os.WriteFile(path, []byte("tugboat: [\n"), 0o600))

	oldFile := cfgFile
	cfgFile = path
	t.Cleanup(func() {
		cfgFile = oldFile
		configFileErr = nil
		viper.Reset()
	})
	viper.Reset()

	initConfig()
	require.Error(t, configFileErr)
	assert.Contains(t, configFileErr.Error(), "failed to read configuration")
}

func TestInitConfig_MissingExplicitFileIsAnError(t *testing.T) {
	oldFile := cfgFile
	cfgFile = filepath.Join(t.TempDir(), "missing.yaml")
	t.Cleanup(func() {
		cfgFile = oldFile
		configFileErr = nil
		viper.Reset()
	})
	viper.Reset()

	initConfig()
	require.Error(t, configFileErr)
	assert.Contains(t, configFileErr.Error(), "failed to read configuration")
}
