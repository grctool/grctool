---
title: "FEAT-012: System-of-Record Operations"
phase: "01-frame"
category: "features"
tags: ["master-index", "system-of-record", "providers", "sync-state", "validation", "operations", "backfill"]
related: ["FEAT-004", "FEAT-007", "adr-010", "adr-011", "prd"]
status: "Implemented"
priority: "P0"
created: 2026-08-27
updated: 2026-12-12
backfill: true
---

# FEAT-012: System-of-Record Operations

## Status

| Field | Value |
|-------|-------|
| Status | Implemented (backfilled) |
| Priority | P0 |
| Implementation | `cmd/index.go`, `cmd/provider.go`, `cmd/sync_status.go`, `cmd/validate_data.go`, `internal/providers/registry.go`, `internal/services/validation/`, `internal/storage/` |

**Implementation status (2026-08-27):** All four operator surfaces are live and
reachable: `grctool index list`, `grctool provider status`, `grctool sync status`,
and `grctool validate-data`. Each was built to satisfy an acceptance criterion of
FEAT-004 (US-005, US-006, US-007) and each shipped without a feature spec of its
own; this document is the backfill and the place where the four are described as
one coherent surface.

The commands honor the separation of concerns fixed in FEAT-004's contract
decision CD-4: index listing and sync state read the local master index through
`StorageService`, provider status reads the `ProviderRegistry`, and neither
borrows the other's data source. `validate-data` is provider-neutral: it
validates the records in the local data folder, also those no provider knows,
and names the provider of each finding by the external IDs stored with the
record. No provider is called.

The gaps found while writing this document are listed under *Known Gaps*. All
are closed.

---

## Overview

GRCTool owns the compliance system of record. That ownership is only real if an
operator can interrogate it: see every entity the master index holds and which
external systems each is mapped into, see which providers are configured and
whether they are reachable, see how fresh each entity's sync state is and where
it conflicts, and get a verdict on whether the index is complete enough to work
from.

FEAT-012 is that operator surface — four read-only commands over the master
index and the provider registry:

| Command | Data source | Question it answers |
|---------|------------|---------------------|
| `grctool index list` | `StorageService.GetAll{Policies,Controls,EvidenceTasks}()` | *What does the system of record contain, and where does each entity live externally?* |
| `grctool provider status` | `ProviderRegistry.ListProviderInfo(ctx)` | *Which providers are registered, what can each do, and is it reachable?* |
| `grctool sync status` | `StorageService` + `SyncMetadata` on each entity | *How current is each entity per provider, and what is in conflict?* |
| `grctool validate-data` | `validation.Service` over `StorageService` | *Is the index complete and internally consistent enough to rely on?* |

They are deliberately four commands rather than one dashboard: they answer
questions about different things (local content, remote connections,
reconciliation state, data quality), and merging them would reintroduce exactly
the confusion CD-4 resolved — treating a provider as a proxy for the record.
Every one of them is read-only; none mutates the index.

## Problem Statement

A system of record that cannot be inspected is a black box. Once GRCTool became
the authority rather than a mirror — with GRCTool-native reference IDs as
primary keys and provider-native identifiers recorded as external IDs — three
operator questions became unanswerable without opening JSON files by hand:

1. **What do I actually own?** After a sync from several providers, which
   entities exist, which are linked to which providers, and which are native to
   GRCTool with no external mapping at all?
2. **Which providers are live?** Provider activation is configuration-driven.
   An operator needs to know that the registry built what the config asked for,
   what each provider is permitted to do (Tugboat is read-only; AccountableHQ
   and Google Drive accept writes), and whether credentials work — before a sync
   runs, not after it half-fails.
3. **Can I trust this record right now?** Which entities are stale, which are in
   conflict between local and remote, and is the index complete enough that
   evidence generated against it will hold up?

And a fourth, which the product-boundary move made urgent: **validation must be
of the index, not of a provider's feed.** Validating "the inbound Tugboat data"
encodes the old mirroring model — it treats one provider as the thing being
checked and implicitly as the authority. What must be validated is the master
index itself, uniformly, whichever provider each entity came from, or none.

---

## Requirements

### Functional Requirements — Master Index Listing (`grctool index list`)

- FR-001: List every entity in the master index with entity type, native ID, GRCTool reference ID, name, and external IDs
- FR-002: External IDs render as `provider:external-id` pairs, sorted by provider name, with `-` for entities that have none
- FR-003: Filter by entity type via `--type policies|controls|evidence-tasks`
- FR-004: Filter to entities carrying an external ID for a given provider via `--provider <name>`
- FR-005: Machine-readable output via `--json`
- FR-006: Human-readable table output with a per-type count summary
- FR-007: An empty index reports "No entities found in the master index" rather than an error

### Functional Requirements — Provider Status (`grctool provider status`)

- FR-010: List every registered provider with its declared capabilities: policies, controls, evidence tasks, write support
- FR-011: Report per-provider health, determined by calling `TestConnection(ctx)` at query time
- FR-012: Report the time each provider's health was last checked
- FR-013: Machine-readable output via `--json`
- FR-014: Deterministic ordering — providers are listed sorted by name
- FR-015: An uninitialized registry and an empty registry are distinguished in the output, and neither is an error
- FR-016: A provider whose connection test fails is reported as unhealthy without preventing the other providers from being reported

### Functional Requirements — Sync State (`grctool sync status`)

- FR-020: Report, for every entity, the last sync time per provider, the content hash per provider, and the conflict state
- FR-021: Summary line counting total entities, entities with sync times, entities with content hashes, and entities in conflict
- FR-022: Conflicts are called out in their own section before the per-type listing
- FR-023: Restrict output to entities in conflict via `--conflicts`
- FR-024: Machine-readable output via `--json`
- FR-025: Entities are grouped by type in the human-readable listing
- FR-026: Timestamps render as RFC 3339

### Functional Requirements — Index Validation (`grctool validate-data`)

- FR-030: Validate the master index — policies, controls, and evidence tasks — uniformly, regardless of which provider each entity was synced from, or none
- FR-031: Policy checks: description present, content volume (substantial at 10+ lines, extensive at 100+ lines), average content length
- FR-032: Control checks: description present, and linkage to at least one policy
- FR-033: Evidence-task checks: description present, guidance present
- FR-034: Attribute every finding to the providers the affected entity is linked to via its external IDs, so an issue can be traced to a source without treating any provider as the authority
- FR-035: Report provider coverage: for each provider the number of policies, controls, evidence tasks, records in all, and issues; and the same for records linked to no provider. A record linked to two providers counts for both. An empty external ID is no link
- FR-035a: JSON names these `providers` and `without_provider`. Each issue has `record`, its reference, and `providers`, the ID at each provider. The fields of earlier versions stay
- FR-036: Overall completeness score and a status of `pass`, `warning`, or `fail`
- FR-037: `--detailed` lists individual issues (display-capped, with an "and N more" line); `--json` emits the full report; `--output <path>` writes a text report to a file
- FR-038: A failing validation exits non-zero so the command is usable as a CI gate

### Functional Requirements — Links (`grctool control link`, `unlink`)

GRCTool owns control mappings. These commands are the one place to change them, and they need no provider.

- FR-L01: `control link <control> --task <ref> --policy <ref>` and `control unlink` add and remove links. `--task` and `--policy` repeat. References are accepted in any spelling the ledger accepts.
- FR-L02: An unknown, ambiguous or wrong-type reference fails and changes nothing. Linking twice succeeds and says so. Unlinking what is not linked fails.
- FR-L03: A link is stored where provider data stores it: on the evidence task (`controls`, `related_controls`) and on the policy (`controls`). Every reader of those fields sees it.
- FR-L04: `control view` shows related tasks and policies, `policy view` linked controls, `evidence view` the task's controls. `tool evidence-task-details` and `tool evidence-relationships` give the JSON.
- FR-L05: Hand-made changes are recorded in `docs/link_edits.json` and applied whenever a record is saved, so a sync neither drops an added link nor restores a removed one.
- FR-L06: Writes take the data-directory lock and are atomic.
- FR-L07: Links can be set at creation (`request task add --control --framework`, `policy add --control`); `request task edit --framework` corrects a local task's framework.

### Non-Functional Requirements

- **Read-only**: None of the four commands mutates the master index, provider configuration, or provider-side state. They are safe to run at any time, including mid-sync.
- **Separation of concerns (CD-4)**: Index and sync state are answered from local storage; provider capability and health from the registry. No command infers local content from a provider or provider state from local content.
- **Provider neutrality**: No provider is special-cased in any of the four. Providers appear as names discovered from configuration and from entity external IDs.
- **Determinism**: Output ordering is stable across runs (providers sorted by name; external IDs sorted by provider) so output can be diffed.
- **Performance**: Index, sync-status, and validation queries are local filesystem reads and complete in seconds for a typical organization. `provider status` performs one live connection test per provider and is bounded by the caller's context.
- **Scriptability**: Every surface offers `--json` so the operator surface is usable from automation and CI.

---

## User Stories

### US-121: See What the System of Record Contains [FEAT-012]

**As a** compliance manager,
**I want to** list every entity in the master index with its reference ID and external IDs
**so that** I can see what GRCTool owns and where each artifact is mirrored externally.

**Acceptance Criteria:**

- [x] `grctool index list` lists policies, controls, and evidence tasks in one table
- [x] Each row shows entity type, native ID, GRCTool reference ID, name, and external IDs
- [x] External IDs render as sorted `provider:id` pairs; entities with none render `-`
- [x] A per-type count summary is printed after the table
- [x] `--json` emits the same entries as structured JSON
- [x] An empty index produces a clear message, not an error or an empty table
- [x] Sync state is shown alongside external IDs — `indexEntry` (`cmd/index.go`) carries `last_synced` (the newest per-provider `LastSyncTime`) and `conflict` (from `SyncMetadata.ConflictState`), rendered as `LAST SYNCED`/`CONFLICT` table columns and JSON fields; the command's help describes exactly this (grctool-592c47c7, closes G1)

### US-122: Narrow the Index to What I Am Working On [FEAT-012]

**As a** compliance engineer,
**I want to** filter the index by entity type and by provider
**so that** I can answer questions like "which controls came from AccountableHQ" without reading the whole index.

**Acceptance Criteria:**

- [x] `--type policies`, `--type controls`, `--type evidence-tasks` each restrict the listing to that type
- [x] `--provider tugboat` restricts the listing to entities carrying an external ID for that provider that is not blank
- [x] The two filters compose
- [x] An unrecognized `--type` value is rejected with an error that names the valid types, rather than printing an empty listing
- [x] An unrecognized `--provider` value is rejected with an error that names the valid providers, rather than looking like a provider with zero mapped entities
- [x] Entities native to the master index (no external IDs at all) can be selected with `--native`. An empty external-ID value does not count as linked. `--native` cannot be combined with `--provider`
- [x] Reverse lookup is exposed: `grctool index lookup --provider <name> --external-id <id> [--type policy|control|evidence_task] [--json]` resolves a provider-native ID to its master-index entity via the existing `Get{Policy,Control,EvidenceTask}ByExternalID` getters, satisfying FEAT-004 US-005's bidirectional-lookup criterion at the operator level (grctool-592c47c7, closes G6). A file that cannot be read and may hold the entity makes the lookup fail; it is not reported as no match

### US-123: Know Which Providers Are Live and What They May Do [FEAT-012]

**As a** platform engineer,
**I want to** see the registered providers with their capabilities and health
**so that** I can confirm configuration produced the registry I expected before running a sync.

**Acceptance Criteria:**

- [x] `grctool provider status` lists every registered provider
- [x] Each row reports support for policies, controls, evidence tasks, and writes
- [x] Health is determined by a live `TestConnection(ctx)` at query time, not from a cached flag
- [x] Providers are listed in sorted order for stable output
- [x] A provider whose connection test fails is shown as unhealthy while the rest still report
- [x] An uninitialized registry and a registry with no providers produce distinct, non-error messages
- [x] `--json` emits the provider info records, including the last-checked timestamp
- [x] Provider-level sync timestamps are deliberately absent, per CD-1 — sync freshness is per-entity-per-provider and belongs to `sync status`
- [x] The reason a provider is unhealthy is reported — `ListProviderInfo` sets `ProviderInfo.Error` to `TestConnection(ctx)`'s error text whenever the connection test fails; `provider status` shows it (truncated in the table, full under `--json`) (grctool-4e4ac3c0)
- [x] The human-readable table shows the last-checked timestamp that the JSON output carries, as UTC RFC3339, or `-` when a provider has not been checked

### US-124: See How Current the Record Is [FEAT-012]

**As a** compliance manager,
**I want to** see per-entity sync freshness and content-hash state
**so that** I know whether the evidence I am about to generate is based on current controls.

**Acceptance Criteria:**

- [x] `grctool sync status` reports last sync time per provider for every entity
- [x] Content hashes per provider are reported, and the summary counts how many entities carry one
- [x] Entities are grouped by type with a count per type
- [x] Timestamps render as RFC 3339
- [x] `--json` emits the full per-entity sync records
- [x] Entities with no sync metadata are listed with `sync=-` rather than omitted, so gaps in coverage are visible
- [x] Staleness is computed — `isStale` (`cmd/sync_status.go`) flags an entity stale when it has never synced or the newest time a provider's sync saw it is older than `--stale-after` (default 7d, Go duration or day-suffix syntax); `sync status --stale` filters to stale entities, the summary line reports a stale count, table rows carry a `[STALE]` marker, and `--json` entries carry a `stale` field (grctool-d2064827)
- [x] Output can be narrowed by entity type (`--type policy|control|evidence_task`) or provider (`--provider tugboat|accountablehq|gdrive`). An unknown value is rejected. A provider matches a non-empty external ID or sync metadata recorded for that provider

### US-125: Find and Understand Sync Conflicts [FEAT-012]

**As a** compliance manager,
**I want to** see which entities are in conflict between local and remote
**so that** I can adjudicate them before they silently diverge.

**Acceptance Criteria:**

- [x] Conflicting entities are listed in a dedicated Conflicts section ahead of the full listing
- [x] Each conflict shows entity type, ID, name, and conflict state (`local_modified`, `remote_modified`, `both_modified`, `resolved`)
- [x] `--conflicts` restricts the entire output to entities in conflict
- [x] `--conflicts` with no conflicts reports that explicitly rather than printing an empty table
- [x] The summary counts entities in conflict
- [x] The conflict listing names which provider the conflict is against — `SyncMetadata.ConflictStates` keys conflict state by provider, and `sync status` renders `provider: state` pairs per entity (grctool-70ae04e6, closes G7)

### US-126: Validate the Master Index, Not a Provider Feed [FEAT-012]

**As a** compliance manager,
**I want** a completeness and quality verdict on the master index itself
**so that** I know the record is sound regardless of which providers it was assembled from.

**Acceptance Criteria:**

- [x] `grctool validate-data` validates every policy, control, and evidence task in the index by the same rules, whichever provider it came from — or none
- [x] The help says that the command checks the records in the local data folder, whichever provider they came from or none, and the report privileges no provider (`TestValidateData_ReportsProviders`)
- [x] Policies are checked for description presence and content volume
- [x] Controls are checked for description presence and for linkage to at least one policy
- [x] Evidence tasks are checked for description and guidance presence
- [x] Findings carry the providers the affected entity is linked to and its ID there, in `--detailed` and `--json` (`TestValidateData_ReportsProviders`)
- [x] The report includes entity and issue totals per provider and for entities linked to no provider (`TestValidateData_ReportsProviders`)
- [x] Overall completeness score and a `pass`/`warning`/`fail` status are reported, and the summary counts policies, controls, and evidence tasks
- [x] Relationship and referential-integrity validation is performed — broken references are critical issues. When no control is stored at all, the references to controls are one warning, because the controls were probably not synced
- [x] Entities are checked for the ID and name the help promises. A missing ID is critical. A missing name is a warning
- [x] The computed substantial (10+ description lines) and extensive (100+ description lines) content-volume counts are surfaced in the report output

### US-127: Use Validation as a Gate [FEAT-012]

**As a** platform engineer,
**I want** validation to fail the build when the index is not usable
**so that** a degraded record cannot silently flow into evidence generation.

**Acceptance Criteria:**

- [x] `--json` emits the full machine-readable report
- [x] `--output <path>` writes a text report to a file
- [x] `--detailed` lists individual issues, capped for display with an "and N more" indicator
- [x] The command returns a non-zero exit when the report status is `fail`
- [x] The report reaches `fail` when a validator emits a critical issue, including a missing ID or a broken relationship, and the command then exits non-zero
- [x] Thresholds are configurable. `validation.fail_below` in config, or `--fail-below`, fails the report when the completeness score is below that percent. `0` keeps the default: fail only on a critical issue. The flag wins when it is set

### US-128: Trust the Boundaries Between These Surfaces [FEAT-012]

**As a** platform engineer,
**I want** each operator command to read from exactly one authority
**so that** the answers do not disagree and a provider outage cannot make the local record look empty.

**Acceptance Criteria:**

- [x] `index list` reads only `StorageService`; it performs no provider I/O and works with every provider unreachable
- [x] `sync status` reads only `StorageService` plus `SyncMetadata`; it performs no provider I/O
- [x] `provider status` reads only the `ProviderRegistry`; it makes no claim about local content
- [x] `validate-data` reads only `StorageService`; provider attribution comes from stored external IDs, never from a live provider call
- [x] Provider-level aggregate sync timestamps are absent from `ProviderInfo` (CD-1), so no surface can report a misleading single freshness number
- [x] None of the four changes a record (`TestRecordCommands_ReadOnlyAndFiltered`). `sync status` may note the configured audit periods in `.state/`

---

## Edge Cases and Error Handling

- **Config cannot be loaded**: each command fails immediately with a wrapped `failed to load config` error rather than operating on defaults
- **Storage cannot be initialized**: fails with a wrapped initialization error before any listing is attempted
- **No provider registry initialized**: `provider status` prints "No provider registry initialized." and exits zero — an unconfigured install is not an error
- **Registry initialized but empty**: distinct message ("No providers registered."), and `[]` under `--json`
- **Provider connection test fails**: that provider is reported unhealthy; other providers are still tested and reported
- **Entity with no sync metadata**: appears in `sync status` with an empty sync map and `sync=-`
- **Entity with no external IDs**: appears in `index list` with `-`, and is counted in validation's total of records without a provider
- **Unknown `--type` or `--provider` on `index list` or `sync status`**: the command exits with an error that names the valid values
- **Long entity names**: truncated with a `..` suffix in table output; full values are preserved under `--json`
- **`--conflicts` with no conflicts**: explicit "No entities with conflicts found." message
- **Validation output file cannot be written**: reported as an error after the summary has already been printed to the terminal, so the operator still sees the result

---

## Known Gaps

Shipped-behavior gaps found while writing this spec. Each maps to an unchecked
criterion above.

| # | Gap | Evidence | Impact |
|---|-----|----------|--------|
| G1 | ~~`index list` advertises sync metadata it never renders~~ **Satisfied** | `indexEntry` (`cmd/index.go`) now carries `last_synced` and `conflict`, derived from each entity's `SyncMetadata` by `syncSummary`; both render as table columns and JSON fields, and the `Long` help for `index` and `index list` describes exactly this (grctool-592c47c7) | Operators see sync state alongside external IDs in one command, matching the help text. |
| G2 | ~~Provider health is a boolean with the cause discarded~~ **Satisfied** | `ProviderInfo.Error` (`internal/interfaces/provider.go`) carries `TestConnection(ctx)`'s error text; `ListProviderInfo` (`internal/providers/registry.go`) populates it whenever a provider is unhealthy, and `provider status` renders it (truncated in the table, full under `--json`) (grctool-4e4ac3c0) | An unhealthy provider now reports its cause — bad credentials, wrong base URL, and network failure read as distinct messages. |
| G3 | ~~`sync status` computes no staleness~~ **Satisfied** | `isStale` (`cmd/sync_status.go`) classifies an entity as stale when it has never synced or the newest time a provider's sync saw it predates `--stale-after` (default 7d); `--stale` filters the listing, the summary counts stale entities, table rows mark them `[STALE]`, and `--json` carries a `stale` field per entity (grctool-d2064827) | An operator can list stale entities directly instead of eyeballing timestamps across the whole index. |
| G4 | ~~`validate-data` can never fail~~ **Satisfied** | Validators emit `Type: "critical"` for missing IDs, broken references, and duplicate identifiers (`internal/services/validation/service.go`; grctool-808d4468) | Non-zero exit is reachable; the command can serve as a CI gate. |
| G5 | ~~Relationship validation is a stub~~ **Satisfied** | `ValidateRelationships` resolves policy/control/evidence-task references and reports broken edges as critical | Broken references are detected. |
| G6 | ~~No CLI reverse lookup from external ID to master-index entity~~ **Satisfied** | `grctool index lookup --provider <name> --external-id <id> [--type policy\|control\|evidence_task] [--json]` (`cmd/index.go`) calls the existing `Get{Policy,Control,EvidenceTask}ByExternalID` getters; a miss exits non-zero with a clear message, `--json` emits a machine-readable `found: false` result (grctool-592c47c7) | The operator question "which entity is Tugboat 327992?" is answered directly from the CLI without grepping JSON. |
| G7 | ~~Conflict state is not per-provider~~ **Satisfied** | `SyncMetadata.ConflictStates` (`internal/domain/common.go`) keys conflict state by provider name, alongside `LastSyncTime` and `ContentHash`; the legacy `ConflictState` field still decodes via a custom `UnmarshalJSON` that migrates a bare legacy value under a sentinel `"unknown"` provider key; `stampSyncMetadata` (`internal/sync/orchestrator.go`) clears only the syncing provider's entry; `sync status`, `--conflicts`, and `--json` render and filter by `HasConflict()`/`conflict_states` (`cmd/sync_status.go`; grctool-70ae04e6) | `sync status` now attributes each conflict to the provider it came from, even with several write-capable providers registered. |

Related: append-only native-ID allocation now ships in `internal/registry`
ledgers (hx-e8ac7c06, grctool-b78aff1c, grctool-b97f9f55). G1, G2, G3, G6, and
G7 are satisfied (grctool-592c47c7, grctool-4e4ac3c0, grctool-d2064827,
grctool-70ae04e6). No FEAT-012 gap remains open from this list.

---

## Success Metrics

| Metric | Target | Status |
|--------|--------|--------|
| Index visibility | 100% of stored entities listable with reference and external IDs | Met |
| Provider transparency | Every registered provider appears with capabilities and a live health result. A provider that is switched off is not registered | Met |
| Provider diagnosability | An unhealthy provider reports why | Met |
| Sync freshness visibility | Per-entity, per-provider sync times and hashes reported | Met |
| Staleness detection | Stale entities identifiable without manual timestamp comparison | Met (G3 satisfied) |
| Conflict visibility | 100% of entities in a conflict state surfaced | Met (G7 satisfied) |
| Provider-neutral validation | Validation rules identical for every entity regardless of source provider | Met |
| Validation as a gate | Non-zero exit on an unusable index | Met (G4) |
| Referential integrity | Broken policy/control/evidence references detected | Met (G5) |
| Scriptability | Every surface offers `--json` | Met |
| Offline operation | Index, sync-status, and validation succeed with every provider unreachable | Met |

---

## Dependencies

- **FEAT-004**: Universal Document Provider Framework — supplies the master index model (`ExternalIDs`, `SyncMetadata`), the `ProviderRegistry` with `ListProviderInfo`, and contract decisions CD-1 through CD-4 that these commands implement
- **FEAT-005**: Configuration (data directory, provider configuration, logging)
- **FEAT-007**: Synchronization populates the external IDs and sync metadata that three of these four commands report on
- **ADR-010 / ADR-011**: System-of-record architecture and the provider framework — define master index, external ID, and conflict-state semantics
- **`internal/storage`**: `GetAll{Policies,Controls,EvidenceTasks}` and the external-ID lookups
- **`internal/services/validation`**: the validation service, report model, and formatters

---

## Out of Scope

- Mutating the master index from these commands (create, edit, delete entities)
- Interactive conflict adjudication — reported here, resolution is roadmap per the current product boundary
- Triggering a sync — `sync status` reports; `grctool sync` performs (FEAT-007)
- Provider configuration management (adding, editing, or removing providers from `.grctool.yaml`)
- Append-only enforcement of native-ID allocation (FEAT-004)
- Audit-period lifecycle state (FEAT-003)
- A web or TUI dashboard over these surfaces
- Evidence-level status — evidence retrieval and archive state belong to FEAT-011; evidence submission state to FEAT-010

---

## Traceability

### Related Artifacts
- **Parent PRD Section**: GRCTool as System of Record — Master Index, Bidirectional Integration Architecture, Data Sovereignty
- **Governing ADRs**: ADR-010 (system of record architecture — master index, external IDs, conflict model), ADR-011 (universal document provider framework — registry and capability model), ADR-006 (hexagonal architecture — the port boundary these commands read across), ADR-002 (Cobra CLI surface)
- **Solution Design**: SD-004 (Universal Document Provider) — these commands are the operator surface of the design; FEAT-004 CD-1 through CD-4 fix their contracts
- **Source**: this feature spec, bead hx-88741cf6; the `validate-data` re-framing is bead hx-c4c74c89. Later status reconciliation is `docs/helix/06-iterate/alignment-reviews/AR-2026-12-04-repo.md`
- **Implementation**: `cmd/index.go`, `cmd/provider.go`, `cmd/sync_status.go`, `cmd/validate_data.go`, `internal/providers/registry.go`, `internal/interfaces/provider.go`, `internal/services/validation/`, `internal/storage/`

### Feature Dependencies
- **Depends On**: FEAT-004 (master index model and provider registry), FEAT-005 (configuration), FEAT-007 (sync populates what is reported)
- **Depended By**: FEAT-001, FEAT-002 (bidirectional sync operators rely on these surfaces to verify provider activation and reconcile state), FEAT-003 (scheduled sync operations are verified through them)

### FEAT-004 Criteria Realized Here
- US-005 (master index): `grctool index list` (forward) and `grctool index lookup` (reverse, grctool-592c47c7) — both shipped (G6 satisfied)
- US-006 (provider registry): `grctool provider status` via `ListProviderInfo` — shipped, including failure diagnostics (G2 satisfied)
- US-007 (sync metadata): `grctool sync status` — freshness, conflicts, and staleness all shipped (G3 satisfied)

---
*Backfill spec: documents functionality that is already implemented in the codebase. Unchecked acceptance criteria are gaps between shipped behavior and the feature as specified, not planned scope creep.*
