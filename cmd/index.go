// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/storage"
	"github.com/spf13/cobra"
)

// indexCmd is the parent command for master index operations.
var indexCmd = &cobra.Command{
	Use:   "index",
	Short: "Query the master index of compliance entities",
	Long: `Query the local master index of compliance entities (policies, controls, evidence tasks).

The master index is the StorageService — all synced entities with their
GRCTool-native IDs, external IDs, and sync state.`,
}

// indexListCmd lists entities from the master index.
var indexListCmd = &cobra.Command{
	Use:   "list",
	Short: "List entities in the master index with external IDs and sync state",
	Long: `Display all entities in the local master index with their reference IDs,
external provider IDs, and sync state (last synced time and conflict flag).

Per CD-3 (FEAT-004): this queries StorageService, not the ProviderRegistry.

Examples:
  # List all entities
  grctool index list

  # Filter by entity type
  grctool index list --type policies
  grctool index list --type controls
  grctool index list --type evidence-tasks

  # Filter by provider
  grctool index list --provider tugboat

  # Entities with no external IDs
  grctool index list --native

  # Output as JSON
  grctool index list --json`,
	RunE: runIndexList,
}

// indexEntry is a row in the master index listing.
type indexEntry struct {
	Type        string            `json:"type"`
	ID          string            `json:"id"`
	ReferenceID string            `json:"reference_id,omitempty"`
	Name        string            `json:"name"`
	ExternalIDs map[string]string `json:"external_ids,omitempty"`
	LastSynced  string            `json:"last_synced,omitempty"`
	Conflict    bool              `json:"conflict"`
}

func runIndexList(cmd *cobra.Command, args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	store, err := storage.NewStorage(cfg.Storage)
	if err != nil {
		return fmt.Errorf("failed to initialize storage: %w", err)
	}
	times := store.SyncTimes()

	entityType, _ := cmd.Flags().GetString("type")
	providerFilter, _ := cmd.Flags().GetString("provider")
	nativeOnly, _ := cmd.Flags().GetBool("native")
	jsonOutput, _ := cmd.Flags().GetBool("json")

	if err := validateIndexListType(entityType); err != nil {
		return err
	}
	if err := validateMasterIndexProvider(providerFilter); err != nil {
		return err
	}
	if nativeOnly && providerFilter != "" {
		return fmt.Errorf("--native selects entities with no external IDs and cannot be combined with --provider")
	}

	var entries []indexEntry

	// Collect policies
	if entityType == "" || entityType == "policies" {
		policies, err := store.GetAllPolicies()
		if err != nil {
			return fmt.Errorf("failed to get policies: %w", err)
		}
		for _, p := range policies {
			if !indexEntrySelected(providerFilter, nativeOnly, p.ExternalIDs) {
				continue
			}
			lastSynced, conflict := syncSummary(times.Of("policy", p.ID, p.ExternalIDs, p.SyncMetadata), p.SyncMetadata)
			entries = append(entries, indexEntry{
				Type:        "policy",
				ID:          p.ID,
				ReferenceID: p.ReferenceID,
				Name:        p.Name,
				ExternalIDs: p.ExternalIDs,
				LastSynced:  lastSynced,
				Conflict:    conflict,
			})
		}
	}

	// Collect controls
	if entityType == "" || entityType == "controls" {
		controls, err := store.GetAllControls()
		if err != nil {
			return fmt.Errorf("failed to get controls: %w", err)
		}
		for _, c := range controls {
			if !indexEntrySelected(providerFilter, nativeOnly, c.ExternalIDs) {
				continue
			}
			lastSynced, conflict := syncSummary(times.Of("control", c.ID, c.ExternalIDs, c.SyncMetadata), c.SyncMetadata)
			entries = append(entries, indexEntry{
				Type:        "control",
				ID:          c.ID,
				ReferenceID: c.ReferenceID,
				Name:        c.Name,
				ExternalIDs: c.ExternalIDs,
				LastSynced:  lastSynced,
				Conflict:    conflict,
			})
		}
	}

	// Collect evidence tasks
	if entityType == "" || entityType == "evidence-tasks" {
		tasks, err := store.GetAllEvidenceTasks()
		if err != nil {
			return fmt.Errorf("failed to get evidence tasks: %w", err)
		}
		for _, t := range tasks {
			if !indexEntrySelected(providerFilter, nativeOnly, t.ExternalIDs) {
				continue
			}
			lastSynced, conflict := syncSummary(times.Of("evidence_task", t.ID, t.ExternalIDs, t.SyncMetadata), t.SyncMetadata)
			entries = append(entries, indexEntry{
				Type:        "evidence_task",
				ID:          t.ID,
				ReferenceID: t.ReferenceID,
				Name:        t.Name,
				ExternalIDs: t.ExternalIDs,
				LastSynced:  lastSynced,
				Conflict:    conflict,
			})
		}
	}

	if jsonOutput {
		data, err := json.MarshalIndent(entries, "", "  ")
		if err != nil {
			return fmt.Errorf("failed to marshal index: %w", err)
		}
		cmd.Println(string(data))
		return nil
	}

	if len(entries) == 0 {
		cmd.Println("No entities found in the master index.")
		return nil
	}

	// Human-readable table
	cmd.Printf("%-15s %-14s %-16s %-30s %-20s %-9s %s\n",
		"TYPE", "ID", "REFERENCE", "NAME", "LAST SYNCED", "CONFLICT", "EXTERNAL IDS")
	cmd.Println(strings.Repeat("-", 120))

	for _, e := range entries {
		name := e.Name
		if len(name) > 28 {
			name = name[:28] + ".."
		}
		lastSynced := e.LastSynced
		if lastSynced == "" {
			lastSynced = "-"
		}
		conflict := "-"
		if e.Conflict {
			conflict = "yes"
		}
		extIDs := formatExternalIDs(e.ExternalIDs)
		cmd.Printf("%-15s %-14s %-16s %-30s %-20s %-9s %s\n",
			e.Type, e.ID, e.ReferenceID, name, lastSynced, conflict, extIDs)
	}

	// Summary
	counts := map[string]int{}
	for _, e := range entries {
		counts[e.Type]++
	}
	parts := make([]string, 0)
	for _, t := range []string{"policy", "control", "evidence_task"} {
		if c, ok := counts[t]; ok {
			parts = append(parts, fmt.Sprintf("%d %s", c, strings.ToLower(entityTypePluralLabel(t))))
		}
	}
	cmd.Printf("\n%d entities total (%s).\n", len(entries), strings.Join(parts, ", "))
	return nil
}

// syncSummary reduces an entity's per-provider SyncMetadata to a compact
// summary: the newest last-sync time across providers, and whether the
// entity carries an unresolved conflict.
func syncSummary(times map[string]time.Time, sm *domain.SyncMetadata) (lastSynced string, conflict bool) {
	if sm == nil {
		return "", false
	}
	var newest time.Time
	for _, t := range times {
		if t.After(newest) {
			newest = t
		}
	}
	if !newest.IsZero() {
		lastSynced = newest.Format(time.RFC3339)
	}
	conflict = sm.ConflictState != ""
	return lastSynced, conflict
}

// indexLookupCmd resolves a provider-native external ID to its local entity.
var indexLookupCmd = &cobra.Command{
	Use:   "lookup",
	Short: "Resolve a provider external ID to its master-index entity",
	Long: `Resolve a provider-native external ID (e.g. a Tugboat Logic numeric ID) to the
entity it maps to in the local master index.

Searches policies, controls, and evidence tasks for the given provider's
external ID via the existing Get{Policy,Control,EvidenceTask}ByExternalID
lookups. Restrict the search to one entity kind with --type.

This reads only the local master index (StorageService); it makes no
provider API calls.

Examples:
  # Resolve a Tugboat external ID, searching every entity type
  grctool index lookup --provider tugboat --external-id 327992

  # Restrict the search to evidence tasks
  grctool index lookup --provider tugboat --external-id 327992 --type evidence_task

  # Output as JSON
  grctool index lookup --provider tugboat --external-id 327992 --json`,
	// A not-found result is a normal, expected outcome that still needs to
	// print a clean --json body to stdout; cobra's default usage dump on
	// error would otherwise land in that same stream.
	SilenceUsage: true,
	RunE:         runIndexLookup,
}

// lookupResult is the outcome of an `index lookup` query.
type lookupResult struct {
	Found       bool              `json:"found"`
	Provider    string            `json:"provider"`
	ExternalID  string            `json:"external_id"`
	Type        string            `json:"type,omitempty"`
	ID          string            `json:"id,omitempty"`
	ReferenceID string            `json:"reference_id,omitempty"`
	Name        string            `json:"name,omitempty"`
	ExternalIDs map[string]string `json:"external_ids,omitempty"`
}

func runIndexLookup(cmd *cobra.Command, args []string) error {
	provider, _ := cmd.Flags().GetString("provider")
	externalID, _ := cmd.Flags().GetString("external-id")
	entityType, _ := cmd.Flags().GetString("type")
	jsonOutput, _ := cmd.Flags().GetBool("json")

	if provider == "" {
		return fmt.Errorf("--provider is required")
	}
	if strings.TrimSpace(externalID) == "" {
		return fmt.Errorf("--external-id is required")
	}
	if err := validateMasterIndexProvider(provider); err != nil {
		return err
	}
	switch entityType {
	case "", "policy", "control", "evidence_task":
	default:
		return fmt.Errorf("invalid --type %q: must be one of policy, control, evidence_task", entityType)
	}

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	store, err := storage.NewStorage(cfg.Storage)
	if err != nil {
		return fmt.Errorf("failed to initialize storage: %w", err)
	}

	result, err := resolveExternalID(store, provider, externalID, entityType)
	if err != nil {
		return fmt.Errorf("cannot tell whether the record is stored: %w", err)
	}

	if !result.Found {
		if jsonOutput {
			data, err := json.MarshalIndent(result, "", "  ")
			if err != nil {
				return fmt.Errorf("failed to marshal lookup result: %w", err)
			}
			cmd.Println(string(data))
		}
		return fmt.Errorf("no entity found for provider %q with external ID %q", provider, externalID)
	}

	if jsonOutput {
		data, err := json.MarshalIndent(result, "", "  ")
		if err != nil {
			return fmt.Errorf("failed to marshal lookup result: %w", err)
		}
		cmd.Println(string(data))
		return nil
	}

	cmd.Printf("Type:         %s\n", result.Type)
	cmd.Printf("ID:           %s\n", result.ID)
	cmd.Printf("Reference ID: %s\n", result.ReferenceID)
	cmd.Printf("Name:         %s\n", result.Name)
	cmd.Printf("External IDs: %s\n", formatExternalIDs(result.ExternalIDs))
	return nil
}

// resolveExternalID tries the Get{Policy,Control,EvidenceTask}ByExternalID
// getters for the requested entityType ("" means try all three, in
// policy/control/evidence_task order, returning the first match). An error
// means that a file which could not be read may hold the record.
func resolveExternalID(store *storage.Storage, provider, externalID, entityType string) (lookupResult, error) {
	result := lookupResult{Provider: provider, ExternalID: externalID}
	var failed []error
	missed := func(err error) {
		if !errors.Is(err, domain.ErrNotFound) {
			failed = append(failed, err)
		}
	}

	if entityType == "" || entityType == "policy" {
		if p, err := store.GetPolicyByExternalID(provider, externalID); err == nil {
			result.Found = true
			result.Type = "policy"
			result.ID = p.ID
			result.ReferenceID = p.ReferenceID
			result.Name = p.Name
			result.ExternalIDs = p.ExternalIDs
			return result, nil
		} else {
			missed(err)
		}
	}

	if entityType == "" || entityType == "control" {
		if c, err := store.GetControlByExternalID(provider, externalID); err == nil {
			result.Found = true
			result.Type = "control"
			result.ID = c.ID
			result.ReferenceID = c.ReferenceID
			result.Name = c.Name
			result.ExternalIDs = c.ExternalIDs
			return result, nil
		} else {
			missed(err)
		}
	}

	if entityType == "" || entityType == "evidence_task" {
		if t, err := store.GetEvidenceTaskByExternalID(provider, externalID); err == nil {
			result.Found = true
			result.Type = "evidence_task"
			result.ID = t.ID
			result.ReferenceID = t.ReferenceID
			result.Name = t.Name
			result.ExternalIDs = t.ExternalIDs
			return result, nil
		} else {
			missed(err)
		}
	}

	return result, errors.Join(failed...)
}

func hasProvider(externalIDs map[string]string, provider string) bool {
	return domain.ExternalID(externalIDs, provider) != ""
}

// hasExternalID reports whether the entity is linked to any provider.
// A key with an empty value does not count.
func hasExternalID(externalIDs map[string]string) bool {
	for provider := range externalIDs {
		if hasProvider(externalIDs, provider) {
			return true
		}
	}
	return false
}

// indexEntrySelected applies --provider and --native. --native is the inverse
// of --provider: it keeps entities that have no external IDs at all.
func indexEntrySelected(providerFilter string, nativeOnly bool, externalIDs map[string]string) bool {
	if nativeOnly {
		return !hasExternalID(externalIDs)
	}
	if providerFilter != "" && !hasProvider(externalIDs, providerFilter) {
		return false
	}
	return true
}

func formatExternalIDs(ids map[string]string) string {
	if !hasExternalID(ids) {
		return "-"
	}
	keys := make([]string, 0, len(ids))
	for k := range ids {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		if hasProvider(ids, k) {
			parts = append(parts, fmt.Sprintf("%s:%s", k, domain.ExternalID(ids, k)))
		}
	}
	return strings.Join(parts, ", ")
}

func init() {
	rootCmd.AddCommand(indexCmd)
	indexCmd.AddCommand(indexListCmd)
	indexCmd.AddCommand(indexLookupCmd)

	indexListCmd.Flags().String("type", "", "Filter by entity type (policies, controls, evidence-tasks)")
	indexListCmd.Flags().String("provider", "", "Filter to entities with external ID from this provider")
	indexListCmd.Flags().Bool("native", false, "Select entities that have no external IDs")
	indexListCmd.Flags().Bool("json", false, "Output in JSON format")

	indexLookupCmd.Flags().String("provider", "", "Provider that issued the external ID (required)")
	indexLookupCmd.Flags().String("external-id", "", "The provider-native external ID to resolve (required)")
	indexLookupCmd.Flags().String("type", "", "Restrict the search to one entity type (policy, control, evidence_task)")
	indexLookupCmd.Flags().Bool("json", false, "Output in JSON format")
}
