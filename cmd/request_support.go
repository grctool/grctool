// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/filelock"
	"github.com/grctool/grctool/internal/registry"
	"github.com/grctool/grctool/internal/requests"
	"github.com/grctool/grctool/internal/scheduler"
	"github.com/grctool/grctool/internal/storage"
	"github.com/grctool/grctool/internal/taskref"
	"github.com/spf13/cobra"
)

func loadRequestContext() (*config.Config, *storage.Storage, requests.Catalog, []requests.Task, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, nil, requests.Catalog{}, nil, err
	}
	if cfg.Storage.DataDir == "" {
		return nil, nil, requests.Catalog{}, nil, fmt.Errorf("storage.data_dir is required")
	}
	store, err := storage.NewStorage(cfg.Storage)
	if err != nil {
		return nil, nil, requests.Catalog{}, nil, err
	}
	cat, err := requests.LoadCatalog(cfg.Storage.DataDir)
	if err != nil {
		return nil, nil, requests.Catalog{}, nil, err
	}
	all, err := store.GetAllEvidenceTasks()
	if err != nil {
		return nil, nil, requests.Catalog{}, nil, err
	}
	var tasks []requests.Task
	for _, task := range all {
		ref := task.ReferenceID
		if ref == "" {
			continue
		}
		tasks = append(tasks, requests.Task{Reference: ref, ID: task.ID, ExternalIDs: task.ExternalIDs, Name: task.Name, Interval: task.CollectionInterval})
	}
	return cfg, store, cat, tasks, nil
}

// withDataLock runs fn holding the data-directory lock that the allocator
// uses (<data_dir>/docs/.allocator.lock). It is the only lock a command
// takes, so locks cannot be taken in different orders.
func withDataLock(dataDir string, fn func() error) error {
	return filelock.With(registry.LockPath(dataDir), 30*time.Second, fn)
}

func saveCatalog(dataDir string, cat requests.Catalog) error {
	return requests.SaveCatalog(dataDir, cat)
}

func periodBounds(cfg *config.Config) ([]requests.PeriodBounds, error) {
	parsed, err := scheduler.AuditPeriodsFromConfig(cfg.Lifecycle.AuditPeriods)
	if err != nil {
		return nil, err
	}
	var out []requests.PeriodBounds
	for _, p := range parsed {
		out = append(out, requests.PeriodBounds{Name: p.Name, Start: p.Start, End: p.End})
	}
	return out, nil
}

func resolvePeriod(cmd *cobra.Command, cfg *config.Config) (string, error) {
	flag, _ := cmd.Flags().GetString("period")
	periods, err := periodBounds(cfg)
	if err != nil {
		return "", err
	}
	return requests.ChoosePeriod(periods, time.Now().UTC(), flag)
}

// explicitPeriod is the --period flag. request list, coverage, and suggest
// require it; they do not default to the audit period that contains today.
func explicitPeriod(cmd *cobra.Command) (string, error) {
	if cmd.Flags().Lookup("period") == nil || !cmd.Flags().Changed("period") {
		return "", fmt.Errorf("--period is required")
	}
	flag, _ := cmd.Flags().GetString("period")
	flag = strings.TrimSpace(flag)
	if flag == "" {
		return "", fmt.Errorf("--period is required")
	}
	return flag, nil
}

func toolMappings(cfg *config.Config) map[string][]string {
	out := map[string][]string{}
	for _, mapping := range cfg.Schedules.TaskMappings {
		if mapping.TaskRef == "" {
			continue
		}
		out[mapping.TaskRef] = append(out[mapping.TaskRef], mapping.Tools...)
	}
	return out
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func wantJSON(cmd *cobra.Command) bool {
	format, _ := cmd.Flags().GetString("output")
	return format == "json"
}

func printTable(w io.Writer, header string, rows [][]string) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, header)
	for _, row := range rows {
		fmt.Fprintln(tw, joinTab(row))
	}
	_ = tw.Flush()
}

func joinTab(cols []string) string {
	out := ""
	for i, col := range cols {
		if i > 0 {
			out += "\t"
		}
		out += col
	}
	return out
}

func exitCoded(cmd *cobra.Command, code int, err error) error {
	if err == nil {
		if code == 0 {
			return nil
		}
		err = fmt.Errorf("exited %d", code)
	}
	fmt.Fprintln(cmd.ErrOrStderr(), err.Error())
	raisePendingEvents()
	os.Exit(code)
	return nil
}

func canonicalEvidenceTaskRef(tasks []domain.EvidenceTask, ref string) string {
	if task := findEvidenceTask(tasks, ref); task != nil {
		return task.ReferenceID
	}
	return ""
}

func findEvidenceTask(tasks []domain.EvidenceTask, ref string) *domain.EvidenceTask {
	// The stored reference wins over any alias of another task.
	for i := range tasks {
		if tasks[i].ReferenceID == ref {
			return &tasks[i]
		}
	}
	task, err := taskref.Resolve(tasks, ref)
	if err != nil {
		return nil
	}
	return task
}
