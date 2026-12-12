// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"fmt"
	"slices"
	"strings"

	"github.com/grctool/grctool/internal/domain"
)

// ofRecord marks issues as those of one stored record: its local reference and
// the provider IDs stored with it.
func ofRecord(issues []ValidationIssue, reference string, externalIDs map[string]string) {
	for i := range issues {
		issues[i].ofRecord = true
		issues[i].Record = reference
		issues[i].Providers = linkedProviders(externalIDs)
	}
}

// linkedProviders leaves out blank IDs, which name no record.
func linkedProviders(externalIDs map[string]string) map[string]string {
	linked := map[string]string{}
	for provider := range externalIDs {
		if id := domain.ExternalID(externalIDs, provider); id != "" {
			linked[provider] = id
		}
	}
	return linked
}

// countProviders fills in the totals by provider from the stored records and
// the issues found in them.
func (v *DataValidatorImpl) countProviders(report *ValidationReport) error {
	report.Providers = map[string]ProviderTotals{}
	count := func(linked map[string]string, add func(*ProviderTotals)) {
		if len(linked) == 0 {
			add(&report.WithoutProvider)
			return
		}
		for provider := range linked {
			totals := report.Providers[provider]
			add(&totals)
			report.Providers[provider] = totals
		}
	}
	policies, err := v.storage.GetAllPolicies()
	if err != nil {
		return err
	}
	for _, policy := range policies {
		count(linkedProviders(policy.ExternalIDs), func(t *ProviderTotals) { t.Policies++; t.Total++ })
	}
	controls, err := v.storage.GetAllControls()
	if err != nil {
		return err
	}
	for _, control := range controls {
		count(linkedProviders(control.ExternalIDs), func(t *ProviderTotals) { t.Controls++; t.Total++ })
	}
	tasks, err := v.storage.GetAllEvidenceTasks()
	if err != nil {
		return err
	}
	for _, task := range tasks {
		count(linkedProviders(task.ExternalIDs), func(t *ProviderTotals) { t.EvidenceTasks++; t.Total++ })
	}
	for _, issue := range report.Issues {
		if issue.ofRecord {
			count(issue.Providers, func(t *ProviderTotals) { t.Issues++ })
		}
	}
	return nil
}

// ProviderLines shows the totals by provider, one line each.
func (r *ValidationReport) ProviderLines() []string {
	line := func(name string, t ProviderTotals) string {
		return fmt.Sprintf("%s: %d records (%d policies, %d controls, %d evidence tasks), %d issues",
			name, t.Total, t.Policies, t.Controls, t.EvidenceTasks, t.Issues)
	}
	var names []string
	for name := range r.Providers {
		names = append(names, name)
	}
	slices.Sort(names)
	var lines []string
	for _, name := range names {
		lines = append(lines, line(name, r.Providers[name]))
	}
	return append(lines, line("without a provider", r.WithoutProvider))
}

// Text is the description with the record and its provider IDs.
func (i ValidationIssue) Text() string {
	if !i.ofRecord {
		return i.Description
	}
	var parts []string
	for provider, id := range i.Providers {
		parts = append(parts, provider+":"+id)
	}
	slices.Sort(parts)
	if len(parts) == 0 {
		parts = []string{"no provider"}
	}
	if i.Record != "" {
		parts = append([]string{i.Record}, parts...)
	}
	return i.Description + " (" + strings.Join(parts, ", ") + ")"
}
