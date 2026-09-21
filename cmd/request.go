// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"fmt"
	"time"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/registry"
	"github.com/grctool/grctool/internal/requests"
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
		Short: "Show uncovered requests, covered requests, and unused tasks",
		RunE:  runRequestCoverage,
	}
	coverage.Flags().String("period", "", "audit period")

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
	_ = taskAdd.MarkFlagRequired("for")
	_ = taskAdd.MarkFlagRequired("name")
	taskEdit := &cobra.Command{
		Use:   "edit <task-ref>",
		Short: "Change a task's local name or collection interval",
		Args:  cobra.ExactArgs(1),
		RunE:  runRequestTaskEdit,
	}
	taskEdit.Flags().String("name", "", "replacement name")
	taskEdit.Flags().String("interval", "", "replacement collection interval")
	task.AddCommand(taskAdd, taskEdit)

	cmd.AddCommand(list, add, edit, remove, mapCmd, unmap, coverage, suggest, task)
	return cmd
}

func init() {
	rootCmd.AddCommand(newRequestCmd())
}

func runRequestList(cmd *cobra.Command, _ []string) error {
	cfg, _, cat, _, err := loadRequestContext()
	if err != nil {
		return err
	}
	period, err := resolvePeriod(cmd, cfg)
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
	cfg, _, cat, _, err := loadRequestContext()
	if err != nil {
		return err
	}
	period, err := resolvePeriod(cmd, cfg)
	if err != nil {
		return exitCoded(cmd, 2, err)
	}
	statement, _ := cmd.Flags().GetString("statement")
	notes, _ := cmd.Flags().GetString("notes")
	req, err := cat.Add(period, statement, notes)
	if err != nil {
		return err
	}
	if err := saveCatalog(cfg.Storage.DataDir, cat); err != nil {
		return err
	}
	return writeJSON(cmd.OutOrStdout(), req)
}

func runRequestEdit(cmd *cobra.Command, args []string) error {
	cfg, _, cat, _, err := loadRequestContext()
	if err != nil {
		return err
	}
	statement, _ := cmd.Flags().GetString("statement")
	notes, _ := cmd.Flags().GetString("notes")
	req, err := cat.Edit(args[0], statement, notes, cmd.Flags().Changed("notes"))
	if err != nil {
		return err
	}
	if err := saveCatalog(cfg.Storage.DataDir, cat); err != nil {
		return err
	}
	return writeJSON(cmd.OutOrStdout(), req)
}

func runRequestRemove(cmd *cobra.Command, args []string) error {
	cfg, _, cat, _, err := loadRequestContext()
	if err != nil {
		return err
	}
	req, err := cat.Remove(args[0])
	if err != nil {
		return err
	}
	if err := saveCatalog(cfg.Storage.DataDir, cat); err != nil {
		return err
	}
	return writeJSON(cmd.OutOrStdout(), req)
}

func runRequestMap(cmd *cobra.Command, args []string) error {
	return mutateMapping(cmd, args, true)
}

func runRequestUnmap(cmd *cobra.Command, args []string) error {
	return mutateMapping(cmd, args, false)
}

func mutateMapping(cmd *cobra.Command, args []string, link bool) error {
	cfg, store, cat, _, err := loadRequestContext()
	if err != nil {
		return err
	}
	all, err := store.GetAllEvidenceTasks()
	if err != nil {
		return err
	}
	if findEvidenceTask(all, args[1]) == nil {
		return fmt.Errorf("task %s not found", args[1])
	}
	var req requests.Request
	if link {
		req, err = cat.Map(args[0], args[1])
	} else {
		req, err = cat.Unmap(args[0], args[1])
	}
	if err != nil {
		return err
	}
	if err := saveCatalog(cfg.Storage.DataDir, cat); err != nil {
		return err
	}
	return writeJSON(cmd.OutOrStdout(), req)
}

func runRequestCoverage(cmd *cobra.Command, _ []string) error {
	cfg, _, cat, tasks, err := loadRequestContext()
	if err != nil {
		return err
	}
	period, err := resolvePeriod(cmd, cfg)
	if err != nil {
		return exitCoded(cmd, 2, err)
	}
	cov := requests.Cover(period, cat, tasks)
	if wantJSON(cmd) {
		return writeJSON(cmd.OutOrStdout(), cov)
	}
	var table [][]string
	for _, req := range cov.Uncovered {
		table = append(table, []string{"uncovered", req.ID, req.Statement})
	}
	for _, item := range cov.Covered {
		table = append(table, []string{"covered", item.Request.ID, fmt.Sprint(item.TaskRefs)})
	}
	for _, task := range cov.Unused {
		table = append(table, []string{"unused", task.Reference, task.Name})
	}
	printTable(cmd.OutOrStdout(), "STATUS\tID\tDETAIL", table)
	return nil
}

func runRequestSuggest(cmd *cobra.Command, _ []string) error {
	cfg, _, cat, tasks, err := loadRequestContext()
	if err != nil {
		return err
	}
	period, err := resolvePeriod(cmd, cfg)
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
	cfg, store, cat, _, err := loadRequestContext()
	if err != nil {
		return err
	}
	requestID, _ := cmd.Flags().GetString("for")
	name, _ := cmd.Flags().GetString("name")
	interval, _ := cmd.Flags().GetString("interval")
	if _, err := cat.Find(requestID); err != nil {
		return err
	}
	reg := registry.NewEvidenceTaskRegistry(cfg.Storage.DataDir)
	if err := reg.LoadRegistry(); err != nil {
		return err
	}
	task := &domain.EvidenceTask{
		ID:                 fmt.Sprintf("local-%d", time.Now().UTC().UnixNano()),
		Name:               name,
		CollectionInterval: interval,
	}
	task.ReferenceID = reg.RegisterTask(task)
	if err := reg.SaveRegistry(); err != nil {
		return err
	}
	task.ExternalIDs = nil
	if err := store.SaveEvidenceTask(task); err != nil {
		return err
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
	_, store, _, _, err := loadRequestContext()
	if err != nil {
		return err
	}
	all, err := store.GetAllEvidenceTasks()
	if err != nil {
		return err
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
	if err := store.SaveEvidenceTask(task); err != nil {
		return err
	}
	return writeJSON(cmd.OutOrStdout(), map[string]string{
		"task_ref": task.ReferenceID,
		"name":     task.Name,
		"interval": task.CollectionInterval,
	})
}
