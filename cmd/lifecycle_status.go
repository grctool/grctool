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
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/lifecycle"
	"github.com/grctool/grctool/internal/scheduler"
	"github.com/grctool/grctool/internal/storage"
	"github.com/spf13/cobra"
)

// statusEntity is one row of `lifecycle status` output.
type statusEntity struct {
	Type       string   `json:"type"`
	Ref        string   `json:"ref"`
	Name       string   `json:"name"`
	State      string   `json:"state"`
	Frameworks []string `json:"frameworks,omitempty"`
	Families   []string `json:"families,omitempty"`
	// Complete is set for policies, controls, and evidence tasks.
	Complete *bool `json:"complete,omitempty"`
	// Excluded marks retired policies and deprecated controls.
	Excluded bool `json:"excluded,omitempty"`
}

// statusPeriod is an audit period row.
type statusPeriod struct {
	Name      string `json:"name"`
	Framework string `json:"framework,omitempty"`
	State     string `json:"state"`
	Start     string `json:"start"`
	End       string `json:"end"`
}

// statusReport is the JSON document of `lifecycle status --output json`.
type statusReport struct {
	Filters struct {
		Types     []string `json:"types"`
		Period    string   `json:"period,omitempty"`
		Framework string   `json:"framework,omitempty"`
		State     string   `json:"state,omitempty"`
	} `json:"filters"`
	Entities     []statusEntity    `json:"entities"`
	AuditPeriods []statusPeriod    `json:"audit_periods"`
	Summary      lifecycle.Summary `json:"summary"`
}

// statusFilters are the validated flag values of lifecycle status.
type statusFilters struct {
	period, framework, state string
	asJSON                   bool
}

func (f statusFilters) any() bool { return f.period != "" || f.framework != "" || f.state != "" }

func runLifecycleStatusFiltered(cmd *cobra.Command, entityTypes []string, f statusFilters) error {
	cfg, err := config.Load()
	if err != nil {
		return configError(fmt.Errorf("failed to load config: %w", err))
	}
	store, err := storage.NewStorage(cfg.Storage)
	if err != nil {
		return configError(fmt.Errorf("failed to initialize storage: %w", err))
	}

	types := make([]lifecycle.EntityType, len(entityTypes))
	for i, t := range entityTypes {
		types[i] = lifecycle.EntityType(t)
	}
	if validateErr := lifecycle.ValidateState(f.state, types, func(t lifecycle.EntityType) *lifecycle.StateMachine {
		sm, _ := getStateMachine(string(t))
		return sm
	}); validateErr != nil {
		return configError(validateErr)
	}

	periods, err := loadStatusPeriods(cfg)
	if err != nil {
		return err
	}
	var period *lifecycle.AuditPeriod
	if f.period != "" {
		for _, p := range periods {
			if strings.EqualFold(p.Name, f.period) {
				period = p
				break
			}
		}
		if period == nil {
			names := make([]string, 0, len(periods))
			for _, p := range periods {
				names = append(names, p.Name)
			}
			return configError(fmt.Errorf("unknown audit period %q (known periods: %s)", f.period, listOrNone(names)))
		}
	}

	all, err := buildStatusEntities(store, scheduleStateDir(cfg))
	if err != nil {
		return err
	}
	if f.framework != "" {
		known := knownFrameworks(all, periods)
		if !containsFold(known, f.framework) {
			return configError(fmt.Errorf("unknown framework %q (known frameworks: %s)", f.framework, listOrNone(known)))
		}
	}

	filter := lifecycle.Filter{Framework: f.framework, State: f.state, Period: period}
	for _, t := range types {
		if t != lifecycle.EntityAuditPeriod {
			filter.Types = append(filter.Types, t)
		}
	}
	var entities []lifecycle.Entity
	if len(filter.Types) > 0 {
		entities = filter.Apply(all)
	}
	summary := lifecycle.Summarize(entities)

	var shownPeriods []*lifecycle.AuditPeriod
	for _, t := range types {
		if t == lifecycle.EntityAuditPeriod {
			shownPeriods = filterPeriods(periods, f, period)
		}
	}

	report := buildStatusReport(entityTypes, f, entities, shownPeriods, summary)
	if f.asJSON {
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	}
	printStatusReport(cmd, report)
	return nil
}

func loadStatusPeriods(cfg *config.Config) ([]*lifecycle.AuditPeriod, error) {
	stateDir := scheduleStateDir(cfg)
	if _, err := scheduler.LoadAuditPeriods(cfg.Lifecycle.AuditPeriods, stateDir, time.Now().UTC()); err != nil {
		return nil, configError(fmt.Errorf("loading audit periods: %w", err))
	}
	periods, err := lifecycle.NewPeriodStore(stateDir).List()
	if err != nil {
		return nil, fmt.Errorf("listing audit periods: %w", err)
	}
	return periods, nil
}

func filterPeriods(periods []*lifecycle.AuditPeriod, f statusFilters, period *lifecycle.AuditPeriod) []*lifecycle.AuditPeriod {
	var out []*lifecycle.AuditPeriod
	for _, p := range periods {
		if period != nil && p != period {
			continue
		}
		if f.framework != "" && !strings.EqualFold(p.Framework, f.framework) {
			continue
		}
		if f.state != "" && !strings.EqualFold(string(p.State), f.state) {
			continue
		}
		out = append(out, p)
	}
	return out
}

func buildStatusReport(types []string, f statusFilters, entities []lifecycle.Entity, periods []*lifecycle.AuditPeriod, summary lifecycle.Summary) statusReport {
	var r statusReport
	r.Filters.Types = types
	r.Filters.Period, r.Filters.Framework, r.Filters.State = f.period, f.framework, f.state
	r.Entities = make([]statusEntity, 0, len(entities))
	for _, e := range entities {
		complete := e.Complete()
		r.Entities = append(r.Entities, statusEntity{
			Type: string(e.Type), Ref: e.Ref, Name: e.Name, State: string(e.State),
			Frameworks: e.Frameworks, Families: e.Families,
			Complete: &complete, Excluded: lifecycle.IsExcluded(e.Type, e.State),
		})
	}
	r.AuditPeriods = make([]statusPeriod, 0, len(periods))
	for _, p := range periods {
		r.AuditPeriods = append(r.AuditPeriods, statusPeriod{
			Name: p.Name, Framework: p.Framework, State: string(p.State),
			Start: p.Start.Format(time.RFC3339), End: p.End.Format(time.RFC3339),
		})
	}
	r.Summary = summary
	return r
}

func printStatusReport(cmd *cobra.Command, r statusReport) {
	out := cmd.OutOrStdout()
	if len(r.Entities) == 0 && len(r.AuditPeriods) == 0 {
		fmt.Fprintln(out, "No entities match the filters.")
		return
	}
	if len(r.Entities) > 0 {
		w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "TYPE\tREF\tNAME\tSTATE\tCOMPLETE")
		for _, e := range r.Entities {
			mark := "no"
			switch {
			case e.Excluded:
				mark = "excluded"
			case e.Complete != nil && *e.Complete:
				mark = "yes"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", e.Type, e.Ref, e.Name, e.State, mark)
		}
		_ = w.Flush()
		fmt.Fprintln(out)
	}
	if len(r.AuditPeriods) > 0 {
		fmt.Fprintf(out, "Audit periods (%d):\n", len(r.AuditPeriods))
		for _, p := range r.AuditPeriods {
			fmt.Fprintf(out, "  %s  state: %s  window: %s .. %s\n", p.Name, p.State, p.Start, p.End)
		}
		fmt.Fprintln(out)
	}
	printCompletionSummary(cmd, r.Summary)
}

// printCompletionSummary prints overall and per-family completion.
func printCompletionSummary(cmd *cobra.Command, s lifecycle.Summary) {
	out := cmd.OutOrStdout()
	fmt.Fprintln(out, "Completion (policy: published, control: effective, evidence task: accepted):")
	fmt.Fprintf(out, "  Overall: %s\n", formatCompletion(s.Overall))
	if len(s.Families) > 0 {
		fmt.Fprintln(out, "  By control family:")
		for _, f := range s.Families {
			fmt.Fprintf(out, "    %-8s %s\n", f.Family, formatCompletion(f.Completion))
		}
	}
}

func formatCompletion(c lifecycle.Completion) string {
	if c.Total == 0 {
		if c.Excluded > 0 {
			return fmt.Sprintf("n/a (0 in scope, %d excluded)", c.Excluded)
		}
		return "n/a (0 in scope)"
	}
	s := fmt.Sprintf("%.1f%% (%d of %d)", c.Percent, c.Complete, c.Total)
	if c.Excluded > 0 {
		s += fmt.Sprintf(", %d excluded", c.Excluded)
	}
	return s
}

// buildStatusEntities reads policies, controls, and evidence tasks from storage
// and links them so an audit period naming tasks can scope controls and policies.
//
// Lifecycle state comes from <data_dir>/.state/lifecycle_state.yaml, falling
// back to a lifecycle_state in the entity's own JSON. A corrupt state file is an
// error, never an empty state.
func buildStatusEntities(store *storage.Storage, stateDir string) ([]lifecycle.Entity, error) {
	states, err := lifecycle.NewEntityStateStore(stateDir).Load()
	if err != nil {
		return nil, err
	}
	policies, err := store.GetAllPolicies()
	if err != nil {
		return nil, fmt.Errorf("loading policies: %w", err)
	}
	controls, err := store.GetAllControls()
	if err != nil {
		return nil, fmt.Errorf("loading controls: %w", err)
	}
	tasks, err := store.GetAllEvidenceTasks()
	if err != nil {
		return nil, fmt.Errorf("loading evidence tasks: %w", err)
	}
	return assembleStatusEntities(states, policies, controls, tasks), nil
}

// assembleStatusEntities is the pure core of buildStatusEntities. Synced data
// links entities from either side (a control lists its tasks, a task lists its
// controls and policies, a policy lists its controls), by ID or by reference,
// so every link is resolved against indexes and applied in both directions.
func assembleStatusEntities(states *lifecycle.EntityStateFile, policies []domain.Policy, controls []domain.Control, tasks []domain.EvidenceTask) []lifecycle.Entity {
	polSM, ctlSM, taskSM := lifecycle.NewPolicyStateMachine(), lifecycle.NewControlStateMachine(), lifecycle.NewEvidenceTaskStateMachine()

	ctlEntities := make([]lifecycle.Entity, len(controls))
	ctlByKey := map[string]int{}
	for i, c := range controls {
		ref := firstNonEmpty(c.ReferenceID, c.ID)
		ctlEntities[i] = lifecycle.Entity{
			Type: lifecycle.EntityControl, Ref: ref, Name: c.Name,
			State:      states.Effective(lifecycle.EntityControl, lifecycle.EntityKey(c.ID, c.ReferenceID), c.LifecycleState, ctlSM),
			Frameworks: controlFrameworks(c),
			Families:   []string{lifecycle.ControlFamily(ref)},
		}
		for _, k := range nonEmpty(c.ID, c.ReferenceID) {
			ctlByKey[strings.ToLower(k)] = i
		}
	}
	polEntities := make([]lifecycle.Entity, len(policies))
	polByKey := map[string]int{}
	for i, p := range policies {
		polEntities[i] = lifecycle.Entity{
			Type: lifecycle.EntityPolicy, Ref: firstNonEmpty(p.ReferenceID, p.ID), Name: p.Name,
			State:      states.Effective(lifecycle.EntityPolicy, lifecycle.EntityKey(p.ID, p.ReferenceID), p.LifecycleState, polSM),
			Frameworks: nonEmpty(p.Framework),
		}
		for _, k := range nonEmpty(p.ID, p.ReferenceID) {
			polByKey[strings.ToLower(k)] = i
		}
	}
	taskEntities := make([]lifecycle.Entity, len(tasks))
	taskByKey := map[string]int{}
	for i, t := range tasks {
		taskEntities[i] = lifecycle.Entity{
			Type: lifecycle.EntityEvidenceTask, Ref: firstNonEmpty(t.ReferenceID, t.ID), Name: t.Name,
			State:      states.Effective(lifecycle.EntityEvidenceTask, lifecycle.EntityKey(t.ID, t.ReferenceID), t.LifecycleState, taskSM),
			Frameworks: taskFrameworks(t), TaskKeys: nonEmpty(t.ID, t.ReferenceID),
		}
		taskEntities[i].AcceptedBefore = taskEntities[i].State != lifecycle.EvidenceAccepted &&
			states.EverReached(lifecycle.EntityEvidenceTask, lifecycle.EntityKey(t.ID, t.ReferenceID), lifecycle.EvidenceAccepted, lifecycle.EvidenceRejected)
		for _, k := range nonEmpty(t.ID, t.ReferenceID) {
			taskByKey[lifecycle.CanonicalTaskKey(k)] = i
		}
	}

	lookup := func(idx map[string]int, keys ...string) (int, bool) {
		for _, k := range keys {
			if k == "" {
				continue
			}
			if i, ok := idx[strings.ToLower(k)]; ok {
				return i, true
			}
		}
		return 0, false
	}
	linkTaskControl := func(ti, ci int) {
		taskEntities[ti].Families = appendUnique(taskEntities[ti].Families, ctlEntities[ci].Families...)
		ctlEntities[ci].TaskKeys = appendUnique(ctlEntities[ci].TaskKeys, taskEntities[ti].TaskKeys...)
	}

	for ti, t := range tasks {
		for _, ck := range t.Controls {
			if ci, ok := lookup(ctlByKey, ck); ok {
				linkTaskControl(ti, ci)
			}
		}
		for _, rc := range t.RelatedControls {
			if ci, ok := lookup(ctlByKey, rc.ID, rc.ReferenceID); ok {
				linkTaskControl(ti, ci)
			}
		}
		for _, pk := range t.Policies {
			if pi, ok := lookup(polByKey, pk); ok {
				polEntities[pi].TaskKeys = appendUnique(polEntities[pi].TaskKeys, taskEntities[ti].TaskKeys...)
			}
		}
		for _, rp := range t.RelatedPolicies {
			if pi, ok := lookup(polByKey, rp.ID, rp.ReferenceID); ok {
				polEntities[pi].TaskKeys = appendUnique(polEntities[pi].TaskKeys, taskEntities[ti].TaskKeys...)
			}
		}
	}
	for ci, c := range controls {
		for _, rt := range c.RelatedEvidenceTasks {
			var ti int
			var ok bool
			for _, k := range nonEmpty(rt.ID, rt.ReferenceID) {
				if ti, ok = taskByKey[lifecycle.CanonicalTaskKey(k)]; ok {
					break
				}
			}
			if ok {
				linkTaskControl(ti, ci)
			} else {
				// A task not in storage still scopes the control by its own keys.
				ctlEntities[ci].TaskKeys = appendUnique(ctlEntities[ci].TaskKeys, nonEmpty(rt.ID, rt.ReferenceID)...)
			}
		}
	}
	// A policy that lists controls is in scope wherever those controls are.
	for pi, p := range policies {
		for _, pc := range p.Controls {
			if ci, ok := lookup(ctlByKey, pc.ID, pc.ReferenceID); ok {
				polEntities[pi].TaskKeys = appendUnique(polEntities[pi].TaskKeys, ctlEntities[ci].TaskKeys...)
			}
		}
	}
	for i := range taskEntities {
		sort.Strings(taskEntities[i].Families)
	}

	out := make([]lifecycle.Entity, 0, len(polEntities)+len(ctlEntities)+len(taskEntities))
	out = append(out, polEntities...)
	out = append(out, ctlEntities...)
	out = append(out, taskEntities...)
	return out
}

func controlFrameworks(c domain.Control) []string {
	fw := nonEmpty(c.Framework)
	for _, fc := range c.FrameworkCodes {
		fw = appendUnique(fw, nonEmpty(fc.Framework)...)
	}
	return fw
}

func taskFrameworks(t domain.EvidenceTask) []string {
	fw := nonEmpty(t.Framework)
	for _, fc := range t.FrameworkCodes {
		fw = appendUnique(fw, nonEmpty(fc.Framework)...)
	}
	return fw
}

func knownFrameworks(entities []lifecycle.Entity, periods []*lifecycle.AuditPeriod) []string {
	var out []string
	for _, e := range entities {
		for _, f := range e.Frameworks {
			if !containsFold(out, f) {
				out = append(out, f)
			}
		}
	}
	for _, p := range periods {
		if p.Framework != "" && !containsFold(out, p.Framework) {
			out = append(out, p.Framework)
		}
	}
	sort.Strings(out)
	return out
}

func containsFold(list []string, want string) bool {
	for _, v := range list {
		if strings.EqualFold(v, want) {
			return true
		}
	}
	return false
}

func listOrNone(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	return strings.Join(items, ", ")
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func nonEmpty(vals ...string) []string {
	var out []string
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			out = append(out, strings.TrimSpace(v))
		}
	}
	return out
}

func appendUnique(list []string, vals ...string) []string {
	for _, v := range vals {
		if !containsFold(list, v) {
			list = append(list, v)
		}
	}
	return list
}
