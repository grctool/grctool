---
title: "FEAT-011: Evidence Retrieval & Archive"
phase: "01-frame"
category: "features"
tags: ["evidence", "retrieval", "archive", "download", "provenance", "tugboat", "backfill"]
related: ["FEAT-007", "FEAT-009", "FEAT-010", "FEAT-004", "prd"]
status: "Implemented"
priority: "P1"
created: 2026-08-27
updated: 2026-08-27
backfill: true
---

# FEAT-011: Evidence Retrieval & Archive

## Status

| Field | Value |
|-------|-------|
| Status | Implemented (backfilled; gaps recorded below) |
| Priority | P1 |
| Provider scope | Tugboat-scoped as shipped — see *Provider Scope Decision* |
| Implementation | `cmd/evidence_download.go`, `internal/tugboat/submissions.go`, `internal/naming/evidence_paths.go`, `internal/registry/` |

**Implementation status (2026-08-27):** `grctool evidence download` is live,
reachable, and doing real work — it queries Tugboat's evidence-attachment API,
downloads file attachments through signed URLs, fetches URL submissions
(resolving Tugboat SPA URLs through the API), renders text-only submissions to
markdown with a provenance header, and files everything under the per-task,
per-window `archive/` subfolder that the evidence scanner already understands.
It was merged without a feature spec; this document is the backfill.

Gaps between shipped behavior and what the feature ought to be are recorded
honestly as unchecked acceptance criteria and collected under *Known Gaps*:
retrieval does not route through the provider-neutral
`interfaces.EvidenceSubmitter` port that `grctool sync` already uses. (The
default-query date truncation, missing file-attachment provenance, and
missing `--list-only --output json` gaps have since been closed — see G1,
G2, and G3.)

---

## Overview

GRCTool retrieves evidence that already exists on a compliance provider and
archives it into the local system of record. Where FEAT-009 and FEAT-010 push
newly *generated* evidence outward, FEAT-011 pulls *previously submitted*
evidence inward: attachments a human uploaded through the provider's web UI,
URLs someone pasted as evidence, automated integration submissions, and
narrative text submissions. Each artifact lands in
`{data_dir}/evidence/{task-dir}/{YYYY-Qn}/archive/`, bucketed by the window its
collection date falls in, where it becomes local input for evidence review,
evaluation, and generation.

This closes the loop that makes the master index self-contained: without
retrieval, the local record holds the *metadata* of an evidence task and only
the evidence GRCTool itself produced, while the artifacts that actually satisfied
the control in past audit periods stay locked in the provider.

## Problem Statement

Compliance teams accumulate years of evidence inside a compliance platform —
uploaded PDFs, screenshots, exported access reviews, links to living documents,
narrative attestations. That history is the raw material for the next audit
cycle: it shows what an auditor accepted before, what format the evidence took,
and which windows are already covered. Retrieving it by hand means clicking
through a web UI task by task, window by window, saving files into ad-hoc
folders with no record of who submitted them or when they were collected.

GRCTool cannot be the system of record while the bulk of the organization's
historical evidence lives only in a provider. Retrieval must be scriptable,
selectable by task, category, or window, idempotent on re-run, and must file
artifacts into the same on-disk layout that the rest of the evidence pipeline
reads. Retrieval that loses provenance — who submitted this, when it was
collected, which submission it came from — produces an archive an auditor cannot
trust.

---

## Provider Scope Decision

**Decision: this spec describes retrieval as explicitly Tugboat-scoped for now,
with provider-neutral retrieval recorded as an unimplemented criterion (US-117)
rather than as shipped behavior.**

The judgment is forced by the code, not by preference:

1. `runEvidenceDownload` constructs a concrete `tugboat.NewClient(&cfg.Tugboat, nil)`
   directly. There is no registry lookup, no capability check, and no provider
   selection flag. Pointing it at AccountableHQ or Google Drive is not a
   configuration change; it is a rewrite of the command.
2. Every query goes through `tugboat.Client.GetEvidenceAttachmentsByTask` /
   `GetEvidenceAttachmentsByTaskAndWindow`, which speak Tugboat's
   `org_evidence_attachment` endpoint and its `observation_period` query
   semantics.
3. The command requires a **numeric** task ID: it calls `strconv.Atoi(task.ID)`
   and skips any task whose ID does not parse, printing a warning. Entities
   native to GRCTool, or sourced from a provider with non-numeric IDs, are
   structurally unreachable. This is the sharpest evidence of coupling — the
   command's addressing model is Tugboat's, not the master index's.
4. URL handling contains Tugboat-specific behavior by design:
   `handleTugboatSPAURL` recognizes `tugboatlogic.com` policy/control/evidence
   URLs and resolves them through the Tugboat API into markdown rather than
   scraping the SPA shell.

Presenting this as provider-neutral would be an aspiration, and the alignment
review that commissioned this spec (AR-2026-08-27-repo, F3) was explicit that
these specs must describe what ships.

**However**, the provider-neutral abstraction this feature should eventually sit
on already exists and is already in use elsewhere:
`interfaces.EvidenceSubmitter` (`internal/interfaces/provider.go`) declares
`ListAttachments(ctx, taskID, opts) ([]Attachment, int, error)` and
`DownloadAttachment(ctx, attachmentID) (io.ReadCloser, string, error)` over a
provider-neutral `interfaces.Attachment`, implemented by
`internal/providers/tugboat/evidence_submitter.go`. `SyncService.syncSubmissions`
resolves that port from the registry and archives attachments through it
(`syncSubmissionsViaProvider` → `saveInterfaceAttachmentsForTask`), falling back
to the legacy direct-client path only when no provider implements it.

So the target state is not speculative: `evidence download` should resolve an
`EvidenceSubmitter` from the provider registry exactly as sync does, take a
`--provider` flag, and address tasks by their master-index reference ID. That is
US-117, and it is unchecked. Note that even sync's provider path currently hard-codes
`resolveEvidenceSubmitter("tugboat")`, so provider selection is a gap on both
surfaces.

Per the vision's "Provider-neutral core" principle, Tugboat is not privileged in
the domain model — but it *is* privileged in this command today, and the spec
says so.

---

## Requirements

### Functional Requirements

- FR-001: Retrieve evidence submissions for a single task via `grctool evidence download <task-ref>`, accepting an `ET-NNNN` reference (case-insensitive) or a numeric Tugboat task ID
- FR-002: Bulk selection across many tasks via `--category` (`risk`, `access-review`, `training`, `termination`), `--search <keyword>`, or `--all`
- FR-003: Window selection via `--window YYYY-Qn`, translated to a Tugboat observation period
- FR-004: Explicit date-range selection via `--start-date` / `--end-date` (`YYYY-MM-DD`), each defaulting to an open bound when only one is supplied
- FR-005: Inventory mode via `--list-only`, showing available submissions without writing files
- FR-006: Artifact-class filter via `--type file|url|text`
- FR-007: Retrieval of three artifact classes: file attachments (fetched through the provider's signed download URL), URL submissions (content fetched and saved), and text-only submissions (rendered to markdown)
- FR-008: Tugboat SPA URLs for policies, controls, and evidence tasks are resolved through the API and saved as markdown rather than stored as an unusable SPA page
- FR-009: Archive layout `{data_dir}/evidence/{task-dir}/{YYYY-Qn}/archive/`, with the window derived from each submission's collected date
- FR-010: Idempotent re-run — an artifact whose destination file already exists is skipped and counted, unless `--force` is given
- FR-011: Provenance header on rendered text submissions: submitter display name, submitted date, collected date, integration type/subtype, and submission ID
- FR-012: Fallback URL reference file when a URL fetch fails, recording the URL, notes, collected date, and the download error
- FR-013: Output control via `--output table|json|quiet` and a run summary reporting tasks processed, files downloaded, bytes, skips, URL and text artifacts, and errors
- FR-014: Per-task error isolation — a task that fails to query or download is reported and counted, and processing continues with the next task
- FR-015: Shell completion of task references for the positional argument
- FR-016: Argument validation — an unknown `--type` or `--category` fails before any network call, and invoking the command with no selector at all fails with guidance

### Non-Functional Requirements

- **Security**: File attachments are fetched from provider-issued signed URLs; destination paths are created through `safeCreateFile`, which validates the path against the destination directory to prevent traversal from provider-supplied filenames. Provider credentials never appear in archived artifacts.
- **Reliability**: A failure on one task, one attachment, or one URL never aborts the run; each is counted and reported in the summary.
- **Idempotence**: Re-running the same retrieval performs no redundant downloads of file and text artifacts and does not duplicate archive contents.
- **Performance**: Attachment listing is paginated automatically at 100 records per page with newest-first ordering; downloads stream to disk rather than buffering whole files in memory.
- **Storage**: Archived artifacts are stored in their original formats under a stable, git-visible path so an operator can diff and review what arrived.

---

## User Stories

### US-111: Retrieve Evidence for a Task [FEAT-011]

**As a** compliance manager preparing for an audit,
**I want to** pull every evidence submission a task already has on the provider
**so that** the local record contains the artifacts an auditor previously accepted, not just task metadata.

**Acceptance Criteria:**

- [x] `grctool evidence download ET-0050` retrieves all submissions for the task
- [x] The task may be addressed by `ET-NNNN` reference or by numeric Tugboat ID
- [x] File attachments, URL submissions, and text-only submissions are all handled
- [x] Artifacts are written under `{data_dir}/evidence/{task-dir}/{window}/archive/`
- [x] A task reference that does not resolve fails with actionable guidance (`grctool sync`, `grctool evidence list`)
- [ ] Tasks whose master-index ID is not a numeric provider ID can be retrieved — currently such tasks are skipped with a warning and counted as errors

### US-112: Inventory Submissions Before Downloading [FEAT-011]

**As a** compliance engineer,
**I want to** see what submissions exist for a task without downloading them
**so that** I can judge scope and cost before pulling megabytes of attachments.

**Acceptance Criteria:**

- [x] `--list-only` lists submissions and writes nothing to the archive
- [x] The listing shows submission ID, artifact class (file/url/text), collected date, and filename/URL/notes excerpt
- [x] The listing ends with a count broken down by artifact class
- [x] `--output quiet` suppresses per-task chatter
- [x] `--output json` emits machine-readable JSON — `--list-only --output json` writes one parseable JSON document per task (task ref, name, submissions array, and totals) to stdout, with human-readable headers and summary lines suppressed (see G3 in *Known Gaps*)

### US-113: Scope Retrieval to an Audit Window [FEAT-011]

**As a** compliance manager working a specific audit period,
**I want to** retrieve only the evidence collected in that period
**so that** I am not re-downloading years of history to close one window.

**Acceptance Criteria:**

- [x] `--window 2025-Q3` retrieves only submissions whose collected date falls in that quarter
- [x] `--start-date` / `--end-date` accept an explicit `YYYY-MM-DD` range
- [x] Supplying only one bound leaves the other open
- [x] Retrieved artifacts are filed into the window directory derived from each submission's own collected date, so a mixed result set lands in the correct windows
- [ ] An unparseable `--window` value is rejected — it currently falls back silently to an all-time range, so a typo quietly changes the meaning of the run

### US-114: Retrieve Evidence Across a Class of Tasks [FEAT-011]

**As a** compliance manager,
**I want to** retrieve evidence for a whole category of tasks in one command
**so that** preparing a recurring review (access reviews, risk assessments) is a single operation.

**Acceptance Criteria:**

- [x] `--category risk|access-review|training|termination` selects tasks by keyword match against task name and reference ID
- [x] `--search <keyword>` selects tasks by free-text match
- [x] `--all` selects every evidence task in the master index
- [x] An unknown category is rejected before any network call, listing the valid categories
- [x] A selector that matches no tasks fails with a message naming the selector that matched nothing
- [x] Invoking the command with no task, category, search, or `--all` fails with guidance rather than doing something surprising
- [ ] Categories are configurable — the four category keyword sets are hard-coded in `cmd/evidence_download.go` and cannot be extended per organization

### US-115: Preserve Provenance of Retrieved Evidence [FEAT-011]

**As an** auditor reviewing the local archive,
**I want** each archived artifact to carry where it came from, who submitted it, and when it was collected
**so that** the archive is admissible as a record rather than a folder of loose files.

**Acceptance Criteria:**

- [x] Text-only submissions are rendered to markdown with submitter, submitted date, collected date, integration source, and submission ID
- [x] A URL submission that cannot be fetched leaves a reference file recording the URL, notes, collected date, and the error
- [x] The window directory an artifact is filed under encodes its collection period
- [x] File attachments carry a provenance record — a downloaded file's `<filename>.provenance.json` sidecar records submission ID, submitter, collected date, and submitted-on date (see G2 in *Known Gaps*)
- [ ] Retrieval writes submission metadata into `archive/.submission/` the way `grctool sync` does via `SaveSubmissionToSubfolder` / `SaveSubmissionHistoryToSubfolder`, so the evidence scanner reports submission status for downloaded windows
- [ ] Archived artifacts are checksummed so later tampering or truncation is detectable

### US-116: Re-Run Retrieval Safely [FEAT-011]

**As a** compliance engineer running retrieval on a schedule,
**I want** re-running a download to be a no-op for artifacts already present
**so that** retrieval can be re-run freely without duplicating or clobbering the archive.

**Acceptance Criteria:**

- [x] File attachments whose destination already exists are skipped and counted as skipped
- [x] Text submissions whose rendered file already exists are skipped and counted
- [x] `--force` re-downloads and overwrites existing artifacts
- [x] The summary distinguishes downloaded from skipped artifacts
- [ ] URL submissions are also skipped when already retrieved — the URL path performs no existence check, so every run re-fetches URL content regardless of `--force`

### US-117: Retrieve Evidence Through the Provider Registry [FEAT-011]

**As a** platform engineer,
**I want** evidence retrieval to run through the provider-neutral `EvidenceSubmitter` port
**so that** retrieval works for any provider that can serve attachments, and no provider is privileged in the retrieval path.

**Acceptance Criteria:**

- [ ] `evidence download` resolves an `interfaces.EvidenceSubmitter` from the provider registry instead of constructing `tugboat.Client` directly
- [ ] A `--provider` flag selects which registered provider to retrieve from; with no flag, providers whose capabilities include evidence tasks are used
- [ ] A provider that does not implement `EvidenceSubmitter` is reported as unsupported rather than failing obscurely
- [ ] Tasks are addressed by master-index reference ID, with the provider-native ID resolved from `ExternalIDs[provider]`, removing the numeric-ID requirement
- [ ] Attachments are handled as provider-neutral `interfaces.Attachment` values, with Tugboat SPA-URL resolution living behind the Tugboat provider rather than in the command
- [ ] `SyncService.resolveEvidenceSubmitter` no longer hard-codes `"tugboat"`, so both retrieval surfaces select providers the same way

*This story documents the target state and is entirely unimplemented. See
**Provider Scope Decision** for why the shipped command is Tugboat-scoped.*

---

## Edge Cases and Error Handling

- **Task not found locally**: fails immediately with remediation steps (run `grctool sync`, verify the task exists upstream, list tasks)
- **Non-numeric task ID**: the task is skipped with a warning and counted as an error; the run continues
- **Attachment query fails for one task**: warning printed, error counted, next task processed
- **Signed download URL fetch returns non-200**: that attachment is counted as an error; other attachments continue
- **URL fetch fails**: a URL reference file capturing the URL, notes, collected date, and error is written instead, and counted as a URL artifact rather than an error
- **Attachment with an empty original filename**: falls back to `attachment_{id}` so the artifact is still archived
- **Submission with an unparseable collected date**: the window falls back to the current quarter, so the artifact is archived rather than dropped
- **Archive directory cannot be created**: that window is skipped with an error; other windows continue
- **Submission with neither file, URL, nor notes**: silently produces no artifact — it is counted in the query total but nothing is written
- **Invalid `--type` or `--category`**: rejected before any config load or network call

---

## Known Gaps

These are shipped-behavior gaps found while writing this spec, recorded rather
than papered over. Each maps to an unchecked criterion above.

| # | Gap | Evidence | Impact |
|---|-----|----------|--------|
| G1 | ~~Default query truncated at 2025-12-31~~ **Satisfied** | `internal/tugboat/observation_period.go` computes an all-history window relative to now (grctool-3732432f) | Current-period evidence is no longer silently omitted when no `--window` is passed. |
| G2 | ~~Downloaded file attachments carry no provenance~~ **Satisfied** | `downloadAttachments` writes a `<filename>.provenance.json` sidecar (via `buildAttachmentProvenance`) recording submitter, submission ID, collected date, and submitted-on date for every downloaded file attachment; missing sidecars are backfilled for previously downloaded files without re-downloading (grctool-4bf5e9ac) | File attachments now carry the same provenance as text submissions. |
| G3 | ~~`--output json` produces no JSON~~ **Satisfied** | `displaySubmissions` builds one `submissionRow` per attachment (via `buildSubmissionRows`, shared with the table renderer) and, for `--list-only --output json`, marshals a `submissionsListDocument` (task ref, task name, submissions, totals) to `cmd.OutOrStdout()`; per-task headers and the run summary are suppressed outside `table` format (grctool-8637c572) | `--list-only --output json` is now parseable by downstream tooling. |
| G4 | Retrieval bypasses the provider-neutral `EvidenceSubmitter` port | `runEvidenceDownload` constructs `tugboat.Client` directly, while `SyncService.syncSubmissions` resolves `interfaces.EvidenceSubmitter` from the registry | Two retrieval paths with different abstraction levels. The command cannot serve any provider but Tugboat, and cannot address tasks by master-index ID. |

Secondary observations: an unparseable `--window` silently degrades to an
all-time range; URL artifacts are re-fetched on every run because the URL path
has no existence check; the four `--category` keyword sets are hard-coded; and
`isTextOnlySubmission` in `cmd/evidence_download.go` is unreferenced outside
tests (the inline filter logic in `filterAttachmentsByType` is what actually runs,
and it treats any attachment object as a file regardless of type).

---

## Success Metrics

| Metric | Target | Status |
|--------|--------|--------|
| Retrieval completeness within an explicit window | 100% of provider submissions in the requested window archived | Met when `--window` or a date range is supplied |
| Retrieval completeness with no date flags | 100% of submissions archived | **Not met** — truncated at 2025-12-31 (G1) |
| Idempotence | Re-run downloads zero file or text artifacts already present | Met for files and text; not met for URLs |
| Error isolation | One failing task or attachment never aborts a run | Met |
| Provenance coverage | 100% of archived artifacts carry submitter, collected date, and submission ID | **Met** — text submissions via markdown header, file attachments via `.provenance.json` sidecar (G2) |
| Machine-readable output | `--output json` parseable by downstream tooling | **Met** — `--list-only --output json` (G3) |
| Provider neutrality | Retrieval works for any registered provider implementing `EvidenceSubmitter` | **Not met** (G4) |

---

## Dependencies

- **FEAT-005**: Configuration (data directory, Tugboat connection settings)
- **FEAT-006**: Authentication (session credentials for the provider API and signed download URLs)
- **FEAT-007**: Synced data (evidence tasks must exist in the master index before their evidence can be retrieved; the evidence-task registry supplies reference IDs)
- **FEAT-004**: Provider framework — supplies `interfaces.EvidenceSubmitter`, the port US-117 targets
- **FEAT-009 / FEAT-010**: Consume the archive — the evidence scanner reads `archive/` when assembling window state, and `evidence evaluate` accepts `archive` as a subfolder
- **Tugboat Logic API**: `org_evidence_attachment` listing, signed attachment download, and policy/control/evidence detail endpoints for SPA URL resolution

---

## Out of Scope

- Pushing evidence to a provider (see FEAT-010)
- Retrieval from AccountableHQ, Google Drive, or any non-Tugboat provider (US-117 records the intended path; nothing ships)
- Bulk archive of submissions across all tasks as part of `grctool sync` — that path exists in `SyncService.syncSubmissions` and belongs to FEAT-007
- Deduplicating an artifact that appears under several tasks or windows
- Redaction or classification of retrieved artifacts
- Deleting or pruning archived evidence
- Retention policy enforcement over the archive

---

## Traceability

### Related Artifacts
- **Parent PRD Section**: Bidirectional Integration Architecture — Inbound; Data Sovereignty
- **Governing ADRs**: ADR-010 (system of record — the master index owns the evidence record), ADR-004 (local JSON/file storage layout), ADR-006 (ports and adapters — the boundary US-117 is missing), ADR-002 (Cobra CLI surface)
- **Solution Design**: none — backfilled from shipped code, consistent with SD-004's provider model
- **Source alignment review**: `docs/helix/06-iterate/alignment-reviews/AR-2026-08-27-repo.md` (F3), bead hx-cf6e30c6
- **Implementation**: `cmd/evidence_download.go`, `internal/tugboat/submissions.go`, `internal/naming/evidence_paths.go`, `internal/registry/`, `internal/services/evidence_scanner.go` (consumer)

### Feature Dependencies
- **Depends On**: FEAT-005 (config), FEAT-006 (auth), FEAT-007 (synced tasks), FEAT-004 (provider port, for US-117)
- **Depended By**: FEAT-009 (archived artifacts are generation context), FEAT-010 (`evidence evaluate --subfolder archive`)

---
*Backfill spec: documents functionality that is already implemented in the codebase. Unchecked acceptance criteria are gaps between shipped behavior and the feature as specified, not planned scope creep.*
