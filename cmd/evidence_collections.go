// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"fmt"
	"strings"

	"github.com/grctool/grctool/internal/requests"
	"github.com/spf13/cobra"
)

func init() {
	cmd := &cobra.Command{
		Use:   "collections",
		Short: "List stored collections for a request or a task",
		Long: `List package collection records in period order.

Each row is the collection window, when it was collected, the tool that
ran, whether a summary is stored, and the file formats in the window. This command does not collect,
evaluate, submit, or call a model.`,
		RunE: runEvidenceCollections,
	}
	cmd.Flags().String("task", "", "evidence task reference")
	cmd.Flags().String("request", "", "auditor request id")
	cmd.Flags().String("output", "table", "output format: table or json")
	evidenceCmd.AddCommand(cmd)
}

func runEvidenceCollections(cmd *cobra.Command, _ []string) error {
	cfg, _, cat, tasks, err := loadRequestContext()
	if err != nil {
		return exitCoded(cmd, 2, err)
	}
	taskRef, _ := cmd.Flags().GetString("task")
	requestID, _ := cmd.Flags().GetString("request")
	taskRef = strings.TrimSpace(taskRef)
	requestID = strings.TrimSpace(requestID)
	if (taskRef == "") == (requestID == "") {
		return exitCoded(cmd, 2, fmt.Errorf("pass exactly one of --task or --request"))
	}
	var refs []string
	if requestID != "" {
		req, findErr := cat.Find(requestID)
		if findErr != nil {
			return findErr
		}
		refs = append(refs, req.TaskRefs...)
	} else {
		found := false
		for _, task := range tasks {
			if task.Reference == taskRef {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("task %s not found", taskRef)
		}
		refs = []string{taskRef}
	}
	cols, err := requests.LoadCollections(cfg.Storage.DataDir)
	if err != nil {
		return exitCoded(cmd, 2, err)
	}
	rows := collectionRows(cols.ForTasks(refs))
	if wantJSON(cmd) {
		return writeJSON(cmd.OutOrStdout(), rows)
	}
	var table [][]string
	for _, row := range rows {
		table = append(table, []string{row.TaskRef, row.Period, row.CollectedAt, row.Tool, row.Summary, row.Format})
	}
	printTable(cmd.OutOrStdout(), "TASK\tPERIOD\tCOLLECTED_AT\tTOOL\tSUMMARY\tFORMAT", table)
	return nil
}

type collectionRow struct {
	TaskRef     string `json:"task_ref"`
	Period      string `json:"period"`
	CollectedAt string `json:"collected_at"`
	Tool        string `json:"tool"`
	Summary     string `json:"summary"`
	Format      string `json:"format"`
}

func collectionRows(recs []requests.Collection) []collectionRow {
	rows := []collectionRow{}
	for _, rec := range recs {
		summary := "missing"
		if strings.TrimSpace(rec.Summary) != "" {
			summary = "present"
		}
		collected := ""
		if !rec.CollectedAt.IsZero() {
			collected = rec.CollectedAt.UTC().Format("2006-01-02T15:04:05Z")
		}
		tools := rec.Tools
		if len(tools) == 0 {
			for _, run := range rec.ToolRuns {
				tools = append(tools, run.Name)
			}
		}
		rows = append(rows, collectionRow{
			TaskRef:     rec.TaskRef,
			Period:      rec.Window,
			CollectedAt: collected,
			Tool:        strings.Join(tools, ","),
			Summary:     summary,
			Format:      strings.Join(rec.Formats, ","),
		})
	}
	return rows
}
