---
title: "FEAT-010: Evidence Submission & Lifecycle Management"
phase: "01-frame"
category: "features"
tags: ["evidence", "submission", "review", "evaluation", "validation", "tugboat", "backfill"]
related: ["FEAT-009", "FEAT-007", "FEAT-006", "prd"]
status: "Implemented"
priority: "P0"
created: 2026-04-01
updated: 2026-12-12
backfill: true
---

# FEAT-010: Evidence Submission & Lifecycle Management

## Status

| Field | Value |
|-------|-------|
| Status | Implemented. Upload is a **preview**: it has only been tested against fake servers, never against the real Tugboat Logic |
| Priority | P0 |
| Implementation | `internal/services/submission/`, `internal/services/validation/`, `internal/storage/submission_storage.go`, `internal/tugboat/evidence_submission.go`, `cmd/evidence.go`, `cmd/evidence_setup.go` |

---

## Overview

GRCTool scores evidence, shows it for review, and uploads it to Tugboat Logic via the Custom Evidence Integration API (preview, tested only against fake servers). The steps are separate commands. None waits for another: evidence can be submitted without a score or an approval, and approval is work people do outside the program. Pre-submission checks stop files the collector would not take. Submission history is kept per window.

An upload needs all of these:

| Setting | What it is |
|---------|------------|
| `tugboat.base_url` | address of Tugboat Logic |
| `tugboat.org_id` | the organization's ID |
| `tugboat.username`, `tugboat.password` | HTTP Basic credentials of the custom integration; the password may be a `${NAME}` placeholder |
| `tugboat.collector_urls` | one collector URL per task, saved by `evidence setup` |
| `TUGBOAT_API_KEY` | the integration's API key, from the environment only |

A browser sign-in (FEAT-006) does not replace them. `evidence submit --help` lists them, and leaving one out sends nothing (`TestEvidenceSubmit_HelpNamesEverySettingAnUploadNeeds`).

`grctool evidence evaluate` remains the scorer. The batch pass that finds tasks with no evidence in the current window, captures it, and then calls this scorer is `grctool evidence update` (FEAT-013). That pass does not submit.

## Problem Statement

Generated evidence is only valuable if it can be validated, reviewed, and submitted to the compliance platform. Without structured lifecycle management, compliance teams generate evidence but then manually upload it to Tugboat Logic, losing traceability between the generated artifact and the submitted version. Quality varies without scoring or checks before submission. The steps are: write → evaluate → review → submit, with clear status at each stage and a record of every submission. The order is advice; `evidence submit` does not ask for a score or an approval.

---

## Requirements

### Functional Requirements

- FR-001: Evaluate evidence quality via `grctool evidence evaluate <task-id> --window <window>`
- FR-002: Review evidence with human-readable assessment via `grctool evidence review <task-id>`. It suggests `evidence submit` only when Tugboat is set up (`tugboat.base_url` and `org_id`); otherwise it suggests `evidence package`
- FR-003: Submit evidence to Tugboat Logic via `grctool evidence submit <task-id> --window <window>`
- FR-004: Configure collector URLs per evidence task via `grctool evidence setup <task-id> --collector-url <url>`
- FR-005: Collector URL storage in `.grctool.yaml` under `tugboat.collector_urls`
- FR-006: Support Tugboat task ID or GRCTool reference ID (`ET-NNNN` or numeric ID) for setup
- FR-007: Dry-run mode for setup (`--dry-run`) previewing changes without modifying config
- FR-008: Pre-submission validation checking evidence completeness and format
- FR-009: Submission via Custom Evidence Integration API with HTTP Basic Auth and an `X-API-KEY` header
- FR-010: Submission history tracking (timestamp, status, response) per task per window
- FR-011: Evidence scoring: completeness 30%, requirements match 30%, quality 20%, control alignment 20%

### Non-Functional Requirements

- **Performance**: Evaluation and review complete within 30 seconds; submission within 10 seconds (targets, not measured)
- **Security**: The username and password are in the configuration file, which is readable by its owner only; the API key is never read from a file. `evidence setup` accepts only HTTPS collector URLs of Tugboat Logic. A URL written into the configuration by hand may be HTTP, as the tests use for a local server
- **Reliability**: Submission failures produce clear error messages with retry guidance; failed submissions do not mark evidence as submitted
- **Auditability**: Complete submission history with timestamps, statuses, and response data preserved per window in `.submission/history.yaml`

---

## User Stories

### US-101: Evaluate Evidence Quality [FEAT-010]

**As a** compliance manager,
**I want to** evaluate generated evidence quality before review
**so that** I can identify evidence that needs improvement before human review.

**Acceptance Criteria:**

- [x] `grctool evidence evaluate ET-0001 --window 2026-Q4` scores evidence on multiple dimensions
- [x] Scoring dimensions are completeness (30%), requirements match (30%), quality (20%) and control alignment (20%)
- [x] Scores are numeric with clear pass/fail thresholds
- [x] Specific recommendations for improvement when scores are below threshold (`TestEvaluate_LowScoreSaysWhatToImprove`)
- [x] Evaluation does not modify the evidence files. It stores its result beside them

### US-102: Review Evidence [FEAT-010]

**As a** compliance manager,
**I want to** review evidence with a human-readable assessment
**so that** I can make an informed approve/reject decision.

**Acceptance Criteria:**

- [x] `grctool evidence review ET-0001` displays evidence with review context
- [x] Review shows: evidence content, quality scores, related controls addressed, sources cited
- [x] Assessment shows the score of each dimension, the issues found and the reasons it is not ready (`TestEvaluate_LowScoreSaysWhatToImprove`)
- [x] Only a stored evaluation makes evidence ready. Without one the review says `NOT EVALUATED` and gives the command (`TestReviewB18_UnevaluatedEvidenceIsNotReady`)
- [ ] Output format is human-readable markdown suitable for sharing with auditors (the review is a plain text report, not Markdown)

### US-103: Configure Collector URL [FEAT-010]

**As a** compliance engineer setting up evidence submission,
**I want to** configure the Tugboat collector URL for each evidence task
**so that** evidence is submitted to the correct Tugboat endpoint.

**Acceptance Criteria:**

- [x] `grctool evidence setup ET-0001 --collector-url "https://..."` configures the URL
- [x] Supports both GRCTool reference IDs (ET-0001) and, for a synced task, Tugboat numeric IDs (327992) (`TestEvidenceSetup_NumericTaskDryRun`)
- [x] `--dry-run` previews changes without modifying configuration (same test)
- [x] Interactive mode prompts for URL when `--collector-url` is omitted (`TestEvidenceSetup_InteractiveURLAndOverwriteConfirmation`)
- [x] Collector URL is persisted in `.grctool.yaml` under `tugboat.collector_urls`
- [x] Validation checks URL format before saving

### US-104: Submit Evidence to Tugboat [FEAT-010]

**As a** compliance manager,
**I want to** submit evidence to Tugboat Logic via the API
**so that** evidence appears in Tugboat for auditor review without manual upload.

Preview: every criterion here was tested only against fake servers.

**Acceptance Criteria:**

- [x] `grctool evidence submit ET-0001 --window 2026-Q4` submits evidence to the configured collector URL
- [x] Pre-submission validation checks evidence exists and collector URL is configured
- [x] Submission uses Custom Evidence Integration API with HTTP Basic Auth and the API key header
- [x] Success/failure status is clearly reported
- [x] Each file carries the date it was collected. A past window without a recorded date in it needs `--collected-date`, checked against the window; today's date is never sent for it (`TestReviewB3_UploadCarriesADateInItsWindow`)
- [x] The same bytes sent again carry the date they were sent with before. `--collected-date` overrides it, and the output names both dates when they differ (`TestRecheckM5_SameBytesKeepTheirDate`)
- [x] A recorded date counts only for the bytes it was recorded for, when the record has a checksum. `evidence-writer` and `evidence update` record one for every file they write (`TestRecheckM6_*`, `TestEvidenceUpdate_RecordsEveryToolFile`)
- [x] `--dry-run` shows the files, dates and refusals of the run with the same flags, and changes no evidence or submission record (`TestRecheckS1_PreviewIsTheRun`)
- [x] A file is accepted only on a clear success: see *What a Collector's Answer Means* (`TestReviewB4_*`, `TestRecheckM1_AnswersAreReadByOneTable`)
- [x] A changed collector address is reported, and nothing is sent to it without `--force`. Only a digest of the address is recorded (`TestReviewB17_ChangedCollectorNeedsForce`, `TestRecheckM3_LatestOutcomeHereCounts`, `TestRecheckM4_EveryPathAndQueryIsItsOwnAddress`)
- [x] Submission metadata (timestamp, status, response) recorded in the window’s `.submission/history.yaml`
- [x] Failed submissions produce actionable error messages

### US-105: Track Submission History [FEAT-010]

**As a** CISO,
**I want** a complete history of all evidence submissions
**so that** I can demonstrate evidence chain of custody to auditors.

**Acceptance Criteria:**

- [x] Each submission attempt is recorded with timestamp, status, and response. An accepted file keeps the collector's message, status and ID, with credentials removed (`TestReviewB16_CollectorAnswerIsRecorded`)
- [x] History is stored per task and window in `.submission/history.yaml`
- [x] A later attempt leaves the entries of earlier ones as they were (`TestEvidenceSubmit_SkipValidationAndHistory`)
- [x] History includes both successful and failed submission attempts

### US-106: Validate Evidence Before Submission [FEAT-010]

**As a** compliance engineer,
**I want** automated validation before submission
**so that** I don't submit incomplete or low-quality evidence.

**Acceptance Criteria:**

- [x] Pre-submission validation runs automatically before `evidence submit`
- [x] Checks: evidence file exists, type and size are allowed, collector URL, username, password and API key are set. Whether Tugboat accepts the credentials shows only when the first file is sent
- [x] `evidence submit` reports Markdown narrative warnings for placeholders, empty evidence fields, and missing sources. Warnings allow upload by default (`TestEvidenceSubmit_PrintsNarrativeWarningsWithoutBlocking`).
- [x] Validation failures block submission with specific error messages
- [x] `--skip-validation` sends without these checks; type, size and settings are still checked (`TestEvidenceSubmit_SkipValidationAndHistory`)

---

## Edge Cases and Error Handling

- Collector URL not configured for task: Submit fails with clear message directing to `evidence setup`
- Tugboat API returns authentication error: The file is recorded as failed with the server's answer (HTTP 4xx). Check `tugboat.username`, `tugboat.password` and `TUGBOAT_API_KEY`
- Evidence file missing or empty: Validation catches before submission attempt
- Network error, timeout or HTTP 5xx after the file was sent: recorded as unknown, because it may have arrived. Not sent again without `--force`. HTTP 4xx is recorded as failed, unless its body says yes; retryable
- A window folder whose records (collection plan, generation metadata, submission, history) name another task or window: not scored, reviewed, packaged or submitted. The message names the record and how to settle it. v0.0.5 folders without such records are used (`TestReviewB1_*`, `TestReviewB2_*`)
- Collector URL format invalid: Validation rejects during `evidence setup`
- Tugboat returns an unclear response (HTTP 202, `pending`, null or unreadable): recorded as unknown, with what it said

---

## What a Collector's Answer Means

Every answer to an upload is read by this table, in `internal/tugboat/collector_answer.go`. The first row that applies counts. Accepted and unknown files are not sent again without `--force`. A rejected file is sent again by the next run, so only HTTP 4xx is a rejection: a success code with a no in its body leaves open what the collector kept.

| Answer | Outcome |
|--------|---------|
| The answer was cut off or is too long to read, and is not HTTP 4xx | unknown |
| HTTP 4xx that does not say yes | rejected |
| HTTP 200 or 201 with an empty body | accepted |
| HTTP 200 or 201 that says yes, with nothing that says no, waits or is unclear | accepted |
| HTTP 201 with a JSON object that has no success, status, message or error, also not in an inner object | accepted |
| Anything else: HTTP 200 that says no, HTTP 202, any other code, a redirect, a contradiction, broken JSON, or text that is neither | unknown |

- **Yes**: `success` is true; `status`, a one-word message, or an answer of one word is `accepted`, `success`, `succeeded`, `successful`, `ok`, `created`, `received`, `submitted`, `complete` or `completed`.
- **No**: `success` is false; the same places hold `failed`, `failure`, `error`, `errors`, `rejected`, `invalid`, `denied`, `refused` or `unsuccessful`; a text starts with `error:` or `failure:`; or `error` or `errors` holds something. An error field is judged by its type and length: null, false, zero, a blank text and an empty list or object hold nothing.
- **Unclear**: any other `success` or `status`, or a one-word message such as `pending`. Also a message with a word such as `not`, `failed` or `pending`, and text that starts like JSON or a web page but is not a JSON object or text value.
- Field names are read without regard to letter case, and a repeated field counts each time. A no, or a word such as `pending`, `queued`, `processing` or `unknown`, in an inner object or list keeps a success from being clear. So does any `status` there that is neither a yes nor `open`, `active` or `enabled`, such as `validationFailed`. A yes there is not a success. `detail` is read like `message`.

A connection that breaks after the file was sent is unknown too.

---

## What Counts as Sent

A receipt is a recorded upload that was accepted or is unknown. It belongs to one collector address, file name and SHA-256 checksum. For each file of a run, its latest receipt at the configured address counts:

| Latest receipt at this address | Ordinary run | `--force` |
|--------------------------------|--------------|-----------|
| accepted | skipped | sent again when every eligible file is accepted here |
| unknown | not sent, reported as unknown | sent |
| none, but one at another address | not sent, reported | sent |
| none | sent | sent |

- An upload accepted at another address is never reported as accepted here.
- A refused upload leaves no receipt. One from before still counts. An edited file has none.
- Two addresses are the same when they differ only in the letter case of scheme and host, or in a default port (80 for `http`, 443 for `https`). Path and query count exactly as written, with every slash.
- When the latest receipt of the window is for another address and a file has none for this one, an ordinary run stops before it sends anything.
- Receipts from v0.0.5, and others without an address, count for any address, until a later upload of the same bytes records one.
- The eligible files are those of the window and, for names no longer in it, the newest submitted copies. A copy that no longer has the bytes that were sent is not sent again.

The date sent with a file is the first of these that lies in the window: `--collected-date`; the date last sent with the same name and bytes; the date recorded when those bytes were written; today.

The type and size of every file are checked before the first one is sent.

---

## Success Metrics

| Metric | Target | Status |
|--------|--------|--------|
| Submission audit trail | Every attempt is recorded in history | Met against fake servers |

Nothing is known yet about how often the real Tugboat Logic accepts an upload, or
how scores relate to what auditors accept. Neither has been measured.

---

## Dependencies

- **FEAT-005**: Configuration (collector URLs, API credentials)
- **FEAT-006**: Not used for submission, which has its own credentials
- **FEAT-007**: Synced data (evidence task metadata for validation)
- **FEAT-009**: Generated evidence (content to submit)
- **Tugboat Logic Custom Evidence Integration API**: REST endpoint for evidence submission

---

## Out of Scope

- Evidence approval workflows with multiple reviewers
- Automated re-submission on schedule
- Evidence recall/retraction after submission
- Submission to non-Tugboat platforms (see FEAT-004)
- Evidence versioning beyond git history

---

## Traceability

### Related Artifacts
- **Parent PRD Section**: Core Capabilities — Evidence Submission API; Key Workflows — Review and Approval
- **Implementation**: `internal/services/submission/`, `internal/services/validation/`, `internal/storage/submission_storage.go`, `internal/tugboat/evidence_submission.go`, `cmd/evidence.go`, `cmd/evidence_setup.go`

### Feature Dependencies
- **Depends On**: FEAT-005 (config), FEAT-007 (synced data), FEAT-009 (generated evidence)
- **Depended By**: None currently (terminal in the pipeline)

---
*Backfill spec: documents functionality that is already implemented in the codebase.*

For a shared evidence folder, run `evidence submit` from one host at a time. If an upload is unfinished, another run may still be active. Confirm that it has stopped and check the collector before using `--force`. While any eligible files are pending or have an unknown result, `--force` sends only those files and names the accepted files it skips. When every eligible file has been accepted, `--force` resends them.

Submit, download and `verify-downloads` use the same rule as every other command
for which folders are a task's. `submit` sends the window's files from all of
them and reads their submission records, so moving or migrating a folder does not
cause an accepted file to be sent again. A folder that cannot be given a task
stops submit and download for that task before anything is sent or written.
