---
title: "FEAT-001: AccountableHQ Bidirectional Policy Sync"
phase: "01-frame"
category: "features"
tags: ["accountablehq", "policy-sync", "bidirectional", "integration", "system-of-record"]
related: ["adr-010", "data-design", "contracts", "SD-001"]
status: "In Progress"
priority: "P1"
created: 2026-03-17
updated: 2026-12-12
---

# FEAT-001: AccountableHQ Bidirectional Policy Sync

## Status

| Field | Value |
|-------|-------|
| Status | In Progress |
| Priority | P1 |
| Owner | TBD |
| Target Phase | Phase 2 (Dual-Write) / Phase 3 (GRCTool-as-Source) |

---

## Problem Statement

Organizations using AccountableHQ for policy management need their policies synchronized with GRCTool's master index without manual import/export. Today, compliance teams maintain policies in AccountableHQ and separately manage compliance artifacts in GRCTool, leading to drift between systems, duplicated effort, and ambiguous source-of-truth ownership. As GRCTool transitions to system of record (ADR-010), AccountableHQ must become a bidirectional integration target -- policies flow in both directions with conflict detection, audit trails, and configurable automation.

**Implementation status (2026-12-12):** The AccountableHQ `SyncProvider` in
`internal/providers/accountablehq/` lists and pushes policies, controls, and
evidence tasks (`ListControls`, `PushControl`, `ListEvidenceTasks`, and
`PushEvidenceTask` in `provider.go`, with the same methods on the REST client
in `http_client.go` and coverage in `provider_test.go`). Conflict detection
and in-cycle audit logging are in that provider. Remaining scope is
live-tenant validation, blocked by bead hx-c9966d70 because live AccountableHQ
credentials are not in this environment. That is not a missing entity-method
gap. The endpoints are assumed from common REST patterns and have only been
tested against fake servers.

---

## User Stories

### US-001: Import Policies from AccountableHQ

**As a** compliance manager,
**I want to** import all policies from AccountableHQ into GRCTool's master index
**so that** I have a single source of truth for all compliance policies.

**Acceptance Criteria**:

- Import retrieves all policies from the AccountableHQ policy repository via API
- Each imported policy is assigned a GRCTool canonical ID (POL-NNNN) and mapped to its AccountableHQ external ID in the master index
- Import is idempotent: re-running import updates existing entries rather than creating duplicates
- [x] Policy metadata (title, version, owner, approval status, last modified) is preserved during import
- A sync prints how many records it pulled, pushed, skipped and left unchanged, and how many are in conflict. New and updated records are not counted apart; the audit trail has the action for each one
- Imported policies are stored in the local filesystem in human-readable format (JSON/Markdown) consistent with existing policy storage conventions

### US-002: Sync Changes Back to AccountableHQ

**As a** compliance manager,
**I want to** have changes made in GRCTool sync back to AccountableHQ
**so that** both systems stay current without manual re-entry.

**Acceptance Criteria**:

- Policies edited locally in GRCTool are pushed to AccountableHQ via the export adapter
- [x] Export sends only the values that changed. Where the server takes no partial update, the other values are sent back as the server last gave them
- [x] Export respects AccountableHQ's API rate limits and handles throttling gracefully
- [x] Export records the resulting AccountableHQ version/timestamp in the master index sync state
- [x] A dry-run mode shows what would be pushed without making changes
- Export failures for individual policies do not block the remaining policies in the batch

### US-003: Conflict Detection on Simultaneous Edits

**As a** security engineer,
**I want** conflict detection when policies are edited in both systems simultaneously
**so that** no changes are silently lost.

**Acceptance Criteria**:

- Sync compares the content of each policy with the last copy both sides had in common (see R1 to R7). Times do not decide whether something changed; `newest_wins` uses them to settle a conflict. `--since` does not narrow the comparison
- When both sides have changed since the last sync, the policy is flagged as a conflict
- [x] Conflict resolution policy is configurable per-policy or globally: `local_wins`, `remote_wins`, `manual`, `newest_wins` (consistent with ADR-010 conflict policies). Without a last common copy, R3 applies
- [x] `manual` conflicts are surfaced in CLI output with a diff showing both versions
- Conflict resolution decisions are recorded in the audit trail
- A change made on both sides is not overwritten without a configured conflict policy or an explicit choice. Fields that only AccountableHQ holds are refreshed, and an edit made there in the moment between read and write can be lost (see *The gap that stays open*)

### US-004: Audit Trail for Sync Operations

**As a** CISO,
**I want** an audit trail of all sync operations showing what changed, when, and in which direction
**so that** I can demonstrate compliance data integrity to auditors.

**Acceptance Criteria**:

- Every sync operation (import, export, bidirectional) produces a structured log entry
- [x] Log entries include: timestamp, direction (inbound/outbound/bidirectional), policies affected, fields changed, conflict resolution decisions, operator identity
- Audit trail is stored locally in a git-friendly format (YAML or JSON) under the data directory
- Each run writes its own file in the audit trail; files of earlier runs are not rewritten (no test compares them byte for byte)
- `grctool sync audit-log` (or equivalent) can query and display sync history with filtering by date range, direction, and policy ID
- [ ] Audit trail is sufficient for SOC2 evidence of change management controls (an auditor has to judge this; none has)

### US-005: Scheduled Automatic Sync

**As a** DevOps engineer,
**I want to** schedule automatic sync on a configurable cadence
**so that** policies stay synchronized without manual intervention.

**Acceptance Criteria**:

- Sync cadence is configurable in `.grctool.yaml` (e.g., every 6 hours, daily, weekly)
- Scheduled sync integrates with the GRCTool task scheduler (FEAT-003)
- Scheduled sync uses the configured conflict resolution policy (no interactive prompts); a conflict without a last common copy waits for the operator (R3)
- [x] Sync failures produce alerts via configured notification channels (log, webhook)
- [x] A lock mechanism prevents concurrent sync operations from overlapping
- [x] `grctool sync status` shows the last sync time, next scheduled sync, and any pending conflicts

---

## How Sync Decides and Writes

These are the sync engine's rules. They hold for every provider that carries
single fields, Google Drive included. Where the engine cannot tell, it asks.

**R1. A lost create is never linked automatically.** When a create was sent and
no record ID was stored from an answer, sync reports the local record, the time
of the attempt and any candidates, including one already imported as a second
local record. Nothing is created again until the operator says so.

- `--link REF=ID` links a local record to a remote one. It is refused when
  another local record has that ID, unless that one is the copy an import made
  of the record: the copy is then unlinked and kept, and is not published or
  offered for publishing.
- `--unlink REF` removes a link. The record is not published again by itself.
- `--retry-create REF` allows one new create. It is used up only when a create
  is really sent, and is refused with `--direction inbound`.
- `--unlink REF --retry-create REF` publishes a deleted record again.

Repeating one of these after it succeeded says it is already done; an unlink and
create of a record the provider still has does nothing. Two names for one local
record are refused. If saving a later change fails, the error names the changes
already saved.

Only a create that was sent and got no clear answer is lost. A provider says
when nothing was sent, and the create is simply tried again next time, or when
the record was made and a later step failed, and the record is linked and the
failure reported. An answer that refuses the create is clear, and HTTP 429 (too
many requests) counts as a refusal: the create is sent again after the wait, and
by the next sync if it is still refused. A create that sends nothing leaves an earlier lost one, and
the permission to retry it, as they were.

**R2. The last common copy changes only to what both sides were seen to hold in
one step, or to what a write was proven to store.** When local and remote agree
by content, the common copy is set to it, which repairs a failed save.

The common copy holds the local text of each field and, where the provider keeps
another form, the remote text too. Local edits are judged against the first and
remote changes against the second. The two are not compared with each other
unless they were proven equal.

An owner that only the remote record has is written into the local file when
that file has never held it (never synced, or synced by a release that did not
keep owners). Otherwise the empty local owner is a difference like any other. A
value is never counted as common to both sides while the local file lacks it.

**R3. Without a common copy, one detail read decides.** The listing is not used.
If the read does not prove that the remote is unchanged, and local and remote
differ, it is a conflict. An upgraded workspace takes a remote change only when
stored data proves the local record unedited; an edit time proves nothing.

Such a conflict is asked about and nothing is written on either side. A conflict
policy from the configuration, a per-document setting and a schedule do not
settle it. Only `--conflict-policy local_wins` or `--conflict-policy remote_wins`
on the command line does, because that is how the operator answers; it decides
every conflict of that run. `newest_wins` never settles it, wherever it is set.
Making both copies agree settles it too. A field that the last common copy lacks
is treated the same way.

**R4. A write counts as stored only when the answer or a later read contains
the field with the sent value.** A field missing from the answer is not
confirmed: the run fails, the common copy is unchanged and the provider's
refusal is reported. A create leaves empty values out, so none goes
unconfirmed. A redirect answer to a write is never followed: the outcome is
unclear, so a POST is a lost create and another write is not stored. A detail
answer, or the body of a write answer, that does not carry the requested ID is
an error and nothing is taken from it. A provider that converts text, as a document editor may,
says which fields it converts. For those, the text it returns after an accepted
write becomes the remote copy. Others, AccountableHQ included, stay strict.

**A field an answer leaves out says nothing.** It is not empty and not changed: the
local value is kept, nothing is sent because of it, and it does not count as
seen on both sides. A field that is sent empty is cleared, also when the answer
before left it out.

**R5. What is checked is what is sent.** A server without PATCH is sent its own
copy of the record with only the changed fields replaced. Every attempt follows
a read of the whole record, unknown fields included, and any difference from
what the payload was built from stops the write as a conflict.

**R6. Doubtful identity is reported and left alone.** Two local files with one
native ID, or a remote ID linked twice, are not imported, exported or created.
A new import takes a native ID that no local record has or is linked to. A create answered with a
known ID is an error that links nothing.

**R7. What grctool only reads, such as approval status, is taken over on every
read where it differs**, also in a conflict, after a push, after a refused
write and in an outbound run. An explicit null clears the approval date.

**R8. A damaged state file stops the sync.** Removing it also removes the record
of lost creates, which could then be sent twice. Restore it from a backup, or:
move the file aside, find in the provider the records made from unlinked local
records, link each with `--direction inbound --link REF=ID`, and only then run a
normal sync.

**Missing records fail the run.** A linked record that the provider no longer
lists, an entirely empty listing included, is an error on every run until it is
restored or unlinked, so a scheduled run raises the failure alert.

**Detection.** Every page of every listing is read, and a record counts as
changed when its content differs from the last common copy. `--since` has no
effect. A total the pages do not add up to fails the run. A server that ignores
paging and gives no total leaves the listing possibly incomplete: sync says so
and reports nothing as deleted from it. No record of that type is created
either, since the provider may already hold it; sync names the ones waiting.
The way out is one record at a time: after looking in the provider for a record
with its title, `--retry-create REF` sends one create for it, and `--link REF=ID`
links one that is there. An answer with an ID already linked is still refused.

**The gap that stays open.** The AccountableHQ API has no conditional writes
that grctool can rely on. An edit made there between the read and the write
that follows it cannot be detected and is overwritten in the fields sent. The
gap is short, not zero.

**New records** are imported in batches, and other commands can use the
workspace between two batches. References are saved before the records that
carry them. A run that is ended in the middle may leave records without a last
synced copy; the next run treats them by R3, so equal ones are taken over, an
edit made on one side is kept, and edits on both sides are a conflict.

**Local files.** A run loads each collection once and reads a record again from
its file before applying a remote change to it or sending it, so an edit made
during the run is not written over.

**Fields and links.** A pull changes only the fields the provider holds; every
other field of the local record, its links included, stays. AccountableHQ holds
no links between records.

**Unreadable records.** While a local file of a record type cannot be read, no
remote record of that type is imported, none is reported as deleted on account
of that file, and `--link` is refused. The other records are synced. The run
names the file and fails, so the next one completes it.

**Numbers as IDs.** An imported record keeps its AccountableHQ number as its
local ID unless another record uses that number or a link names it. It then gets
`accountablehq-<number>`, as it does while a file that may hold such a link
cannot be read.

**Deletion** is not propagated. A record deleted locally is imported again only
when it changes remotely.

**Schedules.** A schedule with any task mapping, or with `scope: evidence`,
collects evidence, as does one that names Tugboat. Another schedule that names a
provider syncs it.

---

## Dependencies

| Dependency | Type | Status | Notes |
|------------|------|--------|-------|
| ADR-010: System of Record Architecture | Architecture | Accepted | Defines the master index, adapter interfaces, and conflict resolution model |
| Master Index Implementation | Technical | In Progress | Domain entities have `ExternalIDs` and `SyncMetadata`. Storage supports `GetByExternalID`. CLI surface (`grctool index list`) and ContentHash computation remain unimplemented. |
| ADR-006: Hexagonal Architecture | Architecture | Accepted | AccountableHQ adapter implements the standard port/adapter pattern |
| FEAT-004: Universal Document Provider Framework | Feature | In Progress | Provides the DataProvider/SyncProvider interfaces and registry this feature builds on |
| FEAT-003: Task Scheduler | Feature | In Progress | Operator commands bind the audit-period machine |
| AccountableHQ API Access | External | TBD | API documentation, authentication credentials, and rate limit details needed |

---

## Risks

| Risk | Probability | Impact | Mitigation |
|------|-------------|--------|------------|
| AccountableHQ API changes or deprecation | Medium | High | Adapter abstraction isolates changes; fake-server tests describe the assumed API |
| Data model mismatches between AccountableHQ and GRCTool | Medium | Medium | Map AccountableHQ fields to GRCTool's policy model; a pull leaves fields AccountableHQ does not hold as they are |
| Conflict resolution complexity overwhelms users | Medium | Medium | Default to `manual`; surface conflicts clearly in CLI; provide `--dry-run` for all sync operations |
| AccountableHQ rate limits block bulk import | Low | Medium | Retry with backoff and honor `Retry-After` |
| Policy content drift during migration period | Medium | Medium | Phased rollout: import-only first, then enable bidirectional; shadow mode validates sync before going live |
| Authentication token expiry during long sync | Low | Low | Authentication is a static API key; an authentication failure fails the run |

---

## Out of Scope

- Interactive adjudication of conflicts the configured strategy cannot settle
- AccountableHQ user/role synchronization
- Real-time push notifications from AccountableHQ (webhook-based sync)
- Multi-tenant AccountableHQ configurations

---

## Success Metrics

| Metric | Target | Measurement |
|--------|--------|-------------|
| Policy import completeness | 100% of AccountableHQ policies present in master index after import | Compare AccountableHQ policy count with master index count |
| Round-trip fidelity | Zero data loss on import-then-export cycle | Content hash comparison after round-trip |
| Conflict detection accuracy | All concurrent edits detected; zero silent overwrites | Integration test suite with concurrent edit scenarios |
| Sync duration | < 60 seconds for 100 policies | End-to-end timing of bidirectional sync |
| Audit trail completeness | Every sync operation has a corresponding audit entry | Audit log entry count matches sync operation count |

---

## References

- [ADR-010: System of Record Architecture](docs/helix/02-design/adr/adr-index.md#adr-010-system-of-record-architecture)
- [Data Design: System of Record Architecture](docs/helix/02-design/data-design/data-design.md#system-of-record-architecture)
- [SD-001: AccountableHQ Adapter Solution Design](docs/helix/02-design/solution-designs/SD-001-accountablehq-adapter.md)
- [AccountableHQ API Discovery Reference](docs/helix/02-design/research/accountablehq-api-discovery.md)
- [AccountableHQ Scraping Evaluation Reference](docs/helix/02-design/research/accountablehq-scraping-evaluation.md)
- [Interface Contracts](docs/helix/02-design/contracts/contracts.md)
