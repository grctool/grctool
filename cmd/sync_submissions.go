// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"fmt"

	"github.com/grctool/grctool/internal/adapters"
	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/interfaces"
	"github.com/grctool/grctool/internal/logger"
	tugboatProvider "github.com/grctool/grctool/internal/providers/tugboat"
	"github.com/grctool/grctool/internal/storage"
	"github.com/grctool/grctool/internal/tugboat"
	"github.com/spf13/cobra"
)

type submittedFileStats struct {
	downloadStats
	Listed int
}

func (s submittedFileStats) saved() int {
	return s.Downloaded + s.URLReferences + s.TextSubmissions
}

// syncSubmittedFiles saves what was submitted for every task the provider
// lists, with the code `evidence download` uses. The task reference comes from
// the local record. Every failure is printed and counted.
func syncSubmittedFiles(ctx context.Context, cmd *cobra.Command, cfg *config.Config, store *storage.Storage, client *tugboat.Client, log logger.Logger) submittedFileStats {
	var total submittedFileStats
	fail := func(format string, args ...any) {
		cmd.PrintErrf(format+"\n", args...)
		total.Errors++
	}
	provider := tugboatProvider.NewTugboatDataProvider(client, adapters.NewTugboatToDomain(), cfg.Tugboat.OrgID, log)
	name := provider.Name()

	remote, err := listProviderTasks(ctx, provider)
	if err != nil {
		fail("Submitted files: cannot list evidence tasks: %v", err)
		return total
	}
	local, err := store.GetAllEvidenceTasks()
	if err != nil {
		fail("Submitted files: cannot read the local evidence tasks: %v", err)
		return total
	}
	for _, listed := range remote {
		id := providerEvidenceTaskID(listed, name)
		if id == "" {
			id = listed.ID
		}
		task := localTaskFor(local, name, id)
		if task == nil || task.ReferenceID == "" {
			fail("Task %s (%q): no local record with a reference; its submitted files were not saved", id, listed.Name)
			continue
		}
		ref := task.ReferenceID
		attachments, _, err := provider.ListAttachments(ctx, id, interfaces.ListOptions{})
		if err != nil {
			fail("%s: cannot list submissions: %v", ref, err)
			continue
		}
		if len(attachments) == 0 {
			continue
		}
		total.Listed += len(attachments)
		if err := store.CheckTaskFolders(ref, ""); err != nil {
			// Nothing of this task is written, so each submission counts.
			for _, att := range attachments {
				fail("%s: %s not saved: %v", ref, attachmentLabel(att), err)
			}
			continue
		}
		stats := downloadAttachmentsWithSubmitter(ctx, cmd, cfg, store, provider, name, task, ref, attachments, "", false, "quiet")
		total.Downloaded += stats.Downloaded
		total.URLReferences += stats.URLReferences
		total.TextSubmissions += stats.TextSubmissions
		total.Skipped += stats.Skipped
		total.Withdrawn += stats.Withdrawn
		total.Errors += stats.Errors
	}
	return total
}

func listProviderTasks(ctx context.Context, provider interfaces.DataProvider) ([]domain.EvidenceTask, error) {
	const pageSize = 100
	var all []domain.EvidenceTask
	for page := 1; ; page++ {
		tasks, _, err := provider.ListEvidenceTasks(ctx, interfaces.ListOptions{Page: page, PageSize: pageSize})
		if err != nil {
			return nil, fmt.Errorf("page %d: %w", page, err)
		}
		all = append(all, tasks...)
		if len(tasks) < pageSize {
			return all, nil
		}
	}
}

func localTaskFor(tasks []domain.EvidenceTask, provider, id string) *domain.EvidenceTask {
	for i := range tasks {
		if providerEvidenceTaskID(tasks[i], provider) == id || tasks[i].ID == id {
			return &tasks[i]
		}
	}
	return nil
}
