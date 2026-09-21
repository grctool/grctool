// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/scheduler"
	syncpkg "github.com/grctool/grctool/internal/sync"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// writeScheduleSyncConfig writes a config with a provider-sync schedule and a
// configured AccountableHQ provider.
func writeScheduleSyncConfig(t *testing.T, conflictPolicy string) *config.Config {
	t.Helper()

	tempDir := t.TempDir()
	dataDir := filepath.Join(tempDir, "data")

	policyLine := ""
	if conflictPolicy != "" {
		policyLine = "        conflict_policy: \"" + conflictPolicy + "\"\n"
	}

	configContent := `
tugboat:
  base_url: "https://api-test.example.com"
  org_id: "test"
  timeout: "30s"
  rate_limit: 10
  cookie_header: "test-cookie"

storage:
  data_dir: "` + dataDir + `"

providers:
  providers:
    - name: "accountablehq"
      type: "accountablehq"
      enabled: true
      settings:
        base_url: "https://api.accountablehq.example.com"
        api_key: "test-key"
` + policyLine + `
schedules:
  schedules:
    - name: "ahq-sync"
      cron: "0 */6 * * *"
      enabled: true
      scope: "policies"
      provider: "accountablehq"
`
	configFile := filepath.Join(tempDir, ".grctool.yaml")
	require.NoError(t, os.WriteFile(configFile, []byte(configContent), 0o644))

	viper.Reset()
	viper.SetConfigFile(configFile)
	require.NoError(t, viper.ReadInConfig())
	t.Cleanup(viper.Reset)

	cfg, err := config.Load()
	require.NoError(t, err)
	return cfg
}

func TestConflictPolicyForProvider_DefaultsToManual(t *testing.T) {
	cfg := writeScheduleSyncConfig(t, "")

	policy, err := conflictPolicyForProvider(cfg, "accountablehq")
	require.NoError(t, err)
	assert.Equal(t, syncpkg.ConflictPolicyManual, policy,
		"an unattended sync must not silently overwrite either side by default")
}

func TestConflictPolicyForProvider_FromSettings(t *testing.T) {
	cfg := writeScheduleSyncConfig(t, "newest_wins")

	policy, err := conflictPolicyForProvider(cfg, "accountablehq")
	require.NoError(t, err)
	assert.Equal(t, syncpkg.ConflictPolicyNewestWins, policy)
}

func TestConflictPolicyForProvider_Invalid(t *testing.T) {
	cfg := writeScheduleSyncConfig(t, "coin_flip")

	_, err := conflictPolicyForProvider(cfg, "accountablehq")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "conflict_policy")
}

func TestConflictPolicyForProvider_PerProviderOnAll(t *testing.T) {
	tempDir := t.TempDir()
	dataDir := filepath.Join(tempDir, "data")
	configContent := `
tugboat:
  base_url: "https://api-test.example.com"
  org_id: "test"
  timeout: "30s"
  rate_limit: 10
storage:
  data_dir: "` + dataDir + `"
providers:
  providers:
    - name: "accountablehq"
      type: "accountablehq"
      enabled: true
      settings:
        conflict_policy: "local_wins"
    - name: "gdrive"
      type: "gdrive"
      enabled: true
      settings:
        conflict_policy: "newest_wins"
`
	configFile := filepath.Join(tempDir, ".grctool.yaml")
	require.NoError(t, os.WriteFile(configFile, []byte(configContent), 0o644))
	viper.Reset()
	viper.SetConfigFile(configFile)
	require.NoError(t, viper.ReadInConfig())
	t.Cleanup(viper.Reset)
	cfg, err := config.Load()
	require.NoError(t, err)

	ahq, err := conflictPolicyForProvider(cfg, "accountablehq")
	require.NoError(t, err)
	drive, err := conflictPolicyForProvider(cfg, "gdrive")
	require.NoError(t, err)
	all, err := conflictPolicyForProvider(cfg, "")
	require.NoError(t, err)

	assert.Equal(t, syncpkg.ConflictPolicyLocalWins, ahq)
	assert.Equal(t, syncpkg.ConflictPolicyNewestWins, drive)
	assert.Equal(t, syncpkg.ConflictPolicyManual, all,
		"an empty name is not a provider; scheduled all must resolve each name, not this fallback")
}

func TestConflictPolicyForProvider_UnknownProvider(t *testing.T) {
	cfg := writeScheduleSyncConfig(t, "")

	policy, err := conflictPolicyForProvider(cfg, "not-configured")
	require.NoError(t, err)
	assert.Equal(t, syncpkg.ConflictPolicyManual, policy)

	policy, err = conflictPolicyForProvider(nil, "")
	require.NoError(t, err)
	assert.Equal(t, syncpkg.ConflictPolicyManual, policy)
}

func TestScheduleConfig_ProviderReachesSyncScheduler(t *testing.T) {
	writeScheduleSyncConfig(t, "")

	s, err := loadScheduler()
	require.NoError(t, err)

	syncSchedules := s.ProviderSyncSchedules()
	require.Len(t, syncSchedules, 1, "the configured provider schedule should drive provider sync")
	assert.Equal(t, "ahq-sync", syncSchedules[0].Name)
	assert.Equal(t, "accountablehq", syncSchedules[0].SyncProviderName())

	// Never run: due immediately, and the sync window is unbounded.
	due, err := s.GetDueSchedules(time.Now())
	require.NoError(t, err)
	require.Len(t, due, 1)
	assert.True(t, due[0].IsProviderSync())

	since, err := s.SyncSince(due[0])
	require.NoError(t, err)
	assert.True(t, since.IsZero())
}

func TestRunScheduledProviderSync_Success(t *testing.T) {
	writeScheduleSyncConfig(t, "")

	s, err := loadScheduler()
	require.NoError(t, err)
	sched := s.ProviderSyncSchedules()[0]

	run := func(_ context.Context, provider string, _ time.Time) ([]scheduler.ProviderSyncResult, error) {
		assert.Equal(t, "accountablehq", provider)
		return []scheduler.ProviderSyncResult{
			{Provider: "accountablehq", Pulled: 4, Pushed: 2, Conflicts: 1, Resolved: 1, Duration: time.Second},
		}, nil
	}

	var buf bytes.Buffer
	summary := runScheduledProviderSync(context.Background(), &buf, s, sched, run)

	assert.False(t, summary.Failed())
	out := buf.String()
	assert.Contains(t, out, "Provider sync")
	assert.Contains(t, out, "accountablehq: pulled 4, pushed 2")
	assert.Contains(t, out, "Sync totals: pulled 4 | pushed 2")
}

func TestRunScheduledProviderSync_Failure(t *testing.T) {
	writeScheduleSyncConfig(t, "")

	s, err := loadScheduler()
	require.NoError(t, err)
	sched := s.ProviderSyncSchedules()[0]

	run := func(_ context.Context, _ string, _ time.Time) ([]scheduler.ProviderSyncResult, error) {
		return nil, errors.New("provider unreachable")
	}

	var buf bytes.Buffer
	summary := runScheduledProviderSync(context.Background(), &buf, s, sched, run)

	assert.True(t, summary.Failed())
	assert.Contains(t, buf.String(), "provider unreachable")
}

func TestRunScheduledProviderSync_RejectsNonSyncSchedule(t *testing.T) {
	writeScheduleSyncConfig(t, "")

	s, err := loadScheduler()
	require.NoError(t, err)

	run := func(_ context.Context, _ string, _ time.Time) ([]scheduler.ProviderSyncResult, error) {
		return nil, nil
	}

	var buf bytes.Buffer
	summary := runScheduledProviderSync(context.Background(), &buf, s,
		scheduler.Schedule{Name: "collection-only"}, run)

	assert.True(t, summary.Failed())
	assert.Contains(t, buf.String(), "Provider sync failed")
}

func TestPrintScheduleDryRun_ProviderSync(t *testing.T) {
	writeScheduleSyncConfig(t, "")

	s, err := loadScheduler()
	require.NoError(t, err)

	var buf bytes.Buffer
	printScheduleDryRun(&buf, s, s.ProviderSyncSchedules()[0])

	out := buf.String()
	assert.Contains(t, out, "Would execute schedule: ahq-sync")
	assert.Contains(t, out, "Would sync accountablehq")
	assert.Contains(t, out, "since the beginning")
}

func TestPrintScheduleDryRun_AllProviders(t *testing.T) {
	writeScheduleSyncConfig(t, "")

	s, err := loadScheduler()
	require.NoError(t, err)

	var buf bytes.Buffer
	printScheduleDryRun(&buf, s, scheduler.Schedule{Name: "all-sync", Provider: "all"})

	assert.Contains(t, buf.String(), "Would sync all sync providers")
}

func TestPrintScheduleDryRun_CollectionOnly(t *testing.T) {
	writeScheduleSyncConfig(t, "")

	s, err := loadScheduler()
	require.NoError(t, err)

	var buf bytes.Buffer
	printScheduleDryRun(&buf, s, scheduler.Schedule{Name: "nightly", Scope: "evidence"})

	out := buf.String()
	assert.Contains(t, out, "Would execute schedule: nightly")
	assert.NotContains(t, out, "Would sync")
}

func TestToProviderSyncResults(t *testing.T) {
	t.Parallel()

	results := toProviderSyncResults([]*syncpkg.OrchestratorResult{
		{Provider: "a", PullCount: 1, PushCount: 2, ConflictCount: 3, ResolvedCount: 2, ManualCount: 1,
			Errors: []string{"x"}, Duration: time.Second},
		nil,
	})

	require.Len(t, results, 1)
	assert.Equal(t, "a", results[0].Provider)
	assert.Equal(t, 1, results[0].Pulled)
	assert.Equal(t, 2, results[0].Pushed)
	assert.Equal(t, 3, results[0].Conflicts)
	assert.Equal(t, 2, results[0].Resolved)
	assert.Equal(t, 1, results[0].Manual)
	assert.Equal(t, []string{"x"}, results[0].Errors)
}

func TestNewProviderSyncFunc_FailsLoudlyWithoutProvider(t *testing.T) {
	writeScheduleSyncConfig(t, "")

	// The provider is declared in config but is not live in the global registry
	// (no credentials, no registry init in tests). The executor must surface
	// that rather than reporting a sync that never happened.
	results, err := newProviderSyncFunc("ahq-sync")(context.Background(), "accountablehq", time.Time{})
	require.Error(t, err)
	assert.Empty(t, results)
}

func TestPrintProviderSyncSummary_Nil(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	printProviderSyncSummary(&buf, nil)
	assert.Empty(t, buf.String())
}
