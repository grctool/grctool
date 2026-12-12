---
title: "FEAT-013: Auditor Request Mapping and Evidence Packages"
phase: "01-frame"
category: "features"
tags: ["evidence", "audit", "evidence-tasks", "schedule", "system-of-record"]
related: ["FEAT-003", "FEAT-005", "FEAT-007", "FEAT-008", "FEAT-009", "FEAT-010", "FEAT-012", "prd"]
status: "Implemented"
priority: "P0"
created: 2026-09-21
updated: 2026-12-12
---

# FEAT-013: Auditor Request Mapping and Evidence Packages

## Status

| Field | Value |
|-------|-------|
| Status | Implemented |
| Priority | P0 |
| Implementation | `cmd/request.go`, `cmd/request_support.go`, `cmd/evidence_update.go`, `cmd/evidence_package.go`, `cmd/evidence_collections.go`, `internal/requests` |

---

## Overview

An audit is supported by an **evidence package**: the collected, summarized
evidence that answers what the auditor asked for, with each piece stamped to
the collection schedule of that evidence.

Evidence tasks prepopulated by Tugboat (FEAT-007) are a starting corpus. They
do not fully match the auditor's list. This feature is how an operator closes
that gap quickly: map existing tasks onto the asks, augment the local task
set where the ask is uncovered, collect from upstream sources (FEAT-008),
summarize what was gathered (this feature owns the package and the summary
record; a person or outside agent may rewrite the summary, FEAT-009), and
keep the collection time against the task's schedule (FEAT-003).

The master index stays authoritative. Augmented tasks are GRCTool-native.
Tugboat is not pushed a new document set.

The operator maintains the request list, the mappings, and the local task
set with `grctool request`. `grctool evidence update` finds mapped tasks
with no evidence in the current collection window, captures that evidence,
and evaluates it. `grctool evidence package` answers the request: an
annotated copy of the list, plus a zip with one folder per requested item.
See Operator tool, Collection update, and Evidence package.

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
- FR-003: Show coverage: requests with no task, requests with tasks and how
  far those tasks have evidence in the window, and tasks that support no
  request, as specified under Coverage.
- FR-004: Augment the master index by creating or editing an evidence task
  locally so an uncovered request becomes covered. New tasks allocate a
  native reference through the append-only ledger. The provider task list
  is not rewritten.
- FR-005: Collect evidence for a mapped task from upstream tools (FEAT-008).
  The collection record names each tool that ran, its parameter `task_ref`, a
  digest of its output, and the type and resource of the source the tool
  returned. Other source metadata is not stored.
- FR-006: Store a summary of what that collection gathered. GRCTool assembles
  it from the tool output and names the source. It does not call a model API. A
  human or external agent may replace or extend the summary.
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
- FR-010: `grctool evidence update` brings collection current for the tasks
  mapped to an audit period, as specified under Collection update. It captures
  only tasks with no evidence in the current window, then evaluates what it
  captured or what was already there and not yet evaluated. It does not
  submit, and it does not call a model API.
- FR-011: `grctool evidence package` builds the response to an auditor
  request list, as specified under Evidence package. The response is the
  request list with one added summary column, and a zip with one folder per
  requested item. Each folder holds a description and the raw evidence
  already collected. The command does not collect, evaluate, submit, or call
  a model API.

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
| `grctool request coverage --period Q1-2026` | For each request: uncovered; mapped, no evidence; partly covered, with the tasks without evidence; or covered. Then the tasks that support no request in that period. Optional `--window`. See Coverage. |
| `grctool request suggest --period Q1-2026` | Title-similarity candidates. Writes no mapping. |
| `grctool request task add --for AR-0001 --name "..." --interval quarterly` | Allocates a new `ET-NNNN` through the evidence-task ledger, maps it to that request, stores no provider external id, and does not write a provider document. `--control` (repeatable) and `--framework` set the task's links and framework (FEAT-012). |
| `grctool request task edit ET-0047` | Changes the local `--name`, `--interval` or `--framework` only. No provider document write. |

Period labels are the ones FEAT-003 already uses (`Q1-2026`, `Annual-2026`).
A request belongs to one period. The same wording in a later period is a new
`AR-NNNN`. Coverage is for the named period: a task mapped only in another
period is unused for this one. A task may be mapped to more than one request,
including requests in different periods.

`list`, `coverage`, and `suggest` require `--period`. `map`, `unmap`,
`edit`, `remove`, and `task add` identify the period through the request id.
A missing request id or task ref fails. The command does not contact a
provider to resolve either.

`list`, `coverage` and `suggest` print a table by default, and with `--output
json` the same records, so they can be scripted. A command that adds or changes
a record prints that record as JSON.

The request list and its mappings live locally with the master index, in a
git-friendly form, separate from evidence-task files. They are not provider
documents. The file layout is an implementation choice; the behavior above
is the requirement.

## Coverage

`grctool request coverage` says what is still missing for the requests of a
period. It writes nothing and calls no provider.

| State | When |
|-------|------|
| uncovered | No task is mapped to the request |
| mapped, no evidence | Tasks are mapped and none has evidence in its window |
| partly covered | Some mapped tasks have evidence in their window. The others are named with the window |
| covered | Every mapped task has evidence in its window |
| unused | A task that supports no request of the period |

- The window is the one `grctool evidence update` and `grctool evidence package`
  use: the current window of the task's collection interval (see Current window).
  Tasks of one request may have different windows. `--window 2026-Q3` names one
  for every task; an invalid label exits 2.
- A window has evidence by the rule of those commands: at least one evidence
  file, also one in `.submitted/` or `archive/`. A collection record whose files
  are gone is no evidence.
- A task without a window, such as a weekly one, has no evidence, and the reason
  is given. `--window` settles it.
- A folder that cannot be given to a task, or cannot be read, counts as no
  evidence for that task and is named.
- The quality of the evidence is not judged. `grctool evidence review` shows the
  score.
- In JSON, `Uncovered`, `Covered` and `Unused` stay as they were: `Covered` lists
  every request that has a task, with `Request` and `TaskRefs`. Each entry also
  has `Status` (`covered`, `partly covered` or `mapped, no evidence`) and
  `Tasks`, with `TaskRef`, `Window`, `HasEvidence` and, for a task without,
  `Reason`.

## Collection update

`grctool evidence update` is the command that fills gaps in the current
collection window and evaluates the result. It is how an operator updates
evidence collection without re-running tasks that are already current and
without scoring them by hand one at a time.

It is not a FEAT-008 collection tool and it does not appear in
`grctool tool list`. It runs the tools already mapped to each task (the same
task-to-tool mappings `grctool schedule run` uses). `grctool schedule run`
stays the cron trigger: it runs a due schedule, it does not select tasks by
missing evidence, and it does not evaluate. `grctool evidence evaluate` stays
the scorer (FEAT-010). This command calls that scorer. `evidence evaluate
--all` scores tasks that already have files; it does not capture the gaps.

It is not `grctool request`, and it does not change requests, mappings, or
task definitions.

### Which tasks

The default set is the tasks mapped to at least one auditor request in the
selected audit period. Tasks the request list does not use are left alone.
`--all-tasks` adds the rest of the master index.

`--period` selects the request list. Period labels stay the FEAT-003 labels
(`Q1-2026`, `Annual-2026`). Those labels are not collection-window labels.
`Q1-2026` is the first calendar quarter of 2026. `Annual-2026` is that
calendar year. If exactly one audit period contains today, it is the default.
If more than one does, or none does, `--period` is required and the command
writes nothing.

The period only selects tasks, so it is not needed when `--task` or
`--all-tasks` names them.

`--task ET-0047` limits the run to that task. When `--period` is also given
without `--all-tasks`, the task must be mapped in that period; otherwise the
command fails instead of doing nothing.

### Current window

The current window is computed from the task's collection interval and today.
The label is the one evidence files already use (`2026-Q3`, `2026`,
`2026-07`, `2026-H2`), which is the label `grctool evidence evaluate --window`
already accepts.

| Interval stored on the task | Window label |
|-----------------------------|--------------|
| `quarter`, `quarterly` | `YYYY-Q[1-4]` containing today |
| `year`, `annual` | `YYYY` |
| `month`, `monthly` | `YYYY-MM` |
| `half`, `semi-annual`, `semiannual` | `YYYY-H1` (January–June) or `YYYY-H2` (July–December) |
| `week`, `weekly` | no shipped window label; the task is reported blocked and not collected |
| empty or unrecognized | reported blocked and not collected |

`--window 2026-Q3` overrides that label for every selected task. The value
must be a shipped window label or the command fails before any capture.

A window counts as having evidence when the task's window directory contains
at least one evidence file, also in `.submitted/` or `archive/`. An empty
directory does not count, and neither does a collection record whose files are
gone.

### What it does for each task

| Situation | Action |
|-----------|--------|
| No evidence in the window, and the task has a tool mapping | Capture, write the package record, then evaluate |
| A collection record exists but its files are gone | Treated as no evidence |
| Evidence is already in the window, and that window has no stored evaluation | Evaluate only. Do not capture again |
| An evaluation is stored, but files were added, changed or removed since | Evaluate again. Do not capture again |
| An evaluation is stored and still fits the files | Skip |
| Capture is required and the task has no tool mapping | Blocked. No empty record is written |
| Capture fails | No package record. The task stays a gap. Other tasks continue |
| Evaluation fails | The collection record stays. The failure is reported. Other tasks continue |

Capture runs the mapped FEAT-008 tools and writes their output into the
window directory evidence generation already uses. The package record for
that window stores the tool names, the parameter `task_ref`, a digest of each
output, the type and resource of its source, a summary assembled from the tool
output, the collection timestamp, and the window (FR-005 through FR-007). A
later window appends. This command does not overwrite an earlier window, and it
does not write a second record when the window already has evidence.

The summary is not a model rewrite. Evaluation is the FEAT-010 scorer:
completeness, requirements match, quality, and control alignment. It does
not modify evidence files, does not call a model API, and does not submit.
The score and pass/fail are stored on the package record for that window.

The command does not review evidence, submit it, or push a document to a
provider.

### Output

Default output is a table. `--output json` prints the same rows: task,
window, action (`captured`, `evaluated`, `skipped`, `blocked`, `failed`),
tools, score, and error.

`--dry-run` prints that plan and writes nothing: no tools, no files, no
package record, no evaluation.

Exit 0 when every selected task was skipped or completed. Exit 1 when any
task failed or was blocked. Exit 2 when the period, the window, or the
config is invalid.

## Evidence package

`grctool evidence package` is the command that answers an auditor's list.
It does not collect or evaluate. Those steps are `grctool evidence update`
and `grctool evidence generate`. This command only packs what is already
stored.

The pieces already exist and are not the response. `grctool request` holds
the list and the mappings. `grctool evidence generate` and `grctool tool
evidence-writer` write per-task files under `evidence/<task-id>/<window>/`.
`grctool evidence update` stores the source-attributed summary, the
collection time, and the window. `grctool evidence evaluate` stores a score.
`grctool evidence generate --all` walks the task corpus, not the auditor's
list. This command assembles those pieces into the annotated list and the zip
with one folder per item. It is not a FEAT-008 tool.

It takes no `--framework` flag and does not merge frameworks into one
narrative.

### Input

The input is the request list for `--period`, using the same period rules as
`grctool evidence update`. Row order is the list order.

`--from <file.csv>` uses that file as the input instead. Every original
column is copied unchanged. Rows match a recorded request when
`--match-column` equals a request id or the request statement. With no
`--match-column`, a row matches when one cell equals a request statement
exactly. Spaces before and after a cell are ignored in the comparison; the
copied column keeps them. A row that matches nothing is still a requested
item. A named match column is the only one compared.

These are refused, before anything is written: a row with more or fewer cells
than the header, a match column that is in the header more than once, and a row
that matches the statements of two requests. The message names the row or the
column. A request id in the match column settles which request is meant.

### Annotated list

The annotated list is the input with one column appended, `included_summary`.
An existing column of that name is not overwritten; the command fails before
writing. The column says what was included for that row:

- The stored summary for each mapped task whose window was packed, prefixed
  with the task ref. A summary a human or external agent has already stored
  is used as stored.
- When a mapped task has raw files but no stored summary, the cell says which
  task and window were included and that no summary is stored. It does not
  invent prose.
- When a row has no mapped task, or a mapped task has no evidence in the
  packed window, the cell says that, naming the task and window.

The same bytes are written twice: `<output-basename>.csv` next to the zip,
and `request.csv` at the root of the zip.

Each summary names the tool and source of the collection. Where the collection
record has none, as for files added with `evidence-writer`, it names what was
recorded when the files were written (for example `manual`).

### Zip

`--output` is required and is the zip path. The command writes only that
zip, the csv beside it, and nothing in the master index. Running it again
replaces those two files. It does not append.

Both paths are checked before anything is written. Neither may be the `--from`
file or lie in the data folder, and the zip may not end in `.csv`. Both files
are written privately first and then put in place, so a run that fails leaves
the files of an earlier one.

One run at a time writes a pair, so the zip and the list beside it are always
of the same run. Other runs, also in other processes, wait up to a minute and
then stop with an error. The lock and the private files are hidden names
beside the outputs and are removed at the end. When a run is killed between
putting the list and the zip in place, the next run for that output first
restores the earlier list, then replaces both files. A system without `flock`
locks only within one process.

The zip contains one folder per input row, in input order. A folder is named
`<request-id>_<sanitized statement>` using the existing task-name sanitizer.
An unmatched `--from` row uses its 1-based row number instead of a request
id. A row that repeats a request ends in `_2`, `_3` and so on, in input order.
The folder always contains:

- `description.md` — the request id and statement, each mapped task's name
  and ref, the window packed, the collection time and evaluation result when
  those are stored, the summary text or an explicit "no summary stored", and
  the list of raw files copied. `pass` is the rule `evidence review` uses: a
  warning is not a pass. When the evaluation did not pass, the description, the
  summary column and the command's output say so. `--strict` does not fail for
  it. The collection time is the recorded one, or "not
  recorded"; the time of an evaluation is never shown as one. A gap is stated here. It is not a narrative
  rewrite.
- `raw/<task-ref>/<window>/` — a copy of that task's evidence files for the
  packed window. Paths inside the window directory are preserved.

Files are copied. They are not reformatted. Hidden pipeline state is not
raw evidence and is not copied: `archive`, `.validation`, and the submission
records and upload cache. A file that `evidence submit` moved to `.submitted`
is still the window's evidence: it is copied, under the name it was sent with,
when a submission record says the collector accepted those bytes. Anything
else in `.submitted` is not copied. A submission record that cannot be read
stops the package.

A request mapped to several tasks still gets one folder. Each task's files
sit under their own `raw/<task-ref>/<window>/`. Tasks on different intervals
can contribute different window labels. `--window` packs that window for
every selected task instead of each task's current window. The current-window
rule is the one Collection update uses. A weekly task has no window label, so
its raw directory is absent and the description says so.

An empty item still gets its folder and description. `raw/` is omitted when
there is nothing to copy.

### What it refuses to do

The command does not run a collection tool, does not evaluate, does not
submit, and does not call a model. It does not change requests, mappings,
tasks, or evidence files.

`--dry-run` prints each row, the folder name, and whether raw files would be
copied. It writes nothing.

By default a gap does not stop the package. The summary column and the
description carry it, and the command exits 0 when the zip is written.
`--strict` writes nothing and exits 1 when any row has no raw data. Exit 2
when the period, the window, `--output`, or the `--from` file is invalid.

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
  asks for coverage, then the first is not a gap and the other two are.
- Given a request mapped to two tasks of which one has evidence in its window,
  when the operator asks for coverage, then the request is partly covered and
  the other task is named; with evidence for both it is covered, and with none it
  is mapped without evidence (`TestCoverage_TellsMappedFromPartlyAndFullyCovered`).
- Given `--window`, when the operator asks for coverage, then the evidence of
  that window decides, and nothing is written (same test).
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

### US-134: Fill and evaluate the current collection window [FEAT-013]

**As an** operator keeping evidence current
**I want** one command that finds tasks with nothing in the current window,
captures that evidence, and evaluates it
**so that** I do not recollect what is already there and I do not score each
task by hand.

**Acceptance criteria**:

- Given three tasks mapped to the current audit period, and only the first
  has evidence in its current window with an evaluation stored, when the
  operator runs `grctool evidence update`, then the first is skipped and the
  other two are captured and then evaluated.
- Given a mapped task whose window directory already has files and no stored
  evaluation, when the operator runs the command, then no collection tool
  runs and the existing files are evaluated.
- Given a mapped task with no tool mapping and no evidence in the window,
  when the operator runs the command, then that task is reported blocked, no
  package record is written, and the other tasks still run.
- Given a task mapped to no request in the selected period, when the operator
  runs the command without `--all-tasks`, then that task is not collected.
- Given a weekly task, when the operator runs the command, then it is
  reported blocked and no window directory is created.
- Given a completed run, when the operator runs the command again, then no
  second package record is written for the same window.
- Given tool output and no model API, when the summary and the evaluation
  are produced, then neither calls a model and nothing is submitted.

### US-135: Answer the request with an annotated list and a zip [FEAT-013]

**As an** operator sending evidence back against an auditor's list
**I want** the response to be that list plus one folder of evidence per row
**so that** an auditor can read what was included and open the raw data
without learning the task corpus.

**Acceptance criteria**:

- Given two requests, the first mapped to `ET-0047` and `ET-0048` and the
  second mapped to nothing, when the operator runs `grctool evidence package`,
  then the annotated list has both rows, in that order, with an
  `included_summary` column, and the zip has two folders.
- Given the first request, when the zip is opened, then its folder contains
  `description.md` and `raw/ET-0047/<window>/` and `raw/ET-0048/<window>/`
  copies of the collected files, and no `.submitted`, `archive`, or
  `.validation` directory.
- Given a window whose files `evidence submit` sent and the collector accepted,
  when the package is built with `--strict`, then the package holds those files
  once each.
- Given a stored summary on `ET-0047` and none on `ET-0048`, when the
  annotated list is read, then the first row's summary column contains the
  stored summary and states that `ET-0048` has no summary, and no model is
  called.
- Given `--from requests.csv` whose columns do not include `included_summary`,
  when the package is written, then every original column is unchanged and
  `included_summary` is the last column.
- Given a request whose window has no files, when the command runs without
  `--strict`, then that folder still exists, its description says the raw
  data is missing, and the master index is unchanged.
- Given the same inputs, when the command runs again, then the zip and the
  csv are replaced and no second copy is nested inside the zip.

## Out of Scope

- Generating a narrative audit report that replaces the evidence package.
- Registering the mapping command as a FEAT-008 collection tool, or storing
  auditor requests in `grctool evidence map`.
- Running collection, writing the package summary, or stamping a schedule
  period inside `grctool request`.
- Submitting, reviewing, or replacing evidence from `grctool evidence update`.
- Recapturing a window that already has evidence.
- Collecting, evaluating, or submitting from `grctool evidence package`.
- A multi-framework package command, or a `--framework` flag on
  `grctool evidence package`.
- Pushing augmented tasks or summaries to Tugboat as documents.
- First-party LLM API synthesis (hx-c912ba38, FEAT-009).
- Interactive conflict adjudication and multi-framework control models.
- Retrieving evidence that was submitted earlier. That is `grctool evidence download` (FEAT-011).

## Dependencies

- FEAT-005 — CLI for `grctool request`
- FEAT-007 — prepopulated task corpus
- FEAT-008 — upstream collection tools (used by `grctool evidence update`, not by `grctool request`)
- FEAT-003 — collection schedule and period
- FEAT-004 — native IDs for augmented tasks
- FEAT-010 — evidence evaluation scorer called by `grctool evidence update`; submission stays a separate step
- FEAT-009 — per-task evidence files the package copies, and external narrative
  synthesis when a summary must be rewritten in prose; not required for the
  source-attributed summary column

## Success Metric

An operator can take an auditor's list, map it onto the existing task
corpus, and add only the missing tasks with `grctool request`, bring the
current window current with `grctool evidence update`, and answer the list
with `grctool evidence package`: the same list plus a summary column, and a
zip with one folder of description and raw data per requested item.
