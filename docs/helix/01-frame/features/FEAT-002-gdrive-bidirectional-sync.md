---
title: "FEAT-002: Google Drive Bidirectional Sync"
phase: "01-frame"
category: "feature"
status: "In Progress"
priority: "P1"
tags: ["google-drive", "bidirectional-sync", "integration", "system-of-record"]
related: ["adr-010", "adr-006", "data-design", "SD-002"]
created: 2026-03-17
updated: 2026-12-12
---

# FEAT-002: Google Drive Bidirectional Sync

## Summary

| Field | Value |
|-------|-------|
| Status | In Progress |
| Priority | P1 |
| Owner | TBD |
| Dependencies | ADR-010 (System of Record), Google Workspace OAuth (existing), Master Index |
| Related | SD-002-gdrive-sync-adapter, FEAT-003 (Task Scheduler) |

**Preview. Google Drive sync has only run against a fake server, never against
real Google. Google may change the text slightly on the way back. GRCTool
shows a changed policy text and does not change your local policy until you
accept it.**

Criteria marked **not verified** need real Google.

## Problem Statement

This section is the situation before the feature was built. What exists now is
under *Implementation status*.

Compliance teams collaborate on policies and controls in Google Docs and Sheets. GRCTool holds the system of record for compliance data (ADR-010), but the Google Workspace tool (`google_workspace.go`) only reads: it extracts evidence and cannot write back.

Without a sync, policies and controls from the master index cannot be published to Google Drive for review, and edits made in Google Docs are invisible to GRCTool. Organizations need their compliance artifacts in the tools their teams already use, while GRCTool stays the authoritative source.

**Implementation status (2026-12-12):** A bidirectional Google Drive
`SyncProvider` is implemented in `internal/providers/gdrive/`. It publishes
policies as Google Docs, exports control matrices and evidence tasks as Google
Sheets, supports selective sync scope, and detects conflicts. The read-only
`google_workspace.go` tool is unchanged. `RefreshAuditorFolder` in `auditor.go`
creates, shares, and refreshes the auditor folder, and `grctool sync provider`
(`cmd/sync_provider.go`) runs the cycle. Remaining scope is the same
live-tenant validation as FEAT-001 (only a fake server has been used), blocked by bead hx-c9966d70 because live
Workspace credentials are not in this environment. That is not a missing
factory in this feature.

Without bidirectional sync, teams face:

- **Manual duplication**: Copying policy content from GRCTool into Google Docs for team review, then manually copying edits back.
- **Version drift**: Google Docs and GRCTool diverge silently, creating compliance risk when outdated versions are referenced.
- **Limited collaboration**: Auditors, executives, and non-technical stakeholders cannot access compliance artifacts in their preferred tools.
- **Operational friction**: No automated way to keep external representations current when the master index changes.

## User Stories

### US-1: Publish policies to Google Drive as formatted Docs

**As a** compliance manager,
**I want to** publish all policies from GRCTool to Google Drive as formatted Google Docs,
**so that** my team can review them collaboratively using familiar commenting and suggestion tools.

**Acceptance criteria:**
- Policies from the master index are converted from Markdown to formatted, editable Google Docs. **Not verified:** needs real Google.
- [x] Template variables (e.g., `{{organization.name}}`) are interpolated before publishing. Missing variables fail publication and identify the policy and variable.
- Each policy creates or updates a single Google Doc; the mapping is stored in the master index.
- Published Docs preserve heading structure, lists, tables, and inline formatting from the Markdown source. **Not verified:** needs real Google.

### US-2: Export control matrices as Google Sheets

**As a** compliance manager,
**I want to** export control matrices as Google Sheets,
**so that** stakeholders can view compliance status in a familiar spreadsheet format.

**Acceptance criteria:**
- Controls are exported as rows in a Google Sheet with columns for: control ID, title, description, framework(s), status, mapped policies, mapped evidence tasks.
- [x] The mapped policies and evidence tasks columns are for reading: editing them in Drive changes no local link.
- [x] Cross-framework control mappings render in one additional column per framework (e.g., `Framework: SOC2`, `Framework: ISO27001`).
- The Sheet updates in place on subsequent syncs rather than creating duplicates.
- [x] Conditional formatting highlights controls by status (implemented, partially implemented, not implemented). Repeated runs reuse the existing rules. **Not verified:** how real Google shows them.

### US-3: Sync Google Docs edits back to GRCTool

**As a** policy author,
**I want** edits made in Google Docs to sync back to GRCTool's master index,
**so that** changes made during collaborative review are not lost and the master index stays current.

**Acceptance criteria:**
- [x] GRCTool compares records by content even when a Drive revision or modification time is unchanged. It records the Drive revision and uses file modification times when no revision is available. `--since` leaves the complete comparison in effect.
- [x] Changed Docs content is converted back to Markdown and shown; it is written to an existing local policy only when accepted. **Not verified:** real Google's Markdown export. Pulls preserve template variables on unambiguously unchanged lines. An edit that overlaps a variable or makes its original location ambiguous is a conflict. A remote win names the variables it replaces.
- [x] A Drive run never changes the name or content of an existing local policy by itself. `--accept REFERENCE=CHANGE` applies exactly the change that was shown; no conflict policy, schedule or first sync does. Tested with the built program against fake converters, including one that changes between two runs.
- [x] No run overwrites an edited Doc: `--keep-local REFERENCE=CHANGE` sends the local text over exactly the change that was shown, and does nothing else. `--direction outbound`, `local_wins` and `newest_wins` leave such a Doc alone.
- [x] An accepted policy pull updates the document title and body. Control and evidence Sheets use the spreadsheet ID and Reference ID together to identify a row. Pulls update only the fields carried in the corresponding rows and preserve local-only data. Links are never read from a Sheet, and a pull keeps the local file's line endings.
- [x] Conflicts (both local and remote changed since last sync) are detected and surfaced to the user with diff context. An upgrade can recover the last synced copy from Drive revision history. **Not verified:** real Google's revision history.
- The policy configured in `.grctool.yaml` (local_wins, remote_wins, manual, newest_wins) settles conflicts in rows of the control and evidence Sheets. It never settles a policy text: an edited Doc or an existing local policy is changed only with `--keep-local` or `--accept`, as above.

### US-4: Read-only auditor access via shared Drive folder

**As an** auditor,
**I want** a read-only Drive folder containing current evidence and policies shared with me for review,
**so that** I can conduct my review without requesting access to GRCTool or internal systems.

**Acceptance criteria:**
- A designated "auditor" folder in Google Drive contains the latest published policies and evidence summaries. **Not verified:** needs real Google.
- The folder is configurable and can be shared with external email addresses at the Viewer permission level. **Not verified:** needs real Google.
- A cycle that publishes refreshes the auditor folder. It is left alone by `--direction inbound`, `--keep-local`, `--dry-run` and `--skip-auditor`.
- [x] Sensitive or draft policies can be excluded with `auditor_exclude` reference globs, `auditor_exclude_statuses` policy or lifecycle statuses, or `auditor_exclude_tags`. The provider withdraws the auditor copies it made itself and suppresses uploads of the excluded policies. It does not touch other files in the folder.

### US-5: Selective sync scope

**As a** CISO,
**I want to** control which policies are mirrored to Drive and which remain local-only,
**so that** I can keep draft, internal-only, or sensitive policies out of Google Drive.

**Acceptance criteria:**
- `.grctool.yaml` supports include/exclude patterns for Drive sync (by policy ID, tag, or status).
- Default behavior is opt-in: no policies are synced unless explicitly configured.
- A `--dry-run` flag previews what would be synced without making changes.
- [x] Changes to the sync scope and auditor exclusions appear as `scope_changed` entries in the sync audit log.

### US-6: Scheduled and on-demand sync

**As a** DevOps engineer,
**I want** sync to run on a configurable schedule and on-demand,
**so that** Drive content stays current without manual intervention.

**Acceptance criteria:**
- [x] `grctool sync provider <name>` runs a full bidirectional sync cycle on demand. For the Google Drive provider, use `grctool sync provider gdrive`.
- `grctool sync provider gdrive --direction outbound` and `--direction inbound` support one-directional sync.
- Scheduler integration (FEAT-003) supports cron-style scheduling for Drive sync.
- [x] Sync operations are idempotent. Publishing twice with no changes sends no second provider write.
- Sync status and last-sync timestamps are recorded in the master index.
- [x] A complete inventory that contains other records reports a missing linked record by name in sync output and sync status, and the run fails so that a schedule raises the failure alert. An entirely empty listing asks the operator to check access and permissions. To republish a confirmed deletion, run `grctool sync provider gdrive --unlink <reference> --retry-create <reference>`. The engine rules R1-R8 in FEAT-001 apply to Drive.

## Acceptance Criteria (Feature-Level)

| # | Criterion | Verification |
|---|-----------|--------------|
| AC-1 | Policies published to Google Drive render as properly formatted Google Docs with headings, lists, and tables intact | Manual review of 5+ published policies. **Not verified:** needs real Google. |
| AC-2 | [x] Control matrices have per-framework columns and conditional formatting | Built-binary publish test and automated column round-trip check. **Not verified:** live rendering needs real Google. |
| AC-3 | Round-trip fidelity: a policy published to Docs and synced back produces semantically equivalent Markdown | Automated test comparing original and round-tripped content. **Not verified:** only fake converters have run. |
| AC-4 | [x] Conflicts are detected when both local and remote changes exist since last sync | Built-binary tests for conflicting edits and upgrades with or without local edits |
| AC-5 | Sync scope filtering correctly includes/excludes policies based on configuration | Unit tests for filter logic |
| AC-6 | [x] Sync allows up to 60 Sheets reads and 60 Sheets writes per user in a rolling minute and 12,000 Drive requests per UTC day, honoring Retry-After | Quota simulator and built-binary tests with a loopback API. Counters persist in the user cache per Google project. **Not verified** against real Google's limits. |
| AC-7 | [x] Repeated publishes with unchanged input send no provider writes | Built-binary test publishing twice against a loopback API |
| AC-8 | The `google-workspace` tool stays read-only and does not use this provider | Unit tests with a mock server. They do not compare its results from before and after this feature |

## Sync safety and limits

Drive policy Docs and shared Sheets use the engine’s guarded read before a write and the saved comparison copy. No run changes an existing local policy's name or content from a Doc until it is accepted; the change is listed on each run until then. A plain sync reports pending local edits to linked records. Use `--direction outbound` to send those edits. A Sheet write addresses only the affected cells. Drive and Sheets can still change in the interval between the last read and the write because these operations have no conditional write in the adapter. Without a reliable per-row edit time, a Sheet conflict under `newest_wins` needs a manual decision.

The auditor folder contains derived copies, outside the engine’s independent source-record links. Its refresh checks the current copy before resending an interrupted update. A later refresh uses the auditor copy’s stable title to locate it.

## Dependencies

| Dependency | Type | Status | Notes |
|------------|------|--------|-------|
| ADR-010: System of Record | Architecture | Accepted | Master index provides canonical data to sync |
| Google Workspace OAuth setup | Infrastructure | Existing | Service account auth pattern in `google_workspace.go`; needs expanded scopes for write access |
| FEAT-004: Universal Document Provider Framework | Feature | In Progress | Provides the DataProvider/SyncProvider interfaces and registry this feature builds on |
| ADR-006: Hexagonal architecture | Architecture | Accepted | Adapter interface pattern for sync integration |
| FEAT-003: Task Scheduler | Feature | In Progress | Operator commands bind the audit-period machine |

## Risks

| Risk | Probability | Impact | Mitigation |
|------|-------------|--------|------------|
| Google API rate limits throttle sync for large policy sets | Medium | Medium | Implement exponential backoff with jitter; batch operations where possible; respect per-minute and per-day quotas |
| Markdown to Google Docs format fidelity loss | High | Medium | Define a supported Markdown subset (headings, lists, tables, bold/italic, code blocks); document known limitations; automated round-trip fidelity tests |
| Large document handling (policies > 100KB) | Low | Medium | Not handled specially; each policy is one upload that Drive converts |
| Conflict resolution produces unexpected results | Medium | High | Default to `manual` conflict policy; surface conflicts with full diff context; require explicit user resolution before overwriting |
| OAuth scope expansion requires admin re-approval | Low | Low | Document required scopes upfront; provide scope migration guide for existing installations |
| Google Docs API structural content complexity | Medium | Medium | Upload Markdown and let Drive convert it |

## Out of Scope

- Real-time collaborative editing (Google Docs native collaboration is preserved; GRCTool syncs periodically, not in real-time).
- Google Forms write-back (Forms remain read-only for evidence extraction).
- Conversion of Google Slides or other Workspace document types.
- Multi-tenant support (single organization per GRCTool instance).

## References

- [ADR-010: System of Record Architecture](docs/helix/02-design/adr/adr-index.md#adr-010-system-of-record-architecture)
- [ADR-006: Hexagonal Architecture](docs/helix/02-design/adr/adr-index.md#adr-006-hexagonal-architecture-ports-and-adapters)
- [Data Design: System of Record Architecture](docs/helix/02-design/data-design/data-design.md#system-of-record-architecture)
- [Google Workspace Setup Guide](docs/01-User-Guide/google-workspace-setup.md)
- [SD-002: Google Drive Sync Adapter](docs/helix/02-design/solution-designs/SD-002-gdrive-sync-adapter.md)
