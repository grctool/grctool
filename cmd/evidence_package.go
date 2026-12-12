// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"fmt"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/requests"
	"github.com/spf13/cobra"
)

func init() {
	cmd := &cobra.Command{
		Use:   "package",
		Short: "Answer an auditor request list with an annotated list and a zip",
		Long: `Build the response to an auditor's list from evidence that is already
collected. The response is the list plus an included_summary column, and a
zip with one folder per requested item. Each folder holds a description and
a copy of the raw evidence. A request that is on the list more than once has a
folder for each row; the repeats end in _2, _3 and so on.

The annotated list is written beside the zip, with the same name ending in
.csv. Both are written only when both can be, and neither may be the --from
file or lie in the data folder. Every row of --from needs as many cells as the
header.

This command does not collect, evaluate, submit, or call a model.
It takes no --framework flag.`,
		RunE: runEvidencePackage,
	}
	cmd.Flags().String("period", "", "audit period")
	cmd.Flags().String("window", "", "pack this window for every task instead of each task's current window")
	cmd.Flags().String("from", "", "original request CSV; original columns are kept")
	cmd.Flags().String("match-column", "", "CSV column that matches a request id or statement")
	cmd.Flags().String("output", "", "zip path (required unless --dry-run)")
	cmd.Flags().Bool("strict", false, "write nothing when any row has no raw data")
	cmd.Flags().Bool("dry-run", false, "print the folders and write nothing")
	evidenceCmd.AddCommand(cmd)
}

func runEvidencePackage(cmd *cobra.Command, _ []string) error {
	cfg, _, cat, tasks, err := loadRequestContext()
	if err != nil {
		return exitCoded(cmd, 2, err)
	}
	period, err := resolvePeriod(cmd, cfg)
	if err != nil {
		return exitCoded(cmd, 2, err)
	}
	window, _ := cmd.Flags().GetString("window")
	if window != "" && !requests.ValidWindow(window) {
		return exitCoded(cmd, 2, fmt.Errorf("invalid window %q", window))
	}
	from, _ := cmd.Flags().GetString("from")
	match, _ := cmd.Flags().GetString("match-column")
	output, _ := cmd.Flags().GetString("output")
	strict, _ := cmd.Flags().GetBool("strict")
	dry, _ := cmd.Flags().GetBool("dry-run")
	if output == "" && !dry {
		return exitCoded(cmd, 2, fmt.Errorf("--output is required"))
	}
	rows, err := requests.BuildPackage(requests.PackageInput{
		DataDir:     cfg.Storage.DataDir,
		Period:      period,
		Window:      window,
		Now:         time.Now().UTC(),
		Catalog:     cat,
		Tasks:       tasks,
		FromCSV:     from,
		MatchColumn: match,
		OutputZip:   output,
		Strict:      strict,
		DryRun:      dry,
	})
	if err != nil {
		code := 2
		if strings.HasPrefix(err.Error(), "strict:") {
			code = 1
		}
		return exitCoded(cmd, code, err)
	}
	var table [][]string
	for _, row := range rows {
		raw := "no"
		if len(row.RawFiles) > 0 {
			raw = "yes"
		}
		table = append(table, []string{row.Folder, raw, row.Summary})
	}
	printTable(cmd.OutOrStdout(), "FOLDER\tRAW\tSUMMARY", table)
	return nil
}
