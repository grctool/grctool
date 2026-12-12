---
title: "FEAT-007: Tugboat Logic Data Synchronization"
phase: "01-frame"
category: "features"
tags: ["sync", "tugboat", "policies", "controls", "evidence-tasks", "backfill"]
related: ["FEAT-005", "FEAT-006", "FEAT-008", "prd"]
status: "Implemented"
priority: "P0"
created: 2026-04-01
updated: 2026-12-12
backfill: true
---

# FEAT-007: Tugboat Logic Data Synchronization

## Status

| Field | Value |
|-------|-------|
| Status | Implemented |
| Priority | P0 |
| Implementation | `internal/services/sync.go`, `internal/tugboat/`, `internal/storage/` |

---

## Overview

GRCTool synchronizes compliance data — policies, controls, and evidence tasks — from Tugboat Logic into the local master index. Tugboat is one registered DataProvider (`SupportsWrite: false` for documents); it is not the system of record. Synced evidence tasks are a starting corpus for an audit. They are not the auditor's request list; mapping that list onto tasks and augmenting the gaps is FEAT-013. Evidence generation, analysis, and submission read the local index, which may also hold artifacts from AccountableHQ, Google Drive, or GRCTool-native entities. Data is stored as human-readable JSON files with a deterministic naming convention, cached for performance, and designed for version control via git.

## Problem Statement

Compliance data lives in Tugboat Logic's web application, but compliance engineers need this data locally for automated evidence generation, infrastructure mapping, and offline analysis. Without automated sync, teams manually export data or work from stale copies, leading to evidence generated against outdated controls, missed evidence tasks, and inconsistent policy references. Sync must be reliable, write only what changed, and produce deterministic output suitable for git tracking.

---

## Requirements

### Functional Requirements

- FR-001: Full sync of policies, controls, and evidence tasks from Tugboat Logic API
- FR-002: Every sync reads every record of the selected types, because no Tugboat request for changes only is known. A record that did not change is not written: neither its JSON file, nor its document, nor the reference ledger. The time of a sync is not a change; when each record was last seen is kept in `docs/sync_times`. `--incremental` is accepted and does the same as a sync without it
- FR-003: Selective sync by resource type (`--policies`, `--controls`, `--evidence`). Procedures cannot be synced: `--procedures` is refused before anything is contacted or recorded
- FR-004: `--force` is accepted and does the same as a sync without it: no sync relies on a cache
- FR-005: Deterministic file naming: `{ReferenceID}_{ID}_{SanitizedName}.json`, where `ID` is the local ID, a text. It is the Tugboat number, or `tugboat-<number>` when another record uses that number (FR-014)
- FR-006: Sync metadata tracking (last sync time, entity hashes, provider source)
- FR-007: Sync summary with total, synced, detailed and error counts for each type. New, updated and unchanged records are not counted apart
- FR-008: Sync validation checking data integrity post-sync
- FR-009: Rate limiting with configurable requests-per-second
- FR-010: Relationship preservation between policies, controls, and evidence tasks
- FR-011: VCR (HTTP recording/playback) support for deterministic testing
- FR-012: A full sync saves the files submitted in Tugboat, filed under the reference of the local task record and written by the same code as `evidence download` (FEAT-011). A file not saved is counted and named, and the command exits non-zero. A withdrawn submission is not retrieved, and nothing already saved is deleted
- FR-013: Links added or removed with `grctool control link` and `unlink` (FEAT-012) are applied to the records a sync saves. The other links of a synced record are replaced when an answer carries its links, and kept when it does not. An entry may be an ID, as text or a whole number, or an object with one. The IDs and the copies of the linked records are replaced together. When an entry has no usable ID, or a linked record may be in a file that cannot be read, all links of the record stay, the rest of it is stored, and the sync is partial
- FR-014: A fetched record is the stored one whose external ID for Tugboat it is. External IDs are compared without the spaces around them, and a blank one is none. A number matches a local ID only for an early Tugboat record: one with no external IDs of any provider and no sync metadata, not even empty ones, since unlinking leaves those. When another record uses the number, the new record is stored as `tugboat-<number>`, and links to it use that ID
- FR-015: A field an answer does not carry is kept, one it carries empty is cleared, and a value GRCTool derives fills only an empty field. `sync_metadata.derived` holds, for each field whose value GRCTool derived, a hash of that value; only a value that fits its hash follows its source. An answer that carries the field, from any provider, removes the mark, and a changed value no longer fits. A stored value without a mark was given. The text of a policy is derived from `current_version` only when the answer carries that version's text: a version sent without it changes nothing, and a policy text sent empty is not filled from a stored version
- FR-016: A file that cannot be read or decoded, or that holds another record, is never written over. It is named, the other records are synced, and the command exits non-zero
- FR-017: A failed listing or record makes the sync partial and the exit code non-zero. What succeeded stays saved
- FR-018: A listing is read as its answers describe it (`next`, `num_pages`, `count`), and only without that information until a page is not full. What one answer announces holds until a later one gives another number. A page that only repeats records, or brings nothing new while more is announced, a next page that skips one, another page than the one asked for, an announced page that does not exist, and a count below the number of records received end the listing as incomplete: the records received are stored and FR-017 applies
- FR-019: A lookup that fails because a file cannot be read is never taken for "not stored"

### Non-Functional Requirements

- **Performance**: Full sync of 200+ policies, 1000+ controls, 500+ evidence tasks completes within 5 minutes (target, not measured on a real organization)
- **Reliability**: A request to Tugboat that fails is not repeated within the run; run the sync again. Partial sync failures do not corrupt previously synced data
- **Storage**: JSON files optimized for git diff readability
- **Security**: Tugboat's address is HTTPS unless the configuration names another one, as tests with a local server do. Credentials are never included in synced data files

---

## User Stories

### US-071: Full Data Sync [FEAT-007]

**As a** compliance manager,
**I want to** sync all compliance data from Tugboat Logic with a single command
**so that** I have a complete local copy of policies, controls, and evidence tasks.

**Acceptance Criteria:**

- [x] `grctool sync` downloads all policies, controls, and evidence tasks
- [x] Each entity is stored as a separate JSON file in the data directory
- [x] Files use deterministic naming: `{ReferenceID}_{ID}_{SanitizedName}.json`
- [x] Sync reports the totals per type, the time it took, and any errors
- [x] Synced data includes the metadata an answer carries: assignments, tags, frameworks, relationships

### US-072: Repeated Sync Without Noise [FEAT-007]

**As a** security engineer running daily syncs,
**I want** a sync that writes only the records that changed
**so that** routine syncs generate minimal git diffs.

**Acceptance Criteria:**

- [x] A Tugboat sync does not rewrite unchanged records (preserving git status); only the files in `docs/sync_times` change. `sync provider` also writes an audit file for each run
- [x] A record is compared with the stored one by content, without the time of the sync
- [x] An unchanged record does not become stale in `sync status` while syncs still see it
- [x] `--incremental` and its help say that every record is read. Fetching changed records only is not supported: no Tugboat request for it is known

### US-073: Selective Resource Sync [FEAT-007]

**As a** DevOps engineer,
**I want to** sync only specific resource types
**so that** I can update just the evidence tasks without re-syncing all policies.

**Acceptance Criteria:**

- [x] `grctool sync --policies` syncs only policies
- [x] `grctool sync --controls` syncs only controls
- [x] `grctool sync --evidence` syncs only evidence tasks
- [x] Flags can be combined for multi-type selective sync (`TestSync_SelectedTypesAndIncremental`)

### US-074: Sync Validation [FEAT-007]

**As a** compliance manager,
**I want to** validate the integrity of synced data
**so that** I know the local data accurately reflects Tugboat Logic.

**Acceptance Criteria:**

- [x] `grctool sync validate` checks synced file integrity
- [x] Validates the number of entities linked to Tugboat against API totals; records of other providers and local ones are not counted, and no generated document is expected for them
- [x] Reports missing, extra, or corrupted files
- [x] `grctool sync summary` shows the last sync, how fresh the data is, and counts

### US-075: View Policies and Controls [FEAT-007]

**As a** compliance engineer,
**I want to** browse and view synced policies and controls from the CLI
**so that** I can understand my compliance posture without opening the Tugboat web UI.

**Acceptance Criteria:**

- [x] `grctool policy list` lists all synced policies with reference IDs and names
- [x] `grctool policy view <policy-id>` displays full policy details in markdown
- [x] `grctool control list` lists all synced controls with categories and frameworks
- [x] `grctool control view <control-id>` displays control details with related evidence tasks
- [x] `grctool evidence list` lists evidence tasks, synced and local, with filtering (status, framework, assignee, etc.)
- [x] `grctool evidence view <task-id>` displays task details with requirements and guidance

---

## Edge Cases and Error Handling

- Authentication expired during sync: Fail with an authentication error; records already stored stay
- Rate limit: At most `tugboat.rate_limit` requests a second are sent. A 429 answer is an error for that record or listing (FR-017)
- Network interruption: What was stored stays. The next sync reads everything again; there is no checkpoint to resume from
- Duplicate reference IDs from API: Deterministic deduplication based on the ID
- Special characters in entity names: Sanitized to filesystem-safe characters in filenames
- Empty API responses: Treated as "no entities" rather than an error; logged as warning

---

## Success Metrics

| Metric | Target | Status |
|--------|--------|--------|
| Full sync reliability | >99% success rate | Not measured |
| Data completeness | 100% of Tugboat entities present locally after sync | Not measured; an incomplete listing is reported (FR-018) |
| File naming determinism | Identical sync runs produce identical filenames | Met |
| Tests | Sync behaviour tested against local fake servers and recordings | Met; not every request has a recording |

---

## Dependencies

- **FEAT-005**: Configuration system (data directory, Tugboat base URL, rate limits)
- **FEAT-006**: Authentication (bearer token for API access)
- **Tugboat Logic API**: REST endpoints for policies, controls, evidence tasks

---

## Out of Scope

- Bidirectional sync (pushing data to Tugboat) — see FEAT-001, FEAT-004
- Real-time streaming or webhook-based sync
- Sync with non-Tugboat compliance platforms — see FEAT-004
- Conflict resolution for concurrent modifications — see FEAT-004
- Uploading evidence files (FEAT-010). Submitted files are saved by a full sync (FR-012, FEAT-011)

---

## Traceability

### Related Artifacts
- **Parent PRD Section**: Core Capabilities — Data Synchronization
- **Implementation**: `internal/services/sync.go`, `internal/tugboat/`, `internal/storage/`, `cmd/sync.go`

### Feature Dependencies
- **Depends On**: FEAT-005 (configuration), FEAT-006 (authentication)
- **Depended By**: FEAT-008 (tools need synced data), FEAT-009 (evidence generation uses synced tasks/controls/policies), FEAT-010 (submission references synced tasks)

---
*Backfill spec: documents functionality that is already implemented in the codebase.*
