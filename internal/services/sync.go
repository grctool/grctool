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
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/adapters"
	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/events"
	"github.com/grctool/grctool/internal/formatters"
	"github.com/grctool/grctool/internal/interfaces"
	"github.com/grctool/grctool/internal/interpolation"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/models"
	"github.com/grctool/grctool/internal/naming"
	"github.com/grctool/grctool/internal/providers"
	tugboatProvider "github.com/grctool/grctool/internal/providers/tugboat"
	"github.com/grctool/grctool/internal/registry"
	"github.com/grctool/grctool/internal/storage"
	"github.com/grctool/grctool/internal/tugboat"
	tugboatModels "github.com/grctool/grctool/internal/tugboat/models"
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
	OrgID       string `json:"org_id"`
	Framework   string `json:"framework,omitempty"`
	Policies    bool   `json:"policies"`
	Controls    bool   `json:"controls"`
	Evidence    bool   `json:"evidence"`
	Submissions bool   `json:"submissions"`
}

// SyncResult represents the result of a synchronization operation
type SyncResult struct {
	Policies      SyncStats     `json:"policies"`
	Controls      SyncStats     `json:"controls"`
	EvidenceTasks SyncStats     `json:"evidence_tasks"`
	Submissions   SyncStats     `json:"submissions"`
	Duration      time.Duration `json:"duration"`
	Errors        []string      `json:"errors,omitempty"`
	StartTime     time.Time     `json:"start_time"`
	EndTime       time.Time     `json:"end_time"`
}

// SyncStats represents statistics for a sync operation
type SyncStats struct {
	Total      int `json:"total"`
	Synced     int `json:"synced"`
	Detailed   int `json:"detailed"`
	Errors     int `json:"errors"`
	Skipped    int `json:"skipped"`
	Downloaded int `json:"downloaded"` // For submissions: number of files downloaded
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
			} else {
				result.Policies.Total += stats.Total
				result.Policies.Synced += stats.Synced
				result.Policies.Detailed += stats.Detailed
				result.Policies.Errors += stats.Errors
			}
		}

		if opts.Controls {
			stats, err := s.syncControlsFromProvider(ctx, provider, opts)
			if err != nil {
				result.Errors = append(result.Errors, fmt.Sprintf("Control sync failed (provider %s): %v", name, err))
			} else {
				result.Controls.Total += stats.Total
				result.Controls.Synced += stats.Synced
				result.Controls.Detailed += stats.Detailed
				result.Controls.Errors += stats.Errors
			}
		}

		if opts.Evidence {
			stats, err := s.syncEvidenceTasksFromProvider(ctx, provider, opts)
			if err != nil {
				result.Errors = append(result.Errors, fmt.Sprintf("Evidence task sync failed (provider %s): %v", name, err))
			} else {
				result.EvidenceTasks.Total += stats.Total
				result.EvidenceTasks.Synced += stats.Synced
				result.EvidenceTasks.Detailed += stats.Detailed
				result.EvidenceTasks.Errors += stats.Errors
			}
		}
	}

	// Sync submissions if requested (still uses direct Tugboat client)
	if opts.Submissions {
		if err := s.syncSubmissions(ctx, opts, &result.Submissions); err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("Submission sync failed: %v", err))
		}
	}

	result.EndTime = time.Now()
	result.Duration = result.EndTime.Sub(result.StartTime)

	return result, nil
}

// Internal sync methods

// syncPolicies is a backward-compatible wrapper that delegates to the first
// registered provider. Kept for callers that use the old SyncOptions pattern.
func (s *SyncService) syncPolicies(ctx context.Context, opts SyncOptions, stats *SyncStats) error {
	providerNames := s.registry.List()
	for _, name := range providerNames {
		provider, err := s.registry.Get(name)
		if err != nil {
			stats.Errors++
			continue
		}
		provStats, err := s.syncPoliciesFromProvider(ctx, provider, opts)
		if err != nil {
			return err
		}
		stats.Total += provStats.Total
		stats.Synced += provStats.Synced
		stats.Detailed += provStats.Detailed
		stats.Errors += provStats.Errors
	}
	return nil
}

// syncControls is a backward-compatible wrapper that delegates to the first
// registered provider. Kept for callers that use the old SyncOptions pattern.
func (s *SyncService) syncControls(ctx context.Context, opts SyncOptions, stats *SyncStats) error {
	providerNames := s.registry.List()
	for _, name := range providerNames {
		provider, err := s.registry.Get(name)
		if err != nil {
			stats.Errors++
			continue
		}
		provStats, err := s.syncControlsFromProvider(ctx, provider, opts)
		if err != nil {
			return err
		}
		stats.Total += provStats.Total
		stats.Synced += provStats.Synced
		stats.Detailed += provStats.Detailed
		stats.Errors += provStats.Errors
	}
	return nil
}

// syncEvidenceTasks is a backward-compatible wrapper that delegates to
// registered providers. Kept for callers that use the old SyncOptions pattern.
func (s *SyncService) syncEvidenceTasks(ctx context.Context, opts SyncOptions, stats *SyncStats) error {
	providerNames := s.registry.List()
	for _, name := range providerNames {
		provider, err := s.registry.Get(name)
		if err != nil {
			stats.Errors++
			continue
		}
		provStats, err := s.syncEvidenceTasksFromProvider(ctx, provider, opts)
		if err != nil {
			return err
		}
		stats.Total += provStats.Total
		stats.Synced += provStats.Synced
		stats.Detailed += provStats.Detailed
		stats.Errors += provStats.Errors
	}
	return nil
}

// syncPoliciesFromProvider fetches all policies from a single DataProvider,
// processes reference IDs, saves to storage, and generates documents.
func (s *SyncService) syncPoliciesFromProvider(ctx context.Context, provider interfaces.DataProvider, opts SyncOptions) (*SyncStats, error) {
	stats := &SyncStats{}

	// Fetch all policies from the provider using pagination
	allPolicies, err := s.fetchAllPolicies(ctx, provider, opts.Framework)
	if err != nil {
		return stats, fmt.Errorf("failed to get policies from provider %s: %w", provider.Name(), err)
	}

	stats.Total = len(allPolicies)
	stats.Detailed = len(allPolicies)

	// Process reference IDs for all policies. The processor only proposes
	// references: master-derived ones (P36) are claims, and the allocator, which
	// knows every ledger row and entity file, decides what each policy gets.
	refProcessor := domain.NewPolicyReferenceProcessor()
	processedPolicies := refProcessor.ProcessPolicyReferences(allPolicies)

	err = s.withAllocator(func(a *registry.Allocator) error {
		for i := range processedPolicies {
			policy := &processedPolicies[i]

			if policy.MasterPolicyID == "" {
				policy.ReferenceID = "" // auto-assigned: let the ledger allocate
			}
			if ref, ok := a.Policies.GetReference(policy.ID); ok {
				policy.ReferenceID = ref // re-sync keeps the reference it has
			}
			if stored, twin := s.storedTwinReference("policy", policy.ID, a.Policies.GetReference, a.Policies.GetPolicyID, func(id string) (string, bool) {
				p, getErr := s.storage.GetPolicy(id)
				if getErr != nil || p == nil {
					return "", false
				}
				return p.ReferenceID, true
			}); twin {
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
			if saveErr := s.savePolicyThroughDataService(ctx, policy); saveErr != nil {
				stats.Errors++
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
		}
		return nil
	})
	if err != nil {
		return stats, fmt.Errorf("allocate policy references: %w", err)
	}

	return stats, nil
}

// syncControlsFromProvider fetches all controls from a single DataProvider,
// processes reference IDs, saves to storage, and generates documents.
func (s *SyncService) syncControlsFromProvider(ctx context.Context, provider interfaces.DataProvider, opts SyncOptions) (*SyncStats, error) {
	stats := &SyncStats{}

	// Fetch all controls from the provider using pagination
	allControls, err := s.fetchAllControls(ctx, provider, opts.Framework)
	if err != nil {
		return stats, fmt.Errorf("failed to get controls from provider %s: %w", provider.Name(), err)
	}

	stats.Total = len(allControls)
	stats.Detailed = len(allControls)

	// Process reference IDs for all controls. A framework prefix in the name
	// (AC1 - ...) is a claim; the rest get their reference from the ledger.
	refProcessor := domain.NewControlReferenceProcessor()
	processedControls := refProcessor.ProcessControlReferences(allControls)

	err = s.withAllocator(func(a *registry.Allocator) error {
		for i := range processedControls {
			control := &processedControls[i]

			if _, _, hasPrefix := refProcessor.ExtractReferenceID(allControls[i].Name); !hasPrefix {
				control.ReferenceID = ""
			}
			if ref, ok := a.Controls.GetReference(control.ID); ok {
				control.ReferenceID = ref
			}
			if stored, twin := s.storedTwinReference("control", control.ID, a.Controls.GetReference, a.Controls.GetControlID, func(id string) (string, bool) {
				c, getErr := s.storage.GetControl(id)
				if getErr != nil || c == nil {
					return "", false
				}
				return c.ReferenceID, true
			}); twin {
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
			if saveErr := s.saveControlThroughDataService(ctx, control); saveErr != nil {
				stats.Errors++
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
		}
		return nil
	})
	if err != nil {
		return stats, fmt.Errorf("allocate control references: %w", err)
	}

	return stats, nil
}

// syncEvidenceTasksFromProvider fetches all evidence tasks from a single DataProvider,
// processes reference IDs, preserves existing references, saves to storage,
// and generates documents.
func (s *SyncService) syncEvidenceTasksFromProvider(ctx context.Context, provider interfaces.DataProvider, opts SyncOptions) (*SyncStats, error) {
	stats := &SyncStats{}

	// Fetch all evidence tasks from the provider using pagination
	allTasks, err := s.fetchAllEvidenceTasks(ctx, provider, opts.Framework)
	if err != nil {
		return stats, fmt.Errorf("failed to get evidence tasks from provider %s: %w", provider.Name(), err)
	}

	stats.Total = len(allTasks)

	// First pass: process related controls and preserve existing reference IDs
	var domainTasks []domain.EvidenceTask
	for _, domainTask := range allTasks {
		// Process reference IDs for related controls
		refProcessor := domain.NewControlReferenceProcessor()
		processedControls := refProcessor.ProcessControlReferences(domainTask.RelatedControls)
		domainTask.RelatedControls = processedControls

		// Check if we have an existing task with a reference ID
		existingTask, getErr := s.storage.GetEvidenceTask(domainTask.ID)
		if getErr == nil && existingTask.ReferenceID != "" {
			// Preserve the existing reference ID
			domainTask.ReferenceID = existingTask.ReferenceID
		}

		domainTasks = append(domainTasks, domainTask)
		stats.Synced++
		stats.Detailed++
	}

	// Register all tasks in the ledger and update their information. The
	// allocator holds the lock and every held reference for the whole step.
	err = s.withAllocator(func(a *registry.Allocator) error {
		s.evidenceTaskRegistry = a.Tasks
		s.evidenceTaskFormatter.SetRegistry(a.Tasks)

		for i := range domainTasks {
			// Register/update the task in the registry (this modifies the task)
			if stored, twin := s.storedTwinReference("evidence task", domainTasks[i].ID, a.Tasks.GetReference, a.Tasks.GetTaskID, func(id string) (string, bool) {
				t, taskErr := s.storage.GetEvidenceTask(id)
				if taskErr != nil || t == nil {
					return "", false
				}
				return t.ReferenceID, true
			}); twin {
				domainTasks[i].ReferenceID = stored
			} else {
				s.evidenceTaskFormatter.RegisterTask(&domainTasks[i])
			}

			// Save the updated task with its reference ID
			if saveErr := s.saveEvidenceTaskThroughDataService(ctx, &domainTasks[i]); saveErr != nil {
				s.logger.Warn("Failed to save updated evidence task",
					logger.String("task_id", domainTasks[i].ID),
					logger.String("provider", provider.Name()),
					logger.Error(saveErr))
			}

			// Generate evidence task document
			if documentErr := s.generateEvidenceTaskDocument(&domainTasks[i]); documentErr != nil {
				s.logger.Warn("Failed to generate evidence task document",
					logger.String("task_id", domainTasks[i].ID),
					logger.String("provider", provider.Name()),
					logger.Error(documentErr))
			}
		}
		return nil
	})
	if err != nil {
		return stats, fmt.Errorf("allocate evidence task references: %w", err)
	}

	return stats, nil
}

// storedTwinReference handles a stored record whose reference the ledger gave
// to a different record because the two are the same reference under the
// current comparison (v0.0.5 compared as typed, so AC-1 and AC1 could both be
// stored for two provider records). The ledger can bind only one of them.
// Giving the other a new reference would rename its file and change what an
// auditor was already shown, so the record keeps the reference it has, both
// records stay as they are, and the user is told how to resolve it.
func (s *SyncService) storedTwinReference(kind, id string, boundRef func(string) (string, bool), holderOf func(string) (string, bool), stored func(string) (string, bool)) (string, bool) {
	if _, bound := boundRef(id); bound {
		return "", false
	}
	ref, ok := stored(id)
	if !ok || strings.TrimSpace(ref) == "" {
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
// when fn returns.
func (s *SyncService) withAllocator(fn func(a *registry.Allocator) error) error {
	a, err := registry.OpenAllocator(s.baseDir, s.storage, s.logger)
	if err != nil {
		return err
	}
	defer a.Close()
	for _, w := range a.Warnings {
		s.logger.Warn(w)
	}
	fnErr := fn(a)
	if err := a.Save(); err != nil {
		return err
	}
	return fnErr
}

// fetchAllPolicies retrieves all policies from a DataProvider, handling pagination.
func (s *SyncService) fetchAllPolicies(ctx context.Context, provider interfaces.DataProvider, framework string) ([]domain.Policy, error) {
	var allPolicies []domain.Policy
	page := 1
	pageSize := 100

	for {
		policies, _, err := provider.ListPolicies(ctx, interfaces.ListOptions{
			Page:      page,
			PageSize:  pageSize,
			Framework: framework,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to list policies page %d: %w", page, err)
		}

		allPolicies = append(allPolicies, policies...)

		if len(policies) < pageSize {
			break
		}
		page++
	}

	return allPolicies, nil
}

// fetchAllControls retrieves all controls from a DataProvider, handling pagination.
func (s *SyncService) fetchAllControls(ctx context.Context, provider interfaces.DataProvider, framework string) ([]domain.Control, error) {
	var allControls []domain.Control
	page := 1
	pageSize := 100

	for {
		controls, _, err := provider.ListControls(ctx, interfaces.ListOptions{
			Page:      page,
			PageSize:  pageSize,
			Framework: framework,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to list controls page %d: %w", page, err)
		}

		allControls = append(allControls, controls...)

		if len(controls) < pageSize {
			break
		}
		page++
	}

	return allControls, nil
}

// fetchAllEvidenceTasks retrieves all evidence tasks from a DataProvider, handling pagination.
func (s *SyncService) fetchAllEvidenceTasks(ctx context.Context, provider interfaces.DataProvider, framework string) ([]domain.EvidenceTask, error) {
	var allTasks []domain.EvidenceTask
	page := 1
	pageSize := 100

	for {
		tasks, _, err := provider.ListEvidenceTasks(ctx, interfaces.ListOptions{
			Page:      page,
			PageSize:  pageSize,
			Framework: framework,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to list evidence tasks page %d: %w", page, err)
		}

		allTasks = append(allTasks, tasks...)

		if len(tasks) < pageSize {
			break
		}
		page++
	}

	return allTasks, nil
}

func (s *SyncService) syncSubmissions(ctx context.Context, opts SyncOptions, stats *SyncStats) error {
	// Try provider-based path: resolve a single evidence-capable provider.
	submitter, providerName, resolveErr := s.resolveEvidenceSubmitter()
	if resolveErr != nil {
		return resolveErr
	}
	if submitter != nil {
		return s.syncSubmissionsViaProvider(ctx, opts, stats, submitter, providerName)
	}

	// Fallback: direct Tugboat client (legacy path)
	if s.tugboatClient == nil {
		return fmt.Errorf("no evidence submitter available: tugboat provider not registered and no direct client configured")
	}
	return s.syncSubmissionsLegacy(ctx, opts, stats)
}

// resolveEvidenceSubmitter checks the registry for a provider that implements EvidenceSubmitter.
func (s *SyncService) resolveEvidenceSubmitter() (interfaces.EvidenceSubmitter, string, error) {
	var candidates []string
	for _, name := range s.registry.List() {
		provider, err := s.registry.Get(name)
		if err != nil || !provider.Capabilities().SupportsEvidenceTasks {
			continue
		}
		if submitter, ok := provider.(interfaces.EvidenceSubmitter); ok && submitter != nil {
			candidates = append(candidates, name)
		}
	}
	if len(candidates) > 1 {
		return nil, "", fmt.Errorf("multiple providers support evidence submission; provider selection is required: %s", strings.Join(candidates, ", "))
	}
	if len(candidates) == 0 {
		return nil, "", nil
	}
	provider, err := s.registry.Get(candidates[0])
	if err != nil {
		return nil, "", err
	}
	submitter, ok := provider.(interfaces.EvidenceSubmitter)
	if !ok {
		return nil, "", nil
	}
	return submitter, candidates[0], nil
}

// syncSubmissionsViaProvider syncs submissions using the EvidenceSubmitter interface.
func (s *SyncService) syncSubmissionsViaProvider(ctx context.Context, opts SyncOptions, stats *SyncStats, submitter interfaces.EvidenceSubmitter, providerName string) error {
	// Get all evidence tasks via the registry (already provider-based)
	tasks, err := s.getAllEvidenceTasksFromProvider(ctx, opts.Framework, providerName)
	if err != nil {
		return fmt.Errorf("failed to get evidence tasks for submission sync: %w", err)
	}

	totalAttachments := 0

	for _, task := range tasks {
		taskID := task.ID
		if extID, ok := task.ExternalIDs[providerName]; ok {
			taskID = extID
		}

		atts, _, err := submitter.ListAttachments(ctx, taskID, interfaces.ListOptions{})
		if err != nil {
			s.logger.Warn("Failed to list attachments for evidence task",
				logger.String("task_id", taskID),
				logger.Error(err))
			stats.Errors++
			continue
		}

		totalAttachments += len(atts)

		if err := s.saveInterfaceAttachmentsForTask(ctx, task, atts, submitter, stats); err != nil {
			s.logger.Warn("Failed to save attachments for evidence task",
				logger.String("task_id", taskID),
				logger.Error(err))
			stats.Errors++
			continue
		}

		stats.Synced++
	}

	stats.Total = totalAttachments
	stats.Detailed = totalAttachments - stats.Errors
	return nil
}

// saveInterfaceAttachmentsForTask saves attachments retrieved via the EvidenceSubmitter interface.
func (s *SyncService) saveInterfaceAttachmentsForTask(ctx context.Context, task domain.EvidenceTask, atts []interfaces.Attachment, submitter interfaces.EvidenceSubmitter, stats *SyncStats) error {
	downloaded := stats.Downloaded
	defer func() {
		if stats.Downloaded > downloaded {
			events.Raise(events.PostGenerate)
		}
	}()
	if len(atts) == 0 {
		return nil
	}

	taskRef := task.ReferenceID
	if taskRef == "" {
		s.logger.Warn("Evidence task has no reference ID, skipping attachment save",
			logger.String("task_id", task.ID))
		return nil
	}

	// Group by window
	windowMap := make(map[string][]interfaces.Attachment)
	for _, att := range atts {
		window := s.getWindowFromDate(att.CollectedDate)
		windowMap[window] = append(windowMap[window], att)
	}

	for window, windowAtts := range windowMap {
		evidenceDir, err := s.storage.PrepareEvidenceArchive(taskRef, window)
		if err != nil {
			s.logger.Warn("Failed to prepare evidence directory",
				logger.String("task_ref", taskRef),
				logger.String("window", window),
				logger.Error(err))
			stats.Errors++
			continue
		}

		for _, att := range windowAtts {
			if att.Type == "url" {
				filename := fmt.Sprintf("url_reference_%s.txt", att.ID)
				destPath, err := attachmentDestination(evidenceDir, filename)
				if err != nil {
					s.logger.Warn("Rejected attachment path", logger.Error(err))
					stats.Errors++
					continue
				}
				urlContent := fmt.Sprintf("URL: %s\nNotes: %s\nCollected: %s\n", att.URL, att.Notes, att.CollectedDate)
				if err := config.WriteNewFile(destPath, []byte(urlContent), 0600); err != nil {
					s.logger.Warn("Failed to save URL reference", logger.Error(err))
					stats.Errors++
				} else {
					stats.Downloaded++
				}
			} else if att.Filename != "" {
				destPath, err := attachmentDestination(evidenceDir, att.Filename)
				if err != nil {
					s.logger.Warn("Rejected attachment path", logger.Error(err))
					stats.Errors++
					continue
				}
				// Download via interface
				reader, _, err := submitter.DownloadAttachment(ctx, att.ID)
				if err != nil {
					s.logger.Warn("Failed to download attachment via provider",
						logger.String("attachment_id", att.ID),
						logger.Error(err))
					stats.Errors++
					continue
				}
				if reader != nil {
					data, readErr := io.ReadAll(reader)
					if err := errors.Join(readErr, reader.Close()); err != nil {
						s.logger.Warn("Failed to read attachment", logger.Error(err))
						stats.Errors++
						continue
					}
					if err := config.WriteNewFile(destPath, data, 0600); err != nil {
						s.logger.Warn("Failed to save attachment", logger.Error(err))
						stats.Errors++
						continue
					}
					stats.Downloaded++
				} else {
					stats.Skipped++
				}
			} else {
				stats.Skipped++
			}
		}
	}

	return nil
}

func attachmentDestination(dir, filename string) (string, error) {
	if !filepath.IsLocal(filename) || filepath.Base(filename) != filename || strings.ContainsRune(filename, '\\') {
		return "", fmt.Errorf("invalid attachment filename %q", filename)
	}
	return filepath.Join(dir, filename), nil
}

// getAllEvidenceTasksFromProvider fetches all evidence tasks from the first registered provider.
func (s *SyncService) getAllEvidenceTasksFromProvider(ctx context.Context, framework, providerName string) ([]domain.EvidenceTask, error) {
	provider, err := s.registry.Get(providerName)
	if err != nil {
		return nil, err
	}
	return s.fetchAllEvidenceTasks(ctx, provider, framework)
}

// syncSubmissionsLegacy is the original direct Tugboat client submission sync.
func (s *SyncService) syncSubmissionsLegacy(ctx context.Context, opts SyncOptions, stats *SyncStats) error {
	apiTasks, err := s.tugboatClient.GetAllEvidenceTasks(ctx, opts.OrgID, opts.Framework)
	if err != nil {
		return fmt.Errorf("failed to get evidence tasks for submission sync: %w", err)
	}

	totalAttachments := 0

	for _, apiTask := range apiTasks {
		attachments, err := s.tugboatClient.GetEvidenceAttachmentsByTask(ctx, apiTask.ID)
		if err != nil {
			s.logger.Warn("Failed to get attachments for evidence task",
				logger.Int("task_id", apiTask.ID),
				logger.Error(err))
			stats.Errors++
			continue
		}

		totalAttachments += len(attachments)

		if err := s.saveAttachmentsForTask(ctx, apiTask.ID, attachments, stats); err != nil {
			s.logger.Warn("Failed to save attachments for evidence task",
				logger.Int("task_id", apiTask.ID),
				logger.Error(err))
			stats.Errors++
			continue
		}

		stats.Synced++
	}

	stats.Total = totalAttachments
	stats.Detailed = totalAttachments - stats.Errors
	return nil
}

// saveAttachmentsForTask groups and saves attachments for a specific task
// It also downloads the actual files for file-type attachments
func (s *SyncService) saveAttachmentsForTask(ctx context.Context, taskID int, attachments []tugboatModels.EvidenceAttachment, stats *SyncStats) error {
	downloaded := stats.Downloaded
	defer func() {
		if stats.Downloaded > downloaded {
			events.Raise(events.PostGenerate)
		}
	}()
	if len(attachments) == 0 {
		return nil // No attachments to save
	}

	// Get the evidence task to find its reference ID (ET-0001)
	task, err := s.storage.GetEvidenceTask(strconv.Itoa(taskID))
	if err != nil {
		// Task not found in storage - might not have been synced yet
		s.logger.Warn("Evidence task not found in storage, skipping attachment save",
			logger.Int("task_id", taskID))
		return nil
	}

	if task.ReferenceID == "" {
		s.logger.Warn("Evidence task has no reference ID, skipping attachment save",
			logger.Int("task_id", taskID))
		return nil
	}

	// Group attachments by collection window
	// For now, we'll use the collection date to determine the window
	// TODO: Implement proper window detection based on collection_interval
	windowMap := make(map[string][]tugboatModels.EvidenceAttachment)
	for _, attachment := range attachments {
		// Extract year-quarter from collection date (YYYY-MM-DD -> YYYY-Qn)
		window := s.getWindowFromDate(attachment.Collected)
		windowMap[window] = append(windowMap[window], attachment)
	}

	// Save attachments for each window
	for window, windowAttachments := range windowMap {
		// Download actual files to archive/ subfolder for file-type attachments
		evidenceDir, err := s.storage.PrepareEvidenceArchive(task.ReferenceID, window)
		if err != nil {
			s.logger.Warn("Failed to prepare evidence directory",
				logger.String("task_ref", task.ReferenceID),
				logger.String("window", window),
				logger.Error(err))
			stats.Errors++
			continue
		}
		taskDirName := filepath.Base(filepath.Dir(filepath.Dir(evidenceDir)))

		s.logger.Debug("Processing attachments for window",
			logger.String("task_ref", task.ReferenceID),
			logger.String("window", window),
			logger.Int("total_attachments", len(windowAttachments)))

		for _, att := range windowAttachments {
			if att.Type == "file" && att.Attachment != nil {
				// Download the file
				filename := att.Attachment.OriginalFilename
				if filename == "" {
					filename = fmt.Sprintf("attachment_%d", att.ID)
				}
				destPath, nameErr := attachmentDestination(evidenceDir, filename)
				if nameErr != nil {
					s.logger.Warn("Rejected attachment path", logger.Error(nameErr))
					stats.Errors++
					continue
				}

				s.logger.Debug("Downloading attachment file",
					logger.Int("attachment_id", att.ID),
					logger.String("filename", filename),
					logger.String("dest", destPath))

				if err := s.tugboatClient.DownloadAttachment(ctx, att.ID, destPath); err != nil {
					s.logger.Warn("Failed to download attachment",
						logger.Int("attachment_id", att.ID),
						logger.String("filename", filename),
						logger.Error(err))
					stats.Errors++
					continue
				}

				stats.Downloaded++
			} else if att.Type == "url" {
				// Save URL to a text file
				filename := fmt.Sprintf("url_reference_%d.txt", att.ID)
				destPath := filepath.Join(evidenceDir, filename)
				urlContent := fmt.Sprintf("URL: %s\nNotes: %s\nCollected: %s\n", att.URL, att.Notes, att.Collected)
				if writeErr := config.WriteNewFile(destPath, []byte(urlContent), 0600); writeErr != nil {
					s.logger.Warn("Failed to save URL reference",
						logger.Int("attachment_id", att.ID),
						logger.Error(writeErr))
					stats.Errors++
				} else {
					stats.Downloaded++
				}
			} else {
				// Log skipped attachments for debugging
				s.logger.Debug("Skipping attachment - not downloadable",
					logger.Int("attachment_id", att.ID),
					logger.String("type", att.Type),
					logger.Field{Key: "has_attachment_object", Value: att.Attachment != nil})
				stats.Skipped++
			}
		}

		submission := s.convertAttachmentsToSubmission(task.ReferenceID, taskDirName, strconv.Itoa(taskID), window, windowAttachments)
		if saveErr := s.storage.SaveSubmissionToSubfolder(submission, naming.SubfolderArchive); saveErr != nil {
			s.logger.Warn("Failed to save submission for window",
				logger.String("task_ref", task.ReferenceID),
				logger.String("window", window),
				logger.Error(saveErr))
			continue
		}

		// Also save to submission history in submitted/ subfolder
		history, err := s.storage.LoadSubmissionHistory(task.ReferenceID, window)
		if err != nil {
			// History doesn't exist yet, create new one
			history = &models.SubmissionHistory{
				TaskRef: task.ReferenceID,
				Window:  window,
				Entries: []models.SubmissionHistoryEntry{},
			}
		}

		// Add entries from attachments (one per attachment)
		for _, att := range windowAttachments {
			entry := models.SubmissionHistoryEntry{
				SubmissionID: strconv.Itoa(att.ID),
				SubmittedAt:  s.parseTime(att.Created),
				SubmittedBy:  s.getDisplayName(att.Owner),
				Status:       "accepted", // Tugboat attachments are already accepted
				FileCount:    1,
				Notes:        att.Notes,
			}
			history.Entries = append(history.Entries, entry)
		}

		if err := s.storage.SaveSubmissionHistoryToSubfolder(history, naming.SubfolderArchive); err != nil {
			s.logger.Warn("Failed to save submission history",
				logger.String("task_ref", task.ReferenceID),
				logger.String("window", window),
				logger.Error(err))
		}
	}

	return nil
}

// Domain storage integration methods
// These methods save domain models directly to domain storage

func (s *SyncService) savePolicyThroughDataService(ctx context.Context, policy *domain.Policy) error {
	// Lifecycle state is local; a fetched record never carries it.
	if existing, err := s.storage.GetPolicy(policy.ID); err == nil && existing != nil && policy.LifecycleState == "" {
		policy.LifecycleState = existing.LifecycleState
	}
	return s.storage.SavePolicy(policy)
}

func (s *SyncService) saveControlThroughDataService(ctx context.Context, control *domain.Control) error {
	if existing, err := s.storage.GetControl(control.ID); err == nil && existing != nil && control.LifecycleState == "" {
		control.LifecycleState = existing.LifecycleState
	}
	return s.storage.SaveControl(control)
}

func (s *SyncService) saveEvidenceTaskThroughDataService(ctx context.Context, task *domain.EvidenceTask) error {
	if existing, err := s.storage.GetEvidenceTask(task.ID); err == nil && existing != nil && task.LifecycleState == "" {
		task.LifecycleState = existing.LifecycleState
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

	// Create lookup maps for efficient checking
	controlMap := make(map[string]bool)
	for _, control := range controls {
		controlMap[fmt.Sprintf("%s", control.ID)] = true
	}

	policyMap := make(map[string]bool)
	for _, policy := range policies {
		policyMap[policy.ID] = true
	}

	// Check for broken references in evidence tasks
	var brokenControlRefs []string
	for _, task := range evidenceTasks {
		// Check control references using unified model
		for _, controlID := range task.Controls {
			if !controlMap[controlID] {
				brokenControlRefs = append(brokenControlRefs, fmt.Sprintf("Task %s references missing control %s", task.ID, controlID))
			}
		}
	}

	if len(brokenControlRefs) > 0 {
		issues = append(issues, fmt.Sprintf("Broken control references: %d found", len(brokenControlRefs)))
		check["broken_control_refs"] = brokenControlRefs
	}

	// Check for data consistency issues
	var inconsistencies []string

	// Check that tasks have proper framework assignments
	for _, task := range evidenceTasks {
		if task.Framework == "" {
			inconsistencies = append(inconsistencies, fmt.Sprintf("Task %s has no framework assigned", task.ID))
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

// Helper methods for submission sync

// getWindowFromDate converts a date string (YYYY-MM-DD) to a window identifier (YYYY-Qn)
func (s *SyncService) getWindowFromDate(dateStr string) string {
	// Parse date
	t, err := time.Parse("2006-01-02", dateStr)
	if err != nil {
		// Default to current quarter if parsing fails
		t = time.Now()
	}

	year := t.Year()
	month := t.Month()

	// Determine quarter based on month
	var quarter int
	switch {
	case month >= 1 && month <= 3:
		quarter = 1
	case month >= 4 && month <= 6:
		quarter = 2
	case month >= 7 && month <= 9:
		quarter = 3
	default:
		quarter = 4
	}

	return fmt.Sprintf("%d-Q%d", year, quarter)
}

// convertAttachmentsToSubmission converts Tugboat attachments to EvidenceSubmission model
func (s *SyncService) convertAttachmentsToSubmission(taskRef string, taskDirName string, taskID string, window string, attachments []tugboatModels.EvidenceAttachment) *models.EvidenceSubmission {
	now := time.Now()
	submission := &models.EvidenceSubmission{
		TaskID:            taskID,
		TaskRef:           taskRef,
		Window:            window,
		Status:            "accepted", // Tugboat attachments are already accepted
		CreatedAt:         now,
		SubmittedAt:       &now,
		AcceptedAt:        &now,
		EvidenceFiles:     []models.EvidenceFileRef{},
		TotalFileCount:    len(attachments),
		ValidationStatus:  "passed",
		CompletenessScore: 1.0,
	}

	// Convert attachments to evidence file refs
	for _, att := range attachments {
		fileRef := models.EvidenceFileRef{
			Title:  att.Notes,
			Source: att.IntegrationType,
		}

		// Handle different attachment types
		if att.Type == "file" && att.Attachment != nil {
			fileRef.Filename = att.Attachment.OriginalFilename
			fileRef.RelativePath = fmt.Sprintf("evidence/%s/%s/%s", taskDirName, window, att.Attachment.OriginalFilename)
		} else if att.Type == "url" {
			fileRef.Filename = "url_reference.txt"
			fileRef.Title = att.URL
			fileRef.RelativePath = fmt.Sprintf("evidence/%s/%s/url_%d.txt", taskDirName, window, att.ID)
		}

		submission.EvidenceFiles = append(submission.EvidenceFiles, fileRef)
	}

	// Set submitted by from first attachment owner
	if len(attachments) > 0 && attachments[0].Owner != nil {
		submission.SubmittedBy = s.getDisplayName(attachments[0].Owner)
	}

	return submission
}

// parseTime parses ISO 8601 timestamp
func (s *SyncService) parseTime(timeStr string) time.Time {
	t, err := time.Parse(time.RFC3339, timeStr)
	if err != nil {
		return time.Now()
	}
	return t
}

// getDisplayName extracts display name from organization member
func (s *SyncService) getDisplayName(member *tugboatModels.OrganizationMember) string {
	if member == nil {
		return "Unknown"
	}
	if member.DisplayName != "" {
		return member.DisplayName
	}
	if member.Email != "" {
		return member.Email
	}
	return fmt.Sprintf("%s %s", member.FirstName, member.LastName)
}
