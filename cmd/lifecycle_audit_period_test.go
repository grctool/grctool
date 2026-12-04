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
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/lifecycle"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLifecycleAuditPeriodTransition(t *testing.T) {
	const (
		periodName = "SOC2-2026"
		start      = "2026-01-01"
		end        = "2026-12-31"
	)

	tests := map[string]struct {
		initial    string
		name       string
		steps      []string
		seedOnly   bool
		wantErr    string
		wantState  string
		wantFrom   string
		wantStatus bool
	}{
		"planning to fieldwork": {
			initial:    "planning",
			steps:      []string{"fieldwork"},
			wantState:  "fieldwork",
			wantFrom:   "planning",
			wantStatus: true,
		},
		"fieldwork to evidence_collection": {
			initial:   "fieldwork",
			steps:     []string{"evidence_collection"},
			wantState: "evidence_collection",
			wantFrom:  "fieldwork",
		},
		"persists then advances past the configured state": {
			initial:    "planning",
			steps:      []string{"fieldwork", "evidence_collection"},
			wantState:  "evidence_collection",
			wantFrom:   "fieldwork",
			wantStatus: true,
		},
		"reject planning to review": {
			initial:   "planning",
			steps:     []string{"review"},
			wantErr:   "invalid transition",
			wantState: "planning",
		},
		"reject unknown period": {
			initial:   "planning",
			name:      "missing",
			steps:     []string{"fieldwork"},
			wantErr:   "not found",
			wantState: "planning",
		},
		"reject unknown state": {
			initial: "planning",
			steps:   []string{"banana"},
			wantErr: "invalid state",
		},
		"reject terminal close": {
			initial:   "close",
			steps:     []string{"fieldwork"},
			wantErr:   "terminal",
			wantState: "close",
		},
		"stored period absent from config": {
			seedOnly:   true,
			steps:      []string{"fieldwork"},
			wantState:  "fieldwork",
			wantFrom:   "planning",
			wantStatus: true,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			target := tt.name
			if target == "" {
				target = periodName
			}

			var periods string
			if !tt.seedOnly {
				initial := tt.initial
				if initial == "" {
					initial = "planning"
				}
				periods = fmt.Sprintf(`
lifecycle:
  audit_periods:
    - name: %q
      start: %q
      end: %q
      state: %q
`, periodName, start, end, initial)
			}
			dataDir := useScheduleConfig(t, fmt.Sprintf(`
tugboat:
  base_url: "https://api-test.example.com"
  org_id: "test"
  timeout: "30s"
  rate_limit: 10
storage:
  data_dir: "__DATA__"
%s
`, periods))

			if tt.seedOnly {
				store := lifecycle.NewPeriodStore(filepath.Join(dataDir, ".state"))
				seedStart := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
				seedEnd := time.Date(2026, 12, 31, 23, 0, 0, 0, time.UTC)
				require.NoError(t, store.Upsert(lifecycle.NewAuditPeriod(periodName, seedStart, seedEnd), time.Now().UTC()))
			}

			buf := new(bytes.Buffer)
			lifecycleTransitionCmd.SetOut(buf)
			lifecycleTransitionCmd.SetErr(buf)

			var err error
			for i, step := range tt.steps {
				buf.Reset()
				err = runLifecycleTransition(lifecycleTransitionCmd, []string{"audit_period", target, step})
				if i < len(tt.steps)-1 {
					require.NoError(t, err)
				}
			}

			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
			} else {
				require.NoError(t, err)
				assert.Contains(t, buf.String(), "Transitioned audit_period "+target)
				assert.Contains(t, buf.String(), tt.wantFrom+" -> "+tt.wantState)
			}

			store := lifecycle.NewPeriodStore(filepath.Join(dataDir, ".state"))
			if tt.wantState != "" {
				got, getErr := store.Get(periodName)
				require.NoError(t, getErr)
				require.NotNil(t, got)
				assert.Equal(t, lifecycle.State(tt.wantState), got.State)
			}
			if tt.wantErr == "not found" {
				missing, getErr := store.Get("missing")
				require.NoError(t, getErr)
				assert.Nil(t, missing)
			}

			_, polErr := os.Stat(filepath.Join(dataDir, "policies"))
			assert.True(t, os.IsNotExist(polErr), "audit periods must not be written as policies")
			_, ctlErr := os.Stat(filepath.Join(dataDir, "controls"))
			assert.True(t, os.IsNotExist(ctlErr))
			_, taskErr := os.Stat(filepath.Join(dataDir, "evidence_tasks"))
			assert.True(t, os.IsNotExist(taskErr))

			if !tt.wantStatus {
				return
			}
			statusBuf := new(bytes.Buffer)
			lifecycleStatusCmd.SetOut(statusBuf)
			lifecycleStatusCmd.SetErr(statusBuf)
			require.NoError(t, runLifecycleStatus(lifecycleStatusCmd, []string{"audit_period"}))
			status := statusBuf.String()
			assert.Contains(t, status, "audit_period Lifecycle")
			assert.Contains(t, status, periodName)
			assert.Contains(t, status, "state: "+tt.wantState)
			assert.Contains(t, status, "window:")
			assert.Contains(t, status, "2026-01-01")
		})
	}
}
