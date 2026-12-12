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
	"maps"
	"os"
	"slices"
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
	// state holds last synced copies for FieldProviders; nil disables them.
	state *StateStore
	// dataLock serializes entity rewrites with other commands.
	dataLock func(func() error) error
	// documentPolicies holds per-document conflict policies, keyed by
	// lower-cased reference, ID or external ID.
	documentPolicies map[string]ConflictPolicy
	// explicit is set by SetExplicitPolicy.
	explicit bool
	// preview runs the cycle without writing anything, anywhere.
	preview bool
	// retryCreate names entities for which one new create is allowed.
	retryCreate []string
	// accept and keep are set by SetAcceptance and SetKeepLocal.
	accept map[string]string
	keep   map[string]string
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

// SetStateStore installs the store of last synced copies.
func (o *SyncOrchestrator) SetStateStore(store *StateStore) {
	o.state = store
}

// SetDataLock installs the lock held while a stored entity is re-read and
// rewritten. It is never held during a provider call.
func (o *SyncOrchestrator) SetDataLock(lock func(func() error) error) {
	o.dataLock = lock
}

// SetDocumentPolicies sets per-document conflict policies, which take
// precedence over the policy the orchestrator was built with. Keys are
// reference IDs, IDs or external IDs, in any case.
func (o *SyncOrchestrator) SetDocumentPolicies(policies map[string]ConflictPolicy) {
	o.documentPolicies = make(map[string]ConflictPolicy, len(policies))
	for key, policy := range policies {
		o.documentPolicies[strings.ToLower(strings.TrimSpace(key))] = policy
	}
}

// SetExplicitPolicy says that the operator gave the conflict policy for this
// run. Only then may it settle a conflict that has no last synced copy.
func (o *SyncOrchestrator) SetExplicitPolicy(explicit bool) {
	o.explicit = explicit
}

// SetPreview makes the cycle a dry run: it reads and compares as a real run
// does, writes nothing locally or remotely, and lists what a real run would do
// in OrchestratorResult.Planned.
func (o *SyncOrchestrator) SetPreview(preview bool) {
	o.preview = preview
}

// SetRetryCreate names entities, by reference ID or ID, for which one new
// create is allowed: after a lost answer, or after their link was removed. A run
// that sends no create leaves them as they were.
func (o *SyncOrchestrator) SetRetryCreate(entities []string) {
	o.retryCreate = entities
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
	// UnchangedCount counts exports that had nothing to send.
	UnchangedCount int `json:"unchanged_count,omitempty"`
	// ManualConflicts shows both versions of every conflict left unresolved.
	ManualConflicts []ManualConflict `json:"manual_conflicts,omitempty"`
	// Waiting lists changes to local policy text that nobody has accepted.
	Waiting []WaitingChange `json:"waiting,omitempty"`
	// Notes are things the operator should know that are not failures.
	Notes []string `json:"notes,omitempty"`
	// Failures are the causes behind Errors, for classification.
	Failures []error `json:"-"`
	// UnsentCount counts linked records with local edits that this direction
	// does not send.
	UnsentCount int `json:"unsent_local_edits,omitempty"`
	// Planned is what a preview would do.
	Planned []PlannedChange `json:"planned,omitempty"`
}

// PlannedChange is one thing a preview would do.
type PlannedChange struct {
	Direction  string   `json:"direction"`
	Action     string   `json:"action"` // "import", "create", "update"
	EntityType string   `json:"entity_type"`
	Reference  string   `json:"reference,omitempty"`
	ExternalID string   `json:"external_id,omitempty"`
	Fields     []string `json:"fields,omitempty"`
}

// SyncProvider runs the detect-resolve-apply cycle for one SyncProvider.
// When an audit trail is attached, the run is recorded and persisted before
// this returns, so the trail survives the process.
func (o *SyncOrchestrator) SyncProvider(ctx context.Context, providerName string, since time.Time) (*OrchestratorResult, error) {
	runLog := o.beginRun([]string{providerName})

	result, err := o.syncProvider(ctx, providerName, since, runLog)
	if err != nil {
		if runLog != nil {
			runLog.RecordError(providerName, "", "", auditMessage(err))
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
				runLog.RecordError(name, "", "", auditMessage(err))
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
		keepUnreportedPolicyFields(&merged, local)
		merged.SyncMetadata = mergeSyncMetadata(local.SyncMetadata, remote.SyncMetadata)
	} else {
		merged.ExternalIDs = mergeExternalIDs(nil, remote.ExternalIDs, provider, extID)
	}
	stampSyncMetadata(&merged.SyncMetadata, provider, hash, now)
	return &merged
}

// keepUnreportedPolicyFields carries over values the provider did not report,
// so a pull from a provider without them does not erase them.
func keepUnreportedPolicyFields(merged, local *domain.Policy) {
	if merged.Owner == "" {
		merged.Owner = local.Owner
	}
	if merged.ApprovalStatus == "" {
		merged.ApprovalStatus = local.ApprovalStatus
	}
	if merged.LastApprovedAt == nil {
		merged.LastApprovedAt = local.LastApprovedAt
	}
	if merged.ReviewInterval == "" {
		merged.ReviewInterval = local.ReviewInterval
	}
	if merged.VersionNum == 0 {
		merged.VersionNum = local.VersionNum
	}
	if merged.Version == "" {
		merged.Version = local.Version
	}
}

// applyReportedClears empties what a provider that tells empty from missing
// reported as empty, which keepUnreportedPolicyFields had restored.
func applyReportedClears(merged, pulled *domain.Policy, unreported []string) {
	reported := func(name string) bool { return !slices.Contains(unreported, name) }
	if pulled.Owner == "" && reported("owner") {
		merged.Owner = ""
	}
	if pulled.ApprovalStatus == "" && reported("approval_status") {
		merged.ApprovalStatus, merged.LastApprovedAt = "", pulled.LastApprovedAt
	}
}

// mergeSyncMetadata keeps the local record of every provider. A pulled entity
// only knows about the provider it came from.
func mergeSyncMetadata(local, remote *domain.SyncMetadata) *domain.SyncMetadata {
	out := &domain.SyncMetadata{}
	for _, src := range []*domain.SyncMetadata{local, remote} {
		if src == nil {
			continue
		}
		out.LastSyncTime = overlay(out.LastSyncTime, src.LastSyncTime)
		out.ContentHash = overlay(out.ContentHash, src.ContentHash)
		out.ConflictStates = overlay(out.ConflictStates, src.ConflictStates)
		out.RemotePresence = overlay(out.RemotePresence, src.RemotePresence)
		out.RemoteVersion = overlay(out.RemoteVersion, src.RemoteVersion)
		out.RemoteModified = overlay(out.RemoteModified, src.RemoteModified)
	}
	return out
}

func overlay[V any](dst, src map[string]V) map[string]V {
	if len(src) == 0 {
		return dst
	}
	if dst == nil {
		dst = make(map[string]V, len(src))
	}
	maps.Copy(dst, src)
	return dst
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
		merged.SyncMetadata = mergeSyncMetadata(local.SyncMetadata, remote.SyncMetadata)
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
		merged.SyncMetadata = mergeSyncMetadata(local.SyncMetadata, remote.SyncMetadata)
	} else {
		merged.ExternalIDs = mergeExternalIDs(nil, remote.ExternalIDs, provider, extID)
	}
	stampSyncMetadata(&merged.SyncMetadata, provider, hash, now)
	return &merged
}

// externalIDFor reads a provider's external identifier, tolerating a nil map.
func externalIDFor(externalIDs map[string]string, provider string) string {
	if externalIDs == nil {
		return ""
	}
	return externalIDs[provider]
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
