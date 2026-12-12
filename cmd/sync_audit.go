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
	"cmp"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/logger"
	syncpkg "github.com/grctool/grctool/internal/sync"
	"github.com/spf13/cobra"
)

// newSyncAuditLogCmd builds the command that queries the persisted provider
// sync audit trail. It is a constructor rather than a package variable so that
// tests can drive a command with its own flag state.
func newSyncAuditLogCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "audit-log",
		Aliases: []string{"audit"},
		Short:   "Query the provider sync audit trail",
		Long: `Query the audit trail written by provider synchronization.

Every sync run records what was imported, what was exported, how conflicts were
resolved, and what failed. Runs are persisted as append-only YAML under
<data_dir>/.audit/sync/ and are never rewritten, so the trail is usable as SOC2
evidence of change management (FEAT-001 US-004).

Examples:
  # Most recent sync activity
  grctool sync audit-log

  # One run, in full
  grctool sync audit-log --run 20260318-040000

  # Everything pushed to AccountableHQ in the last week
  grctool sync audit-log --provider accountablehq --direction outbound --since 168h

  # Every conflict decision recorded this year
  grctool sync audit-log --conflicts --since 2026-01-01

  # The history of one policy, machine-readable
  grctool sync audit-log --entity-id POL-0001 --json

  # Run-level summaries instead of individual operations
  grctool sync audit-log --runs`,
		RunE: runSyncAuditLog,
	}

	registerSyncAuditLogFlags(cmd)
	return cmd
}

func init() {
	syncCmd.AddCommand(newSyncAuditLogCmd())
}

// registerSyncAuditLogFlags declares the audit trail query filters.
func registerSyncAuditLogFlags(syncAuditLogCmd *cobra.Command) {
	syncAuditLogCmd.Flags().String("run", "", "Show only this run ID (e.g. 20260318-040000)")
	syncAuditLogCmd.Flags().String("provider", "", "Filter by provider name (e.g. accountablehq)")
	syncAuditLogCmd.Flags().String("direction", "", "Filter by direction: inbound, outbound, bidirectional, none")
	syncAuditLogCmd.Flags().String("operation", "", "Filter by operation: pull, push, conflict_resolved, conflict_manual, error")
	syncAuditLogCmd.Flags().String("entity-type", "", "Filter by entity type: policy, control, evidence_task")
	syncAuditLogCmd.Flags().String("entity-id", "", "Filter by entity ID or provider-side external ID")
	syncAuditLogCmd.Flags().String("policy", "", "Filter by policy ID (shorthand for --entity-type policy --entity-id)")
	syncAuditLogCmd.Flags().String("actor", "", "Filter by the actor that ran the sync")
	syncAuditLogCmd.Flags().String("since", "", "Only entries at or after this time (YYYY-MM-DD, RFC3339, or a duration such as 168h)")
	syncAuditLogCmd.Flags().String("until", "", "Only entries at or before this time (YYYY-MM-DD, RFC3339, or a duration such as 24h)")
	syncAuditLogCmd.Flags().Bool("conflicts", false, "Show only conflict operations")
	syncAuditLogCmd.Flags().Bool("errors", false, "Show only failed operations")
	syncAuditLogCmd.Flags().Int("limit", 50, "Maximum entries to show (0 for all)")
	syncAuditLogCmd.Flags().Bool("runs", false, "List sync runs and their summaries instead of individual entries")
	syncAuditLogCmd.Flags().Bool("json", false, "Output in JSON format")
}

// syncAuditDir returns the directory holding sync audit logs, per SD-001:
// <data_dir>/.audit/sync.
func syncAuditDir(cfg *config.Config) string {
	base := "."
	if cfg != nil && cfg.Storage.DataDir != "" {
		base = cfg.Storage.DataDir
	}
	return filepath.Join(base, ".audit", "sync")
}

// syncAuditTrail builds the audit trail reader/writer for the current config.
func syncAuditTrail(cfg *config.Config) *syncpkg.AuditTrail {
	dir := syncAuditDir(cfg)
	return syncpkg.NewDataAuditTrail(filepath.Dir(filepath.Dir(dir)), dir, logger.WithComponent("sync-audit"))
}

// auditFilterFromFlags assembles the query filter from command flags.
func auditFilterFromFlags(cmd *cobra.Command, now time.Time) (syncpkg.AuditFilter, error) {
	var f syncpkg.AuditFilter

	f.RunID, _ = cmd.Flags().GetString("run")
	f.Provider, _ = cmd.Flags().GetString("provider")
	f.Direction, _ = cmd.Flags().GetString("direction")
	f.Operation, _ = cmd.Flags().GetString("operation")
	f.EntityType, _ = cmd.Flags().GetString("entity-type")
	f.EntityID, _ = cmd.Flags().GetString("entity-id")
	f.Actor, _ = cmd.Flags().GetString("actor")
	f.ConflictsOnly, _ = cmd.Flags().GetBool("conflicts")
	f.ErrorsOnly, _ = cmd.Flags().GetBool("errors")

	if policyID, _ := cmd.Flags().GetString("policy"); policyID != "" {
		if f.EntityID != "" && !strings.EqualFold(f.EntityID, policyID) {
			return f, fmt.Errorf("--policy and --entity-id conflict; use one")
		}
		f.EntityID = policyID
		if f.EntityType == "" {
			f.EntityType = "policy"
		}
	}

	sinceRaw, _ := cmd.Flags().GetString("since")
	since, err := syncpkg.ParseAuditTime(sinceRaw, now)
	if err != nil {
		return f, fmt.Errorf("--since: %w", err)
	}
	f.Since = since

	untilRaw, _ := cmd.Flags().GetString("until")
	until, err := syncpkg.ParseAuditTime(untilRaw, now)
	if err != nil {
		return f, fmt.Errorf("--until: %w", err)
	}
	f.Until = until

	if !f.Since.IsZero() && !f.Until.IsZero() && f.Until.Before(f.Since) {
		return f, fmt.Errorf("--until (%s) is before --since (%s)",
			f.Until.Format(time.RFC3339), f.Since.Format(time.RFC3339))
	}

	return f, nil
}

func runSyncAuditLog(cmd *cobra.Command, args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	filter, err := auditFilterFromFlags(cmd, time.Now())
	if err != nil {
		return err
	}

	jsonOutput, _ := cmd.Flags().GetBool("json")
	runsOnly, _ := cmd.Flags().GetBool("runs")
	limit, _ := cmd.Flags().GetInt("limit")

	trail := syncAuditTrail(cfg)
	out := cmd.OutOrStdout()

	if runsOnly {
		return printAuditRuns(out, trail, filter, jsonOutput, syncAuditDir(cfg))
	}

	records, err := trail.Query(filter, limit)
	if err != nil {
		return fmt.Errorf("querying sync audit trail: %w", err)
	}

	if jsonOutput {
		data, err := json.MarshalIndent(records, "", "  ")
		if err != nil {
			return fmt.Errorf("failed to marshal audit entries: %w", err)
		}
		fmt.Fprintln(out, string(data))
		return nil
	}

	if len(records) == 0 {
		fmt.Fprintf(out, "No sync audit entries match the filter (%s).\n", syncAuditDir(cfg))
		return nil
	}

	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "TIMESTAMP\tRUN\tPROVIDER\tOPERATION\tDIRECTION\tTYPE\tENTITY\tDETAIL")
	for _, r := range records {
		entity := r.EntityID
		if r.ExternalID != "" && r.ExternalID != r.EntityID {
			entity = fmt.Sprintf("%s (%s)", r.EntityID, r.ExternalID)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			r.Timestamp.Format(time.RFC3339),
			r.RunID,
			orDash(r.Provider),
			orDash(r.Operation),
			orDash(r.Direction),
			orDash(r.EntityType),
			orDash(entity),
			orDash(auditDetail(r)),
		)
	}
	if err := w.Flush(); err != nil {
		return err
	}

	s := syncpkg.SummarizeRecords(records)
	fmt.Fprintf(out, "\n%d entries | pulls: %d | pushes: %d | conflicts resolved: %d | manual: %d | errors: %d\n",
		s.TotalOperations, s.Pulls, s.Pushes, s.ConflictsResolved, s.ConflictsManual, s.Errors)
	if limit > 0 && len(records) == limit {
		fmt.Fprintf(out, "(showing the newest %d; raise --limit or pass --limit 0 for all)\n", limit)
	}
	return nil
}

// printAuditRuns renders run-level summaries.
func printAuditRuns(out interface{ Write([]byte) (int, error) }, trail *syncpkg.AuditTrail, filter syncpkg.AuditFilter, jsonOutput bool, dir string) error {
	runs, err := trail.Runs(filter)
	if err != nil {
		return fmt.Errorf("listing sync runs: %w", err)
	}

	if jsonOutput {
		data, err := json.MarshalIndent(runs, "", "  ")
		if err != nil {
			return fmt.Errorf("failed to marshal audit runs: %w", err)
		}
		fmt.Fprintln(out, string(data))
		return nil
	}

	if len(runs) == 0 {
		fmt.Fprintf(out, "No sync runs recorded (%s).\n", dir)
		return nil
	}

	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "RUN\tSTARTED\tACTOR\tPROVIDERS\tOPS\tPULLS\tPUSHES\tRESOLVED\tMANUAL\tERRORS")
	for _, r := range runs {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d\t%d\t%d\t%d\t%d\t%d\n",
			r.RunID,
			r.StartTime.Format(time.RFC3339),
			orDash(r.Actor),
			orDash(strings.Join(r.Providers, ",")),
			r.Summary.TotalOperations,
			r.Summary.Pulls,
			r.Summary.Pushes,
			r.Summary.ConflictsResolved,
			r.Summary.ConflictsManual,
			r.Summary.Errors,
		)
	}
	return w.Flush()
}

// auditDetail picks the most informative field to show for an entry.
func auditDetail(r syncpkg.AuditRecord) string {
	if len(r.Changes) > 0 {
		names := make([]string, len(r.Changes))
		for i, c := range r.Changes {
			names[i] = c.Field
		}
		detail := "fields: " + strings.Join(names, ",")
		if extra := cmp.Or(r.Details, r.Resolution); extra != "" {
			detail += "; " + extra
		}
		return detail
	}
	if r.Details != "" {
		return r.Details
	}
	if r.Resolution != "" {
		return r.Resolution
	}
	if r.BeforeHash != "" || r.AfterHash != "" {
		return fmt.Sprintf("%s -> %s", shortHash(r.BeforeHash), shortHash(r.AfterHash))
	}
	return ""
}

// shortHash truncates a content hash for display.
func shortHash(h string) string {
	if h == "" {
		return "-"
	}
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

// orDash renders an empty string as a dash.
func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
