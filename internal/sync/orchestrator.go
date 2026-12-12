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

package sync

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/interfaces"
	"github.com/grctool/grctool/internal/logger"
)

// SyncOrchestrator coordinates bidirectional sync across providers.
// It drives a three-phase cycle: detect changes, resolve conflicts,
// and apply updates in both directions.
type SyncOrchestrator struct {
	registry interfaces.ProviderRegistry
	storage  interfaces.StorageService
	detector *ConflictDetector
	resolver *ConflictResolver
	logger   logger.Logger
	policy   ConflictPolicy

	// audit persists a per-run audit log. When nil, sync runs without an
	// audit trail (the orchestrator still works, but nothing is recorded).
	audit *AuditTrail
	// actor names who or what initiated the sync, recorded on every entry.
	actor string
	// direction selects which halves of the apply phase run (FEAT-002 US-6).
	// The zero value means bidirectional.
	direction SyncDirection
	// identity allocates native references for first-time imports. When nil,
	// pull still merges onto an existing local entity found by external ID.
	identity NativeIdentity
}

// NewSyncOrchestrator creates an orchestrator with the given registry,
// storage service, conflict policy, and logger.
func NewSyncOrchestrator(
	registry interfaces.ProviderRegistry,
	storage interfaces.StorageService,
	policy ConflictPolicy,
	log logger.Logger,
) *SyncOrchestrator {
	return &SyncOrchestrator{
		registry:  registry,
		storage:   storage,
		detector:  NewConflictDetector(),
		resolver:  NewConflictResolver(policy),
		logger:    log,
		policy:    policy,
		actor:     DefaultActor(),
		direction: SyncDirectionBidirectional,
	}
}

// SetAuditTrail attaches a persistent audit trail. Every sync run then writes
// a YAML audit log recording what was pulled, pushed, and how conflicts were
// resolved. Without one, sync activity is only visible in process logs.
func (o *SyncOrchestrator) SetAuditTrail(trail *AuditTrail) {
	o.audit = trail
}

// SetActor sets the actor recorded on audit entries (an operator name, or the
// name of the schedule that triggered the sync).
func (o *SyncOrchestrator) SetActor(actor string) {
	if actor != "" {
		o.actor = actor
	}
}

// SetDirection restricts the cycle to one direction (FEAT-002 US-6):
// inbound imports remote changes and writes nothing back, outbound publishes
// local entities and applies nothing locally, and bidirectional — the default —
// does both. Direction is enforced here rather than at each command so that
// every provider reaching the orchestrator obeys the same rule and the
// suppressed half is recorded in the same audit trail as the applied one.
func (o *SyncOrchestrator) SetDirection(direction SyncDirection) {
	o.direction = direction.normalize()
}

// Direction reports the direction the cycle runs in.
func (o *SyncOrchestrator) Direction() SyncDirection {
	return o.direction.normalize()
}

// SetNativeIdentity installs the binder used to allocate GRCTool-native
// references when pull imports an entity that has no local record.
func (o *SyncOrchestrator) SetNativeIdentity(identity NativeIdentity) {
	o.identity = identity
}

// DefaultActor derives an actor identity from the environment, falling back to
// "grctool" when the user cannot be determined.
func DefaultActor() string {
	for _, key := range []string{"GRCTOOL_ACTOR", "USER", "USERNAME", "LOGNAME"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
	}
	return "grctool"
}

// info and error log tolerantly: logger.WithComponent returns nil before the
// global logger is initialized, and a sync must not panic for want of a log line.
func (o *SyncOrchestrator) info(msg string, fields ...logger.Field) {
	if o.logger == nil {
		return
	}
	o.logger.Info(msg, fields...)
}

func (o *SyncOrchestrator) error(msg string, fields ...logger.Field) {
	if o.logger == nil {
		return
	}
	o.logger.Error(msg, fields...)
}

// OrchestratorResult captures the outcome of an orchestrated sync.
type OrchestratorResult struct {
	Provider      string        `json:"provider"`
	PullCount     int           `json:"pull_count"`              // entities pulled from remote to local
	PushCount     int           `json:"push_count"`              // entities pushed from local to remote
	ConflictCount int           `json:"conflict_count"`          // conflicts detected
	ResolvedCount int           `json:"resolved_count"`          // conflicts resolved
	ManualCount   int           `json:"manual_count"`            // conflicts left for manual resolution
	SkippedCount  int           `json:"skipped_count,omitempty"` // operations a one-directional run declined to apply
	Errors        []string      `json:"errors,omitempty"`
	Duration      time.Duration `json:"duration"`
}

// SyncProvider runs the detect-resolve-apply cycle for one SyncProvider.
// When an audit trail is attached, the run is recorded and persisted before
// this returns, so the trail survives the process.
func (o *SyncOrchestrator) SyncProvider(ctx context.Context, providerName string, since time.Time) (*OrchestratorResult, error) {
	runLog := o.beginRun([]string{providerName})

	result, err := o.syncProvider(ctx, providerName, since, runLog)
	if err != nil {
		if runLog != nil {
			runLog.RecordError(providerName, "", "", err.Error())
		}
		o.endRun(runLog)
		return nil, err
	}

	o.endRun(runLog)
	return result, nil
}

// SyncAll runs the detect-resolve-apply cycle for all registered SyncProviders.
// All providers share a single audit log, so one run of `sync` produces one
// audit record covering every provider it touched.
func (o *SyncOrchestrator) SyncAll(ctx context.Context, since time.Time) ([]*OrchestratorResult, error) {
	names := o.registry.ListSyncProviders()
	results := make([]*OrchestratorResult, 0, len(names))

	runLog := o.beginRun(names)

	for _, name := range names {
		res, err := o.syncProvider(ctx, name, since, runLog)
		if err != nil {
			if runLog != nil {
				runLog.RecordError(name, "", "", err.Error())
			}
			o.endRun(runLog)
			return results, fmt.Errorf("sync provider %s: %w", name, err)
		}
		results = append(results, res)

		// Persist after each provider: a failure part-way through a
		// multi-provider run must not discard the providers already synced.
		o.saveRun(runLog)
	}

	o.endRun(runLog)
	return results, nil
}

// beginRun starts an audit log for a sync run, or returns nil when no audit
// trail is attached.
func (o *SyncOrchestrator) beginRun(providers []string) *AuditLog {
	if o.audit == nil {
		return nil
	}
	return o.audit.NewAuditLog(o.actor, providers)
}

// saveRun persists the in-progress audit log without finalizing it.
func (o *SyncOrchestrator) saveRun(runLog *AuditLog) {
	if o.audit == nil || runLog == nil {
		return
	}
	runLog.Finalize()
	if err := o.audit.Save(runLog); err != nil {
		o.error("failed to save sync audit log",
			logger.Field{Key: "run_id", Value: runLog.RunID},
			logger.Field{Key: "error", Value: err.Error()},
		)
	}
}

// endRun finalizes and persists a run's audit log.
func (o *SyncOrchestrator) endRun(runLog *AuditLog) {
	o.saveRun(runLog)
}

// pullItem pairs a change to apply with the local content hash it replaces,
// so the audit trail can record before/after state for every pull.
type pullItem struct {
	entry      interfaces.ChangeEntry
	beforeHash string
}

// syncProvider runs one provider's cycle, recording into the given audit log
// (which may be nil).
func (o *SyncOrchestrator) syncProvider(ctx context.Context, providerName string, since time.Time, runLog *AuditLog) (*OrchestratorResult, error) {
	start := time.Now()
	result := &OrchestratorResult{Provider: providerName}

	// 1. Get the SyncProvider from the registry.
	sp, err := o.registry.GetSyncProvider(providerName)
	if err != nil {
		return nil, err
	}

	// Start the provider's own in-cycle audit log from empty so that only this
	// cycle's provider-side entries are harvested below.
	if src, ok := sp.(ProviderAuditSource); ok {
		src.ClearAuditLog()
	}
	defer o.harvestProviderAudit(sp, providerName, runLog)

	o.info("starting sync", logger.Field{Key: "provider", Value: providerName})

	// 2. DETECT — get remote changes since the given time.
	changeSet, err := sp.DetectChanges(ctx, since)
	if err != nil {
		return nil, fmt.Errorf("detect changes: %w", err)
	}

	// 3. For each change, load local entity and detect conflicts.
	var conflicts []Conflict
	var pullEntries []pullItem

	for _, change := range changeSet.Changes {
		localMeta := o.getLocalSyncMetadata(change.EntityType, change.EntityID, providerName)
		localHash := ""
		if localMeta != nil {
			localHash = localMeta.ContentHash[providerName]
		}

		detected := o.detector.DetectConflicts(localMeta, []interfaces.ChangeEntry{change}, providerName)
		if len(detected) == 0 {
			// In sync — nothing to do.
			continue
		}

		// Classify: remote-only and remote-changed are not true conflicts,
		// they can be pulled directly. Only both_changed and local_changed
		// require conflict resolution.
		for _, d := range detected {
			switch d.Classification {
			case ClassificationRemoteOnly, ClassificationRemoteChanged:
				pullEntries = append(pullEntries, pullItem{entry: change, beforeHash: localHash})
			default:
				conflicts = append(conflicts, d)
			}
		}
	}

	// 4. RESOLVE conflicts.
	resolutions := o.resolver.ResolveAll(conflicts)
	for _, res := range resolutions {
		result.ConflictCount++
		switch res.Winner {
		case "remote":
			// The winning side is the remote one, which means applying it
			// locally. An outbound-only run must not write local storage, so
			// the decision is recorded and left for a bidirectional run.
			if !o.direction.AllowsPull() {
				result.SkippedCount++
				runLog.recordSkipped(providerName, res.Conflict.EntityType, res.Conflict.EntityID,
					DirectionInbound, "remote won the conflict; not applied under direction=outbound")
				continue
			}
			pullEntries = append(pullEntries, pullItem{
				entry: interfaces.ChangeEntry{
					EntityType: res.Conflict.EntityType,
					EntityID:   res.Conflict.EntityID,
					ChangeType: "updated",
					Hash:       res.Conflict.RemoteHash,
					ModifiedAt: res.Conflict.RemoteModified,
				},
				beforeHash: res.Conflict.LocalHash,
			})
			result.ResolvedCount++
			runLog.recordConflictResolved(providerName, res, string(o.policy))
		case "local":
			// Local wins — push local entity to remote.
			if !o.direction.AllowsPush() {
				result.SkippedCount++
				runLog.recordSkipped(providerName, res.Conflict.EntityType, res.Conflict.EntityID,
					DirectionOutbound, "local won the conflict; not pushed under direction=inbound")
				continue
			}
			if pushErr := o.pushEntity(ctx, sp, res.Conflict.EntityType, res.Conflict.EntityID); pushErr != nil {
				result.Errors = append(result.Errors, pushErr.Error())
				runLog.recordError(providerName, res.Conflict.EntityType, res.Conflict.EntityID, pushErr.Error())
			} else {
				result.PushCount++
				runLog.recordConflictResolved(providerName, res, string(o.policy))
				runLog.recordPush(providerName, res.Conflict.EntityType, res.Conflict.EntityID,
					res.Conflict.RemoteHash, res.Conflict.LocalHash)
			}
			result.ResolvedCount++
		default:
			// Manual — mark entity as conflicted.
			result.ManualCount++
			runLog.recordConflictManual(providerName, res.Conflict.EntityType, res.Conflict.EntityID,
				res.Conflict.LocalHash, res.Conflict.RemoteHash)
		}
	}

	// 5. APPLY — pull remote changes to local storage. An outbound-only run
	// records what it saw and applies none of it.
	for _, item := range pullEntries {
		if !o.direction.AllowsPull() {
			result.SkippedCount++
			runLog.recordSkipped(providerName, item.entry.EntityType, item.entry.EntityID,
				DirectionInbound, "remote change not applied under direction=outbound")
			continue
		}
		if pullErr := o.pullEntity(ctx, sp, item.entry); pullErr != nil {
			result.Errors = append(result.Errors, pullErr.Error())
			runLog.recordError(providerName, item.entry.EntityType, item.entry.EntityID, pullErr.Error())
			continue
		}
		result.PullCount++
		runLog.recordPull(providerName, item.entry.EntityType, item.entry.EntityID, item.beforeHash, item.entry.Hash)
	}

	// 6. PUBLISH — export local entities the detect phase cannot see.
	// Detect only reports remote changes, so a locally created policy is never
	// pushed unless we walk local storage. Bidirectional (the default) must do
	// this for unpublished locals; outbound still exports the full set.
	if o.direction.AllowsPush() {
		unpublishedOnly := o.direction.normalize() != SyncDirectionOutbound
		o.publishLocalEntities(ctx, sp, providerName, result, runLog, unpublishedOnly)
	}

	result.Duration = time.Since(start)

	o.info("sync complete",
		logger.Field{Key: "provider", Value: providerName},
		logger.Field{Key: "direction", Value: o.direction.String()},
		logger.Field{Key: "pulled", Value: result.PullCount},
		logger.Field{Key: "pushed", Value: result.PushCount},
		logger.Field{Key: "conflicts", Value: result.ConflictCount},
		logger.Field{Key: "skipped", Value: result.SkippedCount},
	)

	return result, nil
}

// harvestProviderAudit moves a provider's in-cycle audit entries into the run
// log and clears them, so a provider reused across cycles does not double-report.
func (o *SyncOrchestrator) harvestProviderAudit(sp interfaces.SyncProvider, providerName string, runLog *AuditLog) {
	src, ok := sp.(ProviderAuditSource)
	if !ok {
		return
	}
	entries := src.ProviderAuditEntries()
	if runLog != nil && len(entries) > 0 {
		runLog.RecordProviderEntries(providerName, entries)
	}
	src.ClearAuditLog()
}

// getLocalSyncMetadata loads the entity from storage and returns its SyncMetadata.
// Returns nil if the entity is not found locally.
func (o *SyncOrchestrator) getLocalSyncMetadata(entityType, entityID, provider string) *domain.SyncMetadata {
	switch entityType {
	case "policy":
		p, err := o.storage.GetPolicyByExternalID(provider, entityID)
		if err != nil || p == nil {
			return nil
		}
		return p.SyncMetadata
	case "control":
		c, err := o.storage.GetControlByExternalID(provider, entityID)
		if err != nil || c == nil {
			return nil
		}
		return c.SyncMetadata
	case "evidence_task":
		et, err := o.storage.GetEvidenceTaskByExternalID(provider, entityID)
		if err != nil || et == nil {
			return nil
		}
		return et.SyncMetadata
	default:
		return nil
	}
}

// pullEntity fetches an entity from the remote provider and saves it to local
// storage. If a local record is already mapped via ExternalIDs, remote content
// is copied onto that record and the native ID / reference are kept. New
// entities allocate a native reference through NativeIdentity when attached.
func (o *SyncOrchestrator) pullEntity(ctx context.Context, sp interfaces.SyncProvider, change interfaces.ChangeEntry) error {
	now := time.Now()
	providerName := sp.Name()

	switch change.EntityType {
	case "policy":
		remote, err := sp.GetPolicy(ctx, change.EntityID)
		if err != nil {
			return fmt.Errorf("pull policy %s: %w", change.EntityID, err)
		}
		hash := pullHash(change, remote.SyncMetadata, providerName)
		local, _ := o.storage.GetPolicyByExternalID(providerName, change.EntityID)
		policy := mergePulledPolicy(local, remote, providerName, change.EntityID, hash, now)
		if local == nil && o.identity != nil {
			if bindErr := o.identity.BindPolicy(policy); bindErr != nil {
				return fmt.Errorf("allocate native policy reference: %w", bindErr)
			}
		}
		return o.storage.SavePolicy(policy)

	case "control":
		remote, err := sp.GetControl(ctx, change.EntityID)
		if err != nil {
			return fmt.Errorf("pull control %s: %w", change.EntityID, err)
		}
		hash := pullHash(change, remote.SyncMetadata, providerName)
		local, _ := o.storage.GetControlByExternalID(providerName, change.EntityID)
		control := mergePulledControl(local, remote, providerName, change.EntityID, hash, now)
		if local == nil && o.identity != nil {
			if bindErr := o.identity.BindControl(control); bindErr != nil {
				return fmt.Errorf("allocate native control reference: %w", bindErr)
			}
		}
		return o.storage.SaveControl(control)

	case "evidence_task":
		remote, err := sp.GetEvidenceTask(ctx, change.EntityID)
		if err != nil {
			return fmt.Errorf("pull evidence_task %s: %w", change.EntityID, err)
		}
		hash := pullHash(change, remote.SyncMetadata, providerName)
		local, _ := o.storage.GetEvidenceTaskByExternalID(providerName, change.EntityID)
		task := mergePulledTask(local, remote, providerName, change.EntityID, hash, now)
		if local == nil && o.identity != nil {
			if bindErr := o.identity.BindEvidenceTask(task); bindErr != nil {
				return fmt.Errorf("allocate native evidence-task reference: %w", bindErr)
			}
		}
		return o.storage.SaveEvidenceTask(task)

	default:
		return fmt.Errorf("unknown entity type: %s", change.EntityType)
	}
}

// pullHash prefers the change-detection hash when the provider supplied one,
// otherwise the hash already computed on the fetched entity. An empty change
// hash must not wipe a real content hash (GDrive DetectChanges historically
// omitted Hash, which then stored "" and stalled later edits as in_sync).
func pullHash(change interfaces.ChangeEntry, meta *domain.SyncMetadata, provider string) string {
	if change.Hash != "" {
		return change.Hash
	}
	if meta != nil && meta.ContentHash != nil {
		if h := meta.ContentHash[provider]; h != "" {
			return h
		}
	}
	return ""
}

func mergeExternalIDs(local, remote map[string]string, provider, extID string) map[string]string {
	out := make(map[string]string, len(local)+len(remote)+1)
	for k, v := range local {
		if v != "" {
			out[k] = v
		}
	}
	for k, v := range remote {
		if v == "" {
			continue
		}
		if _, exists := out[k]; !exists {
			out[k] = v
		}
	}
	if extID != "" {
		out[provider] = extID
	}
	return out
}

func stampSyncMetadata(meta **domain.SyncMetadata, provider, hash string, now time.Time) {
	if *meta == nil {
		*meta = &domain.SyncMetadata{}
	}
	if (*meta).LastSyncTime == nil {
		(*meta).LastSyncTime = make(map[string]time.Time)
	}
	if (*meta).ContentHash == nil {
		(*meta).ContentHash = make(map[string]string)
	}
	(*meta).LastSyncTime[provider] = now
	(*meta).ContentHash[provider] = hash
	delete((*meta).ConflictStates, provider)
	(*meta).ConflictState = ""
}

func mergePulledPolicy(local, remote *domain.Policy, provider, extID, hash string, now time.Time) *domain.Policy {
	if remote == nil {
		return local
	}
	merged := *remote
	if local != nil {
		merged.ID = local.ID
		merged.ReferenceID = local.ReferenceID
		// Lifecycle state is local; a pull must never erase it.
		merged.LifecycleState = local.LifecycleState
		merged.ExternalIDs = mergeExternalIDs(local.ExternalIDs, remote.ExternalIDs, provider, extID)
		if local.CreatedAt.IsZero() {
			merged.CreatedAt = remote.CreatedAt
		} else {
			merged.CreatedAt = local.CreatedAt
		}
	} else {
		merged.ExternalIDs = mergeExternalIDs(nil, remote.ExternalIDs, provider, extID)
	}
	stampSyncMetadata(&merged.SyncMetadata, provider, hash, now)
	return &merged
}

func mergePulledControl(local, remote *domain.Control, provider, extID, hash string, now time.Time) *domain.Control {
	if remote == nil {
		return local
	}
	merged := *remote
	if local != nil {
		merged.ID = local.ID
		merged.ReferenceID = local.ReferenceID
		// Lifecycle state is local; a pull must never erase it.
		merged.LifecycleState = local.LifecycleState
		merged.ExternalIDs = mergeExternalIDs(local.ExternalIDs, remote.ExternalIDs, provider, extID)
	} else {
		merged.ExternalIDs = mergeExternalIDs(nil, remote.ExternalIDs, provider, extID)
	}
	stampSyncMetadata(&merged.SyncMetadata, provider, hash, now)
	return &merged
}

func mergePulledTask(local, remote *domain.EvidenceTask, provider, extID, hash string, now time.Time) *domain.EvidenceTask {
	if remote == nil {
		return local
	}
	merged := *remote
	if local != nil {
		merged.ID = local.ID
		merged.ReferenceID = local.ReferenceID
		// Lifecycle state is local; a pull must never erase it.
		merged.LifecycleState = local.LifecycleState
		merged.ExternalIDs = mergeExternalIDs(local.ExternalIDs, remote.ExternalIDs, provider, extID)
		if local.CreatedAt.IsZero() {
			merged.CreatedAt = remote.CreatedAt
		} else {
			merged.CreatedAt = local.CreatedAt
		}
	} else {
		merged.ExternalIDs = mergeExternalIDs(nil, remote.ExternalIDs, provider, extID)
	}
	stampSyncMetadata(&merged.SyncMetadata, provider, hash, now)
	return &merged
}

// publishLocalEntities exports local entities to the provider. It runs only for
// an outbound-only cycle: the detect phase reports what changed remotely, so an
// entity that has never reached the provider produces no change entry and would
// otherwise never be published.
//
// Entity types the provider does not support are skipped. Failures are
// collected rather than fatal, so one unpublishable entity does not abandon the
// rest of the export.
func (o *SyncOrchestrator) publishLocalEntities(ctx context.Context, sp interfaces.SyncProvider, providerName string, result *OrchestratorResult, runLog *AuditLog, unpublishedOnly bool) {
	caps := sp.Capabilities()
	if !caps.SupportsWrite {
		msg := fmt.Sprintf("provider %s does not support writes", providerName)
		result.Errors = append(result.Errors, msg)
		runLog.recordError(providerName, "", "", msg)
		return
	}

	if caps.SupportsPolicies {
		policies, err := o.storage.GetAllPolicies()
		if err != nil {
			o.recordPublishError(providerName, "policy", "", err, result, runLog)
		}
		for i := range policies {
			policy := &policies[i]
			before := externalIDFor(policy.ExternalIDs, providerName)
			if unpublishedOnly && before != "" {
				continue
			}
			if pushErr := sp.PushPolicy(ctx, policy); pushErr != nil {
				o.recordPublishError(providerName, "policy", policy.ID, pushErr, result, runLog)
				continue
			}
			o.notePublished(providerName, "policy", policy.ID, before, policy.ExternalIDs, result, runLog)
			if externalIDFor(policy.ExternalIDs, providerName) != before {
				// The provider assigned a remote identifier. Persist it, or the
				// next outbound run creates a second remote copy instead of
				// updating this one.
				touchSyncMetadata(&policy.SyncMetadata, providerName)
				if saveErr := o.storage.SavePolicy(policy); saveErr != nil {
					o.recordPublishError(providerName, "policy", policy.ID, saveErr, result, runLog)
				}
			}
		}
	}

	if caps.SupportsControls {
		controls, err := o.storage.GetAllControls()
		if err != nil {
			o.recordPublishError(providerName, "control", "", err, result, runLog)
		}
		for i := range controls {
			control := &controls[i]
			before := externalIDFor(control.ExternalIDs, providerName)
			if unpublishedOnly && before != "" {
				continue
			}
			if pushErr := sp.PushControl(ctx, control); pushErr != nil {
				o.recordPublishError(providerName, "control", control.ID, pushErr, result, runLog)
				continue
			}
			o.notePublished(providerName, "control", control.ID, before, control.ExternalIDs, result, runLog)
			if externalIDFor(control.ExternalIDs, providerName) != before {
				touchSyncMetadata(&control.SyncMetadata, providerName)
				if saveErr := o.storage.SaveControl(control); saveErr != nil {
					o.recordPublishError(providerName, "control", control.ID, saveErr, result, runLog)
				}
			}
		}
	}

	if caps.SupportsEvidenceTasks {
		tasks, err := o.storage.GetAllEvidenceTasks()
		if err != nil {
			o.recordPublishError(providerName, "evidence_task", "", err, result, runLog)
		}
		for i := range tasks {
			task := &tasks[i]
			before := externalIDFor(task.ExternalIDs, providerName)
			if unpublishedOnly && before != "" {
				continue
			}
			if pushErr := sp.PushEvidenceTask(ctx, task); pushErr != nil {
				o.recordPublishError(providerName, "evidence_task", task.ID, pushErr, result, runLog)
				continue
			}
			o.notePublished(providerName, "evidence_task", task.ID, before, task.ExternalIDs, result, runLog)
			if externalIDFor(task.ExternalIDs, providerName) != before {
				touchSyncMetadata(&task.SyncMetadata, providerName)
				if saveErr := o.storage.SaveEvidenceTask(task); saveErr != nil {
					o.recordPublishError(providerName, "evidence_task", task.ID, saveErr, result, runLog)
				}
			}
		}
	}
}

// notePublished counts a successful export and records it in the audit trail.
func (o *SyncOrchestrator) notePublished(providerName, entityType, entityID, beforeExternalID string, externalIDs map[string]string, result *OrchestratorResult, runLog *AuditLog) {
	result.PushCount++
	runLog.recordPush(providerName, entityType, entityID, beforeExternalID, externalIDFor(externalIDs, providerName))
}

// recordPublishError collects an export failure without abandoning the run.
func (o *SyncOrchestrator) recordPublishError(providerName, entityType, entityID string, err error, result *OrchestratorResult, runLog *AuditLog) {
	msg := fmt.Sprintf("publish %s %s to %s: %v", entityType, entityID, providerName, err)
	result.Errors = append(result.Errors, msg)
	runLog.recordError(providerName, entityType, entityID, msg)
}

// externalIDFor reads a provider's external identifier, tolerating a nil map.
func externalIDFor(externalIDs map[string]string, provider string) string {
	if externalIDs == nil {
		return ""
	}
	return externalIDs[provider]
}

// touchSyncMetadata records the sync time for a provider, allocating the
// metadata when the entity has never been synced.
func touchSyncMetadata(meta **domain.SyncMetadata, provider string) {
	if *meta == nil {
		*meta = &domain.SyncMetadata{}
	}
	if (*meta).LastSyncTime == nil {
		(*meta).LastSyncTime = make(map[string]time.Time)
	}
	(*meta).LastSyncTime[provider] = time.Now()
}

// pushEntity loads an entity from local storage and pushes it to the remote provider.
func (o *SyncOrchestrator) pushEntity(ctx context.Context, sp interfaces.SyncProvider, entityType, entityID string) error {
	providerName := sp.Name()

	switch entityType {
	case "policy":
		policy, err := o.storage.GetPolicyByExternalID(providerName, entityID)
		if err != nil {
			return fmt.Errorf("load policy %s for push: %w", entityID, err)
		}
		return sp.PushPolicy(ctx, policy)

	case "control":
		control, err := o.storage.GetControlByExternalID(providerName, entityID)
		if err != nil {
			return fmt.Errorf("load control %s for push: %w", entityID, err)
		}
		return sp.PushControl(ctx, control)

	case "evidence_task":
		task, err := o.storage.GetEvidenceTaskByExternalID(providerName, entityID)
		if err != nil {
			return fmt.Errorf("load evidence_task %s for push: %w", entityID, err)
		}
		return sp.PushEvidenceTask(ctx, task)

	default:
		return fmt.Errorf("unknown entity type: %s", entityType)
	}
}
