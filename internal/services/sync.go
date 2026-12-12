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

package services

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/adapters"
	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/formatters"
	"github.com/grctool/grctool/internal/interfaces"
	"github.com/grctool/grctool/internal/interpolation"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/providers"
	tugboatProvider "github.com/grctool/grctool/internal/providers/tugboat"
	"github.com/grctool/grctool/internal/registry"
	"github.com/grctool/grctool/internal/storage"
	"github.com/grctool/grctool/internal/tugboat"
)

// SyncService handles synchronization between data providers and local storage.
// It supports iterating over multiple registered DataProviders via a ProviderRegistry,
// while preserving backward compatibility with direct Tugboat client usage.
type SyncService struct {
	tugboatClient         *tugboat.Client
	adapter               *adapters.TugboatToDomain
	registry              interfaces.ProviderRegistry // Provider registry for multi-provider sync
	storage               *storage.Storage            // Single storage interface for all operations
	policyFormatter       *formatters.PolicyFormatter
	controlFormatter      *formatters.ControlFormatter
	evidenceTaskFormatter *formatters.EvidenceTaskFormatter
	evidenceTaskRegistry  *registry.EvidenceTaskRegistry
	documentService       *DocumentService
	baseDir               string
	logger                logger.Logger
	// keptEdits collects, during SyncAll, the records whose hand-made link
	// changes overrode the provider's answer.
	keptEdits []string
}

// NewSyncService creates a new sync service using a direct Tugboat client.
// It creates a ProviderRegistry internally and registers a TugboatDataProvider
// so that the provider-based sync methods work transparently.
// This constructor is backward compatible with existing callers.
func NewSyncService(tugboatClient *tugboat.Client, storage *storage.Storage, cfg *config.Config, log logger.Logger) *SyncService {
	// Create a ProviderRegistry and register the Tugboat provider
	reg := providers.NewProviderRegistry()
	adapter := adapters.NewTugboatToDomain()
	tp := tugboatProvider.NewTugboatDataProvider(tugboatClient, adapter, cfg.Tugboat.OrgID, log)
	if err := reg.Register(tp); err != nil {
		log.Warn("Failed to register tugboat provider in registry", logger.Error(err))
	}

	svc := NewSyncServiceWithRegistry(reg, storage, cfg, log)
	// Preserve the direct tugboat client for submission sync and validation
	svc.tugboatClient = tugboatClient
	svc.adapter = adapter
	return svc
}

// NewSyncServiceWithRegistry creates a new sync service using a ProviderRegistry.
// This allows syncing from any registered DataProvider, not just Tugboat.
// The tugboatClient field is left nil; callers that need submission sync
// should also set it explicitly or use NewSyncService instead.
func NewSyncServiceWithRegistry(reg interfaces.ProviderRegistry, storage *storage.Storage, cfg *config.Config, log logger.Logger) *SyncService {
	// Create interpolator from config
	interpolatorConfig := interpolation.InterpolatorConfig{
		Variables:         cfg.Interpolation.GetFlatVariables(),
		Enabled:           cfg.Interpolation.Enabled,
		OnMissingVariable: interpolation.MissingVariableIgnore,
	}
	interpolator := interpolation.NewStandardInterpolator(interpolatorConfig)

	// Create evidence task registry and load existing entries
	evidenceTaskRegistry := registry.NewEvidenceTaskRegistry(cfg.Storage.DataDir)
	if err := evidenceTaskRegistry.LoadRegistry(); err != nil {
		// Log warning but continue - registry will be created on first use
		log.Warn("Failed to load evidence task registry", logger.Error(err))
	}

	// Create evidence task formatter and set its registry
	evidenceTaskFormatter := formatters.NewEvidenceTaskFormatterWithInterpolation(interpolator)
	evidenceTaskFormatter.SetRegistry(evidenceTaskRegistry)

	return &SyncService{
		registry:              reg,
		storage:               storage,
		policyFormatter:       formatters.NewPolicyFormatterWithInterpolation(interpolator),
		controlFormatter:      formatters.NewControlFormatterWithInterpolation(interpolator),
		evidenceTaskFormatter: evidenceTaskFormatter,
		evidenceTaskRegistry:  evidenceTaskRegistry,
		documentService:       NewDocumentService(cfg),
		baseDir:               cfg.Storage.DataDir,
		logger:                log.WithComponent("sync_service"),
	}
}

// SyncOptions represents options for synchronization
type SyncOptions struct {
	OrgID     string `json:"org_id"`
	Framework string `json:"framework,omitempty"`
	Policies  bool   `json:"policies"`
	Controls  bool   `json:"controls"`
	Evidence  bool   `json:"evidence"`
}

// SyncResult represents the result of a synchronization operation
type SyncResult struct {
	Policies      SyncStats     `json:"policies"`
	Controls      SyncStats     `json:"controls"`
	EvidenceTasks SyncStats     `json:"evidence_tasks"`
	Duration      time.Duration `json:"duration"`
	Errors        []string      `json:"errors,omitempty"`
	// Notes are things the user should know that are not failures.
	Notes     []string  `json:"notes,omitempty"`
	StartTime time.Time `json:"start_time"`
	EndTime   time.Time `json:"end_time"`
}

// SyncStats represents statistics for a sync operation
type SyncStats struct {
	Total    int `json:"total"`
	Synced   int `json:"synced"`
	Detailed int `json:"detailed"`
	Errors   int `json:"errors"`
	Skipped  int `json:"skipped"`
}

// SyncAll performs a complete synchronization of all data types.
// It iterates over all registered providers in the registry for policies,
// controls, and evidence tasks. Submission sync still uses the direct
// Tugboat client when available.
func (s *SyncService) SyncAll(ctx context.Context, opts SyncOptions) (*SyncResult, error) {
	result := &SyncResult{
		StartTime: time.Now(),
		Errors:    []string{},
	}

	// Saving a task or policy applies the recorded link edits. Without them
	// nothing could be saved, so say so before anything is fetched.
	if opts.Policies || opts.Evidence {
		if _, err := s.storage.LoadLinkEdits(); err != nil {
			return nil, fmt.Errorf("nothing was synced: %w", err)
		}
	}

	// Sync policies, controls, and evidence tasks from all registered providers
	providerNames := s.registry.List()
	for _, name := range providerNames {
		provider, err := s.registry.Get(name)
		if err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("Failed to get provider %s: %v", name, err))
			continue
		}

		s.logger.Info("Syncing from provider", logger.String("provider", name))

		if opts.Policies {
			stats, err := s.syncPoliciesFromProvider(ctx, provider, opts)
			if err != nil {
				result.Errors = append(result.Errors, fmt.Sprintf("Policy sync failed (provider %s): %v", name, err))
			}
			result.Policies.Total += stats.Total
			result.Policies.Synced += stats.Synced
			result.Policies.Detailed += stats.Detailed
			result.Policies.Errors += stats.Errors
		}

		if opts.Controls {
			stats, err := s.syncControlsFromProvider(ctx, provider, opts)
			if err != nil {
				result.Errors = append(result.Errors, fmt.Sprintf("Control sync failed (provider %s): %v", name, err))
			}
			result.Controls.Total += stats.Total
			result.Controls.Synced += stats.Synced
			result.Controls.Detailed += stats.Detailed
			result.Controls.Errors += stats.Errors
		}

		if opts.Evidence {
			stats, err := s.syncEvidenceTasksFromProvider(ctx, provider, opts)
			if err != nil {
				result.Errors = append(result.Errors, fmt.Sprintf("Evidence task sync failed (provider %s): %v", name, err))
			}
			result.EvidenceTasks.Total += stats.Total
			result.EvidenceTasks.Synced += stats.Synced
			result.EvidenceTasks.Detailed += stats.Detailed
			result.EvidenceTasks.Errors += stats.Errors
		}
	}

	result.EndTime = time.Now()
	result.Duration = result.EndTime.Sub(result.StartTime)

	result.Notes, s.keptEdits = s.keptEdits, nil
	return result, nil
}

// Internal sync methods

// syncPoliciesFromProvider fetches all policies from a single DataProvider,
// processes reference IDs, saves to storage, and generates documents.
func (s *SyncService) syncPoliciesFromProvider(ctx context.Context, provider interfaces.DataProvider, opts SyncOptions) (*SyncStats, error) {
	stats, started := &SyncStats{}, time.Now()

	// Fetch all policies from the provider using pagination
	allPolicies, listErr := fetchAllPolicies(ctx, provider, opts.Framework)
	if listErr != nil && !errors.Is(listErr, interfaces.ErrListIncomplete) {
		return stats, fmt.Errorf("failed to get policies from provider %s: %w", provider.Name(), listErr)
	}

	stats.Total = len(allPolicies)
	stats.Detailed = len(allPolicies)

	// Process reference IDs for all policies. The processor only proposes
	// references: master-derived ones (P36) are claims, and the allocator, which
	// knows every ledger row and entity file, decides what each policy gets.
	refProcessor := domain.NewPolicyReferenceProcessor()
	processedPolicies := refProcessor.ProcessPolicyReferences(allPolicies)

	stored := map[string]bool{} // by local ID
	unstored, kept := newUnstored("policy", &stats.Errors), keptLinks("policy")
	err := s.withAllocator(func(a *registry.Allocator) error {
		for i := range processedPolicies {
			policy := &processedPolicies[i]
			externalID, idErr := providerID(&policy.ExternalIDs, provider.Name(), policy.ID)
			if idErr != nil {
				unstored.add(policy.Name, idErr)
				continue
			}
			existing, localID, findErr := s.storage.ProviderPolicy(provider.Name(), externalID)
			if findErr != nil {
				unstored.add(externalID, findErr)
				continue
			}
			policy.ID = localID
			if linkErr := s.localizePolicy(provider, policy); linkErr != nil {
				kept.add(externalID, linkErr)
			}

			if policy.MasterPolicyID == "" {
				policy.ReferenceID = "" // auto-assigned: let the ledger allocate
			}
			if ref, ok := a.Policies.GetReference(policy.ID); ok {
				policy.ReferenceID = ref // re-sync keeps the reference it has
			}
			if stored, twin := s.storedTwinReference("policy", policy.ID, a.Policies.GetReference, a.Policies.GetPolicyID, storedReference(existing)); twin {
				policy.ReferenceID = stored
			} else {
				ref, regErr := a.Policies.RegisterPolicyChecked(policy)
				policy.ReferenceID = ref
				if regErr != nil {
					s.logger.Warn("policy reference claim rejected; using the ledger's reference",
						logger.String("policy_id", policy.ID), logger.Error(regErr))
				}
			}

			// Save complete policy info
			if saveErr := s.savePolicyThroughDataService(existing, policy, provider.Name()); saveErr != nil {
				unstored.add(externalID, saveErr)
				continue
			}

			// Generate policy document
			if documentErr := s.generatePolicyDocument(policy); documentErr != nil {
				s.logger.Warn("Failed to generate policy document",
					logger.String("policy_id", policy.ID),
					logger.String("provider", provider.Name()),
					logger.Error(documentErr))
			}

			stats.Synced++
			stored[policy.ID] = true
		}
		s.noteSeen(provider, "policy", stored, opts, started)
		return nil
	})
	if err != nil {
		return stats, fmt.Errorf("allocate policy references: %w", err)
	}

	return stats, errors.Join(listErr, unstored.err(), kept.err())
}

// syncControlsFromProvider fetches all controls from a single DataProvider,
// processes reference IDs, saves to storage, and generates documents.
func (s *SyncService) syncControlsFromProvider(ctx context.Context, provider interfaces.DataProvider, opts SyncOptions) (*SyncStats, error) {
	stats, started := &SyncStats{}, time.Now()

	// Fetch all controls from the provider using pagination
	allControls, listErr := fetchAllControls(ctx, provider, opts.Framework)
	if listErr != nil && !errors.Is(listErr, interfaces.ErrListIncomplete) {
		return stats, fmt.Errorf("failed to get controls from provider %s: %w", provider.Name(), listErr)
	}

	stats.Total = len(allControls)
	stats.Detailed = len(allControls)

	// Process reference IDs for all controls. A framework prefix in the name
	// (AC1 - ...) is a claim; the rest get their reference from the ledger.
	refProcessor := domain.NewControlReferenceProcessor()
	processedControls := refProcessor.ProcessControlReferences(allControls)

	stored := map[string]bool{} // by local ID
	unstored, kept := newUnstored("control", &stats.Errors), keptLinks("control")
	err := s.withAllocator(func(a *registry.Allocator) error {
		for i := range processedControls {
			control := &processedControls[i]
			externalID, idErr := providerID(&control.ExternalIDs, provider.Name(), control.ID)
			if idErr != nil {
				unstored.add(control.Name, idErr)
				continue
			}
			existing, localID, findErr := s.storage.ProviderControl(provider.Name(), externalID)
			if findErr != nil {
				unstored.add(externalID, findErr)
				continue
			}
			control.ID = localID
			if linkErr := s.localizeControl(provider, control); linkErr != nil {
				kept.add(externalID, linkErr)
			}

			if _, _, hasPrefix := refProcessor.ExtractReferenceID(allControls[i].Name); !hasPrefix {
				control.ReferenceID = ""
			}
			if ref, ok := a.Controls.GetReference(control.ID); ok {
				control.ReferenceID = ref
			}
			if stored, twin := s.storedTwinReference("control", control.ID, a.Controls.GetReference, a.Controls.GetControlID, storedReference(existing)); twin {
				control.ReferenceID = stored
			} else {
				ref, regErr := a.Controls.RegisterControlChecked(control)
				control.ReferenceID = ref
				if regErr != nil {
					s.logger.Warn("control reference claim rejected; using the ledger's reference",
						logger.String("control_id", control.ID), logger.Error(regErr))
				}
			}

			// Save complete control info
			if saveErr := s.saveControlThroughDataService(existing, control, provider.Name()); saveErr != nil {
				unstored.add(externalID, saveErr)
				continue
			}

			// Generate control document
			if documentErr := s.generateControlDocument(control); documentErr != nil {
				s.logger.Warn("Failed to generate control document",
					logger.String("control_id", control.ID),
					logger.String("provider", provider.Name()),
					logger.Error(documentErr))
			}

			stats.Synced++
			stored[control.ID] = true
		}
		s.noteSeen(provider, "control", stored, opts, started)
		return nil
	})
	if err != nil {
		return stats, fmt.Errorf("allocate control references: %w", err)
	}

	return stats, errors.Join(listErr, unstored.err(), kept.err())
}

// syncEvidenceTasksFromProvider fetches all evidence tasks from a single DataProvider,
// processes reference IDs, preserves existing references, saves to storage,
// and generates documents.
func (s *SyncService) syncEvidenceTasksFromProvider(ctx context.Context, provider interfaces.DataProvider, opts SyncOptions) (*SyncStats, error) {
	stats, started := &SyncStats{}, time.Now()

	// Fetch all evidence tasks from the provider using pagination
	allTasks, listErr := FetchAllEvidenceTasks(ctx, provider, opts.Framework)
	if listErr != nil && !errors.Is(listErr, interfaces.ErrListIncomplete) {
		return stats, fmt.Errorf("failed to get evidence tasks from provider %s: %w", provider.Name(), listErr)
	}

	stats.Total = len(allTasks)

	// Process related controls.
	var domainTasks []domain.EvidenceTask
	for _, domainTask := range allTasks {
		// Process reference IDs for related controls
		refProcessor := domain.NewControlReferenceProcessor()
		processedControls := refProcessor.ProcessControlReferences(domainTask.RelatedControls)
		domainTask.RelatedControls = processedControls

		domainTasks = append(domainTasks, domainTask)
		stats.Detailed++
	}

	// Register all tasks in the ledger and update their information. The
	// allocator holds the lock and every held reference for the whole step.
	stored := map[string]bool{} // by local ID
	unstored, kept := newUnstored("evidence task", &stats.Errors), keptLinks("evidence task")
	err := s.withAllocator(func(a *registry.Allocator) error {
		s.evidenceTaskRegistry = a.Tasks
		s.evidenceTaskFormatter.SetRegistry(a.Tasks)

		for i := range domainTasks {
			task := &domainTasks[i]
			externalID, idErr := providerID(&task.ExternalIDs, provider.Name(), task.ID)
			if idErr != nil {
				unstored.add(task.Name, idErr)
				continue
			}
			existing, localID, findErr := s.storage.ProviderEvidenceTask(provider.Name(), externalID)
			if findErr != nil {
				unstored.add(externalID, findErr)
				continue
			}
			task.ID = localID
			if linkErr := s.localizeTask(provider, task); linkErr != nil {
				kept.add(externalID, linkErr)
			}
			if existing != nil && existing.ReferenceID != "" {
				task.ReferenceID = existing.ReferenceID // a stored task keeps its reference
			}

			// Register/update the task in the registry (this modifies the task)
			if stored, twin := s.storedTwinReference("evidence task", task.ID, a.Tasks.GetReference, a.Tasks.GetTaskID, storedReference(existing)); twin {
				task.ReferenceID = stored
			} else {
				s.evidenceTaskFormatter.RegisterTask(task)
			}

			// Save the updated task with its reference ID
			if saveErr := s.saveEvidenceTaskThroughDataService(existing, task, provider.Name()); saveErr != nil {
				unstored.add(externalID, saveErr)
				continue
			}

			// Generate evidence task document
			if documentErr := s.generateEvidenceTaskDocument(task); documentErr != nil {
				s.logger.Warn("Failed to generate evidence task document",
					logger.String("task_id", task.ID),
					logger.String("provider", provider.Name()),
					logger.Error(documentErr))
			}
			stats.Synced++
			stored[task.ID] = true
		}
		s.noteSeen(provider, "evidence_task", stored, opts, started)
		return nil
	})
	if err != nil {
		return stats, fmt.Errorf("allocate evidence task references: %w", err)
	}

	return stats, errors.Join(listErr, unstored.err(), kept.err())
}

// noteSeen records which linked records the provider listed. A sync of one
// framework does not say that about the others.
func (s *SyncService) noteSeen(provider interfaces.DataProvider, kind string, stored map[string]bool, opts SyncOptions, at time.Time) {
	if opts.Framework != "" {
		return
	}
	if err := s.storage.NoteSeen(provider.Name(), kind, stored, at); err != nil {
		s.logger.Warn("failed to record the time of the sync", logger.String("kind", kind), logger.Error(err))
	}
}

// storedTwinReference handles a stored record whose reference the ledger gave
// to a different record because the two are the same reference under the
// current comparison (v0.0.5 compared as typed, so AC-1 and AC1 could both be
// stored for two provider records). The ledger can bind only one of them.
// Giving the other a new reference would rename its file and change what an
// auditor was already shown, so the record keeps the reference it has, both
// records stay as they are, and the user is told how to resolve it.
func (s *SyncService) storedTwinReference(kind, id string, boundRef func(string) (string, bool), holderOf func(string) (string, bool), ref string) (string, bool) {
	if _, bound := boundRef(id); bound {
		return "", false
	}
	if strings.TrimSpace(ref) == "" {
		return "", false
	}
	holder, held := holderOf(ref)
	if !held || holder == id {
		return "", false
	}
	heldRef, _ := boundRef(holder)
	s.logger.Warn(fmt.Sprintf("%s %s keeps its reference %s, which counts as the same reference as %s of %s %s. "+
		"Both records are unchanged. To resolve it, give one of them a different reference_id in its file under docs/ "+
		"(and rename the file to match), or remove the file you do not want", kind, id, ref, heldRef, kind, holder))
	return ref, true
}

// withAllocator runs fn with the reference allocator open: the cross-process
// lock held, every ledger row and entity file counted, and the ledgers saved
// when fn returns. The storage reads each collection once for the whole of fn.
func (s *SyncService) withAllocator(fn func(a *registry.Allocator) error) error {
	a, err := registry.OpenAllocator(s.baseDir, s.storage, s.logger)
	if err != nil {
		return err
	}
	defer a.Close()
	defer s.storage.Hold()()
	for _, w := range a.Warnings {
		s.logger.Warn(w)
	}
	fnErr := fn(a)
	if err := a.Save(); err != nil {
		return err
	}
	return fnErr
}

// fetchAll reads a whole list from a provider: with all, if the provider can
// follow its own page information, and else page by page, until a page is not
// full. Records that came before a list turned out to be incomplete are
// returned with that error, which is interfaces.ErrListIncomplete.
func fetchAll[T any](ctx context.Context, opts interfaces.ListOptions, id func(T) string,
	all func(context.Context, interfaces.ListOptions) ([]T, error),
	list func(context.Context, interfaces.ListOptions) ([]T, int, error)) ([]T, error) {
	opts.PageSize = 100
	if all != nil {
		return all(ctx, opts)
	}
	var fetched []T
	seen := map[string]bool{}
	for opts.Page = 1; ; opts.Page++ {
		items, _, err := list(ctx, opts)
		if err != nil {
			return nil, fmt.Errorf("page %d: %w", opts.Page, err)
		}
		before := len(fetched)
		for _, item := range items {
			if key := id(item); key == "" || !seen[key] {
				seen[key] = true
				fetched = append(fetched, item)
			}
		}
		if len(items) < opts.PageSize {
			return fetched, nil
		}
		if len(fetched) == before {
			return fetched, fmt.Errorf("%w: page %d brought no new records", interfaces.ErrListIncomplete, opts.Page)
		}
	}
}

func fetchAllPolicies(ctx context.Context, provider interfaces.DataProvider, framework string) ([]domain.Policy, error) {
	var all func(context.Context, interfaces.ListOptions) ([]domain.Policy, error)
	if full, ok := provider.(interfaces.FullLister); ok {
		all = full.ListAllPolicies
	}
	return fetchAll(ctx, interfaces.ListOptions{Framework: framework}, func(p domain.Policy) string { return p.ID }, all, provider.ListPolicies)
}

func fetchAllControls(ctx context.Context, provider interfaces.DataProvider, framework string) ([]domain.Control, error) {
	var all func(context.Context, interfaces.ListOptions) ([]domain.Control, error)
	if full, ok := provider.(interfaces.FullLister); ok {
		all = full.ListAllControls
	}
	return fetchAll(ctx, interfaces.ListOptions{Framework: framework}, func(c domain.Control) string { return c.ID }, all, provider.ListControls)
}

// FetchAllEvidenceTasks reads the provider's whole task list. See fetchAll.
func FetchAllEvidenceTasks(ctx context.Context, provider interfaces.DataProvider, framework string) ([]domain.EvidenceTask, error) {
	var all func(context.Context, interfaces.ListOptions) ([]domain.EvidenceTask, error)
	if full, ok := provider.(interfaces.FullLister); ok {
		all = full.ListAllEvidenceTasks
	}
	return fetchAll(ctx, interfaces.ListOptions{Framework: framework}, func(t domain.EvidenceTask) string { return t.ID }, all, provider.ListEvidenceTasks)
}

// Domain storage integration methods
// These methods save domain models directly to domain storage

// A list answer says nothing about most of a record, so each save lays the
// fetched record over the stored one. The caller's record becomes the result,
// for the documents generated from it. Lifecycle state and other local fields
// are kept the same way.

func (s *SyncService) savePolicyThroughDataService(existing, policy *domain.Policy, provider string) error {
	if policy.Answered["controls"] {
		sent := make([]string, len(policy.Controls))
		for i, control := range policy.Controls {
			sent[i] = control.ID
		}
		s.noteKeptLinkEdits(refOrID(policy.ReferenceID, policy.ID), policy.ID, sent, false)
	}
	if err := layOver(s.storage, existing, policy, policy.Answered, provider); err != nil {
		return err
	}
	return s.storage.SavePolicy(policy)
}

func (s *SyncService) saveControlThroughDataService(existing, control *domain.Control, provider string) error {
	if err := layOver(s.storage, existing, control, control.Answered, provider); err != nil {
		return err
	}
	return s.storage.SaveControl(control)
}

func (s *SyncService) saveEvidenceTaskThroughDataService(existing, task *domain.EvidenceTask, provider string) error {
	// A link embeds a copy of the control. Take the stored control, which has
	// its reference and everything the embedded one leaves out.
	for i := range task.RelatedControls {
		stored, err := s.storage.GetControl(task.RelatedControls[i].ID)
		if err != nil || stored == nil || stored.ID != task.RelatedControls[i].ID {
			continue
		}
		embedded := *stored
		embedded.RelatedEvidenceTasks, embedded.SyncMetadata = nil, nil
		task.RelatedControls[i] = embedded
	}
	if task.Answered["controls"] {
		s.noteKeptLinkEdits(refOrID(task.ReferenceID, task.ID), task.ID, task.Controls, true)
	}
	if err := layOver(s.storage, existing, task, task.Answered, provider); err != nil {
		return err
	}
	return s.storage.SaveEvidenceTask(task)
}

// Utility methods

// GetSyncSummary provides a summary of the last sync operation
func (s *SyncService) GetSyncSummary(ctx context.Context) (map[string]interface{}, error) {
	// Get actual counts from unified storage
	policies, err := s.storage.GetAllPolicies()
	if err != nil {
		return nil, fmt.Errorf("failed to get policies for summary: %w", err)
	}

	controls, err := s.storage.GetAllControls()
	if err != nil {
		return nil, fmt.Errorf("failed to get controls for summary: %w", err)
	}

	evidenceTasks, err := s.storage.GetAllEvidenceTasks()
	if err != nil {
		return nil, fmt.Errorf("failed to get evidence tasks for summary: %w", err)
	}

	meta := s.resolveSyncMetadata()

	summary := map[string]interface{}{
		"last_sync":            meta.lastSync,
		"total_policies":       len(policies),
		"total_controls":       len(controls),
		"total_evidence_tasks": len(evidenceTasks),
		"sync_status":          meta.status,
	}
	switch meta.status {
	case "never_synced":
		summary["data_freshness"] = "never synced"
	case "unknown":
		summary["data_freshness"] = "unknown"
	default:
		if !meta.lastSync.IsZero() {
			summary["data_freshness"] = time.Since(meta.lastSync).String()
		}
	}
	if len(meta.warnings) > 0 {
		summary["sync_warnings"] = meta.warnings
	}

	return summary, nil
}

// ValidateSync checks if the local data is consistent with remote data
func (s *SyncService) ValidateSync(ctx context.Context, opts SyncOptions) (map[string]interface{}, error) {
	startTime := time.Now()

	// Initialize validation result
	validation := map[string]interface{}{
		"status":         "valid",
		"checks":         make(map[string]interface{}),
		"last_validated": startTime,
		"errors":         []string{},
		"warnings":       []string{},
	}

	checks := make(map[string]interface{})
	var errors []string
	var warnings []string
	var remoteSkipped []map[string]string

	// Validate policy data
	if opts.Policies || (!opts.Policies && !opts.Controls && !opts.Evidence) {
		policyCheck, err := s.validatePolicyData(ctx, opts)
		if err != nil {
			errors = append(errors, fmt.Sprintf("Policy validation failed: %v", err))
			checks["policy_validation"] = map[string]interface{}{
				"status": "error",
				"error":  err.Error(),
			}
		} else {
			checks["policy_validation"] = policyCheck
			if policyCheck["status"] == "warning" {
				if msg, ok := policyCheck["message"].(string); ok {
					warnings = append(warnings, msg)
				}
			}
			if policyCheck["status"] == "skipped" {
				remoteSkipped = append(remoteSkipped, map[string]string{
					"check":  "policy_validation",
					"reason": policyCheck["remote_reason"].(string),
				})
			}
		}
	}

	// Validate control data
	if opts.Controls || (!opts.Policies && !opts.Controls && !opts.Evidence) {
		controlCheck, err := s.validateControlData(ctx, opts)
		if err != nil {
			errors = append(errors, fmt.Sprintf("Control validation failed: %v", err))
			checks["control_validation"] = map[string]interface{}{
				"status": "error",
				"error":  err.Error(),
			}
		} else {
			checks["control_validation"] = controlCheck
			if controlCheck["status"] == "warning" {
				if msg, ok := controlCheck["message"].(string); ok {
					warnings = append(warnings, msg)
				}
			}
			if controlCheck["status"] == "skipped" {
				remoteSkipped = append(remoteSkipped, map[string]string{
					"check":  "control_validation",
					"reason": controlCheck["remote_reason"].(string),
				})
			}
		}
	}

	// Validate evidence task data
	if opts.Evidence || (!opts.Policies && !opts.Controls && !opts.Evidence) {
		evidenceCheck, err := s.validateEvidenceTaskData(ctx, opts)
		if err != nil {
			errors = append(errors, fmt.Sprintf("Evidence task validation failed: %v", err))
			checks["evidence_validation"] = map[string]interface{}{
				"status": "error",
				"error":  err.Error(),
			}
		} else {
			checks["evidence_validation"] = evidenceCheck
			if evidenceCheck["status"] == "warning" {
				if msg, ok := evidenceCheck["message"].(string); ok {
					warnings = append(warnings, msg)
				}
			}
			if evidenceCheck["status"] == "skipped" {
				remoteSkipped = append(remoteSkipped, map[string]string{
					"check":  "evidence_validation",
					"reason": evidenceCheck["remote_reason"].(string),
				})
			}
		}
	}

	// Validate data integrity and relationships
	integrityCheck, err := s.validateDataIntegrity(ctx)
	if err != nil {
		errors = append(errors, fmt.Sprintf("Data integrity validation failed: %v", err))
		checks["data_integrity"] = map[string]interface{}{
			"status": "error",
			"error":  err.Error(),
		}
	} else {
		checks["data_integrity"] = integrityCheck
		switch integrityCheck["status"] {
		case "warning":
			if msg, ok := integrityCheck["message"].(string); ok {
				warnings = append(warnings, msg)
			}
		case "error":
			if msg, ok := integrityCheck["message"].(string); ok {
				errors = append(errors, msg)
			}
		}
	}

	if _, err := s.storage.LoadLinkEdits(); err != nil {
		errors = append(errors, err.Error())
		checks["link_edits"] = map[string]interface{}{"status": "error", "message": err.Error()}
	}

	// Determine overall status. A skipped remote check is listed on its own.
	// It is not a fault, so a workspace with no provider and no local faults
	// stays valid.
	status := "valid"
	if len(errors) > 0 {
		status = "error"
	} else if len(warnings) > 0 {
		status = "warning"
	}

	validation["status"] = status
	validation["checks"] = checks
	validation["errors"] = errors
	validation["warnings"] = warnings
	validation["remote_skipped"] = remoteSkipped
	validation["duration"] = time.Since(startTime).String()

	return validation, nil
}

// Helper methods for sync validation and metadata

type syncMetadataSummary struct {
	lastSync time.Time
	status   string
	warnings []string
}

func (s *SyncService) resolveSyncMetadata() syncMetadataSummary {
	now := time.Now()
	var warnings []string
	var newest time.Time
	hasFull := false
	hasPartial := false
	unreadable := false
	invalidMeta := false
	validFromFiles := false

	keys, err := s.storage.ListSyncTimeKeys()
	if err != nil {
		warnings = append(warnings, fmt.Sprintf("could not list sync metadata records: %v", err))
	}
	for _, key := range keys {
		t, err := s.storage.GetSyncTime(key)
		if err != nil {
			unreadable = true
			warnings = append(warnings, fmt.Sprintf("sync metadata unreadable (%s)", storage.SyncTimeFileLabel(key)))
			continue
		}
		if t.After(now) {
			invalidMeta = true
			warnings = append(warnings, fmt.Sprintf("sync metadata has a future timestamp (%s)", storage.SyncTimeFileLabel(key)))
			continue
		}
		validFromFiles = true
		switch key {
		case "full_sync":
			hasFull = true
		case "partial_sync":
			hasPartial = true
		}
		if t.After(newest) {
			newest = t
		}
	}

	newest = latestSyncTimeFromEntities(s.storage, newest, now)

	status := "never_synced"
	if !newest.IsZero() {
		if hasPartial && !hasFull {
			status = "partial"
		} else {
			status = "completed"
		}
	} else if !validFromFiles && (unreadable || invalidMeta) {
		status = "unknown"
	}

	return syncMetadataSummary{
		lastSync: newest,
		status:   status,
		warnings: warnings,
	}
}

func latestSyncTimeFromEntities(store *storage.Storage, current time.Time, now time.Time) time.Time {
	newest := current
	update := func(t time.Time) {
		if !t.IsZero() && !t.After(now) && t.After(newest) {
			newest = t
		}
	}

	if policies, err := store.GetAllPolicies(); err == nil {
		for _, p := range policies {
			if p.SyncMetadata != nil {
				for _, t := range p.SyncMetadata.LastSyncTime {
					update(t)
				}
			}
		}
	}
	if controls, err := store.GetAllControls(); err == nil {
		for _, c := range controls {
			if c.SyncMetadata != nil {
				for _, t := range c.SyncMetadata.LastSyncTime {
					update(t)
				}
			}
		}
	}
	if tasks, err := store.GetAllEvidenceTasks(); err == nil {
		for _, task := range tasks {
			if task.SyncMetadata != nil {
				for _, t := range task.SyncMetadata.LastSyncTime {
					update(t)
				}
			}
		}
	}
	return newest
}

func remoteSkipReason(err error) string {
	if err == nil {
		return "remote provider unreachable"
	}
	if errors.Is(err, interfaces.ErrListIncomplete) {
		return err.Error()
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "connection refused"),
		strings.Contains(msg, "no such host"),
		strings.Contains(msg, "context deadline exceeded"),
		strings.Contains(msg, "i/o timeout"):
		return "remote provider unreachable"
	default:
		return "remote comparison could not run"
	}
}

// linkedCount counts the records that the provider knows.
func linkedCount[T any](records []T, provider string) int {
	count := 0
	for i := range records {
		if storage.ProviderID(&records[i], provider) != "" {
			count++
		}
	}
	return count
}

// validatePolicyData validates policy data consistency
func (s *SyncService) validatePolicyData(ctx context.Context, opts SyncOptions) (map[string]interface{}, error) {
	// Get local policies
	localPolicies, err := s.storage.GetAllPolicies()
	if err != nil {
		return nil, fmt.Errorf("failed to get local policies: %w", err)
	}

	localCount := len(localPolicies)

	check := map[string]interface{}{
		"local_count": localCount,
		"status":      "valid",
	}

	check["local_message"] = fmt.Sprintf("%d local policy records", localCount)

	if s.tugboatClient == nil {
		check["status"] = "skipped"
		check["remote_status"] = "unavailable"
		check["remote_reason"] = "remote provider not configured"
		return check, nil
	}

	// Get remote policies for comparison
	remotePolicies, err := s.tugboatClient.GetAllPolicies(ctx, opts.OrgID, opts.Framework)
	if err != nil {
		check["status"] = "skipped"
		check["remote_status"] = "unreachable"
		check["remote_reason"] = remoteSkipReason(err)
		return check, nil
	}

	remoteCount := len(remotePolicies)
	check["remote_count"] = remoteCount

	// Records of another provider, and local ones, are not expected there.
	localCount = linkedCount(localPolicies, "tugboat")
	check["linked_count"] = localCount

	if localCount != remoteCount {
		check["status"] = "warning"
		check["message"] = fmt.Sprintf("Policy count mismatch: local=%d, remote=%d", localCount, remoteCount)
	} else {
		check["message"] = fmt.Sprintf("Policy count matches: %d policies", localCount)
	}

	// Since we unified the policy model, detailed data check is no longer needed
	// All policies now contain complete information in a single model

	return check, nil
}

// validateControlData validates control data consistency
func (s *SyncService) validateControlData(ctx context.Context, opts SyncOptions) (map[string]interface{}, error) {
	// Get local controls
	localControls, err := s.storage.GetAllControls()
	if err != nil {
		return nil, fmt.Errorf("failed to get local controls: %w", err)
	}

	localCount := len(localControls)

	check := map[string]interface{}{
		"local_count": localCount,
		"status":      "valid",
	}

	check["local_message"] = fmt.Sprintf("%d local control records", localCount)

	if s.tugboatClient == nil {
		check["status"] = "skipped"
		check["remote_status"] = "unavailable"
		check["remote_reason"] = "remote provider not configured"
		return check, nil
	}

	// Get remote controls for comparison
	remoteControls, err := s.tugboatClient.GetAllControls(ctx, opts.OrgID, opts.Framework)
	if err != nil {
		check["status"] = "skipped"
		check["remote_status"] = "unreachable"
		check["remote_reason"] = remoteSkipReason(err)
		return check, nil
	}

	remoteCount := len(remoteControls)
	check["remote_count"] = remoteCount

	// Records of another provider, and local ones, are not expected there.
	localCount = linkedCount(localControls, "tugboat")
	check["linked_count"] = localCount

	if localCount != remoteCount {
		check["status"] = "warning"
		check["message"] = fmt.Sprintf("Control count mismatch: local=%d, remote=%d", localCount, remoteCount)
	} else {
		check["message"] = fmt.Sprintf("Control count matches: %d controls", localCount)
	}

	// Since we unified the control model, detailed data check is no longer needed
	// All controls now contain complete information in a single model

	return check, nil
}

// validateEvidenceTaskData validates evidence task data consistency
func (s *SyncService) validateEvidenceTaskData(ctx context.Context, opts SyncOptions) (map[string]interface{}, error) {
	// Get local evidence tasks
	localTasks, err := s.storage.GetAllEvidenceTasks()
	if err != nil {
		return nil, fmt.Errorf("failed to get local evidence tasks: %w", err)
	}

	localCount := len(localTasks)

	check := map[string]interface{}{
		"local_count": localCount,
		"status":      "valid",
	}

	check["local_message"] = fmt.Sprintf("%d local evidence task records", localCount)

	if s.tugboatClient == nil {
		check["status"] = "skipped"
		check["remote_status"] = "unavailable"
		check["remote_reason"] = "remote provider not configured"
		return check, nil
	}

	// Get remote evidence tasks for comparison
	remoteTasks, err := s.tugboatClient.GetAllEvidenceTasks(ctx, opts.OrgID, opts.Framework)
	if err != nil {
		check["status"] = "skipped"
		check["remote_status"] = "unreachable"
		check["remote_reason"] = remoteSkipReason(err)
		return check, nil
	}

	remoteCount := len(remoteTasks)
	check["remote_count"] = remoteCount

	// Records of another provider, and local ones, are not expected there.
	localCount = linkedCount(localTasks, "tugboat")
	check["linked_count"] = localCount

	if localCount != remoteCount {
		check["status"] = "warning"
		check["message"] = fmt.Sprintf("Evidence task count mismatch: local=%d, remote=%d", localCount, remoteCount)
	} else {
		check["message"] = fmt.Sprintf("Evidence task count matches: %d tasks", localCount)
	}

	// Since we unified the evidence task model, detailed data check is no longer needed
	// All evidence tasks now contain complete information in a single model

	return check, nil
}

// validateDataIntegrity validates data integrity and relationships
func (s *SyncService) validateDataIntegrity(ctx context.Context) (map[string]interface{}, error) {
	check := map[string]interface{}{
		"status":  "valid",
		"message": "Data integrity checks passed",
	}

	var issues []string

	// Check for orphaned data
	evidenceTasks, err := s.storage.GetAllEvidenceTasks()
	if err != nil {
		return nil, fmt.Errorf("failed to get evidence tasks: %w", err)
	}

	controls, err := s.storage.GetAllControls()
	if err != nil {
		return nil, fmt.Errorf("failed to get controls: %w", err)
	}

	policies, err := s.storage.GetAllPolicies()
	if err != nil {
		return nil, fmt.Errorf("failed to get policies: %w", err)
	}

	// Check for broken references in evidence tasks
	var brokenControlRefs []string
	for _, task := range evidenceTasks {
		for _, value := range task.Controls {
			if !slices.ContainsFunc(controls, func(c domain.Control) bool { return storage.ControlMatches(c, value) }) {
				brokenControlRefs = append(brokenControlRefs, fmt.Sprintf("Task %s references missing control %s", taskName(task), value))
			}
		}
	}

	if len(brokenControlRefs) > 0 {
		issues = append(issues, fmt.Sprintf("Broken control references: %d found", len(brokenControlRefs)))
		check["broken_control_refs"] = brokenControlRefs
	}

	// Check for data consistency issues
	var inconsistencies []string

	// A task without a framework is worth a note only when nothing it is
	// linked to has one either.
	for _, task := range evidenceTasks {
		if !hasFramework(task, controls, policies) {
			ref := taskName(task)
			inconsistencies = append(inconsistencies, fmt.Sprintf(
				"Task %s has no framework, and nothing it is linked to has one; set it with `grctool request task edit %s --framework SOC2`, or link a control that has one with `grctool control link <control> --task %s`",
				ref, ref, ref))
		}
	}

	if len(inconsistencies) > 0 {
		issues = append(issues, fmt.Sprintf("Data inconsistencies: %d found", len(inconsistencies)))
		check["inconsistencies"] = inconsistencies
	}

	files, err := s.storage.ClassifyEntityFiles()
	if err != nil {
		return nil, fmt.Errorf("failed to inspect local entity files: %w", err)
	}
	if len(files.Missing) > 0 || len(files.Extra) > 0 || len(files.Corrupt) > 0 || len(files.MarkdownUnverified) > 0 {
		check["missing_files"] = files.Missing
		check["extra_files"] = files.Extra
		check["corrupt_files"] = files.Corrupt
		check["markdown_unverified"] = files.MarkdownUnverified
		for _, path := range files.Missing {
			issues = append(issues, "missing "+path)
		}
		for _, path := range files.Extra {
			issues = append(issues, "extra "+path)
		}
		for _, path := range files.Corrupt {
			issues = append(issues, "corrupt "+path)
		}
		for _, path := range files.MarkdownUnverified {
			issues = append(issues, "markdown not verified "+path+" (other synced entities of this type have markdown)")
		}
	}

	// A corrupt or missing file is a failure. Extra files and broken
	// relationships stay warnings. Missing markdown is a warning only for a
	// provider-linked entity when another synced entity of that type has markdown.
	if len(issues) > 0 {
		if len(files.Missing) > 0 || len(files.Corrupt) > 0 {
			check["status"] = "error"
		} else {
			check["status"] = "warning"
		}
		check["message"] = fmt.Sprintf("Data integrity issues found: %s", strings.Join(issues, "; "))
		check["issues"] = issues
	}

	return check, nil
}

// generatePolicyDocument creates a comprehensive markdown document for a policy
func (s *SyncService) generatePolicyDocument(policy *domain.Policy) error {
	// Generate the document content
	documentContent := s.policyFormatter.ToDocumentMarkdown(policy)

	// Generate filename
	filename := s.policyFormatter.GetDocumentFilename(policy)

	// Use document service to write the file
	return s.documentService.GenerateDocument(PolicyDocument, filename, documentContent)
}

// generateControlDocument creates a comprehensive markdown document for a control
func (s *SyncService) generateControlDocument(control *domain.Control) error {
	// Generate the document content
	documentContent := s.controlFormatter.ToDocumentMarkdown(control)

	// Generate filename
	filename := s.controlFormatter.GetDocumentFilename(control)

	// Use document service to write the file
	return s.documentService.GenerateDocument(ControlDocument, filename, documentContent)
}

// generateEvidenceTaskDocument creates a comprehensive markdown document for an evidence task
func (s *SyncService) generateEvidenceTaskDocument(task *domain.EvidenceTask) error {
	// Generate the document content
	documentContent := s.evidenceTaskFormatter.ToDocumentMarkdown(task)

	// Generate filename
	filename := s.evidenceTaskFormatter.GetDocumentFilename(task)

	// Use document service to write the file
	return s.documentService.GenerateDocument(EvidenceTaskDocument, filename, documentContent)
}

func taskName(task domain.EvidenceTask) string {
	if task.ReferenceID != "" {
		return task.ReferenceID
	}
	return task.ID
}

// hasFramework reports whether the task, or a control or policy it is linked
// to, names a framework.
func hasFramework(task domain.EvidenceTask, controls []domain.Control, policies []domain.Policy) bool {
	named := func(framework string, codes []domain.FrameworkCode) bool {
		return framework != "" || slices.ContainsFunc(codes, func(c domain.FrameworkCode) bool { return c.Framework != "" })
	}
	if named(task.Framework, task.FrameworkCodes) {
		return true
	}
	linked := slices.Clone(task.RelatedControls)
	for _, control := range controls {
		if slices.ContainsFunc(task.Controls, func(v string) bool { return storage.ControlMatches(control, v) }) ||
			slices.ContainsFunc(task.RelatedControls, func(c domain.Control) bool { return storage.EmbeddedControlMatches(control, c) }) {
			linked = append(linked, control)
		}
	}
	for _, control := range linked {
		if named(control.Framework, control.FrameworkCodes) {
			return true
		}
	}
	for _, policy := range task.RelatedPolicies {
		if policy.Framework != "" {
			return true
		}
	}
	return slices.ContainsFunc(policies, func(p domain.Policy) bool {
		return p.Framework != "" && slices.Contains(task.Policies, p.ID)
	})
}
