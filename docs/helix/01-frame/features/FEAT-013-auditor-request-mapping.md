---
title: "FEAT-013: Auditor Request Mapping and Evidence Packages"
phase: "01-frame"
category: "features"
tags: ["evidence", "audit", "evidence-tasks", "schedule", "system-of-record"]
related: ["FEAT-003", "FEAT-007", "FEAT-008", "FEAT-009", "FEAT-012", "prd"]
status: "Specified"
priority: "P0"
created: 2026-09-21
updated: 2026-09-21
---

# FEAT-013: Auditor Request Mapping and Evidence Packages

## Status

| Field | Value |
|-------|-------|
| Status | Specified — not yet shipped |
| Priority | P0 |
| Implementation | none yet |

---

## Overview

An audit is supported by an **evidence package**: the collected, summarized
evidence that answers what the auditor asked for, with each piece stamped to
the collection schedule of that evidence.

Evidence tasks prepopulated by Tugboat (FEAT-007) are a starting corpus. They
do not fully match the auditor's list. This feature is how an operator closes
that gap quickly: map existing tasks onto the asks, augment the local task
set where the ask is uncovered, collect from upstream sources (FEAT-008),
summarize what was gathered (FEAT-009's prompt assembly is the current
synthesis path; this feature owns the package and the summary record), and
keep the collection time against the task's schedule (FEAT-003).

The master index stays authoritative. Augmented tasks are GRCTool-native.
Tugboat is not pushed a new document set.

## Problem Statement

Auditors ask for lists of things. The evidence-task list synced from Tugboat
was written for a GRC platform's program, not for that ask. Operators then
spend the audit cycle translating: which tasks almost answer a request,
which requests have no task, and which collected files belong to which
period. Doing that by hand is slow, and a pile of undated tool output does
not show that evidence was collected on the schedule the task requires.

## Requirements

### Functional

- FR-001: Record an auditor request list scoped to an audit period. Each
  request has a stable local id, a short statement of what was asked, and
  optional notes. The list is not imported as evidence tasks.
- FR-002: Map each request to zero or more master-index evidence tasks,
  including tasks whose external id is a Tugboat id. A task may support
  more than one request. Mapping is explicit; title similarity may be
  suggested, but a suggestion is not a mapping until the operator accepts it.
- FR-003: Show coverage: requests with no task, requests with tasks, and
  tasks that support no request.
- FR-004: Augment the master index by creating or editing an evidence task
  locally so an uncovered request becomes covered. New tasks allocate a
  native reference through the append-only ledger. The provider task list
  is not rewritten.
- FR-005: Collect evidence for a mapped task from upstream tools (FEAT-008).
  The package records which tool ran, the parameters, and the source
  metadata the tool already returns.
- FR-006: Store a summary of what that collection gathered. The summary
  cites sources. GRCTool may assemble it from tool output. It does not call
  a model API. A human or external agent may replace or extend the summary
  (FEAT-009).
- FR-007: Record the collection against the task's schedule. The record
  includes the time the collection ran and the schedule period it satisfies
  (the task's collection interval and the scheduled window). A later run for
  a later period does not overwrite the earlier record.
- FR-008: An operator can list, for a request or for a task, the collections
  in period order: period, collected-at, tool, summary present or missing.

### Non-functional

- NFR-001: Mapping and augmentation of a request list is a local operation.
  It must not require a live provider call.
- NFR-002: Re-running collection for a new period appends a record. It does
  not destroy earlier periods.

## User Stories

### US-129: See the auditor's list separately from the task corpus [FEAT-013]

**As an** operator preparing for an audit
**I want** to record the list of things the auditor asked for
**so that** I am not treating the Tugboat task export as the request.

**Acceptance criteria**:

- Given an audit period, when the operator adds three requests, then those
  requests are stored locally and do not appear as new evidence tasks.
- Given a Tugboat-synced task corpus, when the operator lists requests, then
  the task corpus is unchanged.

### US-130: Map existing tasks onto asks [FEAT-013]

**As an** operator
**I want** to attach existing evidence tasks to each auditor request
**so that** I reuse what Tugboat already prepopulated when it actually fits.

**Acceptance criteria**:

- Given a request and a task `ET-0047` synced from Tugboat, when the operator
  maps the task to the request, then the mapping is stored and the task's
  native id and Tugboat external id are both unchanged.
- Given three requests and a mapping on only the first, when the operator
  asks for coverage, then the first is covered and the other two are gaps.
- Given a task mapped to no request, when the operator asks for coverage,
  then that task is listed as unused by the request list.

### US-131: Augment the task set where the ask is not covered [FEAT-013]

**As an** operator
**I want** to add a local evidence task for a request nothing covers
**so that** I can collect what the auditor asked for without waiting on Tugboat.

**Acceptance criteria**:

- Given an uncovered request, when the operator creates a task for it, then
  the task receives a new native reference from the ledger and is mapped to
  that request.
- Given that new task, when the operator lists Tugboat external ids, then
  the new task has none.
- Given an existing mapped task, when the operator edits its name or
  collection interval locally, then the master-index record changes and no
  provider document write is attempted.

### US-132: Collect, summarize, and stamp the schedule period [FEAT-013]

**As an** operator
**I want** each collection to record what was gathered, from where, and for
which scheduled period
**so that** the evidence package shows coverage over time.

**Acceptance criteria**:

- Given a mapped task whose collection interval is quarterly, when a tool
  collection runs inside a scheduled window, then the package stores the
  tool name, source metadata, a summary, the collection timestamp, and that
  window.
- Given a second collection in a later window, when the operator lists
  collections for the task, then both periods are present and the first
  summary is unchanged.
- Given tool output and no model API, when the summary is produced by
  GRCTool, then it is assembled from the tool output and source attribution
  only.

## Out of Scope

- Generating a narrative audit report that replaces the evidence package.
- Pushing augmented tasks or summaries to Tugboat as documents.
- First-party LLM API synthesis (hx-c912ba38, FEAT-009).
- Interactive conflict adjudication and multi-framework control models.
- Provider-neutral evidence retrieval from Tugboat's archive (FEAT-011 US-117).

## Dependencies

- FEAT-007 — prepopulated task corpus
- FEAT-008 — upstream collection tools
- FEAT-003 — collection schedule and period
- FEAT-004 — native IDs for augmented tasks
- FEAT-009 — external narrative synthesis when a summary must be rewritten
  in prose; not required for the source-attributed tool summary

## Success Metric

An operator can take an auditor's list, map it onto the existing task
corpus, add only the missing tasks, and produce a period-stamped summary
per collection without re-keying the Tugboat export and without an undated
pile of tool output.
