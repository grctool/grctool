//go:build functional

// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package functional

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestJoin_ConfigShowPrintsOnlyHarmlessProviderAndSyncSettings(t *testing.T) {
	dir := t.TempDir()
	config := `storage:
  data_dir: ./data
providers:
  providers:
    - name: drive
      type: gdrive
      enabled: true
      settings:
        api_endpoint: http://127.0.0.1:1/api
        conflict_policy: local_wins
        auditor_folder: true
        auditor_notify: false
        scope_controls_enabled: true
        auditor_emails: auditor@example.test
        auditor_folder_name: Quarterly Audit
        root_folder_id: folder-id-zzz
        scope_controls_sheet_id: sheet-id-zzz
        credentials_file: /secret/credentials-zzz.json
        impersonate_user: admin@example.test
    - name: accountablehq
      type: accountablehq
      enabled: true
      settings:
        base_url: http://127.0.0.1:2
        api_key: ahq-key-zzz
        timeout: 30s
        rate_limit: "7"
sync:
  conflict_policy: remote_wins
  policy_conflict_policies:
    POL-0001: manual
    native-id-zzz: local_wins
  alerts:
    webhook_url: https://hooks.example.test/services/webhook-zzz
    webhook_timeout: 10s
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".grctool.yaml"), []byte(config), 0o600))

	all, code := grc(t, dir, "config", "show")
	require.Equal(t, 0, code, all)
	// The report follows the startup log lines.
	start := strings.Index(all, "\nproviders:\n")
	require.GreaterOrEqual(t, start, 0, all)
	out := all[start:]

	assert.NotContains(t, all, "Unknown config key")
	for _, shown := range []string{
		"api_endpoint: http://127.0.0.1:1/api", "conflict_policy: local_wins", "auditor_folder: true",
		"auditor_notify: false", "scope_controls_enabled: true", "base_url: http://127.0.0.1:2", "timeout: 30s", `rate_limit: "7"`,
		"conflict_policy: remote_wins", "POL-0001: manual", "webhook_timeout: 10s",
	} {
		assert.Contains(t, out, shown)
	}
	for _, hidden := range []string{"zzz", "example.test", "Quarterly"} {
		assert.NotContains(t, out, hidden)
	}
}

func TestJoin_AnUnreadableLinkedFileIsNotReplacedByAnImport(t *testing.T) {
	f, dir := reviewWorkspace(t, nil)
	path := policyFiles(t, dir)[0]
	// Finder's files are not records and not worth a word.
	for _, name := range []string{"._" + filepath.Base(path), ".DS_Store"} {
		require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(path), name), []byte("\x00finder"), 0o600))
	}
	out := mustAHQSync(t, dir)
	assert.NotContains(t, out, "cannot read")

	require.NoError(t, os.WriteFile(path, []byte("{broken"), 0o600))
	f.put("pol-1", map[string]any{"content": "a newer remote text"})
	f.takeWrites()

	out, code := grc(t, dir, "sync", "provider", "accountablehq")

	assert.NotEqual(t, 0, code, out)
	assert.Contains(t, out, "not imported while a local policy file cannot be read")
	assert.Contains(t, out, filepath.Base(path))
	kept, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "{broken", string(kept))
	assert.Empty(t, f.takeWrites())
}
