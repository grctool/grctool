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
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/lifecycle"
	"github.com/grctool/grctool/internal/storage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// buildBinary builds grctool once per test into a temp dir.
func buildBinary(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("builds the binary")
	}
	bin := filepath.Join(t.TempDir(), "grctool")
	out, err := exec.Command("go", "build", "-o", bin, "..").CombinedOutput()
	require.NoError(t, err, string(out))
	return bin
}

// runParallel starts one grctool process per argument list at the same time
// (released together) and fails the test if any exits non-zero.
func runParallel(t *testing.T, bin, dir, home string, argLists [][]string) {
	t.Helper()
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make([]string, len(argLists))
	for i, args := range argLists {
		wg.Add(1)
		go func(i int, args []string) {
			defer wg.Done()
			c := exec.Command(bin, args...)
			c.Dir = dir
			c.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
			<-start
			if out, err := c.CombinedOutput(); err != nil {
				errs[i] = fmt.Sprintf("%v: %v\n%s", args, err, out)
			}
		}(i, args)
	}
	close(start)
	wg.Wait()
	for _, e := range errs {
		assert.Empty(t, e)
	}
}

func writeProcConfig(t *testing.T, extra string) (dir, home, dataDir string) {
	t.Helper()
	root := t.TempDir()
	dir, home, dataDir = filepath.Join(root, "work"), filepath.Join(root, "home"), filepath.Join(root, "data")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.MkdirAll(home, 0o755))
	cfg := `
tugboat:
  base_url: "https://api-test.example.com"
  org_id: "test"
  timeout: "30s"
  rate_limit: 10
storage:
  data_dir: "` + dataDir + `"
` + extra
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".grctool.yaml"), []byte(cfg), 0o644))
	return
}

// Separate processes changing different entities at the same time must all be
// recorded: the load, validate and save cycle is under a cross-process lock.
func TestStateFiles_ParallelProcessesLoseNoUpdates(t *testing.T) {
	bin := buildBinary(t)
	const n = 20

	t.Run("lifecycle transition", func(t *testing.T) {
		dir, home, dataDir := writeProcConfig(t, "")
		store, err := storage.NewStorage(config.StorageConfig{DataDir: dataDir})
		require.NoError(t, err)
		var calls [][]string
		for i := 1; i <= n; i++ {
			ref := fmt.Sprintf("POL-%04d", i)
			require.NoError(t, store.SavePolicy(&domain.Policy{ID: fmt.Sprint(1000 + i), ReferenceID: ref, Name: ref}))
			calls = append(calls, []string{"lifecycle", "transition", "policy", ref, "review"})
		}
		runParallel(t, bin, dir, home, calls)

		data, err := os.ReadFile(filepath.Join(dataDir, ".state", "lifecycle_state.yaml"))
		require.NoError(t, err)
		var f lifecycle.EntityStateFile
		require.NoError(t, yaml.Unmarshal(data, &f))
		assert.Len(t, f.Entities[lifecycle.EntityPolicy], n, "every transition is recorded")
	})

	t.Run("schedule state", func(t *testing.T) {
		var sched strings.Builder
		var calls [][]string
		for i := 1; i <= n; i++ {
			fmt.Fprintf(&sched, "    - {name: s%02d, cron: \"0 0 1 1 *\", enabled: true}\n", i)
			calls = append(calls, []string{"schedule", "run", fmt.Sprintf("s%02d", i), "--force"})
		}
		dir, home, dataDir := writeProcConfig(t, "schedules:\n  schedules:\n"+sched.String())
		runParallel(t, bin, dir, home, calls)

		data, err := os.ReadFile(filepath.Join(dataDir, ".state", "schedule_state.yaml"))
		require.NoError(t, err)
		var st struct {
			Schedules map[string]yaml.Node `yaml:"schedules"`
		}
		require.NoError(t, yaml.Unmarshal(data, &st))
		assert.Len(t, st.Schedules, n, "every schedule run is recorded")
	})

	t.Run("audit period state", func(t *testing.T) {
		var periods strings.Builder
		var calls [][]string
		for i := 1; i <= n; i++ {
			fmt.Fprintf(&periods, "    - {name: p%02d, framework: SOC2, start: \"2026-01-01\", end: \"2026-12-31\", state: planning}\n", i)
			calls = append(calls, []string{"lifecycle", "transition", "audit_period", fmt.Sprintf("p%02d", i), "fieldwork"})
		}
		dir, home, dataDir := writeProcConfig(t, "lifecycle:\n  audit_periods:\n"+periods.String())
		// Create the period state once, then change every period in parallel.
		c := exec.Command(bin, "lifecycle", "status", "audit_period")
		c.Dir, c.Env = dir, []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
		o, err := c.CombinedOutput()
		require.NoError(t, err, string(o))
		runParallel(t, bin, dir, home, calls)

		ps, err := lifecycle.NewPeriodStore(filepath.Join(dataDir, ".state")).List()
		require.NoError(t, err)
		require.Len(t, ps, n)
		for _, p := range ps {
			assert.Equal(t, lifecycle.AuditFieldwork, p.State, p.Name)
		}
	})
}
