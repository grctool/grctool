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
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/lifecycle"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// useScheduleConfig writes a config whose storage.data_dir is a temp directory
// and points viper at it. The returned path is that data directory.
func useScheduleConfig(t *testing.T, body string) string {
	t.Helper()
	tempDir := t.TempDir()
	dataDir := filepath.Join(tempDir, "data")
	content := strings.ReplaceAll(body, "__DATA__", dataDir)
	configFile := filepath.Join(tempDir, ".grctool.yaml")
	require.NoError(t, os.WriteFile(configFile, []byte(content), 0o644))

	viper.Reset()
	viper.SetConfigFile(configFile)
	require.NoError(t, viper.ReadInConfig())
	t.Cleanup(viper.Reset)
	return dataDir
}

func setScheduleRunFlags(t *testing.T, dryRun, force bool, output string) {
	t.Helper()
	require.NoError(t, scheduleRunCmd.Flags().Set("dry-run", strconv.FormatBool(dryRun)))
	require.NoError(t, scheduleRunCmd.Flags().Set("force", strconv.FormatBool(force)))
	require.NoError(t, scheduleRunCmd.Flags().Set("output", output))
	require.NoError(t, scheduleRunCmd.Flags().Set("event", ""))
	require.NoError(t, scheduleRunCmd.Flags().Set("control", ""))
	t.Cleanup(func() {
		_ = scheduleRunCmd.Flags().Set("dry-run", "false")
		_ = scheduleRunCmd.Flags().Set("force", "false")
		_ = scheduleRunCmd.Flags().Set("output", "")
		_ = scheduleRunCmd.Flags().Set("event", "")
		_ = scheduleRunCmd.Flags().Set("control", "")
	})
}

// periodWindow returns UTC bounds for an open, future, or past audit window.
func periodWindow(kind string) (string, string) {
	now := time.Now().UTC()
	switch kind {
	case "future":
		return now.Add(48 * time.Hour).Format(time.RFC3339), now.Add(96 * time.Hour).Format(time.RFC3339)
	case "past":
		return now.Add(-96 * time.Hour).Format(time.RFC3339), now.Add(-48 * time.Hour).Format(time.RFC3339)
	default:
		return now.Add(-24 * time.Hour).Format(time.RFC3339), now.Add(24 * time.Hour).Format(time.RFC3339)
	}
}

func schedulePeriodConfig(schedulePeriod, periodName, state, window string) string {
	start, end := "", ""
	if window != "" && window != "none" {
		start, end = periodWindow(window)
	}
	auditLine := ""
	if schedulePeriod != "" {
		auditLine = fmt.Sprintf("\n      audit_period: %q", schedulePeriod)
	}
	periodBlock := ""
	if periodName != "" && start != "" {
		if state == "" {
			state = "planning"
		}
		periodBlock = fmt.Sprintf(`
lifecycle:
  audit_periods:
    - name: %q
      start: %q
      end: %q
      state: %q
`, periodName, start, end, state)
	}
	return fmt.Sprintf(`
tugboat:
  base_url: "https://api-test.example.com"
  org_id: "test"
  timeout: "30s"
  rate_limit: 10
storage:
  data_dir: "__DATA__"
schedules:
  schedules:
    - name: "nightly"
      cron: "0 0 * * *"
      enabled: true
      scope: "evidence"
      provider: "local"%s
%s
`, auditLine, periodBlock)
}

func TestScheduleRun_RefusesWhenPeriodNotCollecting(t *testing.T) {
	const executeLine = "Executing schedule: nightly (scope: evidence, provider: local)"
	const dryRunLine = "[dry-run] Would execute schedule: nightly (scope: evidence, provider: local)"

	tests := map[string]struct {
		schedulePeriod string
		periodName     string
		state          string
		window         string
		force          bool
		dryRun         bool
		output         string
		prime          bool
		wantErr        string
		wantContain    []string
		wantAbsent     []string
		wantResult     string
		wantReason     string
	}{
		"no audit period runs": {
			wantContain: []string{executeLine, "Tasks: 0"},
			wantAbsent:  []string{"Skipping", `"result"`},
			wantResult:  "executed",
		},
		"fieldwork inside window runs": {
			schedulePeriod: "SOC2-2026",
			periodName:     "SOC2-2026",
			state:          "fieldwork",
			window:         "open",
			wantContain:    []string{executeLine},
			wantAbsent:     []string{"Skipping"},
			wantResult:     "executed",
		},
		"evidence collection inside window runs": {
			schedulePeriod: "SOC2-2026",
			periodName:     "SOC2-2026",
			state:          "evidence_collection",
			window:         "open",
			wantContain:    []string{executeLine},
			wantAbsent:     []string{"Skipping"},
		},
		"planning is not collecting": {
			schedulePeriod: "SOC2-2026",
			periodName:     "SOC2-2026",
			state:          "planning",
			window:         "open",
			wantContain:    []string{"Skipping schedule nightly", "planning", "not collecting", "--force"},
			wantAbsent:     []string{executeLine, "Tasks:"},
			wantResult:     "skipped",
			wantReason:     "planning",
		},
		"review is not collecting": {
			schedulePeriod: "SOC2-2026",
			periodName:     "SOC2-2026",
			state:          "review",
			window:         "open",
			wantContain:    []string{"Skipping schedule nightly", "review", "not collecting"},
			wantAbsent:     []string{executeLine},
			wantResult:     "skipped",
			wantReason:     "review",
		},
		"fieldwork outside future window is not collecting": {
			schedulePeriod: "SOC2-2026",
			periodName:     "SOC2-2026",
			state:          "fieldwork",
			window:         "future",
			wantContain:    []string{"Skipping schedule nightly", "outside its window", "not collecting"},
			wantAbsent:     []string{executeLine},
			wantResult:     "skipped",
			wantReason:     "outside its window",
		},
		"fieldwork outside past window is not collecting": {
			schedulePeriod: "SOC2-2026",
			periodName:     "SOC2-2026",
			state:          "fieldwork",
			window:         "past",
			wantContain:    []string{"Skipping schedule nightly", "outside its window"},
			wantAbsent:     []string{executeLine},
		},
		"unbound period name is not collecting": {
			schedulePeriod: "missing",
			wantContain:    []string{"Skipping schedule nightly", "not bound", "not collecting"},
			wantAbsent:     []string{executeLine},
			wantResult:     "skipped",
			wantReason:     "not bound",
		},
		"force runs when period is not collecting": {
			schedulePeriod: "SOC2-2026",
			periodName:     "SOC2-2026",
			state:          "planning",
			window:         "open",
			force:          true,
			wantContain:    []string{executeLine},
			wantAbsent:     []string{"Skipping"},
			wantResult:     "executed",
		},
		"dry-run previews a skip": {
			schedulePeriod: "SOC2-2026",
			periodName:     "SOC2-2026",
			state:          "planning",
			window:         "open",
			dryRun:         true,
			wantContain:    []string{"[dry-run] Would skip schedule nightly", "not collecting"},
			wantAbsent:     []string{executeLine, dryRunLine, "Tasks:"},
			wantResult:     "skipped",
			wantReason:     "not collecting",
		},
		"dry-run previews execution when collecting": {
			schedulePeriod: "SOC2-2026",
			periodName:     "SOC2-2026",
			state:          "fieldwork",
			window:         "open",
			dryRun:         true,
			wantContain:    []string{dryRunLine},
			wantAbsent:     []string{executeLine, "Skipping", "Would skip"},
			wantResult:     "dry-run",
		},
		"force dry-run previews execution when not collecting": {
			schedulePeriod: "SOC2-2026",
			periodName:     "SOC2-2026",
			state:          "planning",
			window:         "open",
			force:          true,
			dryRun:         true,
			wantContain:    []string{dryRunLine},
			wantAbsent:     []string{"Would skip", executeLine},
		},
		"collecting but not due is unchanged": {
			schedulePeriod: "SOC2-2026",
			periodName:     "SOC2-2026",
			state:          "fieldwork",
			window:         "open",
			prime:          true,
			wantContain:    []string{`Schedule "nightly" is not currently due. Use --force to run anyway.`},
			wantAbsent:     []string{executeLine, "Skipping schedule"},
			wantResult:     "skipped",
			wantReason:     "not currently due",
		},
		"json lists a skip without human text": {
			schedulePeriod: "SOC2-2026",
			periodName:     "SOC2-2026",
			state:          "planning",
			window:         "open",
			output:         "json",
			wantAbsent:     []string{"Skipping", executeLine},
			wantResult:     "skipped",
			wantReason:     "planning",
		},
		"json lists an execution without human text": {
			schedulePeriod: "SOC2-2026",
			periodName:     "SOC2-2026",
			state:          "evidence_collection",
			window:         "open",
			output:         "json",
			wantAbsent:     []string{executeLine, "Tasks:"},
			wantResult:     "executed",
		},
		"unsupported output": {
			output:  "yaml",
			wantErr: "unsupported --output",
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			body := schedulePeriodConfig(tt.schedulePeriod, tt.periodName, tt.state, tt.window)
			dataDir := useScheduleConfig(t, body)
			setScheduleRunFlags(t, tt.dryRun, tt.force, tt.output)

			if tt.prime {
				s, err := loadScheduler()
				require.NoError(t, err)
				require.NoError(t, s.MarkCompleted("nightly", time.Now()))
			}

			buf := new(bytes.Buffer)
			scheduleRunCmd.SetOut(buf)
			scheduleRunCmd.SetErr(buf)
			scheduleRunCmd.SetContext(context.Background())

			err := runScheduleRun(scheduleRunCmd, []string{"nightly"})
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			output := buf.String()
			for _, part := range tt.wantContain {
				assert.Contains(t, output, part)
			}
			for _, part := range tt.wantAbsent {
				assert.NotContains(t, output, part)
			}

			if tt.output == "json" {
				var got []scheduleRunRecord
				require.NoError(t, json.Unmarshal(buf.Bytes(), &got))
				require.Len(t, got, 1)
				assert.Equal(t, "nightly", got[0].Schedule)
				assert.Equal(t, tt.schedulePeriod, got[0].Period)
				assert.Equal(t, tt.wantResult, got[0].Result)
				if tt.wantReason != "" {
					assert.Contains(t, got[0].Reason, tt.wantReason)
				}
				return
			}

			if tt.wantResult == "skipped" {
				statePath := filepath.Join(dataDir, ".state", "schedule_state.yaml")
				_, statErr := os.Stat(statePath)
				if tt.prime {
					require.NoError(t, statErr)
				} else {
					assert.True(t, os.IsNotExist(statErr), "a refused schedule must not be recorded as run")
				}
			}
		})
	}
}

func TestScheduleRun_AllSkipsClosedPeriodAndRunsUnbound(t *testing.T) {
	start, end := periodWindow("open")
	body := fmt.Sprintf(`
tugboat:
  base_url: "https://api-test.example.com"
  org_id: "test"
  timeout: "30s"
  rate_limit: 10
storage:
  data_dir: "__DATA__"
schedules:
  schedules:
    - name: "plain"
      cron: "0 0 * * *"
      enabled: true
      scope: "evidence"
      provider: "local"
    - name: "planned"
      cron: "0 0 * * *"
      enabled: true
      scope: "evidence"
      provider: "local"
      audit_period: "Q1"
lifecycle:
  audit_periods:
    - name: "Q1"
      start: %q
      end: %q
      state: "planning"
`, start, end)
	useScheduleConfig(t, body)
	setScheduleRunFlags(t, false, false, "json")

	buf := new(bytes.Buffer)
	scheduleRunCmd.SetOut(buf)
	scheduleRunCmd.SetErr(buf)
	scheduleRunCmd.SetContext(context.Background())

	require.NoError(t, runScheduleRun(scheduleRunCmd, nil))

	var got []scheduleRunRecord
	require.NoError(t, json.Unmarshal(buf.Bytes(), &got))
	require.Len(t, got, 2)
	assert.Equal(t, "plain", got[0].Schedule)
	assert.Equal(t, "", got[0].Period)
	assert.Equal(t, "executed", got[0].Result)
	assert.Equal(t, "planned", got[1].Schedule)
	assert.Equal(t, "Q1", got[1].Period)
	assert.Equal(t, "skipped", got[1].Result)
	assert.Contains(t, got[1].Reason, "not collecting")
}

func TestScheduleListAndStatus_ShowCollecting(t *testing.T) {
	start, end := periodWindow("open")
	body := fmt.Sprintf(`
tugboat:
  base_url: "https://api-test.example.com"
  org_id: "test"
  timeout: "30s"
  rate_limit: 10
storage:
  data_dir: "__DATA__"
schedules:
  schedules:
    - name: "plain"
      cron: "0 0 * * *"
      enabled: true
      scope: "evidence"
      provider: "local"
    - name: "open"
      cron: "0 0 * * *"
      enabled: true
      scope: "evidence"
      provider: "local"
      audit_period: "SOC2-2026"
    - name: "planned"
      cron: "0 0 * * *"
      enabled: true
      scope: "evidence"
      provider: "local"
      audit_period: "Q1"
lifecycle:
  audit_periods:
    - name: "SOC2-2026"
      start: %q
      end: %q
      state: "fieldwork"
    - name: "Q1"
      start: %q
      end: %q
      state: "planning"
`, start, end, start, end)
	useScheduleConfig(t, body)

	listBuf := new(bytes.Buffer)
	scheduleListCmd.SetOut(listBuf)
	scheduleListCmd.SetErr(listBuf)
	require.NoError(t, runScheduleList(scheduleListCmd, nil))
	list := listBuf.String()
	assert.Contains(t, list, "PERIOD")
	assert.Contains(t, list, "COLLECTING")
	saw := map[string]string{}
	for _, line := range strings.Split(list, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "plain", "open", "planned":
			saw[fields[0]] = fields[len(fields)-1]
			assert.Contains(t, line, fields[0])
		}
	}
	assert.Equal(t, "unbound", saw["plain"])
	assert.Equal(t, "yes", saw["open"])
	assert.Equal(t, "no", saw["planned"])

	statusBuf := new(bytes.Buffer)
	scheduleStatusCmd.SetOut(statusBuf)
	scheduleStatusCmd.SetErr(statusBuf)
	require.NoError(t, runScheduleStatus(scheduleStatusCmd, nil))
	status := statusBuf.String()
	assert.Contains(t, status, "period: -, collecting: unbound")
	assert.Contains(t, status, "period: SOC2-2026, collecting: yes")
	assert.Contains(t, status, "period: Q1, collecting: no")
}

func TestLoadScheduler_BindsAuditPeriods(t *testing.T) {
	start, end := periodWindow("open")
	body := fmt.Sprintf(`
tugboat:
  base_url: "https://api-test.example.com"
  org_id: "test"
  timeout: "30s"
  rate_limit: 10
storage:
  data_dir: "__DATA__"
lifecycle:
  audit_periods:
    - name: "SOC2-2026"
      start: %q
      end: %q
      state: "planning"
`, start, end)
	dataDir := useScheduleConfig(t, body)

	s, err := loadScheduler()
	require.NoError(t, err)
	require.NotNil(t, s.AuditPeriod("SOC2-2026"))
	assert.Equal(t, lifecycle.AuditPlanning, s.AuditPeriod("SOC2-2026").State)

	store := lifecycle.NewPeriodStore(filepath.Join(dataDir, ".state"))
	_, err = store.Transition("SOC2-2026", lifecycle.AuditFieldwork, time.Now().UTC(), "open fieldwork")
	require.NoError(t, err)

	s, err = loadScheduler()
	require.NoError(t, err)
	require.NotNil(t, s.AuditPeriod("SOC2-2026"))
	assert.Equal(t, lifecycle.AuditFieldwork, s.AuditPeriod("SOC2-2026").State)
}

func TestLoadScheduler_EmptyPeriodList(t *testing.T) {
	useScheduleConfig(t, `
tugboat:
  base_url: "https://api-test.example.com"
  org_id: "test"
  timeout: "30s"
  rate_limit: 10
storage:
  data_dir: "__DATA__"
`)
	s, err := loadScheduler()
	require.NoError(t, err)
	assert.Nil(t, s.AuditPeriod("SOC2-2026"))
}
