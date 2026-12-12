// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGitHubCacheReplacementKeepsCredentialsPrivate(t *testing.T) {
	provider := NewGitHubAuthProvider("fixture-token", t.TempDir(), &mockLogger{})
	require.NoError(t, os.WriteFile(provider.cacheFile, nil, 0o600))
	require.NoError(t, os.Chmod(provider.cacheFile, 0o660))
	require.NoError(t, provider.saveToCache(&GitHubTokenCache{Token: "fixture-token"}))
	info, err := os.Stat(provider.cacheFile)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}
