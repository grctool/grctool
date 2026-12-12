// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package accountablehq

import "github.com/grctool/grctool/internal/domain"

// MergePull applies the fields AccountableHQ's answer carried to the current
// local record. A field it left out keeps its local value. Everything else the
// record has, links included, AccountableHQ says nothing about and stays as it
// is. It implements the sync engine's PullMerger.
func (p *AccountableHQSyncProvider) MergePull(local, remote any) (any, []string) {
	take := func(answered map[string]bool, name string, to *string, value string) {
		if answered == nil || answered[name] {
			*to = value
		}
	}
	switch l := local.(type) {
	case *domain.Policy:
		r := remote.(*domain.Policy)
		merged := *l
		take(r.Answered, "title", &merged.Name, r.Name)
		take(r.Answered, "content", &merged.Content, r.Content)
		take(r.Answered, "status", &merged.Status, r.Status)
		take(r.Answered, "category", &merged.Category, r.Category)
		merged.VersionNum, merged.Version = r.VersionNum, r.Version
		// The engine restores an empty owner or approval unless AccountableHQ
		// reported it as empty.
		merged.Owner, merged.ApprovalStatus, merged.LastApprovedAt = r.Owner, r.ApprovalStatus, r.LastApprovedAt
		if !r.UpdatedAt.IsZero() {
			merged.UpdatedAt = r.UpdatedAt
		}
		merged.ExternalIDs, merged.SyncMetadata = r.ExternalIDs, r.SyncMetadata
		return &merged, nil
	case *domain.Control:
		r := remote.(*domain.Control)
		merged := *l
		take(r.Answered, "name", &merged.Name, r.Name)
		take(r.Answered, "description", &merged.Description, r.Description)
		take(r.Answered, "status", &merged.Status, r.Status)
		take(r.Answered, "category", &merged.Category, r.Category)
		take(r.Answered, "framework", &merged.Framework, r.Framework)
		merged.ExternalIDs, merged.SyncMetadata = r.ExternalIDs, r.SyncMetadata
		return &merged, nil
	case *domain.EvidenceTask:
		r := remote.(*domain.EvidenceTask)
		merged := *l
		take(r.Answered, "title", &merged.Name, r.Name)
		take(r.Answered, "description", &merged.Description, r.Description)
		take(r.Answered, "status", &merged.Status, r.Status)
		take(r.Answered, "category", &merged.Category, r.Category)
		if !r.UpdatedAt.IsZero() {
			merged.UpdatedAt = r.UpdatedAt
		}
		merged.ExternalIDs, merged.SyncMetadata = r.ExternalIDs, r.SyncMetadata
		return &merged, nil
	}
	return remote, nil
}
