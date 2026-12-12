// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/storage"
	syncengine "github.com/grctool/grctool/internal/sync"
	"github.com/spf13/cobra"
)

// defaultStaleAfter is the staleness threshold used when --stale-after is
// not given.
const defaultStaleAfter = 7 * 24 * time.Hour

// syncStatusCmd shows entity-level sync metadata.
var syncStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show entity-level sync freshness, conflicts, and staleness",
	Long: `Display sync metadata for all entities, including last sync time per provider,
content hash status, conflict state, and staleness.

Per CD-4 (FEAT-004): this queries StorageService + SyncMetadata on domain entities,
not the ProviderRegistry.

An entity is stale when it has never synced, or when its newest per-provider
last sync time is older than the --stale-after threshold (default 7d).

Examples:
  # Show sync status for all entities
  grctool sync status

  # Filter by conflict state
  grctool sync status --conflicts

  # Show only stale entities, using the default 7-day threshold
  grctool sync status --stale

  # Show only entities that haven't synced in the last 24 hours
  grctool sync status --stale --stale-after 24h

  # Narrow by entity type or provider
  grctool sync status --type policy
  grctool sync status --provider tugboat

  # Output as JSON
  grctool sync status --json`,
	RunE: runSyncStatus,
}

type syncEntry struct {
	Type           string            `json:"type"`
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	LastSyncTime   map[string]string `json:"last_sync_time,omitempty"`
	ContentHash    map[string]string `json:"content_hash,omitempty"`
	ConflictStates map[string]string `json:"conflict_states,omitempty"`
	RemotePresence map[string]string `json:"remote_presence,omitempty"`
	Stale          bool              `json:"stale"`
}

func runSyncStatus(cmd *cobra.Command, args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	store, err := storage.NewStorage(cfg.Storage)
	if err != nil {
		return fmt.Errorf("failed to initialize storage: %w", err)
	}

	conflictsOnly, _ := cmd.Flags().GetBool("conflicts")
	staleOnly, _ := cmd.Flags().GetBool("stale")
	jsonOutput, _ := cmd.Flags().GetBool("json")
	staleAfterFlag, _ := cmd.Flags().GetString("stale-after")
	entityType, _ := cmd.Flags().GetString("type")
	providerFilter, _ := cmd.Flags().GetString("provider")

	if validateErr := validateSyncStatusType(entityType); validateErr != nil {
		return validateErr
	}
	if validateErr := validateMasterIndexProvider(providerFilter); validateErr != nil {
		return validateErr
	}

	threshold, err := parseStaleAfter(staleAfterFlag)
	if err != nil {
		return err
	}

	now := time.Now()
	times := store.SyncTimes()
	includeEntry := func(seen map[string]time.Time, meta *domain.SyncMetadata) (bool, bool) {
		stale := isStale(seen, now, threshold)
		if conflictsOnly && !meta.HasConflict() {
			return false, stale
		}
		if staleOnly && !stale {
			return false, stale
		}
		return true, stale
	}

	var entries []syncEntry

	// Collect policies
	if entityType == "" || entityType == "policy" {
		policies, err := store.GetAllPolicies()
		if err != nil {
			return fmt.Errorf("failed to get policies: %w", err)
		}
		for _, p := range policies {
			if !syncEntryMatchesProvider(providerFilter, p.ExternalIDs, p.SyncMetadata) {
				continue
			}
			seen := times.Of("policy", p.ID, p.ExternalIDs, p.SyncMetadata)
			e := syncEntry{Type: "policy", ID: p.ID, Name: p.Name}
			if p.SyncMetadata != nil {
				e.LastSyncTime = formatTimeMap(seen)
				e.ContentHash = p.SyncMetadata.ContentHash
				e.ConflictStates = p.SyncMetadata.ConflictStates
				e.RemotePresence = linkedPresence(p.ExternalIDs, p.SyncMetadata.RemotePresence)
			}
			include, stale := includeEntry(seen, p.SyncMetadata)
			e.Stale = stale
			if include {
				entries = append(entries, e)
			}
		}
	}

	// Collect controls
	if entityType == "" || entityType == "control" {
		controls, err := store.GetAllControls()
		if err != nil {
			return fmt.Errorf("failed to get controls: %w", err)
		}
		for _, c := range controls {
			if !syncEntryMatchesProvider(providerFilter, c.ExternalIDs, c.SyncMetadata) {
				continue
			}
			seen := times.Of("control", c.ID, c.ExternalIDs, c.SyncMetadata)
			e := syncEntry{Type: "control", ID: c.ID, Name: c.Name}
			if c.SyncMetadata != nil {
				e.LastSyncTime = formatTimeMap(seen)
				e.ContentHash = c.SyncMetadata.ContentHash
				e.ConflictStates = c.SyncMetadata.ConflictStates
				e.RemotePresence = linkedPresence(c.ExternalIDs, c.SyncMetadata.RemotePresence)
			}
			include, stale := includeEntry(seen, c.SyncMetadata)
			e.Stale = stale
			if include {
				entries = append(entries, e)
			}
		}
	}

	// Collect evidence tasks
	if entityType == "" || entityType == "evidence_task" {
		tasks, err := store.GetAllEvidenceTasks()
		if err != nil {
			return fmt.Errorf("failed to get evidence tasks: %w", err)
		}
		for _, t := range tasks {
			if !syncEntryMatchesProvider(providerFilter, t.ExternalIDs, t.SyncMetadata) {
				continue
			}
			seen := times.Of("evidence_task", t.ID, t.ExternalIDs, t.SyncMetadata)
			e := syncEntry{Type: "evidence_task", ID: t.ID, Name: t.Name}
			if t.SyncMetadata != nil {
				e.LastSyncTime = formatTimeMap(seen)
				e.ContentHash = t.SyncMetadata.ContentHash
				e.ConflictStates = t.SyncMetadata.ConflictStates
				e.RemotePresence = linkedPresence(t.ExternalIDs, t.SyncMetadata.RemotePresence)
			}
			include, stale := includeEntry(seen, t.SyncMetadata)
			e.Stale = stale
			if include {
				entries = append(entries, e)
			}
		}
	}

	if jsonOutput {
		data, err := json.MarshalIndent(entries, "", "  ")
		if err != nil {
			return fmt.Errorf("failed to marshal sync status: %w", err)
		}
		cmd.Println(string(data))
		return nil
	}

	// The JSON document stays a list of entities.
	defer printNextScheduledSyncs(cmd, now)

	if len(entries) == 0 {
		switch {
		case conflictsOnly && staleOnly:
			cmd.Println("No stale entities with conflicts found.")
		case conflictsOnly:
			cmd.Println("No entities with conflicts found.")
		case staleOnly:
			cmd.Println("No stale entities found.")
		default:
			cmd.Println("No entities found.")
		}
		return nil
	}

	// Summary stats
	var withSync, withHash, withConflict, withStale int
	for _, e := range entries {
		if len(e.LastSyncTime) > 0 {
			withSync++
		}
		if len(e.ContentHash) > 0 {
			withHash++
		}
		if entryHasConflict(e) {
			withConflict++
		}
		if e.Stale {
			withStale++
		}
	}

	cmd.Printf("Sync Status: %d entities, %d synced, %d hashed, %d with conflicts, %d stale\n\n",
		len(entries), withSync, withHash, withConflict, withStale)

	if withConflict > 0 {
		cmd.Println("Conflicts:")
		for _, e := range entries {
			if entryHasConflict(e) {
				cmd.Printf("  %-15s %-14s %s (%s)\n", e.Type, e.ID, e.Name, formatConflictStates(e.ConflictStates))
			}
		}
		cmd.Println()
	}

	for _, e := range entries {
		for _, provider := range slices.Sorted(maps.Keys(e.RemotePresence)) {
			cmd.Printf("  %s %s: %s\n", e.Type, terminalSafe(e.Name), syncengine.RemotePresenceMessage(provider, e.RemotePresence[provider]))
		}
	}

	// Show entities grouped by type
	for _, typeName := range []string{"policy", "control", "evidence_task"} {
		var typeEntries []syncEntry
		for _, e := range entries {
			if e.Type == typeName {
				typeEntries = append(typeEntries, e)
			}
		}
		if len(typeEntries) == 0 {
			continue
		}
		cmd.Printf("%s: %d\n", entityTypePluralLabel(typeName), len(typeEntries))
		for _, e := range typeEntries {
			syncInfo := "-"
			if len(e.LastSyncTime) > 0 {
				parts := make([]string, 0)
				for provider, t := range e.LastSyncTime {
					parts = append(parts, fmt.Sprintf("%s:%s", provider, t))
				}
				syncInfo = strings.Join(parts, ", ")
			}
			name := e.Name
			if len(name) > 35 {
				name = name[:35] + ".."
			}
			staleMarker := ""
			if e.Stale {
				staleMarker = " [STALE]"
			}
			cmd.Printf("  %-14s %-37s sync=%s%s\n", e.ID, name, syncInfo, staleMarker)
		}
	}

	return nil
}

// isStale reports whether an entity's sync metadata indicates staleness as
// of now, given a staleness threshold. An entity is stale when it has never
// synced (no per-provider times), or when the newest time a provider's sync saw
// it is older than the threshold. It is a pure
// function so callers can inject the clock in tests.
// syncEntryMatchesProvider reports whether an entity is associated with
// provider, either by a non-empty external ID or by sync metadata recorded
// for that provider. An empty provider matches every entity.
func syncEntryMatchesProvider(provider string, externalIDs map[string]string, meta *domain.SyncMetadata) bool {
	if provider == "" {
		return true
	}
	if id, ok := externalIDs[provider]; ok && strings.TrimSpace(id) != "" {
		return true
	}
	if meta == nil {
		return false
	}
	if _, ok := meta.LastSyncTime[provider]; ok {
		return true
	}
	if _, ok := meta.ContentHash[provider]; ok {
		return true
	}
	if _, ok := meta.ConflictStates[provider]; ok {
		return true
	}
	return false
}

func isStale(seen map[string]time.Time, now time.Time, threshold time.Duration) bool {
	if len(seen) == 0 {
		return true
	}
	var newest time.Time
	for _, t := range seen {
		if t.After(newest) {
			newest = t
		}
	}
	return now.Sub(newest) > threshold
}

// parseStaleAfter parses a --stale-after value into a duration. It accepts
// Go duration strings (e.g. "168h", "30m") plus a "d" (day) suffix, since
// time.ParseDuration has no day unit. An empty string yields the default
// threshold.
func parseStaleAfter(s string) (time.Duration, error) {
	if s == "" {
		return defaultStaleAfter, nil
	}
	if numPart, ok := strings.CutSuffix(s, "d"); ok {
		days, err := strconv.ParseFloat(numPart, 64)
		if err != nil || days < 0 {
			return 0, fmt.Errorf("invalid --stale-after duration %q", s)
		}
		return time.Duration(days * float64(24*time.Hour)), nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("invalid --stale-after duration %q: %w", s, err)
	}
	if d < 0 {
		return 0, fmt.Errorf("invalid --stale-after duration %q: must not be negative", s)
	}
	return d, nil
}

// entryHasConflict reports whether any provider on the entry has an
// unresolved conflict, matching domain.SyncMetadata.HasConflict semantics.
func entryHasConflict(e syncEntry) bool {
	return (&domain.SyncMetadata{ConflictStates: e.ConflictStates}).HasConflict()
}

// formatConflictStates renders an entity's per-provider conflict states as
// "provider: state" pairs, sorted by provider name for stable output.
func formatConflictStates(states map[string]string) string {
	if len(states) == 0 {
		return ""
	}
	providers := make([]string, 0, len(states))
	for provider := range states {
		providers = append(providers, provider)
	}
	sort.Strings(providers)
	parts := make([]string, 0, len(providers))
	for _, provider := range providers {
		parts = append(parts, fmt.Sprintf("%s: %s", provider, states[provider]))
	}
	return strings.Join(parts, ", ")
}

func formatTimeMap(times map[string]time.Time) map[string]string {
	if len(times) == 0 {
		return nil
	}
	result := make(map[string]string, len(times))
	for k, v := range times {
		result[k] = v.Format(time.RFC3339)
	}
	return result
}

func init() {
	syncCmd.AddCommand(syncStatusCmd)

	syncStatusCmd.Flags().Bool("conflicts", false, "Show only entities with unresolved conflicts")
	syncStatusCmd.Flags().Bool("json", false, "Output in JSON format")
	syncStatusCmd.Flags().Bool("stale", false, "Show only stale entities")
	syncStatusCmd.Flags().String("stale-after", "7d", "Staleness threshold (Go duration, or a number with a 'd' day suffix)")
	syncStatusCmd.Flags().String("type", "", "Filter by entity type (policy, control, evidence_task)")
	syncStatusCmd.Flags().String("provider", "", "Filter to entities for this provider (tugboat, accountablehq, gdrive)")
}

func linkedPresence(ids, states map[string]string) map[string]string {
	var linked map[string]string
	for provider, state := range states {
		if ids[provider] != "" {
			if linked == nil {
				linked = make(map[string]string)
			}
			linked[provider] = state
		}
	}
	return linked
}
