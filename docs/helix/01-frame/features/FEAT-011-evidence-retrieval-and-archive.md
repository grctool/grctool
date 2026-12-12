---
title: "FEAT-011: Evidence Retrieval & Archive"
phase: "01-frame"
category: "features"
tags: ["evidence", "retrieval", "archive", "download", "provenance", "tugboat", "backfill"]
related: ["FEAT-007", "FEAT-009", "FEAT-010", "FEAT-004", "prd"]
status: "Implemented"
priority: "P1"
created: 2026-08-27
updated: 2026-12-12
backfill: true
---

# FEAT-011: Evidence Retrieval & Archive

## Status

| Field | Value |
|-------|-------|
| Status | Implemented (backfilled). **Preview**: tested only against fake servers, never against the real Tugboat Logic |
| Priority | P1 |
| Provider scope | Registry-based retrieval with a Tugboat adapter |
| Implementation | `cmd/evidence_download.go`, `internal/tugboat/submissions.go`, `internal/naming/evidence_paths.go`, `internal/registry/` |

**Implementation status (2026-08-27):** `grctool evidence download` can be
called in the built program. It queries Tugboat's evidence-attachment API,
downloads file attachments through signed URLs, fetches URL submissions
(resolving Tugboat SPA URLs through the API), renders text-only submissions to
markdown with a provenance header, and files everything under the per-task,
per-window `archive/` subfolder that the evidence scanner already understands.
It was merged without a feature spec; this document is the backfill.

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

The command resolves a registered `interfaces.EvidenceSubmitter`. It selects the only
capable provider automatically and accepts `--provider` when multiple providers
can serve evidence. Local task references resolve to provider IDs through the
master index. The Tugboat adapter handles its signed download URLs and resolves
its application links through the API. Loopback tests exercise the Tugboat
integration. Live tenant validation remains outstanding.

---

## Requirements

### Functional Requirements

- FR-001: Retrieve evidence submissions for a single task via `grctool evidence download <task-ref>`, accepting an `ET-NNNN` reference (case-insensitive) or a provider-native task ID
- FR-002: Bulk selection across many tasks via `--category` (configured categories with built-in defaults), `--search <keyword>`, or `--all`
- FR-003: Window selection via `--window` with a year, half-year, quarter, or month
- FR-004: Explicit date-range selection via `--start-date` / `--end-date` (`YYYY-MM-DD`). When only one is supplied the other side is not limited: the provider is asked from 2013-01-01, or up to tomorrow (UTC)
- FR-005: Inventory mode via `--list-only`, showing available submissions without writing files
- FR-006: Artifact-class filter via `--type file|url|text`
- FR-007: Retrieval of three artifact classes: file attachments (fetched through the provider's signed download URL), URL submissions (content fetched and saved), and text-only submissions (rendered to markdown)
- FR-008: Tugboat SPA URLs for policies, controls, and evidence tasks are resolved through the API and saved as markdown rather than stored as an unusable SPA page
- FR-009: Archive layout `{data_dir}/evidence/{task-dir}/{YYYY-Qn}/archive/`, with the window derived from each submission's collected date
- FR-010: Idempotent re-run — a recorded artifact with a matching checksum is skipped unless `--force` is given
- FR-011: Provenance header on rendered text submissions: submitter display name, submitted date, collected date, integration type/subtype, and submission ID
- FR-012: Fallback URL reference file when a URL fetch fails, recording the URL, notes, collected date, and the download error
- FR-013: Output control via `--output table|json|quiet` (`json` prints a document only with `--list-only`) and a run summary reporting tasks processed, files downloaded, bytes, skips, URL and text artifacts, and errors
- FR-014: Per-task error isolation — a task that fails to query or download is reported and counted, and processing continues with the next task
- FR-015: Shell completion of task references for the positional argument
- FR-016: Argument validation — an unknown `--type` or `--category` fails before any network call, and invoking the command with no selector at all fails with guidance

### Non-Functional Requirements

- **Security**: File attachments are fetched from provider-issued signed URLs; provider names are reduced to safe basenames, metadata names are reserved, and downloads are staged in the archive before publication. Provider credentials never appear in archived artifacts.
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
- [x] Tasks whose master-index ID is not a numeric provider ID can be retrieved — provider-native IDs resolve from `ExternalIDs`; unlinked local tasks report nothing to download (`TestEvidenceDownload_NativeTaskWithoutProviderIDIsNothingToDownload`)

### US-112: Inventory Submissions Before Downloading [FEAT-011]

**As a** compliance engineer,
**I want to** see what submissions exist for a task without downloading them
**so that** I can judge scope and cost before pulling megabytes of attachments.

**Acceptance Criteria:**

- [x] A task is looked up in Tugboat only by its Tugboat ID. A numeric task ID stands in for it only on a record of an early version that has no external ID of any provider and no sync metadata (FEAT-007 FR-014). Once a record has an external ID, also one added later, it needs the Tugboat one. A number from another provider is not used, also by `sync` (`TestReviewB6_DownloadUsesOnlyTheTugboatID`)
- [x] Date bounds are calendar days. A collected date with a time counts as its day (`TestReviewB13_LastDayOfTheWindowIsIncluded`). The provider is asked for one day more than the range, because it may compare times with the start of the last day; whole days are then chosen locally (`TestRecheckS2_LastDayDoesNotDependOnTheService`)
- [x] `--list-only` lists submissions and writes nothing to the archive
- [x] The listing shows submission ID, artifact class (file/url/text), collected date, and filename/URL/notes excerpt
- [x] The listing ends with a count broken down by artifact class
- [x] `--output quiet` suppresses per-task chatter
- [x] `--list-only --output json` emits machine-readable JSON. Without `--list-only`, `json` prints no document. It writes one parseable JSON document per task (task ref, name, submissions array, and totals) to stdout, with human-readable headers and summary lines suppressed, also for a task with no provider ID, whose list is empty (see G3 in *Known Gaps*)

### US-113: Scope Retrieval to an Audit Window [FEAT-011]

**As a** compliance manager working a specific audit period,
**I want to** retrieve only the evidence collected in that period
**so that** I am not re-downloading years of history to close one window.

**Acceptance Criteria:**

- [x] `--window 2025-Q3` retrieves only submissions whose collected date falls in that quarter
- [x] `--start-date` / `--end-date` accept an explicit `YYYY-MM-DD` range
- [x] Supplying only one bound leaves the other open, within the dates of FR-004
- [x] Retrieved artifacts are filed into the window directory derived from each submission's own collected date, so a mixed result set lands in the correct windows
- [x] An unparseable `--window` value is rejected — with valid forms (`TestEvidenceDownload_InvalidWindowShowsAcceptedForms`, `TestWindowToDateRangeRejectsInvalidAndSupportsSharedForms`)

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
- [x] Categories are configurable (`TestConfiguredEvidenceCategories`)

### US-115: Preserve Provenance of Retrieved Evidence [FEAT-011]

**As an** auditor reviewing the local archive,
**I want** each archived artifact to carry where it came from, who submitted it, and when it was collected
**so that** the archive is admissible as a record rather than a folder of loose files.

**Acceptance Criteria:**

- [x] Text-only submissions are rendered to markdown with submitter, submitted date, collected date, integration source, and submission ID
- [x] A URL submission that cannot be fetched leaves a reference file recording the URL, notes, collected date, and the error
- [x] The window directory an artifact is filed under encodes its collection period
- [x] File attachments carry a provenance record — a downloaded file's `<filename>.provenance.json` sidecar records submission ID, submitter, collected date, and submitted-on date (see G2 in *Known Gaps*)
- [x] Retrieval writes submission metadata into `archive/.submission/` using the same storage methods as sync (`TestDownloadAttachmentsWithSubmitter_SavesChecksumsAndRetrievalMetadata`)
- [x] Archived artifacts are checksummed so later tampering or truncation is detectable

### US-116: Re-Run Retrieval Safely [FEAT-011]

**As a** compliance engineer running retrieval on a schedule,
**I want** re-running a download to be a no-op for artifacts already present
**so that** retrieval can be re-run freely without duplicating or clobbering the archive.

**Acceptance Criteria:**

- [x] File attachments with matching recorded checksums are counted as skipped
- [x] Text submissions with matching recorded checksums are counted as skipped
- [x] `--force` re-downloads and overwrites existing artifacts
- [x] The summary distinguishes downloaded from skipped artifacts
- [x] URL submissions are also skipped when already retrieved — skip only when URL and local checksum still match; `--force` retrieves again (`TestDownloadAttachmentsWithSubmitter_URLSkipsOnlyMatchingVerifiedArtifact`)

### US-117: Retrieve Evidence Through the Provider Registry [FEAT-011]

**As a** platform engineer,
**I want** evidence retrieval to run through the provider-neutral `EvidenceSubmitter` port
**so that** retrieval works for any provider that can serve attachments, and no provider is privileged in the retrieval path.

**Acceptance Criteria:**

- [x] `evidence download` resolves an `interfaces.EvidenceSubmitter` from the provider registry instead of constructing `tugboat.Client` directly
- [x] A `--provider` flag selects which registered provider to retrieve from. Without it the one provider that can serve evidence is used; when there are several, the command stops and asks for `--provider`
- [x] A provider that does not implement `EvidenceSubmitter` is reported as unsupported rather than failing obscurely
- [x] Tasks are addressed by master-index reference ID, with the provider-native ID resolved from `ExternalIDs[provider]`, removing the numeric-ID requirement
- [x] Attachments are handled as provider-neutral `interfaces.Attachment` values, with Tugboat SPA-URL resolution living behind the Tugboat provider rather than in the command
- [ ] `grctool sync` selects the provider the same way (it is a Tugboat command: it builds the Tugboat provider itself and then saves files with the same code)

Providers without the evidence submission capability receive an actionable error.


---

## Edge Cases and Error Handling

- **Task not found locally**: fails immediately with remediation steps (run `grctool sync`, verify the task exists upstream, list tasks)
- **Local task without provider ID**: reports that there is nothing to download; the run continues
- **Attachment query fails for one task**: warning printed, error counted, next task processed
- **Signed download URL fetch returns non-200**: that attachment is counted as an error; other attachments continue
- **URL fetch fails**: a replaceable reference records the missing document, URL, notes, collected date, and error. The command reports failure and retries on the next run
- **Duplicate filenames**: the first artifact keeps its basename. Later artifacts receive the attachment ID before the extension, and reruns reuse recorded names.
- **Interrupted transfer**: the final name is published only after the temporary file is complete. Transfers with a declared length are checked before publication.
- **Unrecorded local file**: retrieval compares the provider content with the local file before recording a checksum.
- **Different local file**: retrieval preserves it, reports its filename, and exits with an error. Use `--force` to replace it.
- **Reserved or empty filename**: attachments fall back to `attachment_{id}`.
- **Submission with an unparseable collected date**: it is not saved, because its period is unknown. It is counted as an error and named, and the command exits non-zero. To file it, name its task and the window with `--window`
- **Archive directory cannot be created**: that window is skipped with an error; other windows continue
- **Submission with neither file, URL, nor notes**: silently produces no artifact — it is counted in the query total but nothing is written
- **Invalid `--type` or `--category`**: rejected before querying the provider

---

## Known Gaps

These gaps were found while writing this spec. All are closed for
`evidence download`.

| # | Gap | Evidence | Impact |
|---|-----|----------|--------|
| G1 | ~~Default query truncated at 2025-12-31~~ **Satisfied** | `GetEvidenceAttachmentsByTaskAndWindow` sends the requested range. Its defaults are 2013-01-01 and tomorrow in UTC | Current-period evidence is no longer silently omitted when no `--window` is passed. |
| G2 | ~~Downloaded file attachments carry no provenance~~ **Satisfied** | `downloadAttachmentsWithSubmitter` writes a `<filename>.provenance.json` sidecar (via `buildAttachmentProvenance`) recording submitter, submission ID, collected date, and submitted-on date for every downloaded file attachment; missing sidecars are backfilled after comparing previously unrecorded files with the provider (grctool-4bf5e9ac) | File attachments now carry the same provenance as text submissions. |
| G3 | ~~`--output json` produces no JSON~~ **Satisfied** | `displaySubmissions` builds one `submissionRow` per attachment (via `buildSubmissionRows`, shared with the table renderer) and, for `--list-only --output json`, marshals a `submissionsListDocument` (task ref, task name, submissions, totals) to `cmd.OutOrStdout()`; per-task headers and the run summary are suppressed outside `table` format (grctool-8637c572) | `--list-only --output json` is now parseable by downstream tooling. |
| G4 | ~~Retrieval bypasses the provider-neutral `EvidenceSubmitter` port~~ **Satisfied** for `evidence download` | The command resolves the provider from the registry; tests cover provider selection and task external IDs. `sync` uses the Tugboat provider directly | Any configured provider implementing the port can serve retrieval. |

Retrieval now rejects malformed windows, supports configurable category keywords, and tracks URL retrieval checksums in submission metadata. A failed URL fetch is retried on a later run.

---

## Success Metrics

| Metric | Target | Status |
|--------|--------|--------|
| Retrieval completeness | Every submission that is supported, dated, in range and not withdrawn is archived, or named as not saved | Tested against fake servers |
| Idempotence | Re-run downloads zero file or text artifacts already present | Covered for files, text and URLs with matching checksums |
| Error isolation | One failing task or attachment never aborts a run | Met |
| Provenance coverage | Archived files and texts carry submitter, collected date, and submission ID | **Met** — text submissions via markdown header, file attachments via `.provenance.json` sidecar (G2) |
| Machine-readable output | `--output json` parseable by downstream tooling | **Met** — `--list-only --output json` writes one JSON document after another, one per task (G3) |
| Provider neutrality | Retrieval works for any registered provider implementing `EvidenceSubmitter` | Implemented; live provider validation remains outstanding |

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
- Live tenant validation for non-Tugboat providers
- Bulk archive of submissions across all tasks as part of `grctool sync`, which belongs to FEAT-007 (FR-012). It saves through this feature's retrieval code, so the rules here apply: a submission marked deleted at the provider is not retrieved, and one with an unreadable collected date is counted as not saved, not filed under the current quarter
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
- **Source**: this feature spec, bead hx-cf6e30c6. Later status reconciliation is `docs/helix/06-iterate/alignment-reviews/AR-2026-12-04-repo.md`
- **Implementation**: `cmd/evidence_download.go`, `internal/tugboat/submissions.go`, `internal/naming/evidence_paths.go`, `internal/registry/`, `internal/services/evidence_scanner.go` (consumer)

### Feature Dependencies
- **Depends On**: FEAT-005 (config), FEAT-006 (auth), FEAT-007 (synced tasks), FEAT-004 (provider port, for US-117)
- **Depended By**: FEAT-009 (archived artifacts are generation context), FEAT-010 (`evidence evaluate --subfolder archive`)

---
*Backfill spec: documents functionality that is already implemented in the codebase. Unchecked acceptance criteria are gaps between shipped behavior and the feature as specified, not planned scope creep.*
