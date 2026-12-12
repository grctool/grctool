// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/interfaces"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/providers"
	"github.com/grctool/grctool/internal/providers/gdrive"
	"github.com/grctool/grctool/internal/registry"
	"github.com/grctool/grctool/internal/storage"
	syncengine "github.com/grctool/grctool/internal/sync"
	"github.com/spf13/cobra"
)

// syncProviderCmd runs a bidirectional sync cycle for a registered provider.
//
// This is a provider-generic surface rather than a `grctool drive sync`
// command: GRCTool is multi-provider, the cycle is driven entirely through the
// registry and the sync orchestrator, and every SyncProvider (Google Drive,
// AccountableHQ, ...) reaches it the same way. Provider-specific work — such as
// the Google Drive auditor folder — hangs off the provider type after the
// generic cycle has run.
//
// It is a subcommand of `sync` rather than a flag on it because the bare
// `grctool sync` command is the Tugboat Logic download path, which runs through
// SyncService rather than the orchestrator; overloading it with --provider
// would give one command two unrelated engines.
var syncProviderCmd = &cobra.Command{
	Use:   "provider [name]",
	Short: "Run a bidirectional sync cycle for a registered provider",
	Long: `Run the detect-resolve-apply sync cycle for a registered sync provider.

The cycle is driven by the provider registry and the sync orchestrator, so it
works for any provider that implements SyncProvider. Changes made remotely since
the last sync are pulled into local storage, conflicts are resolved according to
the configured conflict policy, and locally-winning entities are pushed back.

Selective sync scope (FEAT-002 US-5) is honored by the provider itself: entity
types that are switched off are neither pulled nor pushed, and include/exclude
globs filter individual entities on push.

--direction restricts the cycle to one way (FEAT-002 US-6). An inbound run
imports remote changes and writes nothing back — including the auditor folder,
which is an outbound publish. An outbound run publishes local entities to the
provider and applies nothing locally; remote changes it saw but did not apply
are recorded in the audit trail as skipped.

For the Google Drive provider the cycle also refreshes the read-only auditor
folder (FEAT-002 US-4) when it is enabled in the provider settings:

  providers:
    providers:
      - name: gdrive
        type: gdrive
        enabled: true
        settings:
          root_folder_id: "0AB..."
          policies_include: "POL-00*"
          auditor_folder: "true"
          auditor_emails: "auditor@firm.example"
          auditor_exclude: "POL-9*"

Examples:
  # Sync one provider since the last recorded sync
  grctool sync provider gdrive

  # Sync every registered sync provider
  grctool sync provider --all

  # Preview without writing anything
  grctool sync provider gdrive --dry-run

  # Re-scan the last 7 days, resolving conflicts in favor of the remote
  grctool sync provider gdrive --since 168h --conflict-policy remote_wins

  # Import remote edits without writing anything back
  grctool sync provider gdrive --direction inbound

  # Publish local policies, controls, and evidence tasks to the provider
  grctool sync provider gdrive --direction outbound`,
	Args: cobra.MaximumNArgs(1),
	RunE: runSyncProvider,
}

func init() {
	syncCmd.AddCommand(syncProviderCmd)

	syncProviderCmd.Flags().Bool("all", false, "Sync every registered sync provider")
	syncProviderCmd.Flags().String("since", "", "Detect changes since this time (duration like 24h, or an RFC3339 timestamp); defaults to the last recorded sync")
	syncProviderCmd.Flags().String("conflict-policy", "", "Conflict resolution policy: manual, local_wins, remote_wins, newest_wins (default manual)")
	syncProviderCmd.Flags().String("direction", "", "Sync one way only: inbound (import), outbound (publish), or bidirectional (default)")
	syncProviderCmd.Flags().Bool("dry-run", false, "Report what would be synced without writing anything")
	syncProviderCmd.Flags().Bool("skip-auditor", false, "Skip the Google Drive auditor folder refresh")
	syncProviderCmd.Flags().Bool("json", false, "Output in JSON format")
}

// syncProviderReport is the per-provider outcome of a sync cycle.
type syncProviderReport struct {
	Provider  string `json:"provider"`
	DryRun    bool   `json:"dry_run"`
	Since     string `json:"since"`
	Direction string `json:"direction"`

	// Scope is reported so that the audit trail shows what the cycle was
	// allowed to touch (FEAT-002 US-5).
	Scope *gdrive.SyncScope `json:"scope,omitempty"`

	// Detected is populated on a dry run instead of Result.
	Detected *syncChangePreview `json:"detected,omitempty"`

	Result  *syncengine.OrchestratorResult `json:"result,omitempty"`
	Auditor *gdrive.AuditorFolderResult    `json:"auditor,omitempty"`
	// AuditorPlan describes the auditor refresh a dry run would perform.
	AuditorPlan *auditorPlan `json:"auditor_plan,omitempty"`
	Errors      []string     `json:"errors,omitempty"`
}

// syncChangePreview summarizes remote changes without applying them.
type syncChangePreview struct {
	Total      int            `json:"total"`
	ByType     map[string]int `json:"by_type,omitempty"`
	EntityIDs  []string       `json:"entity_ids,omitempty"`
	DetectedAt time.Time      `json:"detected_at"`
}

// auditorPlan is the dry-run view of an auditor folder refresh. The publish and
// exclude lists come from the provider so that the preview and the refresh it
// previews cannot drift apart.
type auditorPlan struct {
	gdrive.AuditorRefreshPlan
	Viewers []string `json:"viewers,omitempty"`
}

// syncProviderRegistry resolves the registry the command syncs through. It is
// a function variable rather than a direct call to providers.GlobalRegistry so
// that a test can hand the command its own registry instead of depending on
// whether some other test in the same binary happened to initialize the global
// one.
var syncProviderRegistry = func() *providers.ProviderRegistry {
	return providers.GlobalRegistry()
}

func runSyncProvider(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("failed to load configuration: %w", err)
	}

	log := syncProviderLogger()

	// The registry is populated during CLI startup from the providers section
	// of the config; a nil registry means the command was reached without it,
	// which must fail loudly rather than silently syncing nothing.
	registry := syncProviderRegistry()
	if registry == nil {
		return fmt.Errorf("provider registry is not initialized")
	}

	syncAll, _ := cmd.Flags().GetBool("all")
	dryRun, _ := cmd.Flags().GetBool("dry-run")
	skipAuditor, _ := cmd.Flags().GetBool("skip-auditor")
	jsonOutput, _ := cmd.Flags().GetBool("json")
	sinceFlag, _ := cmd.Flags().GetString("since")
	policyFlag, _ := cmd.Flags().GetString("conflict-policy")
	directionFlag, _ := cmd.Flags().GetString("direction")

	direction, err := syncengine.ParseSyncDirection(directionFlag)
	if err != nil {
		return err
	}

	names, err := syncProviderNames(registry, args, syncAll)
	if err != nil {
		return err
	}

	store, err := storage.NewStorage(cfg.Storage)
	if err != nil {
		return fmt.Errorf("failed to initialize storage: %w", err)
	}

	reports := make([]*syncProviderReport, 0, len(names))
	var failures []string

	for _, name := range names {
		report, err := runOneProviderSync(ctx, providerSyncRequest{
			name:        name,
			cfg:         cfg,
			log:         log,
			registry:    registry,
			store:       store,
			since:       sinceFlag,
			policy:      policyFlag,
			direction:   direction,
			dryRun:      dryRun,
			skipAuditor: skipAuditor,
		})
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		reports = append(reports, report)
	}

	if jsonOutput {
		data, err := json.MarshalIndent(reports, "", "  ")
		if err != nil {
			return fmt.Errorf("failed to marshal sync results: %w", err)
		}
		cmd.Println(string(data))
	} else {
		for _, report := range reports {
			printSyncProviderReport(cmd, report)
		}
	}

	if len(failures) > 0 {
		return fmt.Errorf("sync failed for %d provider(s): %s", len(failures), strings.Join(failures, "; "))
	}
	return nil
}

// providerSyncRequest bundles what one provider's cycle needs.
type providerSyncRequest struct {
	name        string
	cfg         *config.Config
	log         logger.Logger
	registry    *providers.ProviderRegistry
	store       *storage.Storage
	since       string
	policy      string
	direction   syncengine.SyncDirection
	dryRun      bool
	skipAuditor bool
}

// runOneProviderSync executes the sync cycle for a single provider.
func runOneProviderSync(ctx context.Context, req providerSyncRequest) (*syncProviderReport, error) {
	sp, err := req.registry.GetSyncProvider(req.name)
	if err != nil {
		return nil, err
	}

	pc, hasConfig := providerConfigFor(req.cfg, req.name)

	since, err := resolveSyncSince(req.since, req.store, req.name)
	if err != nil {
		return nil, err
	}

	report := &syncProviderReport{
		Provider:  req.name,
		DryRun:    req.dryRun,
		Since:     since.Format(time.RFC3339),
		Direction: req.direction.String(),
	}

	gp, isGDrive := sp.(*gdrive.GDriveSyncProvider)
	if isGDrive {
		scope := gp.Scope()
		report.Scope = &scope
	}

	startedAt := time.Now()

	if req.dryRun {
		changes, err := sp.DetectChanges(ctx, since)
		if err != nil {
			return nil, fmt.Errorf("detect changes: %w", err)
		}
		report.Detected = summarizeChanges(changes)
	} else {
		policy, err := resolveConflictPolicy(req.policy, pc, hasConfig)
		if err != nil {
			return nil, err
		}
		orchestrator := syncengine.NewSyncOrchestrator(req.registry, req.store, policy, req.log)
		attachNativeIdentity(orchestrator, req.cfg, req.log)
		// Persist the audit trail. A manual sync mutates the same compliance
		// record a scheduled one does, so it must leave the same evidence of
		// what was imported, exported, and how conflicts were resolved.
		orchestrator.SetAuditTrail(syncAuditTrail(req.cfg))
		orchestrator.SetActor("cli:sync provider")
		// Direction is the orchestrator's, not the command's: every provider
		// that reaches the cycle obeys it the same way (FEAT-002 US-6).
		orchestrator.SetDirection(req.direction)
		result, err := orchestrator.SyncProvider(ctx, req.name, since)
		if err != nil {
			return nil, err
		}
		report.Result = result
	}

	// The auditor folder is an outbound publish, so an inbound-only run leaves
	// it alone rather than writing to Drive while claiming not to.
	if isGDrive && !req.skipAuditor && hasConfig && req.direction.AllowsPush() {
		auditorCfg, err := auditorConfigFromSettings(pc)
		if err != nil {
			return nil, err
		}
		if auditorCfg.Enabled {
			if err := refreshAuditorFolder(ctx, gp, auditorCfg, req, report); err != nil {
				return nil, err
			}
		}
	}

	if !req.dryRun {
		if err := req.store.SetSyncTime(syncTimeKey(req.name), startedAt); err != nil {
			report.Errors = append(report.Errors, fmt.Sprintf("failed to record sync time: %v", err))
		}
	}

	return report, nil
}

// refreshAuditorFolder provisions and refreshes the Drive auditor folder, or
// reports the plan when running a dry run.
func refreshAuditorFolder(ctx context.Context, gp *gdrive.GDriveSyncProvider, auditorCfg gdrive.AuditorConfig, req providerSyncRequest, report *syncProviderReport) error {
	policies, err := req.store.GetAllPolicies()
	if err != nil {
		return fmt.Errorf("load policies for auditor folder: %w", err)
	}
	// Evidence summaries are mirrored alongside the policies (FEAT-002 US-4):
	// an auditor needs to see that evidence was collected, not only what the
	// policies say.
	tasks, err := req.store.GetAllEvidenceTasks()
	if err != nil {
		return fmt.Errorf("load evidence tasks for auditor folder: %w", err)
	}
	content := gdrive.AuditorContent{Policies: policies, EvidenceTasks: tasks}

	if req.dryRun {
		report.AuditorPlan = &auditorPlan{
			AuditorRefreshPlan: gp.PlanAuditorRefresh(auditorCfg, content),
			Viewers:            auditorCfg.Viewers,
		}
		return nil
	}

	result, err := gp.RefreshAuditorFolder(ctx, auditorCfg, content)
	if result != nil {
		report.Auditor = result
	}
	if err != nil {
		return fmt.Errorf("refresh auditor folder: %w", err)
	}
	return nil
}

// syncProviderLogger returns the component logger, falling back to a no-op when
// the global logger has not been wired (which happens when the command runs
// outside normal CLI startup).
func syncProviderLogger() logger.Logger {
	if log := logger.WithComponent("sync-provider"); log != nil {
		return log
	}
	return logger.NewMultiLogger()
}

// syncProviderNames resolves which providers to sync from the arguments.
func syncProviderNames(registry *providers.ProviderRegistry, args []string, all bool) ([]string, error) {
	registered := registry.ListSyncProviders()

	if all {
		if len(registered) == 0 {
			return nil, fmt.Errorf("no sync providers are registered; declare one under providers.providers in .grctool.yaml")
		}
		return registered, nil
	}

	if len(args) == 0 {
		return nil, fmt.Errorf("provider name is required (or use --all); registered sync providers: %s",
			describeProviderList(registered))
	}
	return []string{args[0]}, nil
}

// describeProviderList renders a provider name list for error messages.
func describeProviderList(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

// providerConfigFor finds the config entry backing a registered provider.
// Providers register under their own Name(), which may differ from the config
// entry name, so the type name is accepted as a fallback. Matching is
// case-insensitive, and the lookup goes through providers.EffectiveProviders so
// that an installation configured only through the legacy `tugboat:` block is
// found as well.
func providerConfigFor(cfg *config.Config, name string) (config.ProviderConfig, bool) {
	if cfg == nil || name == "" {
		return config.ProviderConfig{}, false
	}
	configured := providers.EffectiveProviders(cfg)
	for _, pc := range configured {
		if strings.EqualFold(pc.Name, name) {
			return pc, true
		}
	}
	for _, pc := range configured {
		if strings.EqualFold(pc.Type, name) {
			return pc, true
		}
	}
	return config.ProviderConfig{}, false
}

// syncTimeKey namespaces the stored last-sync timestamp per provider.
func syncTimeKey(provider string) string {
	return "provider_" + provider
}

// resolveSyncSince interprets the --since flag, falling back to the last
// recorded sync time for the provider and then to the zero time (full scan).
func resolveSyncSince(flagValue string, store interfaces.StorageService, provider string) (time.Time, error) {
	trimmed := strings.TrimSpace(flagValue)
	if trimmed == "" {
		last, err := store.GetSyncTime(syncTimeKey(provider))
		if err != nil {
			// No recorded sync yet: scan everything.
			return time.Time{}, nil
		}
		return last, nil
	}

	if d, err := time.ParseDuration(trimmed); err == nil {
		if d < 0 {
			d = -d
		}
		return time.Now().Add(-d), nil
	}
	if ts, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return ts, nil
	}
	return time.Time{}, fmt.Errorf("invalid --since %q: expected a duration like 24h or an RFC3339 timestamp", flagValue)
}

// attachNativeIdentity wires the append-only ledgers into the orchestrator so
// a first-time pull allocates GRCTool-native references instead of adopting
// the provider's ID as the primary key.
func attachNativeIdentity(orch *syncengine.SyncOrchestrator, cfg *config.Config, log logger.Logger) {
	if orch == nil || cfg == nil {
		return
	}
	var scanner registry.Scanner
	if store, serr := storage.NewStorage(cfg.Storage); serr == nil {
		scanner = store
	}
	binder, err := registry.LoadLedgerBinderWithScanner(cfg.Storage.DataDir, log, scanner)
	if err != nil {
		if log != nil {
			log.Warn("native identity ledgers unavailable; first-time pulls will keep provider IDs",
				logger.Error(err))
		}
		return
	}
	orch.SetNativeIdentity(binder)
}

// auditorConfigFromSettings derives the auditor folder configuration from a
// provider's settings block.
func auditorConfigFromSettings(pc config.ProviderConfig) (gdrive.AuditorConfig, error) {
	cfg := gdrive.AuditorConfig{
		FolderName: providers.Setting(pc, "auditor_folder_name", ""),
		Viewers:    settingCSV(pc, "auditor_emails"),
		Exclude:    settingCSV(pc, "auditor_exclude"),
	}

	for _, f := range []struct {
		key    string
		target *bool
	}{
		{"auditor_folder", &cfg.Enabled},
		{"auditor_notify", &cfg.Notify},
		{"auditor_revoke_unlisted", &cfg.RevokeUnlisted},
	} {
		value, err := settingBoolean(pc, f.key)
		if err != nil {
			return cfg, err
		}
		*f.target = value
	}

	// Listing auditors without switching the folder on is almost certainly an
	// oversight rather than a request for an unshared folder, so treat the
	// viewer list as opting in.
	if len(cfg.Viewers) > 0 {
		cfg.Enabled = true
	}

	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// settingBoolean parses a boolean provider setting, defaulting to false.
func settingBoolean(pc config.ProviderConfig, key string) (bool, error) {
	raw := strings.TrimSpace(providers.Setting(pc, key, ""))
	if raw == "" {
		return false, nil
	}
	switch strings.ToLower(raw) {
	case "true", "yes", "1", "on":
		return true, nil
	case "false", "no", "0", "off":
		return false, nil
	default:
		return false, fmt.Errorf("invalid boolean %q for provider setting %q", raw, key)
	}
}

// settingCSV splits a comma-separated provider setting into trimmed entries.
func settingCSV(pc config.ProviderConfig, key string) []string {
	raw := providers.Setting(pc, key, "")
	if raw == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// summarizeChanges condenses a change set for dry-run output.
func summarizeChanges(changes *interfaces.ChangeSet) *syncChangePreview {
	preview := &syncChangePreview{ByType: map[string]int{}}
	if changes == nil {
		return preview
	}
	preview.DetectedAt = changes.DetectedAt
	preview.Total = len(changes.Changes)
	for _, c := range changes.Changes {
		preview.ByType[c.EntityType]++
		preview.EntityIDs = append(preview.EntityIDs, c.EntityID)
	}
	sort.Strings(preview.EntityIDs)
	return preview
}

// printSyncProviderReport renders one provider's outcome for humans.
func printSyncProviderReport(cmd *cobra.Command, report *syncProviderReport) {
	header := fmt.Sprintf("Provider: %s (since %s, direction %s)",
		report.Provider, report.Since, syncengine.SyncDirection(report.Direction).String())
	if report.DryRun {
		header += " [dry run]"
	}
	cmd.Println(header)

	if report.Scope != nil {
		cmd.Printf("  Scope: policies=%s controls=%s evidence_tasks=%s\n",
			describeEntityScope(report.Scope.Policies),
			describeEntityScope(report.Scope.Controls),
			describeEntityScope(report.Scope.EvidenceTasks))
	}

	if report.Detected != nil {
		cmd.Printf("  Would sync %d change(s)\n", report.Detected.Total)
		for _, entityType := range sortedKeys(report.Detected.ByType) {
			cmd.Printf("    %-14s %d\n", entityType, report.Detected.ByType[entityType])
		}
	}

	if report.Result != nil {
		cmd.Printf("  Pulled: %d  Pushed: %d  Conflicts: %d (resolved %d, manual %d)  Skipped: %d  in %s\n",
			report.Result.PullCount, report.Result.PushCount, report.Result.ConflictCount,
			report.Result.ResolvedCount, report.Result.ManualCount, report.Result.SkippedCount,
			report.Result.Duration.Round(time.Millisecond))
		for _, e := range report.Result.Errors {
			cmd.Printf("    error: %s\n", e)
		}
	}

	if plan := report.AuditorPlan; plan != nil {
		cmd.Printf("  Auditor folder %q: would publish %d document(s), exclude %d\n",
			plan.FolderName, len(plan.Publish), len(plan.Exclude))
		if len(plan.Viewers) > 0 {
			cmd.Printf("    viewers: %s\n", strings.Join(plan.Viewers, ", "))
		}
	}

	if aud := report.Auditor; aud != nil {
		state := "refreshed"
		if aud.FolderCreated {
			state = "created"
		}
		cmd.Printf("  Auditor folder %q %s (%s): %d published, %d excluded, %d withdrawn\n",
			aud.FolderName, state, aud.FolderID, len(aud.Published), len(aud.Excluded), len(aud.Removed))
		if len(aud.ViewersAdded) > 0 {
			cmd.Printf("    shared read-only with: %s\n", strings.Join(aud.ViewersAdded, ", "))
		}
		if len(aud.ViewersRevoked) > 0 {
			cmd.Printf("    revoked access for: %s\n", strings.Join(aud.ViewersRevoked, ", "))
		}
		for _, e := range aud.Errors {
			cmd.Printf("    error: %s\n", e)
		}
	}

	for _, e := range report.Errors {
		cmd.Printf("  warning: %s\n", e)
	}
	cmd.Println()
}

// describeEntityScope renders one entity type's scope for the summary line.
func describeEntityScope(es gdrive.EntityScope) string {
	if !es.Enabled {
		return "off"
	}
	parts := []string{"on"}
	if len(es.Include) > 0 {
		parts = append(parts, "include="+strings.Join(es.Include, "|"))
	}
	if len(es.Exclude) > 0 {
		parts = append(parts, "exclude="+strings.Join(es.Exclude, "|"))
	}
	return strings.Join(parts, ",")
}

// sortedKeys returns a map's keys in a deterministic order.
func sortedKeys(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
