// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package sync

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/interfaces"
)

// ScopedProvider allows a complete inventory to include records that should
// take no part in a particular sync.
type ScopedProvider interface {
	IncludesLocal(entity any) bool
	IncludesRemote(entityType string) bool
}

// RecordKeyProvider interprets stored links from versions with different IDs.
type RecordKeyProvider interface {
	SyncExternalID(entity any) string
}

// PullMerger applies the parts a provider carries onto the current local
// record. It reports local template variables the pull would discard.
type PullMerger interface {
	MergePull(local, remote any) (merged any, lost []string)
}

// LegacyBaselineProvider can verify a local record from historical data.
type LegacyBaselineProvider interface {
	LegacyLocalUnchanged(ctx context.Context, entity any, externalID string) bool
}

func (c *cycle) externalID(entity any) string {
	if provider, ok := c.sp.(RecordKeyProvider); ok {
		return strings.TrimSpace(provider.SyncExternalID(entity))
	}
	return domain.ExternalID(partsOf(entity).externalIDs, c.name)
}

func (c *cycle) includes(entity any, kind string) bool {
	scope, ok := c.sp.(ScopedProvider)
	return !ok || scope.IncludesRemote(kind) && (entity == nil || scope.IncludesLocal(entity))
}

func (c *cycle) mergePull(change interfaces.ChangeEntry, local, remote any) (any, []string, error) {
	if local == nil {
		return remote, nil, nil
	}
	if provider, ok := c.sp.(interface {
		MergePullWithBaseline(any, any, map[string]string) (any, []string, error)
	}); ok {
		if state := c.states[stateKey(change.EntityType, change.EntityID)]; state != nil && state.Fields != nil {
			return provider.MergePullWithBaseline(local, remote, state.remoteFields())
		}
	}
	if provider, ok := c.sp.(PullMerger); ok {
		merged, lost := provider.MergePull(local, remote)
		return merged, lost, nil
	}
	return remote, nil, nil
}

func (c *cycle) inventoryRecord(ctx context.Context, kind, id string) (*RemoteRecord, error) {
	if provider, ok := c.sp.(interface {
		InventoryRecord(context.Context, string, string) (*RemoteRecord, error)
	}); ok {
		return provider.InventoryRecord(ctx, kind, id)
	}
	return c.fields.RemoteRecord(ctx, kind, id)
}

type remotePresenceProvider interface {
	CheckRemotePresence(context.Context, string, string) (state string, exists bool, err error)
}

func RemotePresenceMessage(provider, state string) string {
	system := provider
	switch provider {
	case "gdrive":
		system = "Drive"
	case "accountablehq":
		system = "AccountableHQ"
	}
	switch state {
	case "trashed":
		return "document is trashed in Drive; restore it or explicitly unlink it"
	case "not_found":
		return "document was not found in Drive; check its ID and access before unlinking"
	case "no_access":
		return "no access to document in Drive; check its sharing permissions"
	case "empty":
		return fmt.Sprintf("%s returned an entirely empty listing; check access and permissions before treating any links as deleted", system)
	}
	return fmt.Sprintf("deleted in %s; to publish again, run grctool sync provider %s --unlink <reference> --retry-create <reference>", system, provider)
}

// reportMissing only uses a successful complete inventory. An entirely empty
// inventory cannot distinguish a permission change from mass deletion.
func (c *cycle) reportMissing(ctx context.Context, changes *interfaces.ChangeSet) {
	if !c.tracking() {
		return
	}
	entries := changes.Changes
	for _, kind := range changes.Partial {
		reason := changes.PartialReasons[kind]
		if reason == "" {
			reason = c.name + " did not confirm the full inventory"
		}
		c.result.Notes = append(c.result.Notes, fmt.Sprintf(
			"the %s listing may be incomplete: %s; no %s is reported as deleted from it", kind, reason, kind))
	}
	seen := make(map[string]bool, len(entries))
	for _, entry := range entries {
		seen[stateKey(entry.EntityType, entry.EntityID)] = true
	}
	for _, key := range slices.Sorted(maps.Keys(c.linked)) {
		kind, id, _ := strings.Cut(key, "/")
		local := c.load(kind, id)
		if local == nil || !c.includes(local, kind) || c.skip[key] || !seen[key] && slices.Contains(changes.Partial, kind) {
			continue
		}
		parts := partsOf(local)
		state := ""
		if !seen[key] {
			if provider, ok := c.sp.(remotePresenceProvider); ok {
				status, exists, err := provider.CheckRemotePresence(ctx, kind, id)
				if err != nil {
					c.fail(kind, parts.id, err)
					c.skip[key] = true
					continue
				}
				state = status
				if exists {
					changes.Changes = append(changes.Changes, interfaces.ChangeEntry{
						EntityType: kind, EntityID: id, ChangeType: "updated",
					})
					c.listed[key], seen[key] = true, true
				}
			}
			if !seen[key] {
				if state == "" {
					state = "deleted"
					if len(seen) == 0 {
						state = "empty"
					}
				}
				c.skip[key] = true
				c.fail(kind, parts.id, fmt.Errorf("%s %s (%s): %s", kind, parts.title, parts.name(), RemotePresenceMessage(c.name, state)))
			}
		}
		meta := *parts.meta
		if c.o.preview || meta == nil && state == "" || meta != nil && meta.RemotePresence[c.name] == state {
			continue
		}
		_ = c.rewrite(kind, parts.id, local, func(entity any) {
			target := partsOf(entity).meta
			if *target == nil {
				*target = &domain.SyncMetadata{}
			}
			if state == "" {
				delete((*target).RemotePresence, c.name)
			} else {
				if (*target).RemotePresence == nil {
					(*target).RemotePresence = map[string]string{}
				}
				(*target).RemotePresence[c.name] = state
			}
		})
	}
}
