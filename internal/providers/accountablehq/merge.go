// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package accountablehq

import "github.com/grctool/grctool/internal/domain"

// MergePull applies the fields AccountableHQ holds to the current local record.
// Everything else it has, links included, AccountableHQ says nothing about and
// stays as it is. It implements the sync engine's PullMerger.
func (p *AccountableHQSyncProvider) MergePull(local, remote any) (any, []string) {
	switch l := local.(type) {
	case *domain.Policy:
		r := remote.(*domain.Policy)
		merged := *l
		merged.Name, merged.Content, merged.Status, merged.Category = r.Name, r.Content, r.Status, r.Category
		merged.VersionNum, merged.Version = r.VersionNum, r.Version
		// The engine restores an empty owner or approval unless AccountableHQ
		// reported it as empty.
		merged.Owner, merged.ApprovalStatus, merged.LastApprovedAt = r.Owner, r.ApprovalStatus, r.LastApprovedAt
		merged.UpdatedAt = r.UpdatedAt
		merged.ExternalIDs, merged.SyncMetadata = r.ExternalIDs, r.SyncMetadata
		return &merged, nil
	case *domain.Control:
		r := remote.(*domain.Control)
		merged := *l
		merged.Name, merged.Description, merged.Status = r.Name, r.Description, r.Status
		merged.Category, merged.Framework = r.Category, r.Framework
		merged.ExternalIDs, merged.SyncMetadata = r.ExternalIDs, r.SyncMetadata
		return &merged, nil
	case *domain.EvidenceTask:
		r := remote.(*domain.EvidenceTask)
		merged := *l
		merged.Name, merged.Description, merged.Status = r.Name, r.Description, r.Status
		merged.Category, merged.UpdatedAt = r.Category, r.UpdatedAt
		merged.ExternalIDs, merged.SyncMetadata = r.ExternalIDs, r.SyncMetadata
		return &merged, nil
	}
	return remote, nil
}
