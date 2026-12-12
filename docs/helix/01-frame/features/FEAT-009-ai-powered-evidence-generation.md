---
title: "FEAT-009: Evidence Prompt and Context Assembly"
phase: "01-frame"
category: "features"
tags: ["evidence", "generation", "prompt-as-data", "backfill"]
related: ["FEAT-008", "FEAT-010", "FEAT-007", "prd"]
status: "Partially Implemented"
priority: "P0"
created: 2026-04-01
updated: 2026-12-12
backfill: true
---

# FEAT-009: Evidence Prompt and Context Assembly

## Status

| Field | Value |
|-------|-------|
| Status | Partially Implemented — prompt and context assembly ships; a person or outside agent writes the evidence |
| Priority | P0 |
| Implementation | `internal/evidence/`, `internal/services/evidence.go`, `internal/services/evidence/`, `cmd/evidence.go` |

---

## Overview

`grctool evidence generate` writes what a person or an outside agent needs to
write evidence for a task: a prompt, instructions and a template, and with
`--with-tool-data` the output of evidence tools. It takes them from the synced
and local compliance data and the configured names.

**The command writes no evidence and calls no model.** There is no LLM SDK in
`go.mod` and no model setting in the configuration. The writer saves the
evidence with `grctool tool evidence-writer` or puts a file in the window, and
`grctool evidence evaluate` scores it. Whether the evidence explains itself and
cites its sources is up to the writer; GRCTool asks for sources and scores what
it finds.

GRCTool calling a model API itself was decided against for this product
(hx-c912ba38).

The summary stored on an evidence package (FEAT-013) does not come from a
model. GRCTool assembles a source-attributed summary from tool output.
When that summary needs a prose narrative, a human or external agent writes it
from the assembled prompt. The package still keeps the collection timestamp and
the schedule period whether or not a narrative is added.

The auditor-facing response is not `grctool evidence generate --all`. That
command writes the context of every pending task. `grctool evidence package` (FEAT-013) is the
command that annotates the request list and zips one folder per requested
item around those files.

## Problem Statement

Even with automated tool data, converting raw infrastructure outputs into auditor-ready evidence requires domain expertise and writing effort. An outside agent can help, but only if given structured context about the task requirements, related controls, applicable policies, and tool outputs. People review the result before it is used.

---

## Requirements

### Functional Requirements

- FR-001: Build the prompt, instructions and template for a single task via `grctool evidence generate <task-id>`
- FR-002: Do the same for every pending task via `--all`. Completed tasks are left out. A task together with `--all` is refused
- FR-003: The order is: read the context, write the prompt files, run tools if asked. The command ends there
- FR-004: Context includes: task description, guidance, related controls, related policies, and the configured names filled in unless `interpolation.enabled` is false (FEAT-005)
- FR-005: `--with-tool-data` runs tools for each task, also with `--all`, and saves each one's output as JSON in `tool_outputs/` beside the prompt. The tools are those named with `--tools`, or else those that fit the task's text. At most `evidence.generation.max_tool_calls` (default 50) run for each task. A tool that failed or was not run because of the limit is named
- FR-006: `--tools` without `--with-tool-data` runs nothing and limits the tools the prompt lists. An unknown tool is refused, and so is one that writes or calls a provider instead of reading evidence
- FR-007: *(withdrawn)* GRCTool has no model settings, because it calls no model
- FR-008: `--format csv|markdown` sets the format that the prompt, the instructions and the template ask the writer for. Without it `evidence.generation.default_format` decides, then CSV. Other formats are refused
- FR-009: The prompt asks the writer for the source of each statement. GRCTool does not add a reasoning section
- FR-013: Without `--output-dir` the files go to `<data_dir>/evidence/<task-id>/<window>/.context/`. With it they go to `<output-dir>/<task-id>/<window>/.context/`, and nothing is written in the data folder. A directory inside the data folder is refused
- FR-014: When the files of an earlier run are replaced, the command says so and when they were written. Tool output of an earlier run that the new one does not write stays; the instructions name the files of this run
- FR-010: Window-based evidence management (e.g., "2026-Q1") for rolling collection
- FR-011: Evidence stored locally in `evidence/<task-id>/<window>/` directory structure
- FR-012: Collection plan generation for multi-source evidence tasks

### Non-Functional Requirements

- **Performance**: A single task takes less than 60 seconds without slow tools (target, not measured)
- **Security**: GRCTool holds no model API key
- **Reliability**: A tool failure does not stop the prompt or the other tools. With `--all`, a task that fails is named, the others go on, and the command exits non-zero
- **Auditability**: Tool output is saved as it was returned, with its source

---

## User Stories

### US-091: Assemble the Context for a Task [FEAT-009]

**As a** compliance manager,
**I want to** get a prompt with everything that is known about an evidence task
**so that** I or an agent I use can write the evidence from it.

**Acceptance Criteria:**

- [ ] `grctool evidence generate ET-0001` generates evidence for the specified task (not by itself: it writes the prompt, instructions and template; a person or agent writes the evidence and saves it with `grctool tool evidence-writer`)
- [ ] Generated evidence addresses the task's requirements and guidance (depends on the person or agent who writes it; not checked by a test)
- [ ] Evidence references related controls and policies by name and ID (depends on the person or agent who writes it)
- [ ] Output includes a reasoning section explaining how evidence supports the control (depends on the person or agent who writes it)
- [x] The files are saved under the window, or under `--output-dir`, and ask for the format given (`TestFEAT009_GenerateAndUpdateShareOneLayout`, `TestGenerate_OutputDirHoldsTheWholeContext`, `TestGenerate_FormatComesFromTheFlagThenTheConfiguration`)
- [x] What the command cannot do is refused before anything is written (`TestGenerate_RefusesWhatItCannotDo`)

### US-092: Assemble the Context for All Pending Tasks [FEAT-009]

**As a** compliance manager preparing for an audit,
**I want to** assemble the context of all pending tasks at once
**so that** the writing can start from one operation.

**Acceptance Criteria:**

- [x] `grctool evidence generate --all` processes every pending task, with the same options as for one (`TestGenerate_AllCoversEveryPendingTask`)
- [x] Progress reporting shows which tasks are being processed (same test)
- [x] Individual task failures do not block remaining tasks, and a task file that cannot be read counts as one (`TestGenerate_AllGoesOnAfterATaskThatFails`, `TestGenerate_AllNamesTasksItCannotRead`)
- [x] Summary report shows success/failure counts and any errors, and a failure makes the exit code non-zero (same test)

### US-093: Context with Tool Data [FEAT-009]

**As a** security engineer,
**I want** tool output saved beside the prompt
**so that** evidence can be written from current infrastructure state, not just policy descriptions.

**Acceptance Criteria:**

- [x] `--with-tool-data` runs the tools for the task, within `max_tool_calls` (`TestGenerate_NamesToolsThatFailedOrWereNotRun`)
- [x] Tool outputs are saved in `.context/tool_outputs/` beside the prompt, and the instructions name them. They are not copied into the prompt (`TestGenerate_AllCoversEveryPendingTask`)
- [ ] Evidence cites specific tool findings (e.g., "Terraform security analyzer found...") (depends on the person or agent who writes it)
- [ ] Multiple tool outputs are aggregated into a coherent evidence package (each tool writes its own file; combining them is left to the writer)

### US-094: Window-Based Evidence Management [FEAT-009]

**As a** compliance manager collecting quarterly evidence,
**I want** evidence organized by collection window (e.g., "2026-Q1")
**so that** I maintain distinct evidence sets for each audit period.

**Acceptance Criteria:**

- [x] Evidence is organized in `evidence/<task-id>/<window>/` directories
- [x] Multiple windows can coexist for the same task (run by hand)
- [x] Each window tracks: collection date, format, validation status
- [x] Previous windows are preserved when generating new evidence

### US-095: Limit Tool Calls [FEAT-009]

**As an** operator,
**I want to** limit how many tools one task may run
**so that** a run over many tasks stays short.

**Acceptance Criteria:**


- [x] The limit is `evidence.generation.max_tool_calls` (default: 50), for each task (`TestGenerate_NamesToolsThatFailedOrWereNotRun`)

---

## Edge Cases and Error Handling

- A model is never called, so no model key or service can be missing
- Assembled prompt written but never consumed: the evidence file simply does not
  appear; `grctool evidence evaluate` reports the task as having no evidence
- Evidence task has no related controls or policies: The prompt is assembled from the task description and guidance alone
- Tool data collection partially fails: The outputs there are stay; the failed tools are named in the output and in the instructions
- Duplicate generation for same window: The files are replaced and the command says so. Evidence files of the window are not touched

---

## Success Metrics

| Metric | Target | Status |
|--------|--------|--------|
| Assembly time (single task) | < 60 seconds without slow tools | Not measured |

---

## Dependencies

- **FEAT-005**: Configuration (output settings). GRCTool does not require a Claude API key or model parameters.
- **FEAT-007**: Synced data (evidence tasks, controls, policies for context)
- **FEAT-008**: Tool framework (infrastructure data collection)
- Narrative synthesis is not a GRCTool call to the Claude API or any model API. A human or external agent writes it from the assembled prompt.

---

## Out of Scope

- Calling any model
- Evidence version control beyond git (no built-in versioning system)
- Real-time evidence generation triggered by infrastructure changes
- Collaborative evidence editing or co-authoring
- Evidence written by GRCTool itself (decided against, hx-c912ba38)

---

## Traceability

### Related Artifacts
- **Parent PRD Section**: Core Capabilities — Evidence prompts; Audit Workflow Overview
- **Implementation**: `internal/evidence/`, `internal/services/evidence.go`, `internal/services/evidence/`, `cmd/evidence.go`

### Feature Dependencies
- **Depends On**: FEAT-005 (config), FEAT-007 (synced data), FEAT-008 (tools)
- **Depended By**: FEAT-010 (submission of generated evidence)

---
*Backfill spec: documents functionality that is already implemented in the codebase.*
