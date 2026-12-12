// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/events"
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
works for any provider that implements SyncProvider. Changes made remotely are
pulled into local storage (Google Drive policy text only once accepted, below),
conflicts are resolved according to the configured conflict policy, and
locally-winning entities are pushed back.

Google Drive: Preview. Google Drive sync has only run against a fake server, never against
real Google. Google may change the text slightly on the way back. GRCTool
shows a changed policy text and does not change your local policy until you
accept it.

A Drive run never changes the name or content of an existing local policy from
its Doc by itself, and never overwrites a Doc that was edited. It shows what
would change and two commands: --accept REFERENCE=CHANGE takes the Doc's text,
--keep-local REFERENCE=CHANGE sends the local text over it. The CHANGE stands
for exactly what was shown; if either side changed since, nothing happens. No
conflict policy, direction or schedule does either. --keep-local does nothing
but send the named policies.

Selective sync scope (FEAT-002 US-5) is honored by the provider itself: entity
types that are switched off are neither pulled nor pushed, and include/exclude
globs filter individual entities on push. Google Drive sends nothing until a
type is switched on with a scope_ setting.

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
          credentials_file: "/path/to/service-account.json"
          root_folder_id: "0AB..."
          scope_policies_include: "POL-00*"
          scope_controls_enabled: "true"
          scope_evidence_tasks_enabled: "true"
          auditor_folder: "true"
          auditor_emails: "auditor@firm.example"
          auditor_exclude: "POL-9*"

Examples:
  # Sync one provider
  grctool sync provider gdrive

  # Sync every registered sync provider
  grctool sync provider --all

  # Preview without writing anything
  grctool sync provider gdrive --dry-run

  # Resolve conflicts in favor of the remote
  grctool sync provider accountablehq --conflict-policy remote_wins

  # Accept a change to a policy that a Drive run listed
  grctool sync provider gdrive --accept POL-0001=3f9a1c2b4d5e

  # Or send the local policy over it
  grctool sync provider gdrive --keep-local POL-0001=3f9a1c2b4d5e

  # Import remote changes without writing anything back
  grctool sync provider gdrive --direction inbound

  # Publish local policies, controls, and evidence tasks to the provider
  grctool sync provider gdrive --direction outbound`,
	Args: cobra.MaximumNArgs(1),
	RunE: runSyncProvider,
}

func init() {
	syncCmd.AddCommand(syncProviderCmd)

	syncProviderCmd.Flags().Bool("all", false, "Sync every registered sync provider")
	syncProviderCmd.Flags().String("since", "", "Time (duration like 24h, or RFC3339) for providers that list by time; AccountableHQ and Google Drive compare every record")
	syncProviderCmd.Flags().String("conflict-policy", "", "Conflict resolution policy: manual, local_wins, remote_wins, newest_wins (default manual). Where no last synced copy exists, only local_wins or remote_wins given here decides; it applies to every conflict in this run")
	syncProviderCmd.Flags().String("direction", "", "Sync one way only: inbound (import), outbound (publish), or bidirectional (default)")
	syncProviderCmd.Flags().Bool("dry-run", false, "Report what would be synced without writing anything")
	syncProviderCmd.Flags().StringSlice("retry-create", nil, "Allow one new create of these unlinked entities (reference or ID), after a lost answer or an unlink")
	syncProviderCmd.Flags().StringSlice("link", nil, "Link a local entity to a remote record before syncing, as REFERENCE=REMOTE_ID")
	syncProviderCmd.Flags().StringSlice("unlink", nil, "Remove the link of these entities (reference or ID) before syncing; they are not published again without --retry-create")
	syncProviderCmd.Flags().StringSlice("accept", nil, "Google Drive: apply a waiting change to a local policy, as REFERENCE=CHANGE as the report prints it")
	syncProviderCmd.Flags().StringSlice("keep-local", nil, "Google Drive: send a local policy over a waiting change, as REFERENCE=CHANGE as the report prints it, and do nothing else")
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

	// Detected and Preview are populated on a dry run instead of Result.
	Detected *syncChangePreview             `json:"detected,omitempty"`
	Preview  *syncengine.OrchestratorResult `json:"preview,omitempty"`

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
	links, err := linkFlags(cmd)
	if err != nil {
		return err
	}
	accept, err := changeFlag(cmd, "accept")
	if err != nil {
		return err
	}
	keep, err := changeFlag(cmd, "keep-local")
	if err != nil {
		return err
	}
	directionFlag, _ := cmd.Flags().GetString("direction")

	direction, err := syncengine.ParseSyncDirection(directionFlag)
	if err != nil {
		return err
	}

	names, err := syncProviderNames(registry, args, syncAll)
	if err != nil {
		return err
	}
	switch {
	case syncAll && len(accept) > 0:
		return fmt.Errorf("--accept names a change of one provider; do not use it with --all")
	case len(keep) > 0 && (syncAll || len(accept) > 0 || directionFlag != "" || policyFlag != "" ||
		len(links.Link)+len(links.Unlink)+len(links.Create) > 0):
		return fmt.Errorf("--keep-local sends the named policies and does nothing else; " +
			"do not use it with --all, --accept, --direction, --conflict-policy, --link, --unlink or --retry-create")
	case len(accept) > 0 && !direction.AllowsPull():
		return fmt.Errorf("--accept changes a local policy, and --direction outbound changes none")
	case syncAll && len(links.Link)+len(links.Unlink)+len(links.Create) > 0:
		return fmt.Errorf("--link, --unlink and --retry-create name records of one provider; do not use them with --all")
	case len(links.Create) > 0 && !direction.AllowsPush():
		return fmt.Errorf("--retry-create allows a create, and --direction inbound sends nothing")
	case dryRun && len(links.Link)+len(links.Unlink) > 0:
		return fmt.Errorf("--link and --unlink change local records; do not use them with --dry-run")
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
			links:       links,
			accept:      accept,
			keep:        keep,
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
	// The report above is complete; a failed entity still fails the command.
	// A manual conflict is not a failure.
	if n := failedEntities(reports); n > 0 {
		return fmt.Errorf("sync finished with %d error(s); see the report above", n)
	}

	// post_sync is raised once, and only when every provider synced without
	// error. Raise does nothing inside a schedule run.
	if !dryRun && len(reports) > 0 {
		events.Raise(events.PostSync)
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
	links       syncengine.Links
	accept      map[string]string
	keep        map[string]string
}

// linkFlags reads the operator's changes to record links.
func linkFlags(cmd *cobra.Command) (syncengine.Links, error) {
	links := syncengine.Links{Link: map[string]string{}}
	links.Create, _ = cmd.Flags().GetStringSlice("retry-create")
	links.Unlink, _ = cmd.Flags().GetStringSlice("unlink")
	pairs, _ := cmd.Flags().GetStringSlice("link")
	for _, pair := range pairs {
		name, id, ok := strings.Cut(pair, "=")
		if !ok || name == "" || id == "" || links.Link[name] != "" {
			return links, fmt.Errorf("invalid --link %q: give each entity once, as REFERENCE=REMOTE_ID", pair)
		}
		links.Link[name] = id
	}
	return links, nil
}

// failedEntities counts the errors the providers' syncs recorded, including a
// failure to save what a sync has to remember.
func failedEntities(reports []*syncProviderReport) int {
	n := 0
	for _, r := range reports {
		n += len(r.Errors)
		for _, result := range []*syncengine.OrchestratorResult{r.Result, r.Preview} {
			if result != nil {
				n += len(result.Errors)
			}
		}
	}
	return n
}

// runOneProviderSync executes the sync cycle for a single provider.
func runOneProviderSync(ctx context.Context, req providerSyncRequest) (report *syncProviderReport, err error) {
	sp, err := req.registry.GetSyncProvider(req.name)
	if err != nil {
		return nil, err
	}

	pc, hasConfig := providerConfigFor(req.cfg, req.name)

	// A dry run writes nothing, so it neither takes the sync lock nor alerts.
	var result *syncengine.OrchestratorResult
	if !req.dryRun {
		defer func() { alertSyncFailure(ctx, req.cfg, req.name, result, err) }()
		lock, lockErr := lockProviderSync(syncDataDir(req.cfg, req.store), req.name)
		if lockErr != nil {
			return nil, lockErr
		}
		defer func() { _ = lock.Release() }()
	}

	since, err := resolveSyncSince(req.since, req.store, req.name)
	if err != nil {
		return nil, err
	}

	report = &syncProviderReport{
		Provider:  req.name,
		DryRun:    req.dryRun,
		Since:     since.Format(time.RFC3339),
		Direction: req.direction.String(),
	}

	gp, isGDrive := sp.(*gdrive.GDriveSyncProvider)
	if isGDrive {
		if setupErr := configureDriveSync(gp, req.cfg, pc, req.name, req.store); setupErr != nil {
			return nil, setupErr
		}
		scope := gp.Scope()
		report.Scope = &scope
	}

	startedAt := time.Now()

	// A dry run runs the same cycle, so it rejects the same configuration.
	policy, documents, err := syncConflictPolicies(req.cfg, req.policy, req.name)
	if err != nil {
		return nil, err
	}
	orchestrator := syncengine.NewSyncOrchestrator(req.registry, req.store, policy, req.log)
	configureSyncOrchestrator(orchestrator, req.cfg, syncDataDir(req.cfg, req.store), req.log, documents)
	orchestrator.SetActor("cli:sync provider")
	orchestrator.SetExplicitPolicy(strings.TrimSpace(req.policy) != "")
	// Direction is the orchestrator's, not the command's: every provider that
	// reaches the cycle obeys it the same way (FEAT-002 US-6).
	orchestrator.SetDirection(req.direction)
	orchestrator.SetRetryCreate(req.links.Create)
	orchestrator.SetAcceptance(req.accept)
	orchestrator.SetKeepLocal(req.keep)
	if req.dryRun {
		orchestrator.SetPreview(true)
		orchestrator.SetAuditTrail(nil)
	}
	var linkNotes []string
	if len(req.links.Link)+len(req.links.Unlink)+len(req.links.Create) > 0 {
		if linkNotes, err = orchestrator.Relink(ctx, req.name, req.links); err != nil {
			return nil, err
		}
	}
	if req.dryRun {
		preview, previewErr := orchestrator.SyncProvider(ctx, req.name, since)
		if previewErr != nil {
			return nil, previewErr
		}
		preview.Notes = append(linkNotes, preview.Notes...)
		report.Preview = preview
		report.Detected = summarizeChanges(remoteChangesIn(preview))
	} else {
		result, err = orchestrator.SyncProvider(ctx, req.name, since)
		if err != nil {
			return nil, err
		}
		if _, complete := sp.(syncengine.FieldProvider); complete && req.since != "" {
			result.Notes = append(result.Notes, "--since has no effect: every record of this provider is compared")
		}
		result.Notes = append(linkNotes, result.Notes...)
		report.Result = result
	}

	// The auditor folder is an outbound publish, so an inbound-only run leaves
	// it alone rather than writing to Drive while claiming not to.
	if isGDrive && !req.skipAuditor && len(req.keep) == 0 && hasConfig && req.direction.AllowsPush() {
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

	// The next run looks for changes from the recorded time, so it only moves
	// when nothing is left to retry.
	if !req.dryRun && len(req.keep) == 0 && len(result.Errors) == 0 {
		if err := req.store.SetSyncTime(syncTimeKey(req.name), startedAt); err != nil {
			report.Errors = append(report.Errors, fmt.Sprintf("failed to record sync time: %v", err))
		}
	}

	return report, nil
}

func configureDriveSync(gp *gdrive.GDriveSyncProvider, cfg *config.Config, pc config.ProviderConfig, name string, store *storage.Storage) error {
	auditor, err := auditorConfigFromSettings(pc)
	if err != nil {
		return err
	}
	var variables map[string]string
	if cfg != nil && cfg.Interpolation.Enabled {
		variables = cfg.Interpolation.GetFlatVariables()
	}
	local := map[string]*domain.Policy{}
	var policies []domain.Policy
	scope := gp.Scope()
	if scope.Policies.Enabled || scope.Controls.Enabled {
		policies, err = store.GetAllPolicies()
		if err != nil {
			return fmt.Errorf("load policies for Drive change detection: %w", err)
		}
		for i := range policies {
			policy := &policies[i]
			if id := domain.ExternalID(policy.ExternalIDs, name); id != "" {
				local[id] = policy
			}
		}
	}
	gp.ConfigureDocuments(variables, local)
	gp.ConfigurePolicyMappings(policies)
	var linkedControls []domain.Control
	var linkedTasks []domain.EvidenceTask
	if scope.Controls.Enabled {
		linkedControls, err = store.GetAllControls()
		if err != nil {
			return fmt.Errorf("load controls for Drive sheet links: %w", err)
		}
	}
	if scope.EvidenceTasks.Enabled {
		linkedTasks, err = store.GetAllEvidenceTasks()
		if err != nil {
			return fmt.Errorf("load evidence tasks for Drive sheet links: %w", err)
		}
	}
	gp.ConfigureStoredSheets(linkedControls, linkedTasks)
	mappingTasks := linkedTasks
	if scope.Controls.Enabled && !scope.EvidenceTasks.Enabled {
		mappingTasks, err = store.GetAllEvidenceTasks()
		if err != nil {
			return fmt.Errorf("load evidence tasks for Drive sheet links: %w", err)
		}
	}
	gp.ConfigureTaskMappings(mappingTasks)
	gp.ConfigureScopeAudit(syncDataDir(cfg, store), auditor)
	return nil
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

// printSyncFindings reports what a cycle, or a dry run of one, has to tell.
func printSyncFindings(cmd *cobra.Command, result *syncengine.OrchestratorResult) {
	if result.UnsentCount > 0 {
		cmd.Println("  " + unsentNotice(result.UnsentCount))
	}
	for _, note := range result.Notes {
		cmd.Printf("    note: %s\n", terminalSafe(note))
	}
	for _, e := range result.Errors {
		cmd.PrintErrf("    error: %s\n", terminalSafe(e))
	}
	printWaiting(cmd, result.Provider, result.Waiting)
	printManualConflicts(cmd, result.Provider, result.ManualConflicts)
}

// unsentNotice says how many local edits a plain sync left unsent.
func unsentNotice(count int) string {
	return fmt.Sprintf("%d linked record(s) have local edits that were not sent; --direction outbound sends them", count)
}

// describePlanned is one line of a dry run.
func describePlanned(change syncengine.PlannedChange) string {
	verb := map[string]string{syncengine.DirectionInbound: "import", syncengine.DirectionOutbound: "send"}[change.Direction]
	if change.Direction == syncengine.DirectionOutbound && change.Action == "create" {
		verb = "create"
	}
	name := change.Reference
	if name == "" {
		name = "record " + change.ExternalID
	}
	line := fmt.Sprintf("  Would %s %s %s", verb, change.EntityType, terminalSafe(name))
	if len(change.Fields) > 0 {
		line += ": " + strings.Join(change.Fields, ", ")
	}
	return line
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
		FolderName:      providers.Setting(pc, "auditor_folder_name", ""),
		Viewers:         settingCSV(pc, "auditor_emails"),
		Exclude:         settingCSV(pc, "auditor_exclude"),
		ExcludeStatuses: settingCSV(pc, "auditor_exclude_statuses"),
		ExcludeTags:     settingCSV(pc, "auditor_exclude_tags"),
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

// remoteChangesIn lists the remote changes a dry run found: those it would
// import and those left in conflict.
func remoteChangesIn(preview *syncengine.OrchestratorResult) *interfaces.ChangeSet {
	changes := &interfaces.ChangeSet{Provider: preview.Provider, DetectedAt: time.Now()}
	add := func(entityType, externalID string) {
		changes.Changes = append(changes.Changes, interfaces.ChangeEntry{EntityType: entityType, EntityID: externalID})
	}
	for _, p := range preview.Planned {
		if p.Direction == syncengine.DirectionInbound {
			add(p.EntityType, p.ExternalID)
		}
	}
	for _, m := range preview.ManualConflicts {
		add(m.EntityType, m.ExternalID)
	}
	return changes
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
		if report.Result.UnchangedCount > 0 {
			cmd.Printf("  Unchanged, nothing sent: %d\n", report.Result.UnchangedCount)
		}
		printSyncFindings(cmd, report.Result)
	}

	if preview := report.Preview; preview != nil {
		for _, change := range preview.Planned {
			cmd.Println(describePlanned(change))
		}
		printSyncFindings(cmd, preview)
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
			cmd.PrintErrf("    error: %s\n", e)
		}
	}

	for _, e := range report.Errors {
		cmd.PrintErrf("  warning: %s\n", e)
	}
	cmd.Println()
}

// printManualConflicts shows both versions of each unresolved conflict.
func printManualConflicts(cmd *cobra.Command, provider string, conflicts []syncengine.ManualConflict) {
	for _, c := range conflicts {
		name := c.Reference
		if name == "" {
			name = c.EntityID
		}
		cmd.Printf("  Conflict: %s %s (remote %s) needs a decision. - local, + remote:\n",
			c.EntityType, terminalSafe(name), terminalSafe(c.ExternalID))
		if c.Accept == "" {
			printFieldDiffs(cmd, c.Fields, false)
			continue
		}
		printFieldDiffs(cmd, c.Fields, true)
		cmd.Printf("    accept the Doc's text: %s\n", changeCommandLine(provider, "accept", c.Accept))
		cmd.Printf("    keep the local text:   %s\n", changeCommandLine(provider, "keep-local", c.Accept))
	}
	// The text of an existing policy from Drive is settled by its own commands.
	var noCopy []string
	withCopy, drive := false, false
	for _, c := range conflicts {
		switch {
		case c.Accept != "":
			drive = true
		case c.NoCopy:
			noCopy = append(noCopy, terminalSafe(cmp.Or(c.Reference, c.EntityID)))
		default:
			withCopy = true
		}
	}
	if len(noCopy) > 0 {
		command := "grctool sync provider " + provider + " --conflict-policy "
		cmd.Printf("  No last synced copy shows which side of %s changed, so no setting, schedule or newest_wins decides.\n"+
			"  To settle, make both copies agree, or run one of these. It decides every conflict of that run:\n"+
			"    keep the local version:  %slocal_wins\n"+
			"    take the remote version: %sremote_wins\n", strings.Join(noCopy, ", "), command, command)
	}
	if withCopy {
		cmd.Println("  To settle a conflict that has a last synced copy, make both copies agree, run again with " +
			"--conflict-policy, or, for a policy, set sync.policy_conflict_policies.")
	}
	if drive {
		cmd.Println("  No conflict policy applies to the text of an existing policy from Drive; only the commands shown with it do.")
	}
}

// terminalSafe removes control characters, so remote content cannot send
// escape sequences to the operator's terminal.
func terminalSafe(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\t' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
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

// changeFlag reads a flag that names waiting changes as REFERENCE=CHANGE.
func changeFlag(cmd *cobra.Command, flag string) (map[string]string, error) {
	values, _ := cmd.Flags().GetStringSlice(flag)
	changes := map[string]string{}
	for _, value := range values {
		name, change, found := strings.Cut(value, "=")
		if !found || name == "" || change == "" {
			return nil, fmt.Errorf("--%s takes REFERENCE=CHANGE, as the report prints it, not %q; "+
				"run the sync without it to see what is waiting", flag, value)
		}
		changes[name] = change
	}
	return changes, nil
}

// changeCommandLine is the command that settles one waiting change.
func changeCommandLine(provider, flag, change string) string {
	return fmt.Sprintf("grctool sync provider %s --%s %s", provider, flag, terminalSafe(change))
}

// A waiting change is shortened to these, so that one long document does not
// bury the rest of the report.
const (
	shownDiffLines = 20
	shownLineRunes = 200
)

func printFieldDiffs(cmd *cobra.Command, fields []syncengine.FieldDiff, shorten bool) {
	for _, field := range fields {
		cmd.Printf("    %s:\n", field.Field)
		lines := field.Diff
		more := 0
		if shorten && len(lines) > shownDiffLines {
			lines, more = lines[:shownDiffLines], len(lines)-shownDiffLines
		}
		for _, line := range lines {
			line = terminalSafe(line)
			if runes := []rune(line); shorten && len(runes) > shownLineRunes {
				line = string(runes[:shownLineRunes]) + "..."
			}
			cmd.Printf("      %s\n", line)
		}
		if more > 0 {
			cmd.Printf("      ... %d more lines; the Doc has the full text\n", more)
		}
	}
}

// printWaiting lists the changes to local policy text nobody has accepted.
func printWaiting(cmd *cobra.Command, provider string, waiting []syncengine.WaitingChange) {
	if len(waiting) == 0 {
		return
	}
	cmd.Printf("  Waiting to be accepted (%d): the Doc differs from what was last seen. No local policy was changed.\n", len(waiting))
	for _, w := range waiting {
		cmd.Printf("  policy %s (remote %s). - local now, + what accepting writes:\n",
			terminalSafe(w.Reference), terminalSafe(w.ExternalID))
		printFieldDiffs(cmd, w.Fields, true)
		for _, note := range w.Notes {
			cmd.Printf("    note: %s\n", terminalSafe(note))
		}
		cmd.Printf("    accept: %s\n", changeCommandLine(provider, "accept", w.Accept))
		cmd.Printf("    keep local: %s\n", changeCommandLine(provider, "keep-local", w.Accept))
	}
}
