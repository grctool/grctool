---
title: "FEAT-013: Auditor Request Mapping and Evidence Packages"
phase: "01-frame"
category: "features"
tags: ["evidence", "audit", "evidence-tasks", "schedule", "system-of-record"]
related: ["FEAT-003", "FEAT-005", "FEAT-007", "FEAT-008", "FEAT-009", "FEAT-012", "prd"]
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
| Implementation | none yet; intended command `grctool request` |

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

The operator maintains the request list, the mappings, and the local task
set with one command, `grctool request` (see Operator tool). Collecting,
summarizing, and stamping a schedule period are a later step on the package.
They are not part of that command.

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
- FR-009: The operator maintains the request list, the mappings, and local
  additions to the task set through `grctool request`, as specified under
  Operator tool. A suggestion is not a mapping. Creating a task allocates a
  native reference and does not write a provider document.

### Non-functional

- NFR-001: Mapping and augmentation of a request list is a local operation.
  Every `grctool request` subcommand must complete with no live provider call.
- NFR-002: Re-running collection for a new period appends a record. It does
  not destroy earlier periods.

## Operator tool

`grctool request` is the command that maintains auditor-request mappings and
extends the evidence-task set. It reads and writes the local request list
and the master index only.

It is not a FEAT-008 collection tool. It does not register in
`grctool tool list`, and it does not take a tool `Execute` request. Those
tools gather evidence from upstream systems. This command decides which
local tasks answer which asks.

It is also not `grctool evidence map`. That command already draws
relationships among evidence tasks, controls, and policies. It does not
store an auditor request list, and it is not how a request becomes covered.

Collection, the source-attributed summary, and the schedule-period stamp
(FR-005 through FR-008, US-132) stay on the package workflow. `grctool
request` does not run a collection tool.

| Command | What it does |
|---------|----------------|
| `grctool request list --period Q1-2026` | Lists the requests recorded for that audit period. |
| `grctool request add --period Q1-2026 --statement "..."` | Adds a request. Allocates `AR-NNNN` from a request sequence that is not the evidence-task ledger. Does not create an evidence task. Optional `--notes`. |
| `grctool request edit AR-0001` | Corrects `--statement` or `--notes`. Does not change mappings or tasks. |
| `grctool request remove AR-0001` | Drops that request and its mappings. Does not delete evidence tasks. |
| `grctool request map AR-0001 ET-0047` | Records an explicit mapping. The task's native id and any Tugboat external id stay as they are. Mapping the same pair again changes nothing. |
| `grctool request unmap AR-0001 ET-0047` | Removes that one link. The task stays in the master index. |
| `grctool request coverage --period Q1-2026` | Uncovered requests, covered requests with their task refs, and tasks that support no request in that period. |
| `grctool request suggest --period Q1-2026` | Title-similarity candidates. Writes no mapping. |
| `grctool request task add --for AR-0001 --name "..." --interval quarterly` | Allocates a new `ET-NNNN` through the evidence-task ledger, maps it to that request, stores no provider external id, and does not write a provider document. |
| `grctool request task edit ET-0047` | Changes the local `--name` or `--interval` only. No provider document write. |

Period labels are the ones FEAT-003 already uses (`Q1-2026`, `Annual-2026`).
A request belongs to one period. The same wording in a later period is a new
`AR-NNNN`. Coverage is for the named period: a task mapped only in another
period is unused for this one. A task may be mapped to more than one request,
including requests in different periods.

`list`, `coverage`, and `suggest` require `--period`. `map`, `unmap`,
`edit`, `remove`, and `task add` identify the period through the request id.
A missing request id or task ref fails. The command does not contact a
provider to resolve either.

Default output is a table. `--output json` prints the same records so the
list, the coverage gaps, and the suggestions can be scripted.

The request list and its mappings live locally with the master index, in a
git-friendly form, separate from evidence-task files. They are not provider
documents. The file layout is an implementation choice; the behavior above
is the requirement.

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

### US-133: Maintain mappings and extend the task set from one command [FEAT-013]

**As an** operator closing the gap between the auditor's list and the task
corpus
**I want** one local command that records requests, maps and unmaps tasks,
shows coverage, and adds or edits tasks
**so that** I can do that work quickly without hand-editing the index and
without a provider round-trip.

**Acceptance criteria**:

- Given an audit period and no provider configured, when the operator adds a
  request, maps `ET-0047`, asks for coverage, and unmaps that task, then no
  provider call is made and the task's native id and Tugboat external id are
  unchanged.
- Given title-similarity output from `grctool request suggest`, when the
  operator has not run `grctool request map`, then coverage still shows that
  request as a gap.
- Given an uncovered request, when the operator runs `grctool request task
  add` for it, then the new task's reference comes from the evidence-task
  ledger, the task is mapped to that request, and the task has no provider
  external id.
- Given `grctool request remove` on a request that was mapped to a task, when
  the operator lists evidence tasks, then the task is still present.
- Given `grctool tool list` and `grctool evidence map`, when the operator
  looks for this workflow, then it is `grctool request` and neither of those
  commands stores the auditor request list.

## Out of Scope

- Generating a narrative audit report that replaces the evidence package.
- Registering the mapping command as a FEAT-008 collection tool, or storing
  auditor requests in `grctool evidence map`.
- Running collection, writing the package summary, or stamping a schedule
  period inside `grctool request`.
- Pushing augmented tasks or summaries to Tugboat as documents.
- First-party LLM API synthesis (hx-c912ba38, FEAT-009).
- Interactive conflict adjudication and multi-framework control models.
- Provider-neutral evidence retrieval from Tugboat's archive (FEAT-011 US-117).

## Dependencies

- FEAT-005 — CLI for `grctool request`
- FEAT-007 — prepopulated task corpus
- FEAT-008 — upstream collection tools (used by the package, not by `grctool request`)
- FEAT-003 — collection schedule and period
- FEAT-004 — native IDs for augmented tasks
- FEAT-009 — external narrative synthesis when a summary must be rewritten
  in prose; not required for the source-attributed tool summary

## Success Metric

An operator can take an auditor's list, map it onto the existing task
corpus, and add only the missing tasks with `grctool request`, then produce
a period-stamped summary per collection without re-keying the Tugboat export
and without an undated pile of tool output.
