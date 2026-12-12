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
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/events"
	"github.com/grctool/grctool/internal/lifecycle"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/scheduler"
	"github.com/grctool/grctool/internal/storage"
	"github.com/grctool/grctool/internal/tools"
	"github.com/spf13/cobra"
)

// scheduleCmd is the parent command for schedule management.
var scheduleCmd = &cobra.Command{
	Use:          "schedule",
	SilenceUsage: true,
	Short:        "Manage evidence collection schedules",
	Long: `Manage cron-based evidence collection schedules.

Schedules define when evidence collection tasks run automatically.
Use subcommands to list, check status, and execute scheduled tasks.`,
}

// scheduleListCmd shows all configured schedules.
var scheduleListCmd = &cobra.Command{
	Use:   "list",
	Short: "List all configured schedules",
	Long:  `Display all configured schedules with their cron expression, trigger, enabled state, scope, provider, audit period, whether that period is collecting, last run, and next due time.`,
	RunE:  runScheduleList,
}

// scheduleStatusCmd shows what's due.
var scheduleStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show schedule status and what's due",
	Long: `Show which schedules are due now, upcoming, and recently completed, including each schedule's audit period and whether that period is collecting.

Evidence tasks are grouped as overdue, due this week, due this month, and upcoming, with each task's schedule, last collected date, and next due date.
Use --output json for the same information as one JSON document.`,
	RunE: runScheduleStatus,
}

// scheduleStatusReport is the JSON document of `schedule status --output json`.
type scheduleStatusReport struct {
	Overdue  []scheduleStatusEntry `json:"overdue"`
	DueNow   []scheduleStatusEntry `json:"due_now"`
	Upcoming []scheduleStatusEntry `json:"upcoming"`
	// OnDemand holds manual and event schedules, which no clock makes due.
	OnDemand          []scheduleStatusEntry       `json:"on_demand"`
	RecentlyCompleted []scheduleStatusEntry       `json:"recently_completed"`
	Tasks             *scheduler.TaskDueGrouping  `json:"tasks,omitempty"`
	PoliciesDue       []scheduler.PolicyReview    `json:"policies_due_for_review"`
	ControlsOverdue   []scheduler.ControlTestFlag `json:"controls_overdue_for_testing"`
}

// scheduleStatusEntry is one schedule in the JSON status document.
type scheduleStatusEntry struct {
	Name       string `json:"name"`
	Period     string `json:"period,omitempty"`
	Collecting string `json:"collecting,omitempty"`
	LastRun    string `json:"last_run,omitempty"`
	NextDue    string `json:"next_due,omitempty"`
	RunCount   int    `json:"run_count,omitempty"`
	LastError  string `json:"last_error,omitempty"`
}

// scheduleRunCmd executes due schedules.
var scheduleRunCmd = &cobra.Command{
	Use:   "run [schedule-name]",
	Short: "Execute due schedules",
	Long: `Execute all due schedules, or a specific named schedule.

By default, only periodic schedules that are currently due will be executed.
Event and manual schedules are not cron-due. Name a manual schedule to run it,
or pass --event to run schedules listening for that event. Commands raise the
events themselves: post_sync after a successful sync, post_generate after new
evidence is written, and post_change after a command changes a policy, control,
evidence task or request. A schedule run raises none.
Pass --control to run every evidence task mapped to that control.
Use --force to run a schedule regardless of whether it is due or its audit period is collecting.
Use --dry-run to list the tasks and tools that would run without making changes.
Use --output json for a list of schedules that ran or were skipped.

A schedule bound to an audit period is skipped when that period is not collecting, unless --force is set.
Schedules with no audit period run as usual.

Use --period NAME to run a full collection cycle for an audit period: every
evidence task in the period's scope that has a task_mappings entry, plus the
tasks of schedules bound to that period. The period must be collecting
(fieldwork or evidence_collection, inside its window) unless --force is set.
Schedules bound to the period are marked completed or failed by their tasks.

Flags override the YAML defaults:
  --schedule NAME  run that schedule (repeatable; same as the positional name)
  --parallel N     collect up to N evidence tasks at once (YAML: schedules.parallel, default 1)

Tool execution is performed via the evidence collection orchestrator. Tools
within a task always run in order. One failing task does not stop the others,
and each task reports its own status ("ok", "failed", "skipped").
Schedules are marked completed/failed after execution.

Exit codes:
  0  every schedule that ran succeeded (skipped schedules are not failures)
  1  partial failure: at least one schedule had a failing task; the others ran
  2  config error: bad flag value, unknown schedule, or unreadable config`,
	Args: configArgs(cobra.MaximumNArgs(1)),
	RunE: runScheduleRun,
}

func init() {
	scheduleStatusCmd.Flags().String("output", "", "output format: json (default: human text)")
	scheduleCmd.SetFlagErrorFunc(configFlagError)
	rootCmd.AddCommand(scheduleCmd)
	scheduleCmd.AddCommand(scheduleListCmd)
	scheduleCmd.AddCommand(scheduleStatusCmd)
	scheduleCmd.AddCommand(scheduleRunCmd)
	// Cobra reads SilenceUsage from the command that ran, not its parent.
	for _, c := range scheduleCmd.Commands() {
		c.SilenceUsage = true
	}

	// Flags for schedule run
	scheduleRunCmd.Flags().Bool("dry-run", false, "show what would execute without running")
	scheduleRunCmd.Flags().Bool("force", false, "run even if not due or the audit period is not collecting")
	scheduleRunCmd.Flags().String("output", "", "output format: json (default: human text)")
	scheduleRunCmd.Flags().String("event", "", "run enabled schedules listening for this event")
	scheduleRunCmd.Flags().Int("parallel", 0, "evidence tasks to collect at once (default: schedules.parallel in .grctool.yaml, else 1)")
	scheduleRunCmd.Flags().StringArray("schedule", nil, "run this schedule by name; repeat to run several (same as the positional name)")
	scheduleRunCmd.Flags().String("period", "", "run a full collection cycle for this audit period")
	scheduleRunCmd.Flags().String("control", "", "run evidence tasks mapped to this control reference")
}

// scheduleStateDir is the directory shared by schedule state and audit-period state.
func scheduleStateDir(cfg *config.Config) string {
	if cfg != nil && cfg.Storage.DataDir != "" {
		return filepath.Join(cfg.Storage.DataDir, ".state")
	}
	return "."
}

// loadScheduler creates a Scheduler from the current config and binds audit periods.
func loadScheduler() (*scheduler.Scheduler, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, configError(fmt.Errorf("loading config: %w", err))
	}

	if validateErr := scheduler.ValidateConfig(cfg.Schedules); validateErr != nil {
		return nil, configError(validateErr)
	}

	stateDir := scheduleStateDir(cfg)
	log := logger.WithComponent("scheduler")
	s := scheduler.NewScheduler(cfg.Schedules.Schedules, stateDir, log)

	periods, err := scheduler.LoadAuditPeriods(cfg.Lifecycle.AuditPeriods, stateDir, time.Now().UTC())
	if err != nil {
		return nil, configError(fmt.Errorf("loading audit periods: %w", err))
	}
	s.SetAuditPeriods(periods)
	return s, nil
}

// auditPeriodDisplay reports the period column and whether it is collecting now.
// An unset period is shown as "-" and "unbound". A name that is not loaded is
// shown as given and "unbound".
func auditPeriodDisplay(s *scheduler.Scheduler, periodName string, now time.Time) (string, string) {
	if periodName == "" {
		return "-", "unbound"
	}
	p := s.AuditPeriod(periodName)
	if p == nil {
		return periodName, "unbound"
	}
	if p.IsCollecting(now) {
		return periodName, "yes"
	}
	return periodName, "no"
}

// auditPeriodSkipReason explains why a period-bound schedule must not run at now.
// It returns "" when the schedule has no audit period or that period is collecting.
func auditPeriodSkipReason(s *scheduler.Scheduler, periodName string, now time.Time) string {
	if periodName == "" {
		return ""
	}
	p := s.AuditPeriod(periodName)
	if p == nil {
		return fmt.Sprintf("audit period %q is not bound, so it is not collecting", periodName)
	}
	if p.IsCollecting(now) {
		return ""
	}
	if !lifecycle.IsCollectionState(p.State) {
		return fmt.Sprintf("audit period %q is in state %q, which is not collecting", p.Name, p.State)
	}
	return fmt.Sprintf("audit period %q is outside its window (%s to %s), so it is not collecting",
		p.Name, p.Start.Format(time.RFC3339), p.End.Format(time.RFC3339))
}

// scheduleRunRecord is one entry in `schedule run --output json`.
type scheduleRunRecord struct {
	Schedule string `json:"schedule"`
	Period   string `json:"period"`
	Result   string `json:"result"`
	Reason   string `json:"reason,omitempty"`
	// Tasks is each evidence task's own status for schedules that ran.
	Tasks []scheduler.TaskStatus `json:"tasks,omitempty"`
	// Plan is the tasks and tools a dry run would execute.
	Plan []scheduler.PlannedTask `json:"plan,omitempty"`
}

func runScheduleList(cmd *cobra.Command, args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return configError(fmt.Errorf("loading config: %w", err))
	}
	if validateErr := scheduler.ValidateConfig(cfg.Schedules); validateErr != nil {
		return configError(validateErr)
	}

	schedules := cfg.Schedules.Schedules
	if len(schedules) == 0 {
		fmt.Fprintln(cmd.OutOrStdout(), "No schedules configured.")
		fmt.Fprintln(cmd.OutOrStdout(), "Add schedules to your .grctool.yaml under the 'schedules' section.")
		return nil
	}

	s, err := loadScheduler()
	if err != nil {
		return err
	}

	state, err := s.GetStatus()
	if err != nil {
		return fmt.Errorf("loading schedule state: %w", err)
	}

	now := time.Now().UTC()
	w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tCRON\tTRIGGER\tENABLED\tSCOPE\tPROVIDER\tLAST RUN\tNEXT DUE\tPERIOD\tCOLLECTING")
	fmt.Fprintln(w, "----\t----\t-------\t-------\t-----\t--------\t--------\t--------\t------\t----------")

	for _, sc := range schedules {
		enabled := "yes"
		if !sc.Enabled {
			enabled = "no"
		}

		scope := sc.Scope
		if scope == "" {
			scope = "all"
		}
		provider := sc.Provider
		if provider == "" {
			provider = "-"
		}

		lastRun := "-"
		nextDue := "-"
		if ss, ok := state.Schedules[sc.Name]; ok {
			if !ss.LastRun.IsZero() {
				lastRun = ss.LastRun.Format(time.RFC3339)
			}
			if !ss.NextDue.IsZero() {
				nextDue = ss.NextDue.Format(time.RFC3339)
			}
		}
		if nextDue == "-" && sc.Enabled && scheduler.NormalizeTrigger(sc.Trigger) == scheduler.TriggerPeriodic {
			// Never run: a periodic schedule is due now, and its next run after
			// that follows from the cron expression.
			if ss, ok := state.Schedules[sc.Name]; !ok || ss.LastRun.IsZero() {
				nextDue = "due now"
			} else if next, err := scheduler.NextRun(sc.Cron, ss.LastRun); err == nil {
				nextDue = next.Format(time.RFC3339)
			}
		}

		period, collecting := auditPeriodDisplay(s, sc.AuditPeriod, now)
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			sc.Name, sc.Cron, scheduler.NormalizeTrigger(sc.Trigger), enabled, scope, provider, lastRun, nextDue, period, collecting)
	}

	return w.Flush()
}

func runScheduleStatus(cmd *cobra.Command, args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return configError(fmt.Errorf("loading config: %w", err))
	}

	s, err := loadScheduler()
	if err != nil {
		return err
	}

	now := time.Now()

	due, err := s.GetDueSchedules(now)
	if err != nil {
		return fmt.Errorf("checking due schedules: %w", err)
	}

	state, err := s.GetStatus()
	if err != nil {
		return fmt.Errorf("loading schedule state: %w", err)
	}

	out := cmd.OutOrStdout()
	format, _ := cmd.Flags().GetString("output")
	if format != "" && format != "json" {
		return configError(fmt.Errorf("unsupported --output %q (want json)", format))
	}
	if format == "json" {
		return writeScheduleStatusJSON(out, cfg, s, state, due, now)
	}

	// Build lookup for due schedules.
	dueSet := make(map[string]bool, len(due))
	for _, d := range due {
		dueSet[d.Name] = true
	}

	// Categorize schedules: overdue, due now, upcoming.
	var overdue, dueNow, upcoming, onDemand []string
	for _, sc := range cfg.Schedules.Schedules {
		if !sc.Enabled {
			continue
		}
		if scheduler.NormalizeTrigger(sc.Trigger) != scheduler.TriggerPeriodic {
			onDemand = append(onDemand, sc.Name)
			continue
		}
		if dueSet[sc.Name] {
			// If it has run before and the last run had an error or it was due
			// before the last run, it's overdue.
			if ss, ok := state.Schedules[sc.Name]; ok && ss.LastError != "" {
				overdue = append(overdue, sc.Name)
			} else {
				dueNow = append(dueNow, sc.Name)
			}
		} else {
			upcoming = append(upcoming, sc.Name)
		}
	}

	// Overdue
	fmt.Fprintln(out, "=== Overdue ===")
	if len(overdue) == 0 {
		fmt.Fprintln(out, "  No overdue schedules.")
	} else {
		for _, name := range overdue {
			ss := state.Schedules[name]
			period, collecting := auditPeriodDisplay(s, configuredAuditPeriod(cfg, name), now)
			fmt.Fprintf(out, "  %s  last_error: %s  last_run: %s  runs: %d  period: %s  collecting: %s\n",
				name, ss.LastError, ss.LastRun.Format(time.RFC3339), ss.RunCount, period, collecting)
		}
	}
	fmt.Fprintln(out)

	// Due Now
	fmt.Fprintln(out, "=== Due Now ===")
	if len(dueNow) == 0 {
		fmt.Fprintln(out, "  No schedules are currently due.")
	} else {
		for _, name := range dueNow {
			for _, d := range due {
				if d.Name == name {
					period, collecting := auditPeriodDisplay(s, d.AuditPeriod, now)
					fmt.Fprintf(out, "  %s  (cron: %s, scope: %s, period: %s, collecting: %s)\n",
						d.Name, d.Cron, d.Scope, period, collecting)
					break
				}
			}
		}
	}
	fmt.Fprintln(out)

	// Upcoming
	fmt.Fprintln(out, "=== Upcoming ===")
	if len(upcoming) == 0 {
		fmt.Fprintln(out, "  No upcoming schedules.")
	} else {
		for _, name := range upcoming {
			nextDue := "-"
			if ss, ok := state.Schedules[name]; ok && !ss.NextDue.IsZero() {
				nextDue = ss.NextDue.Format(time.RFC3339)
			}
			period, collecting := auditPeriodDisplay(s, configuredAuditPeriod(cfg, name), now)
			fmt.Fprintf(out, "  %s  next_due: %s  period: %s  collecting: %s\n", name, nextDue, period, collecting)
		}
	}
	fmt.Fprintln(out)

	// On demand: manual and event schedules run when named or when their event fires.
	fmt.Fprintln(out, "=== On Demand (manual and event) ===")
	if len(onDemand) == 0 {
		fmt.Fprintln(out, "  No manual or event schedules.")
	} else {
		for _, name := range onDemand {
			period, collecting := auditPeriodDisplay(s, configuredAuditPeriod(cfg, name), now)
			fmt.Fprintf(out, "  %s  trigger: %s  period: %s  collecting: %s\n", name, scheduleTrigger(cfg, name), period, collecting)
		}
	}
	fmt.Fprintln(out)

	// Recently Completed (schedules that have run and have state)
	fmt.Fprintln(out, "=== Recently Completed ===")
	hasCompleted := false
	for name, ss := range state.Schedules {
		if !ss.LastRun.IsZero() {
			hasCompleted = true
			status := "ok"
			if ss.LastError != "" {
				status = fmt.Sprintf("error: %s", ss.LastError)
			}
			period, collecting := auditPeriodDisplay(s, configuredAuditPeriod(cfg, name), now)
			fmt.Fprintf(out, "  %s  last_run: %s  runs: %d  status: %s  period: %s  collecting: %s\n",
				name, ss.LastRun.Format(time.RFC3339), ss.RunCount, status, period, collecting)
		}
	}
	if !hasCompleted {
		fmt.Fprintln(out, "  No schedules have run yet.")
	}
	fmt.Fprintln(out)

	// Evidence task due/overdue groupings.
	printTaskDueGroupings(out, cfg, now)
	printPolicyReviews(out, cfg, now)
	printControlTests(out, cfg, now)

	return nil
}

// printTaskDueGroupings shows evidence tasks grouped by due urgency.
func printTaskDueGroupings(out interface{ Write([]byte) (int, error) }, cfg *config.Config, now time.Time) {
	store, err := storage.NewStorage(cfg.Storage)
	if err != nil {
		return
	}

	tasks, err := store.GetAllEvidenceTasks()
	if err != nil || len(tasks) == 0 {
		return
	}

	grouping := groupEvidenceTasks(cfg, tasks, loadTaskMappings(cfg), now)
	if grouping == nil {
		return
	}
	printTaskGrouping(out, grouping)
}

// taskScheduleName lists the schedules the explicit task_ref mappings give a task.
func taskScheduleName(cfg *config.Config, ref string) string {
	return scheduleNamesFor(resolveTaskMappings(cfg.Schedules.TaskMappings, nil, nil), ref)
}

// groupEvidenceTasks groups scheduled evidence tasks by due urgency.
// It returns nil when no task has a due date.
func groupEvidenceTasks(cfg *config.Config, tasks []domain.EvidenceTask, mappings []scheduler.TaskToolMapping, now time.Time) *scheduler.TaskDueGrouping {
	var details []scheduler.TaskDueDetail
	for _, t := range tasks {
		ref := t.ReferenceID
		if ref == "" {
			ref = t.ID
		}
		category, daysUntil := scheduler.ClassifyTaskDue(t.NextDue, now)
		if category == scheduler.TaskNoSchedule {
			continue
		}
		details = append(details, scheduler.TaskDueDetail{
			TaskRef:       ref,
			TaskName:      t.Name,
			Schedule:      scheduleNamesFor(mappings, ref),
			LastCollected: t.LastCollected,
			Category:      category,
			DueDate:       t.NextDue,
			DaysUntil:     daysUntil,
		})
	}

	if len(details) == 0 {
		return nil
	}
	return scheduler.GroupTasksByDue(details)
}

// taskLine formats one task row with its schedule, last collected, and due dates.
func taskLine(d scheduler.TaskDueDetail, when string) string {
	sched := d.Schedule
	if sched == "" {
		sched = "-"
	}
	last := "never"
	if d.LastCollected != nil && !d.LastCollected.IsZero() {
		last = d.LastCollected.Format("2006-01-02")
	}
	return fmt.Sprintf("  %s  %s  (%s, due: %s, schedule: %s, last collected: %s)",
		d.TaskRef, d.TaskName, when, d.DueDate.Format("2006-01-02"), sched, last)
}

func printTaskGrouping(out interface{ Write([]byte) (int, error) }, grouping *scheduler.TaskDueGrouping) {

	fmt.Fprintln(out, "=== Evidence Tasks: Overdue ===")
	if len(grouping.Overdue) == 0 {
		fmt.Fprintln(out, "  No overdue tasks.")
	} else {
		for _, d := range grouping.Overdue {
			fmt.Fprintln(out, taskLine(d, fmt.Sprintf("overdue %d days", -d.DaysUntil)))
		}
	}
	fmt.Fprintln(out)

	fmt.Fprintln(out, "=== Evidence Tasks: Due This Week ===")
	if len(grouping.DueThisWeek) == 0 {
		fmt.Fprintln(out, "  No tasks due this week.")
	} else {
		for _, d := range grouping.DueThisWeek {
			fmt.Fprintln(out, taskLine(d, fmt.Sprintf("due in %d days", d.DaysUntil)))
		}
	}
	fmt.Fprintln(out)

	fmt.Fprintln(out, "=== Evidence Tasks: Due This Month ===")
	if len(grouping.DueThisMonth) == 0 {
		fmt.Fprintln(out, "  No tasks due this month.")
	} else {
		for _, d := range grouping.DueThisMonth {
			fmt.Fprintln(out, taskLine(d, fmt.Sprintf("due in %d days", d.DaysUntil)))
		}
	}
	fmt.Fprintln(out)

	fmt.Fprintln(out, "=== Evidence Tasks: Upcoming ===")
	if len(grouping.Upcoming) == 0 {
		fmt.Fprintln(out, "  No upcoming tasks.")
	} else {
		for _, d := range grouping.Upcoming {
			fmt.Fprintln(out, taskLine(d, fmt.Sprintf("due in %d days", d.DaysUntil)))
		}
	}
}

// applyRecordedDates gives each policy and control the latest of the approval or
// test date its provider sent and the one "lifecycle transition" recorded.
func applyRecordedDates(cfg *config.Config, policies []domain.Policy, controls []domain.Control) error {
	state, err := lifecycle.NewEntityStateStore(scheduleStateDir(cfg)).Load()
	if err != nil {
		return err
	}
	latest := func(provider *time.Time, t lifecycle.EntityType, id, ref string, to lifecycle.State) *time.Time {
		recorded := state.LastReached(t, lifecycle.EntityKey(id, ref), to)
		if recorded.IsZero() || provider != nil && provider.After(recorded) {
			return provider
		}
		return &recorded
	}
	for i := range policies {
		p := &policies[i]
		p.LastApprovedAt = latest(p.LastApprovedAt, lifecycle.EntityPolicy, p.ID, p.ReferenceID, lifecycle.PolicyApproved)
	}
	for i := range controls {
		c := &controls[i]
		c.TestedDate = latest(c.TestedDate, lifecycle.EntityControl, c.ID, c.ReferenceID, lifecycle.ControlTested)
	}
	return nil
}

func printPolicyReviews(out interface{ Write([]byte) (int, error) }, cfg *config.Config, now time.Time) {
	store, err := storage.NewStorage(cfg.Storage)
	if err != nil {
		return
	}
	policies, err := store.GetAllPolicies()
	if err != nil {
		return
	}
	if err := applyRecordedDates(cfg, policies, nil); err != nil {
		fmt.Fprintf(out, "=== Policies Due for Review ===\n  Not known: %v\n\n", err)
		return
	}
	due := scheduler.PolicyReviewsDue(policies, cfg.Lifecycle.PolicyReviewCadence, cfg.Lifecycle.PolicyReviewReminder, now)
	fmt.Fprintln(out, "=== Policies Due for Review ===")
	if len(due) == 0 {
		fmt.Fprintln(out, "  No policies are due for review.")
		fmt.Fprintln(out)
		return
	}
	for _, item := range due {
		dueOn := "never"
		if !item.Due.IsZero() {
			dueOn = item.Due.UTC().Format("2006-01-02")
		}
		fmt.Fprintf(out, "  %s  %s  status: %s  interval: %s  due: %s\n",
			item.Ref, item.Name, item.Status, item.Interval, dueOn)
	}
	fmt.Fprintln(out)
}

func printControlTests(out interface{ Write([]byte) (int, error) }, cfg *config.Config, now time.Time) {
	store, err := storage.NewStorage(cfg.Storage)
	if err != nil {
		return
	}
	controls, err := store.GetAllControls()
	if err != nil {
		return
	}
	if err := applyRecordedDates(cfg, nil, controls); err != nil {
		fmt.Fprintf(out, "=== Controls Overdue for Testing ===\n  Not known: %v\n\n", err)
		return
	}
	flagged := scheduler.ControlsOverdueForTesting(controls, cfg.Lifecycle.ControlTestCadence, now)
	fmt.Fprintln(out, "=== Controls Overdue for Testing ===")
	if len(flagged) == 0 {
		fmt.Fprintln(out, "  No controls are overdue for testing.")
		fmt.Fprintln(out)
		return
	}
	for _, item := range flagged {
		last := "never"
		if !item.LastTested.IsZero() {
			last = item.LastTested.UTC().Format("2006-01-02")
		}
		dueOn := "-"
		if !item.Due.IsZero() {
			dueOn = item.Due.UTC().Format("2006-01-02")
		}
		fmt.Fprintf(out, "  %s  %s  status: %s  cadence: %s  last_tested: %s  due: %s\n",
			item.Ref, item.Name, item.Status, item.Cadence, last, dueOn)
	}
	fmt.Fprintln(out)
}

// writeScheduleStatusJSON writes the status document used by external dashboards.
func writeScheduleStatusJSON(out io.Writer, cfg *config.Config, s *scheduler.Scheduler, state *scheduler.SchedulerState, due []scheduler.Schedule, now time.Time) error {
	report := scheduleStatusReport{
		Overdue: []scheduleStatusEntry{}, DueNow: []scheduleStatusEntry{},
		Upcoming: []scheduleStatusEntry{}, OnDemand: []scheduleStatusEntry{}, RecentlyCompleted: []scheduleStatusEntry{},
		PoliciesDue: []scheduler.PolicyReview{}, ControlsOverdue: []scheduler.ControlTestFlag{},
	}
	dueSet := map[string]bool{}
	for _, d := range due {
		dueSet[d.Name] = true
	}
	entry := func(name string) scheduleStatusEntry {
		period, collecting := auditPeriodDisplay(s, configuredAuditPeriod(cfg, name), now)
		if period == "-" {
			period = ""
		}
		e := scheduleStatusEntry{Name: name, Period: period, Collecting: collecting}
		if ss, ok := state.Schedules[name]; ok {
			if !ss.LastRun.IsZero() {
				e.LastRun = ss.LastRun.Format(time.RFC3339)
			}
			if !ss.NextDue.IsZero() {
				e.NextDue = ss.NextDue.Format(time.RFC3339)
			}
			e.RunCount, e.LastError = ss.RunCount, ss.LastError
		}
		return e
	}
	for _, sc := range cfg.Schedules.Schedules {
		if !sc.Enabled {
			continue
		}
		e := entry(sc.Name)
		switch {
		case scheduler.NormalizeTrigger(sc.Trigger) != scheduler.TriggerPeriodic:
			report.OnDemand = append(report.OnDemand, e)
		case dueSet[sc.Name] && e.LastError != "":
			report.Overdue = append(report.Overdue, e)
		case dueSet[sc.Name]:
			report.DueNow = append(report.DueNow, e)
		default:
			report.Upcoming = append(report.Upcoming, e)
		}
		if e.LastRun != "" {
			report.RecentlyCompleted = append(report.RecentlyCompleted, e)
		}
	}

	if store, err := storage.NewStorage(cfg.Storage); err == nil {
		if tasks, err := store.GetAllEvidenceTasks(); err == nil {
			report.Tasks = groupEvidenceTasks(cfg, tasks, loadTaskMappings(cfg), now)
		}
		if policies, err := store.GetAllPolicies(); err == nil {
			if err := applyRecordedDates(cfg, policies, nil); err != nil {
				return err
			}
			if items := scheduler.PolicyReviewsDue(policies, cfg.Lifecycle.PolicyReviewCadence, cfg.Lifecycle.PolicyReviewReminder, now); items != nil {
				report.PoliciesDue = items
			}
		}
		if controls, err := store.GetAllControls(); err == nil {
			if err := applyRecordedDates(cfg, nil, controls); err != nil {
				return err
			}
			if items := scheduler.ControlsOverdueForTesting(controls, cfg.Lifecycle.ControlTestCadence, now); items != nil {
				report.ControlsOverdue = items
			}
		}
	}
	return writeJSON(out, report)
}

// scheduleTrigger returns the normalized trigger of a configured schedule.
func scheduleTrigger(cfg *config.Config, name string) string {
	for _, sc := range cfg.Schedules.Schedules {
		if sc.Name == name {
			return scheduler.NormalizeTrigger(sc.Trigger)
		}
	}
	return scheduler.TriggerPeriodic
}

// configuredAuditPeriod returns the audit period named on a schedule, or "".
func configuredAuditPeriod(cfg *config.Config, name string) string {
	if cfg == nil {
		return ""
	}
	for _, sc := range cfg.Schedules.Schedules {
		if sc.Name == name {
			return sc.AuditPeriod
		}
	}
	return ""
}

func runScheduleRun(cmd *cobra.Command, args []string) error {
	dryRun, _ := cmd.Flags().GetBool("dry-run")
	force, _ := cmd.Flags().GetBool("force")
	format, _ := cmd.Flags().GetString("output")
	eventName, _ := cmd.Flags().GetString("event")
	controlRef, _ := cmd.Flags().GetString("control")
	periodName, _ := cmd.Flags().GetString("period")
	parallelFlag, _ := cmd.Flags().GetInt("parallel")
	scheduleFlags, _ := cmd.Flags().GetStringArray("schedule")
	if format != "" && format != "json" {
		return configError(fmt.Errorf("unsupported --output %q (want json)", format))
	}
	if eventName != "" && controlRef != "" {
		return configError(fmt.Errorf("--event and --control cannot be combined"))
	}
	names := scheduleNames(args, scheduleFlags)
	if periodName != "" && (len(names) > 0 || eventName != "" || controlRef != "") {
		return configError(fmt.Errorf("--period cannot be combined with a schedule name, --schedule, --event, or --control"))
	}
	if len(names) > 0 && (eventName != "" || controlRef != "") {
		return configError(fmt.Errorf("a schedule name cannot be combined with --event or --control"))
	}
	if cmd.Flags().Changed("parallel") && parallelFlag < 1 {
		return configError(fmt.Errorf("--parallel must be 1 or more, got %d", parallelFlag))
	}
	asJSON := format == "json"
	// Nothing a schedule run does starts another schedule.
	defer events.BeginScheduleRun()()

	s, err := loadScheduler()
	if err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return configError(fmt.Errorf("loading config: %w", err))
	}
	parallel := effectiveParallel(parallelFlag, cfg.Schedules.Parallel)
	for _, name := range names {
		if !scheduleConfigured(cfg, name) {
			return configError(fmt.Errorf("schedule %q not found in configuration", name))
		}
	}

	now := time.Now()
	out := cmd.OutOrStdout()
	records := make([]scheduleRunRecord, 0)

	switch {
	case periodName != "":
		rec, err := runPeriodCycle(cmd, s, cfg, periodName, now, dryRun, force, asJSON, parallel)
		if err != nil {
			return err
		}
		records = append(records, rec)
	case controlRef != "":
		rec, err := runControlSchedule(cmd, controlRef, dryRun, asJSON, parallel)
		if err != nil {
			return err
		}
		records = append(records, rec)
	case eventName != "":
		matches := s.SchedulesForEvent(eventName)
		if len(matches) == 0 {
			if !asJSON {
				fmt.Fprintf(out, "No enabled schedules listen for event %q.\n", eventName)
			}
		} else {
			orch := loadOrchestrator(s)
			for _, match := range matches {
				records = append(records, runOneSchedule(cmd, s, orch, match, now, dryRun, force, asJSON, parallel))
			}
		}
	case len(names) > 0:
		for _, name := range names {
			rec, err := runNamedSchedule(cmd, s, name, now, dryRun, force, asJSON, parallel)
			if err != nil {
				return err
			}
			records = append(records, rec)
		}
	default:
		due, err := s.GetDueSchedules(now)
		if err != nil {
			return fmt.Errorf("checking due schedules: %w", err)
		}

		if len(due) == 0 && !force {
			if !asJSON {
				fmt.Fprintln(out, "No schedules are currently due.")
			}
		} else {
			orch := loadOrchestrator(s)
			for _, d := range due {
				records = append(records, runOneSchedule(cmd, s, orch, d, now, dryRun, force, asJSON, parallel))
			}
		}
	}

	if asJSON {
		if err := writeJSON(out, records); err != nil {
			return err
		}
	}
	if failed := failedSchedules(records); len(failed) > 0 {
		return &ExitError{Code: ExitPartialFailure, Err: fmt.Errorf(
			"%d of %d schedules had failing tasks: %s", len(failed), len(records), strings.Join(failed, ", "))}
	}
	return nil
}

// scheduleNames merges the positional schedule name and --schedule values,
// dropping blanks and repeats, in the order given.
func scheduleNames(args, flagValues []string) []string {
	var names []string
	seen := map[string]bool{}
	for _, n := range append(append([]string{}, args...), flagValues...) {
		n = strings.TrimSpace(n)
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		names = append(names, n)
	}
	return names
}

// effectiveParallel picks the --parallel value when set, else the YAML default,
// else 1.
func effectiveParallel(flagValue, yamlValue int) int {
	switch {
	case flagValue > 0:
		return flagValue
	case yamlValue > 0:
		return yamlValue
	default:
		return 1
	}
}

// postSyncParallel is the YAML parallelism for schedules run after a sync.
func postSyncParallel() int {
	cfg, err := config.Load()
	if err != nil {
		return 1
	}
	return effectiveParallel(0, cfg.Schedules.Parallel)
}

func scheduleConfigured(cfg *config.Config, name string) bool {
	for _, sc := range cfg.Schedules.Schedules {
		if sc.Name == name {
			return true
		}
	}
	return false
}

// failedSchedules lists the schedules whose run failed.
func failedSchedules(records []scheduleRunRecord) []string {
	var failed []string
	for _, r := range records {
		if r.Result == "failed" {
			failed = append(failed, r.Schedule)
		}
	}
	return failed
}

// runNamedSchedule runs a specific schedule by name.
func runNamedSchedule(cmd *cobra.Command, s *scheduler.Scheduler, name string, now time.Time, dryRun, force, asJSON bool, parallel int) (scheduleRunRecord, error) {
	out := cmd.OutOrStdout()

	cfg, err := config.Load()
	if err != nil {
		return scheduleRunRecord{}, fmt.Errorf("loading config: %w", err)
	}

	// Find the named schedule.
	var found *config.ScheduleConfig
	for i := range cfg.Schedules.Schedules {
		if cfg.Schedules.Schedules[i].Name == name {
			found = &cfg.Schedules.Schedules[i]
			break
		}
	}

	if found == nil {
		return scheduleRunRecord{}, configError(fmt.Errorf("schedule %q not found in configuration", name))
	}

	kind := scheduler.NormalizeTrigger(found.Trigger)
	sched := scheduler.Schedule{
		Name: found.Name, Cron: found.Cron, Enabled: found.Enabled,
		Scope: found.Scope, Provider: found.Provider, AuditPeriod: found.AuditPeriod,
		Trigger: kind, Event: found.Event,
	}
	explicit := kind == scheduler.TriggerManual || kind == scheduler.TriggerEvent

	if !force {
		if reason := auditPeriodSkipReason(s, sched.AuditPeriod, now); reason != "" {
			return runOneSchedule(cmd, s, nil, sched, now, dryRun, force, asJSON, parallel), nil
		}
		if explicit {
			return runOneSchedule(cmd, s, nil, sched, now, dryRun, force, asJSON, parallel), nil
		}

		due, err := s.GetDueSchedules(now)
		if err != nil {
			return scheduleRunRecord{}, fmt.Errorf("checking due schedules: %w", err)
		}

		isDue := false
		for _, d := range due {
			if d.Name == name {
				isDue = true
				break
			}
		}

		if !isDue {
			if !asJSON {
				fmt.Fprintf(out, "Schedule %q is not currently due. Use --force to run anyway.\n", name)
			}
			return scheduleRunRecord{
				Schedule: name,
				Period:   sched.AuditPeriod,
				Result:   "skipped",
				Reason:   "not currently due",
			}, nil
		}
	}

	return runOneSchedule(cmd, s, nil, sched, now, dryRun, force, asJSON, parallel), nil
}

// runOneSchedule executes, previews, or skips one schedule. Human text matches
// the historical schedule run output when asJSON is false. orch may be nil;
// it is created only when the schedule actually runs.
func runOneSchedule(cmd *cobra.Command, s *scheduler.Scheduler, orch *scheduler.Orchestrator, sched scheduler.Schedule, now time.Time, dryRun, force, asJSON bool, parallel int) scheduleRunRecord {
	out := cmd.OutOrStdout()
	rec := scheduleRunRecord{Schedule: sched.Name, Period: sched.AuditPeriod}

	if !force {
		if reason := auditPeriodSkipReason(s, sched.AuditPeriod, now); reason != "" {
			rec.Result = "skipped"
			rec.Reason = reason
			if !asJSON {
				verb := "Skipping"
				if dryRun {
					verb = "[dry-run] Would skip"
				}
				fmt.Fprintf(out, "%s schedule %s: %s. Use --force to run anyway.\n", verb, sched.Name, reason)
			}
			return rec
		}
	}

	if cfg, err := config.Load(); err == nil {
		if warning := scheduleAmbiguity(cfg, sched); warning != "" {
			fmt.Fprintf(cmd.ErrOrStderr(), "Warning: %s\n", warning)
		}
		if syncsProvider(cfg, sched) {
			return runProviderSyncSchedule(cmd, s, sched, rec, now, dryRun, asJSON)
		}
	}

	if dryRun {
		rec.Result = "dry-run"
		if orch == nil {
			orch = loadOrchestrator(s)
		}
		rec.Plan = orch.BuildPlanForSchedule(sched.Name).Tasks
		if !asJSON {
			fmt.Fprintf(out, "[dry-run] Would execute schedule: %s (scope: %s, provider: %s)\n",
				sched.Name, sched.Scope, sched.Provider)
			printPlan(out, rec.Plan)
		}
		return rec
	}

	if !asJSON {
		fmt.Fprintf(out, "Executing schedule: %s (scope: %s, provider: %s)\n",
			sched.Name, sched.Scope, sched.Provider)
	}

	if orch == nil {
		orch = loadOrchestrator(s)
	}
	summary, err := executeRecordingState(cmd, orch, orch.BuildPlanForSchedule(sched.Name), parallel)
	if err != nil {
		rec.Result = "failed"
		rec.Reason = err.Error()
		fmt.Fprintf(os.Stderr, "Error: schedule %s: %v\n", sched.Name, err)
		return rec
	}
	rec.Tasks = summary.Tasks
	if !asJSON {
		printCollectionSummary(out, summary)
	}

	if summary.Failed > 0 {
		rec.Result = "failed"
		rec.Reason = fmt.Sprintf("%d tools failed", summary.Failed)
		if err := s.MarkFailed(sched.Name, now, rec.Reason); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: failed to save state for %s: %v\n", sched.Name, err)
		}
		return rec
	}

	rec.Result = "executed"
	if err := s.MarkCompleted(sched.Name, now); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: failed to save state for %s: %v\n", sched.Name, err)
	}
	return rec
}

// runControlSchedule runs the evidence tasks linked to one control.
func runControlSchedule(cmd *cobra.Command, ref string, dryRun, asJSON bool, parallel int) (scheduleRunRecord, error) {
	out := cmd.OutOrStdout()
	rec := scheduleRunRecord{Schedule: "control:" + ref}

	cfg, err := config.Load()
	if err != nil {
		return scheduleRunRecord{}, fmt.Errorf("loading config: %w", err)
	}
	store, err := storage.NewStorage(cfg.Storage)
	if err != nil {
		return scheduleRunRecord{}, fmt.Errorf("opening storage: %w", err)
	}
	tasks, err := store.GetAllEvidenceTasks()
	if err != nil {
		return scheduleRunRecord{}, fmt.Errorf("loading evidence tasks: %w", err)
	}
	matched := scheduler.EvidenceTasksForControl(tasks, ref)
	if len(matched) == 0 {
		rec.Result = "skipped"
		rec.Reason = "no evidence tasks mapped to control"
		if !asJSON {
			fmt.Fprintf(out, "No evidence tasks are mapped to control %q.\n", ref)
		}
		return rec, nil
	}

	orch := loadOrchestrator(nil)
	var refs, missing []string
	for _, task := range matched {
		taskRef := task.ReferenceID
		if taskRef == "" {
			taskRef = task.ID
		}
		if _, ok := orch.GetMappingForTask(taskRef); ok {
			refs = append(refs, taskRef)
		} else {
			missing = append(missing, taskRef)
		}
	}

	if dryRun {
		rec.Result = "dry-run"
		if len(refs) > 0 {
			rec.Plan = orch.BuildPlan(refs).Tasks
		}
		if !asJSON {
			fmt.Fprintf(out, "[dry-run] Would test control %s via tasks: %s\n", ref, strings.Join(refs, ", "))
			printPlan(out, rec.Plan)
			if len(missing) > 0 {
				fmt.Fprintf(out, "[dry-run] Tasks with no tool mapping: %s\n", strings.Join(missing, ", "))
			}
		}
		return rec, nil
	}
	if len(refs) == 0 {
		rec.Result = "skipped"
		rec.Reason = "matched tasks have no tool mappings"
		if !asJSON {
			fmt.Fprintf(out, "Evidence tasks for control %q have no tool mappings: %s\n", ref, strings.Join(missing, ", "))
		}
		return rec, nil
	}

	if !asJSON {
		fmt.Fprintf(out, "Testing control %s via tasks: %s\n", ref, strings.Join(refs, ", "))
	}
	summary, err := executeRecordingState(cmd, orch, orch.BuildPlan(refs), parallel)
	if err != nil {
		return rec, err
	}
	rec.Tasks = summary.Tasks
	if !asJSON {
		printCollectionSummary(out, summary)
	}
	if summary.Failed > 0 {
		rec.Result = "failed"
		rec.Reason = fmt.Sprintf("%d tools failed", summary.Failed)
		return rec, nil
	}
	rec.Result = "executed"
	return rec, nil
}

// runPeriodCycle runs a full collection cycle for one audit period: the tasks
// of schedules bound to the period, then every other task in the period's scope
// that has a task mapping. Tasks in scope with no mapping are reported, not run.
func runPeriodCycle(cmd *cobra.Command, s *scheduler.Scheduler, cfg *config.Config, name string, now time.Time, dryRun, force, asJSON bool, parallel int) (scheduleRunRecord, error) {
	out := cmd.OutOrStdout()
	periods, err := loadStatusPeriods(cfg)
	if err != nil {
		return scheduleRunRecord{}, err
	}
	var period *lifecycle.AuditPeriod
	var known []string
	for _, p := range periods {
		known = append(known, p.Name)
		if strings.EqualFold(p.Name, strings.TrimSpace(name)) {
			period = p
		}
	}
	if period == nil {
		return scheduleRunRecord{}, configError(fmt.Errorf("unknown audit period %q (known periods: %s)", name, listOrNone(known)))
	}
	rec := scheduleRunRecord{Schedule: "period:" + period.Name, Period: period.Name}

	if !force {
		if reason := auditPeriodSkipReason(s, period.Name, now); reason != "" {
			rec.Result, rec.Reason = "skipped", reason
			if !asJSON {
				fmt.Fprintf(out, "Skipping audit period %s: %s. Use --force to run anyway.\n", period.Name, reason)
			}
			return rec, nil
		}
	}

	store, err := storage.NewStorage(cfg.Storage)
	if err != nil {
		return scheduleRunRecord{}, fmt.Errorf("opening storage: %w", err)
	}
	tasks, err := store.GetAllEvidenceTasks()
	if err != nil {
		return scheduleRunRecord{}, fmt.Errorf("loading evidence tasks: %w", err)
	}
	controls, err := store.GetAllControls()
	if err != nil {
		return scheduleRunRecord{}, fmt.Errorf("loading controls: %w", err)
	}
	orch := loadOrchestrator(s)

	// Schedules bound to the period go first, with their own tools.
	plan := &scheduler.CollectionPlan{}
	seen := map[string]bool{}
	taskSchedules := map[string][]string{}
	var bound []string
	for _, sc := range cfg.Schedules.Schedules {
		// Provider sync schedules collect nothing, so a collection cycle must
		// not record them as run.
		if !sc.Enabled || !strings.EqualFold(sc.AuditPeriod, period.Name) ||
			syncsProvider(cfg, scheduler.Schedule{Name: sc.Name, Provider: sc.Provider, Scope: sc.Scope}) {
			continue
		}
		bound = append(bound, sc.Name)
		for _, pt := range orch.BuildPlanForSchedule(sc.Name).Tasks {
			key := lifecycle.CanonicalTaskKey(pt.TaskRef)
			taskSchedules[key] = append(taskSchedules[key], sc.Name)
			if !seen[key] {
				seen[key] = true
				plan.Tasks = append(plan.Tasks, pt)
			}
		}
	}

	// Then the period's own scope: listed tasks, and stored tasks it covers.
	var scope []string
	scope = append(scope, period.Tasks...)
	all := assembleStatusEntities(nil, nil, controls, tasks)
	inScope := lifecycle.Filter{Types: []lifecycle.EntityType{lifecycle.EntityEvidenceTask}, Period: period}
	for _, e := range inScope.Apply(all) {
		scope = append(scope, e.Ref)
	}
	var unmapped []string
	for _, ref := range scope {
		key := lifecycle.CanonicalTaskKey(ref)
		if seen[key] {
			continue
		}
		seen[key] = true
		if _, ok := orch.GetMappingForTask(ref); !ok {
			unmapped = append(unmapped, ref)
			continue
		}
		plan.Tasks = append(plan.Tasks, orch.BuildPlan([]string{ref}).Tasks...)
	}

	if len(plan.Tasks) == 0 {
		rec.Result, rec.Reason = "skipped", "no mapped evidence tasks in the period's scope"
		if !asJSON {
			fmt.Fprintf(out, "No evidence tasks with a tool mapping are in scope for audit period %s.\n", period.Name)
			if len(unmapped) > 0 {
				fmt.Fprintf(out, "Tasks with no tool mapping: %s\n", strings.Join(unmapped, ", "))
			}
		}
		return rec, nil
	}

	if dryRun {
		rec.Result = "dry-run"
		rec.Plan = plan.Tasks
		if !asJSON {
			var refs []string
			for _, pt := range plan.Tasks {
				refs = append(refs, pt.TaskRef)
			}
			fmt.Fprintf(out, "[dry-run] Would collect audit period %s via tasks: %s\n", period.Name, strings.Join(refs, ", "))
			printPlan(out, plan.Tasks)
			if len(unmapped) > 0 {
				fmt.Fprintf(out, "[dry-run] Tasks with no tool mapping: %s\n", strings.Join(unmapped, ", "))
			}
		}
		return rec, nil
	}

	if !asJSON {
		fmt.Fprintf(out, "Collecting audit period %s (%d tasks)\n", period.Name, len(plan.Tasks))
	}
	summary, err := executeRecordingState(cmd, orch, plan, parallel)
	if err != nil {
		return rec, err
	}
	rec.Tasks = summary.Tasks
	if !asJSON {
		printCollectionSummary(out, summary)
		if len(unmapped) > 0 {
			fmt.Fprintf(out, "  Tasks with no tool mapping: %s\n", strings.Join(unmapped, ", "))
		}
	}

	// A bound schedule fails when any of its tasks failed.
	failedTask := map[string]bool{}
	for _, ts := range summary.Tasks {
		if ts.Status == scheduler.TaskStatusFailed {
			failedTask[lifecycle.CanonicalTaskKey(ts.TaskRef)] = true
		}
	}
	for _, sc := range bound {
		failed := false
		for key, scs := range taskSchedules {
			for _, n := range scs {
				if n == sc && failedTask[key] {
					failed = true
				}
			}
		}
		var markErr error
		if failed {
			markErr = s.MarkFailed(sc, now, "audit period collection had failing tasks")
		} else {
			markErr = s.MarkCompleted(sc, now)
		}
		if markErr != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "Warning: failed to save state for %s: %v\n", sc, markErr)
		}
	}

	if summary.Failed > 0 {
		rec.Result = "failed"
		rec.Reason = fmt.Sprintf("%d tools failed", summary.Failed)
	} else {
		rec.Result = "executed"
	}
	return rec, nil
}

// raisePendingEvents runs the event schedules for what the finished command
// did. After a sync their output follows the sync's on stdout. Otherwise it goes
// to stderr, so the command's own output, which may be JSON, is unchanged.
func raisePendingEvents() {
	for _, event := range events.Take() {
		out := &cobra.Command{}
		out.SetContext(context.Background())
		if event == events.PostSync {
			out.SetOut(rootCmd.OutOrStdout())
		} else {
			out.SetOut(rootCmd.ErrOrStderr())
		}
		out.SetErr(rootCmd.ErrOrStderr())
		runEventSchedules(out, event)
	}
}

// runEventSchedules runs enabled event schedules for event. It is a no-op when
// none are configured. A failure is reported on stderr and does not change the
// result of the command that raised the event.
func runEventSchedules(cmd *cobra.Command, event string) {
	cfg, err := config.Load()
	if err != nil {
		return
	}
	listening := false
	for _, sc := range cfg.Schedules.Schedules {
		if sc.Enabled && scheduler.NormalizeTrigger(sc.Trigger) == scheduler.TriggerEvent &&
			strings.EqualFold(strings.TrimSpace(sc.Event), event) {
			listening = true
			break
		}
	}
	if !listening {
		return
	}

	s, err := loadScheduler()
	if err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "Warning: %s schedules not run: %v\n", event, err)
		return
	}
	defer events.BeginScheduleRun()()
	now := time.Now()
	orch := loadOrchestrator(s)
	for _, sched := range s.SchedulesForEvent(event) {
		rec := runOneSchedule(cmd, s, orch, sched, now, false, false, false, postSyncParallel())
		if rec.Result == "failed" {
			fmt.Fprintf(cmd.ErrOrStderr(), "Warning: %s schedule %s failed: %s\n", event, sched.Name, rec.Reason)
		}
	}
}

// loadOrchestrator creates an Orchestrator from schedule-task-tool mappings in config.
func loadOrchestrator(_ *scheduler.Scheduler) *scheduler.Orchestrator {
	log := logger.WithComponent("orchestrator")

	cfg, err := config.Load()
	if err != nil {
		log.Warn("failed to load config for task mappings; orchestrator will have no mappings",
			logger.String("error", err.Error()))
		return scheduler.NewOrchestrator(nil, log)
	}

	mappings := loadTaskMappings(cfg)

	return scheduler.NewOrchestrator(mappings, log)
}

// toolExecutor wraps the global tool registry ExecuteTool as the executor
// function expected by Orchestrator.Execute.
func toolExecutor(ctx context.Context, toolName string, params map[string]interface{}) (string, error) {
	params = maps.Clone(params)
	if err := addSearchWords(toolName, params); err != nil {
		return "", err
	}
	result, _, err := tools.ExecuteTool(ctx, toolName, params)
	return result, err
}

// collectToolExecutor runs one tool for schedule collection. Tests replace it
// with a stub so exit-code behavior does not depend on the live tool registry.
var collectToolExecutor scheduler.Executor = toolExecutor

// executeSchedule runs a single schedule through the orchestrator.
func executeSchedule(ctx context.Context, orch *scheduler.Orchestrator, sched scheduler.Schedule) *scheduler.CollectionSummary {
	return executeScheduleParallel(ctx, orch, sched, 1)
}

// executeScheduleParallel runs a schedule's mapped tasks, up to parallel at once.
func executeScheduleParallel(ctx context.Context, orch *scheduler.Orchestrator, sched scheduler.Schedule, parallel int) *scheduler.CollectionSummary {
	return orch.ExecuteParallel(ctx, orch.BuildPlanForSchedule(sched.Name), collectToolExecutor, parallel)
}

// printPlan lists the tasks and tools of a dry run.
func printPlan(out io.Writer, tasks []scheduler.PlannedTask) {
	if len(tasks) == 0 {
		fmt.Fprintln(out, "[dry-run]   No tasks are mapped to it.")
		return
	}
	for _, task := range tasks {
		var names []string
		for _, tool := range task.Tools {
			names = append(names, tool.ToolName)
		}
		if len(names) == 0 {
			names = []string{"no tools"}
		}
		fmt.Fprintf(out, "[dry-run]   %s: %s\n", task.TaskRef, strings.Join(names, ", "))
	}
}

// printCollectionSummary outputs the per-task results and overall summary of a collection run.
func printCollectionSummary(out interface{ Write([]byte) (int, error) }, summary *scheduler.CollectionSummary) {
	// Print per-task results when there are results to show.
	if len(summary.Results) > 0 {
		currentTask := ""
		for _, r := range summary.Results {
			if r.TaskRef != currentTask {
				currentTask = r.TaskRef
				fmt.Fprintf(out, "  Task %s:\n", currentTask)
			}
			status := "ok"
			if !r.Success {
				status = "FAILED"
				if r.Error != "" {
					status = fmt.Sprintf("FAILED: %s", r.Error)
				}
			}
			fmt.Fprintf(out, "    - %s: %s (%s)\n", r.ToolName, status, r.Duration.Round(time.Millisecond))
		}
	}
	for _, t := range summary.Tasks {
		if t.Status == scheduler.TaskStatusOK {
			fmt.Fprintf(out, "  Task status %s: ok\n", t.TaskRef)
		} else if t.Error != "" {
			fmt.Fprintf(out, "  Task status %s: %s (%s)\n", t.TaskRef, t.Status, t.Error)
		} else {
			fmt.Fprintf(out, "  Task status %s: %s\n", t.TaskRef, t.Status)
		}
	}
	fmt.Fprintf(out, "  Tasks: %d | Tools: %d | Succeeded: %d | Failed: %d | Skipped: %d | Duration: %s\n",
		summary.TotalTasks, summary.TotalTools, summary.Succeeded, summary.Failed, summary.Skipped,
		summary.Duration.Round(time.Millisecond))
}

// printScheduleDryRun describes what a schedule would do without running it.
func printScheduleDryRun(out interface{ Write([]byte) (int, error) }, s *scheduler.Scheduler, d scheduler.Schedule) {
	fmt.Fprintf(out, "[dry-run] Would execute schedule: %s (scope: %s, provider: %s)\n",
		d.Name, d.Scope, d.Provider)

	if !d.IsProviderSync() {
		return
	}

	target := d.SyncProviderName()
	if target == "" {
		target = "all sync providers"
	}
	since := "the beginning"
	if t, err := s.SyncSince(d); err == nil && !t.IsZero() {
		since = t.Format(time.RFC3339)
	}
	fmt.Fprintf(out, "[dry-run]   Would sync %s for changes since %s\n", target, since)
}
