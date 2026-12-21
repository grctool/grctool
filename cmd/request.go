// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"fmt"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/registry"
	"github.com/grctool/grctool/internal/requests"
	"github.com/grctool/grctool/internal/storage"
	"github.com/spf13/cobra"
)

func newRequestCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "request",
		Short: "Maintain auditor requests and the local evidence-task set",
		Long: `Record what an auditor asked for, map those asks onto evidence tasks,
and add local tasks where the corpus does not cover the ask.

This command does not call a provider and it does not collect evidence.
It is not "grctool evidence map" and it is not a collection tool.`,
	}
	cmd.PersistentFlags().String("output", "table", "output format: table or json")

	list := &cobra.Command{
		Use:   "list",
		Short: "List auditor requests for a period",
		RunE:  runRequestList,
	}
	list.Flags().String("period", "", "audit period (Q1-2026, Annual-2026)")

	add := &cobra.Command{
		Use:   "add",
		Short: "Add an auditor request without creating an evidence task",
		RunE:  runRequestAdd,
	}
	add.Flags().String("period", "", "audit period")
	add.Flags().String("statement", "", "what the auditor asked for")
	add.Flags().String("notes", "", "optional notes")
	_ = add.MarkFlagRequired("statement")

	edit := &cobra.Command{
		Use:   "edit <request-id>",
		Short: "Correct a request statement or notes",
		Args:  cobra.ExactArgs(1),
		RunE:  runRequestEdit,
	}
	edit.Flags().String("statement", "", "replacement statement")
	edit.Flags().String("notes", "", "replacement notes")

	remove := &cobra.Command{
		Use:   "remove <request-id>",
		Short: "Drop a request and its mappings without deleting tasks",
		Args:  cobra.ExactArgs(1),
		RunE:  runRequestRemove,
	}

	mapCmd := &cobra.Command{
		Use:   "map <request-id> <task-ref>",
		Short: "Map an existing evidence task onto a request",
		Args:  cobra.ExactArgs(2),
		RunE:  runRequestMap,
	}
	unmap := &cobra.Command{
		Use:   "unmap <request-id> <task-ref>",
		Short: "Remove one mapping",
		Args:  cobra.ExactArgs(2),
		RunE:  runRequestUnmap,
	}

	coverage := &cobra.Command{
		Use:   "coverage",
		Short: "Show which requests have a task and evidence, and unused tasks",
		Long: `Show what is still missing for the requests of an audit period.

  uncovered            no task is mapped to the request
  mapped, no evidence  no mapped task has evidence
  partly covered       some mapped tasks have evidence; the others are named
  covered              every mapped task has evidence
  unused               a task that no request of the period uses

Evidence is looked for where evidence update and evidence package look for it:
in the current window of each task's collection interval, or in the one given
with --window. Any evidence file counts, also one in .submitted/ or archive/.
Its quality is not judged; evidence review shows the score.

In JSON, Covered lists every request with a task. Status says which of the last
three it is, and Tasks says it for each task. This command writes nothing.`,
		RunE: runRequestCoverage,
	}
	coverage.Flags().String("period", "", "audit period")
	coverage.Flags().String("window", "", "look in this window for every task instead of each task's current window")

	suggest := &cobra.Command{
		Use:   "suggest",
		Short: "Suggest task matches without recording them",
		RunE:  runRequestSuggest,
	}
	suggest.Flags().String("period", "", "audit period")

	task := &cobra.Command{Use: "task", Short: "Add or edit a local evidence task"}
	taskAdd := &cobra.Command{
		Use:   "add",
		Short: "Allocate a local evidence task and map it to a request",
		RunE:  runRequestTaskAdd,
	}
	taskAdd.Flags().String("for", "", "request id the new task answers")
	taskAdd.Flags().String("name", "", "task name")
	taskAdd.Flags().String("interval", "quarterly", "collection interval")
	taskAdd.Flags().StringArray("control", nil, "control reference the task supports (repeatable)")
	taskAdd.Flags().String("framework", "", "framework (SOC2, ISO27001, ...)")
	_ = taskAdd.MarkFlagRequired("for")
	_ = taskAdd.MarkFlagRequired("name")
	taskEdit := &cobra.Command{
		Use:   "edit <task-ref>",
		Short: "Change a task's local name, collection interval or framework",
		Args:  cobra.ExactArgs(1),
		RunE:  runRequestTaskEdit,
	}
	taskEdit.Flags().String("name", "", "replacement name")
	taskEdit.Flags().String("interval", "", "replacement collection interval")
	taskEdit.Flags().String("framework", "", "set or correct the framework")
	task.AddCommand(taskAdd, taskEdit)

	cmd.AddCommand(list, add, edit, remove, mapCmd, unmap, coverage, suggest, task)
	return cmd
}

func init() {
	rootCmd.AddCommand(newRequestCmd())
}

func runRequestList(cmd *cobra.Command, _ []string) error {
	_, _, cat, _, err := loadRequestContext()
	if err != nil {
		return err
	}
	period, err := explicitPeriod(cmd)
	if err != nil {
		return exitCoded(cmd, 2, err)
	}
	rows := cat.InPeriod(period)
	if wantJSON(cmd) {
		return writeJSON(cmd.OutOrStdout(), rows)
	}
	var table [][]string
	for _, req := range rows {
		table = append(table, []string{req.ID, req.Statement, fmt.Sprint(req.TaskRefs)})
	}
	printTable(cmd.OutOrStdout(), "ID\tSTATEMENT\tTASKS", table)
	return nil
}

func runRequestAdd(cmd *cobra.Command, _ []string) error {
	return mutateCatalog(cmd, func(cfg *config.Config, _ *storage.Storage, cat *requests.Catalog) (any, error) {
		period, err := resolvePeriod(cmd, cfg)
		if err != nil {
			return nil, exitCoded(cmd, 2, err)
		}
		statement, _ := cmd.Flags().GetString("statement")
		notes, _ := cmd.Flags().GetString("notes")
		return cat.Add(period, statement, notes)
	})
}

func runRequestEdit(cmd *cobra.Command, args []string) error {
	return mutateCatalog(cmd, func(_ *config.Config, _ *storage.Storage, cat *requests.Catalog) (any, error) {
		statement, _ := cmd.Flags().GetString("statement")
		notes, _ := cmd.Flags().GetString("notes")
		return cat.Edit(args[0], statement, notes, cmd.Flags().Changed("notes"))
	})
}

func runRequestRemove(cmd *cobra.Command, args []string) error {
	return mutateCatalog(cmd, func(_ *config.Config, _ *storage.Storage, cat *requests.Catalog) (any, error) {
		return cat.Remove(args[0])
	})
}

func runRequestMap(cmd *cobra.Command, args []string) error {
	return mutateMapping(cmd, args, true)
}

func runRequestUnmap(cmd *cobra.Command, args []string) error {
	return mutateMapping(cmd, args, false)
}

func mutateMapping(cmd *cobra.Command, args []string, link bool) error {
	return mutateCatalog(cmd, func(_ *config.Config, store *storage.Storage, cat *requests.Catalog) (any, error) {
		all, err := store.GetAllEvidenceTasks()
		if err != nil {
			return nil, err
		}
		taskRef := canonicalEvidenceTaskRef(all, args[1])
		if taskRef == "" {
			return nil, fmt.Errorf("task %s not found", args[1])
		}
		if link {
			return cat.Map(args[0], taskRef)
		}
		return cat.Unmap(args[0], taskRef)
	})
}

// mutateCatalog changes the request catalog while holding the data-directory
// lock, which request task add and the allocator also use. The catalog is read
// after the lock is taken and written before it is released, so parallel runs
// each see the previous run's result. Nothing under the lock calls a network
// service or runs a tool, and no second lock is taken.
func mutateCatalog(cmd *cobra.Command, change func(*config.Config, *storage.Storage, *requests.Catalog) (any, error)) error {
	cfg, _, _, _, err := loadRequestContext()
	if err != nil {
		return err
	}
	var result any
	err = withDataLock(cfg.Storage.DataDir, func() error {
		cfg, store, cat, _, loadErr := loadRequestContext()
		if loadErr != nil {
			return loadErr
		}
		if result, loadErr = change(cfg, store, &cat); loadErr != nil {
			return loadErr
		}
		return saveCatalog(cfg.Storage.DataDir, cat)
	})
	if err != nil {
		return err
	}
	return writeJSON(cmd.OutOrStdout(), result)
}

func runRequestCoverage(cmd *cobra.Command, _ []string) error {
	cfg, _, cat, tasks, err := loadRequestContext()
	if err != nil {
		return err
	}
	period, err := explicitPeriod(cmd)
	if err != nil {
		return exitCoded(cmd, 2, err)
	}
	window, _ := cmd.Flags().GetString("window")
	if cmd.Flags().Changed("window") && !requests.ValidWindow(window) {
		return exitCoded(cmd, 2, fmt.Errorf("invalid window %q", window))
	}
	cov := requests.Cover(requests.CoverageInput{
		DataDir: cfg.Storage.DataDir, Period: period, Window: window, Now: time.Now().UTC(), Catalog: cat, Tasks: tasks,
	})
	if wantJSON(cmd) {
		return writeJSON(cmd.OutOrStdout(), cov)
	}
	var table [][]string
	for _, req := range cov.Uncovered {
		table = append(table, []string{"uncovered", req.ID, req.Statement})
	}
	for _, item := range cov.Covered {
		detail := fmt.Sprint(item.TaskRefs)
		for _, task := range item.Tasks {
			if !task.HasEvidence {
				detail += "; " + task.TaskRef + ": " + task.Reason
			}
		}
		table = append(table, []string{string(item.Status), item.Request.ID, detail})
	}
	for _, task := range cov.Unused {
		table = append(table, []string{"unused", task.Reference, task.Name})
	}
	printTable(cmd.OutOrStdout(), "STATUS\tID\tDETAIL", table)
	return nil
}

func runRequestSuggest(cmd *cobra.Command, _ []string) error {
	_, _, cat, tasks, err := loadRequestContext()
	if err != nil {
		return err
	}
	period, err := explicitPeriod(cmd)
	if err != nil {
		return exitCoded(cmd, 2, err)
	}
	got := requests.Suggest(period, cat, tasks)
	if wantJSON(cmd) {
		return writeJSON(cmd.OutOrStdout(), got)
	}
	var table [][]string
	for _, item := range got {
		table = append(table, []string{item.RequestID, item.TaskRef, item.Reason})
	}
	printTable(cmd.OutOrStdout(), "REQUEST\tTASK\tREASON", table)
	return nil
}

func runRequestTaskAdd(cmd *cobra.Command, _ []string) error {
	cfg, store, _, _, err := loadRequestContext()
	if err != nil {
		return err
	}
	requestID, _ := cmd.Flags().GetString("for")
	name, _ := cmd.Flags().GetString("name")
	interval, _ := cmd.Flags().GetString("interval")
	alloc, err := registry.OpenAllocator(cfg.Storage.DataDir, store, nil)
	if err != nil {
		return err
	}
	defer alloc.Close() // the lock covers allocate, ledger save, the task file and the catalog
	// Read the catalog only now that the lock is held, so a parallel run's
	// mapping is not overwritten.
	_, _, cat, _, err := loadRequestContext()
	if err != nil {
		return err
	}
	if _, findErr := cat.Find(requestID); findErr != nil {
		return findErr
	}
	controlRefs, _ := cmd.Flags().GetStringArray("control")
	controls, err := resolveControls(store, controlRefs)
	if err != nil {
		cmd.SilenceUsage = true
		return err
	}
	framework, _ := cmd.Flags().GetString("framework")
	for _, w := range alloc.Warnings {
		fmt.Fprintln(cmd.ErrOrStderr(), "warning:", w)
	}
	reg := alloc.Tasks
	task := &domain.EvidenceTask{
		ID:                 fmt.Sprintf("local-%d", time.Now().UTC().UnixNano()),
		Name:               name,
		CollectionInterval: interval,
		Framework:          framework,
	}
	task.ReferenceID = reg.RegisterTask(task)
	if saveErr := alloc.Save(); saveErr != nil {
		return saveErr
	}
	task.ExternalIDs = nil
	if saveTaskErr := store.SaveEvidenceTask(task); saveTaskErr != nil {
		return saveTaskErr
	}
	for _, control := range controls {
		if _, linkErr := changeLinks(store, control, []*domain.EvidenceTask{task}, nil, true); linkErr != nil {
			return fmt.Errorf("task %s was created, but linking it failed: %w", task.ReferenceID, linkErr)
		}
	}
	req, err := cat.Map(requestID, task.ReferenceID)
	if err != nil {
		return err
	}
	if err := saveCatalog(cfg.Storage.DataDir, cat); err != nil {
		return err
	}
	return writeJSON(cmd.OutOrStdout(), map[string]any{"request": req, "task_ref": task.ReferenceID, "external_ids": task.ExternalIDs})
}

func runRequestTaskEdit(cmd *cobra.Command, args []string) error {
	cfg, _, _, _, err := loadRequestContext()
	if err != nil {
		return err
	}
	var out map[string]string
	err = withDataLock(cfg.Storage.DataDir, func() error {
		_, store, _, _, loadErr := loadRequestContext()
		if loadErr != nil {
			return loadErr
		}
		all, loadErr := store.GetAllEvidenceTasks()
		if loadErr != nil {
			return loadErr
		}
		task := findEvidenceTask(all, args[0])
		if task == nil {
			return fmt.Errorf("task %s not found", args[0])
		}
		if name, _ := cmd.Flags().GetString("name"); name != "" {
			task.Name = name
		}
		if interval, _ := cmd.Flags().GetString("interval"); interval != "" {
			task.CollectionInterval = interval
		}
		if framework, _ := cmd.Flags().GetString("framework"); framework != "" {
			task.Framework = framework
			task.SyncMetadata.SetByHand("framework")
		}
		if saveErr := store.SaveEvidenceTask(task); saveErr != nil {
			return saveErr
		}
		out = map[string]string{"task_ref": task.ReferenceID, "name": task.Name, "interval": task.CollectionInterval, "framework": task.Framework}
		return nil
	})
	if err != nil {
		return err
	}
	return writeJSON(cmd.OutOrStdout(), out)
}
