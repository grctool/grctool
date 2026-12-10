// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/storage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScheduleRun_EventManualAndControl(t *testing.T) {
	body := `
tugboat:
  base_url: "https://api-test.example.com"
  org_id: "test"
  timeout: "30s"
  rate_limit: 10
storage:
  data_dir: "__DATA__"
schedules:
  schedules:
    - name: yearly
      cron: "0 0 1 1 *"
      enabled: true
      trigger: periodic
    - name: manual-yearly
      cron: "0 0 1 1 *"
      enabled: true
      trigger: manual
    - name: after-sync
      enabled: true
      trigger: event
      event: post_sync
  task_mappings:
    - task_ref: ET9
      tools: ["missing-tool"]
      schedule: after-sync
`
	dataDir := useScheduleConfig(t, body)
	lastRun := time.Now().UTC().Format(time.RFC3339)
	state := "schedules:\n  yearly:\n    name: yearly\n    last_run: " + lastRun + "\n    run_count: 1\n  manual-yearly:\n    name: manual-yearly\n    last_run: " + lastRun + "\n    run_count: 1\n"
	require.NoError(t, os.MkdirAll(filepath.Join(dataDir, ".state"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, ".state", "schedule_state.yaml"), []byte(state), 0o644))

	cfg, err := config.Load()
	require.NoError(t, err)
	store, err := storage.NewStorage(cfg.Storage)
	require.NoError(t, err)
	require.NoError(t, store.SaveEvidenceTask(&domain.EvidenceTask{
		ID: "9", ReferenceID: "ET9", Name: "Collect logs", Controls: []string{"C1"},
	}))

	setScheduleRunFlags(t, true, false, "")

	yearly := new(bytes.Buffer)
	scheduleRunCmd.SetOut(yearly)
	scheduleRunCmd.SetErr(yearly)
	scheduleRunCmd.SetContext(context.Background())
	require.NoError(t, runScheduleRun(scheduleRunCmd, []string{"yearly"}))
	assert.Contains(t, yearly.String(), `Schedule "yearly" is not currently due`)

	manual := new(bytes.Buffer)
	scheduleRunCmd.SetOut(manual)
	scheduleRunCmd.SetErr(manual)
	require.NoError(t, runScheduleRun(scheduleRunCmd, []string{"manual-yearly"}))
	assert.Contains(t, manual.String(), "[dry-run] Would execute schedule: manual-yearly")

	require.NoError(t, scheduleRunCmd.Flags().Set("event", "post_sync"))
	eventOut := new(bytes.Buffer)
	scheduleRunCmd.SetOut(eventOut)
	scheduleRunCmd.SetErr(eventOut)
	require.NoError(t, runScheduleRun(scheduleRunCmd, nil))
	assert.Contains(t, eventOut.String(), "[dry-run] Would execute schedule: after-sync")
	require.NoError(t, scheduleRunCmd.Flags().Set("event", "other"))
	other := new(bytes.Buffer)
	scheduleRunCmd.SetOut(other)
	require.NoError(t, runScheduleRun(scheduleRunCmd, nil))
	assert.Contains(t, other.String(), `No enabled schedules listen for event "other"`)
	require.NoError(t, scheduleRunCmd.Flags().Set("event", ""))

	require.NoError(t, scheduleRunCmd.Flags().Set("control", "C1"))
	controlOut := new(bytes.Buffer)
	scheduleRunCmd.SetOut(controlOut)
	require.NoError(t, runScheduleRun(scheduleRunCmd, nil))
	assert.Contains(t, controlOut.String(), "[dry-run] Would test control C1 via tasks: ET9")
	require.NoError(t, scheduleRunCmd.Flags().Set("control", ""))

	require.NoError(t, scheduleRunCmd.Flags().Set("event", "post_sync"))
	err = runScheduleRun(scheduleRunCmd, []string{"yearly"})
	require.EqualError(t, err, "a schedule name cannot be combined with --event or --control")
}

func TestScheduleStatus_ReviewAndCadence(t *testing.T) {
	body := `
tugboat:
  base_url: "https://api-test.example.com"
  org_id: "test"
  timeout: "30s"
  rate_limit: 10
storage:
  data_dir: "__DATA__"
lifecycle:
  policy_review_cadence: "12m"
  policy_review_reminder: "30d"
  control_test_cadence: "quarterly"
`
	useScheduleConfig(t, body)
	cfg, err := config.Load()
	require.NoError(t, err)
	store, err := storage.NewStorage(cfg.Storage)
	require.NoError(t, err)

	approved := time.Now().UTC().AddDate(-1, -1, 0)
	require.NoError(t, store.SavePolicy(&domain.Policy{
		ID: "1", ReferenceID: "P1", Name: "Access", ReviewInterval: "12m", LastApprovedAt: &approved,
	}))
	freshPolicy := time.Now().UTC()
	require.NoError(t, store.SavePolicy(&domain.Policy{
		ID: "2", ReferenceID: "P2", Name: "Fresh Policy", ReviewInterval: "12m", LastApprovedAt: &freshPolicy,
	}))
	tested := time.Now().UTC().AddDate(0, -4, 0)
	require.NoError(t, store.SaveControl(&domain.Control{
		ID: "1", ReferenceID: "C1", Name: "Logging", TestingCadence: "quarterly", TestedDate: &tested,
	}))
	recent := time.Now().UTC().AddDate(0, 0, -1)
	require.NoError(t, store.SaveControl(&domain.Control{
		ID: "2", ReferenceID: "C2", Name: "Fresh Control", TestingCadence: "quarterly", TestedDate: &recent,
	}))

	buf := new(bytes.Buffer)
	scheduleStatusCmd.SetOut(buf)
	scheduleStatusCmd.SetErr(buf)
	require.NoError(t, runScheduleStatus(scheduleStatusCmd, nil))
	status := buf.String()
	assert.Contains(t, status, "=== Policies Due for Review ===")
	assert.Contains(t, status, "P1  Access  status: overdue")
	assert.NotContains(t, status, "Fresh Policy")
	assert.Contains(t, status, "=== Controls Overdue for Testing ===")
	assert.Contains(t, status, "C1  Logging  status: overdue")
	assert.NotContains(t, status, "Fresh Control")
	assert.True(t, strings.Contains(status, "cadence: quarterly"))
}
