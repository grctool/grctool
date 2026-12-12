---
title: "FEAT-009: AI-Powered Evidence Generation"
phase: "01-frame"
category: "features"
tags: ["evidence", "ai", "claude", "generation", "prompt-as-data", "backfill"]
related: ["FEAT-008", "FEAT-010", "FEAT-007", "prd"]
status: "Partially Implemented"
priority: "P0"
created: 2026-04-01
updated: 2026-09-21
backfill: true
---

# FEAT-009: AI-Powered Evidence Generation

## Status

| Field | Value |
|-------|-------|
| Status | Partially Implemented — prompt assembly ships; automated API synthesis does not |
| Priority | P0 |
| Implementation | `internal/evidence/`, `internal/services/evidence.go`, `internal/services/evidence/`, `cmd/evidence.go` |

---

## Overview

GRCTool assembles rich, structured prompts for compliance evidence generation from
tool outputs, synced compliance data, and organizational context. The pipeline
follows a multi-phase approach: context assembly from synced data, data collection
from infrastructure tools, and prompt assembly using a "prompt-as-data" pattern,
followed by quality validation of the resulting evidence. Generated evidence
includes reasoning and source attribution for auditability.

**Synthesis is performed by an external agent, not by GRCTool.** The tool writes
an assembled prompt, instructions, a template, and the collected tool data to
disk; a human or an AI coding agent (such as Claude Code) reads those and writes
the evidence back. GRCTool makes no LLM API calls: there is no Anthropic SDK in
`go.mod`, no `evidence.claude` configuration struct, and no request to any model
endpoint anywhere in the codebase.

Whether to add first-party API synthesis is an open product decision, tracked as
bead hx-c912ba38 and recorded under Out of Scope below. This spec describes what
ships today; it was corrected on 2026-08-28 after an alignment review found it
asserting API behavior the product does not have.

The summary stored on an evidence package (FEAT-013) is not this pipeline's
model call. GRCTool can assemble a source-attributed summary from tool output.
When that summary needs a prose narrative, a human or external agent writes it
from the assembled prompt. The package still keeps the collection timestamp and
the schedule period whether or not a narrative is added.

The auditor-facing response is not `grctool evidence generate --all`. That
command writes one task's files. `grctool evidence package` (FEAT-013) is the
command that annotates the request list and zips one folder per requested
item around those files.

## Problem Statement

Even with automated tool data, converting raw infrastructure outputs into auditor-ready evidence narratives requires domain expertise and significant writing effort. Compliance engineers spend hours per evidence task translating Terraform configs, GitHub permission matrices, and workflow analyses into structured evidence that addresses specific control requirements. AI can automate this synthesis — but only if given rich, structured context about the task requirements, related controls, applicable policies, and available tool outputs. The evidence generation pipeline must be transparent (reasoning visible), traceable (sources cited), and reviewable (human approval before submission).

---

## Requirements

### Functional Requirements

- FR-001: Generate evidence for a single task via `grctool evidence generate <task-id>`
- FR-002: Bulk generation via `grctool evidence generate --all`
- FR-003: Multi-phase pipeline: context → data collection → prompt assembly → output. The pipeline ends at prompt assembly; a human or external agent writes the narrative.
- FR-004: Context includes: task description, guidance, related controls, related policies, template variables
- FR-005: Optional tool data collection (`--with-tool-data`) executing relevant tools for the task
- FR-006: Prompt-as-data pattern — tools produce structured JSON; prompt assembler creates AI input
- FR-007: *(not implemented)* Claude AI model configurable (model, max_tokens, temperature) via `.grctool.yaml` — requires first-party API synthesis; see hx-c912ba38
- FR-008: Multiple output formats: CSV (tabular evidence), Markdown (narrative evidence)
- FR-009: Evidence includes reasoning and source attribution sections
- FR-010: Window-based evidence management (e.g., "2026-Q1") for rolling collection
- FR-011: Evidence stored locally in `evidence/<task-id>/<window>/` directory structure
- FR-012: Collection plan generation for multi-source evidence tasks

### Non-Functional Requirements

- **Performance**: Single evidence generation completes within 60 seconds (AI response time dependent)
- **Quality**: ≥80% of generated evidence accepted after single human review
- **Security**: *(not applicable while synthesis is external)* GRCTool holds no model API key. Should first-party synthesis be added, the key must come from an environment variable and never be logged — the logging layer's credential redaction (`internal/logger/redact.go`) already covers `sk-ant-` shaped tokens
- **Reliability**: Tool failures during data collection do not block evidence generation; partial data produces partial evidence with warnings
- **Auditability**: All generated evidence includes reasoning chain and source references

---

## User Stories

### US-091: Generate Evidence for a Task [FEAT-009]

**As a** compliance manager,
**I want to** generate evidence for a specific evidence task using AI
**so that** I get audit-ready evidence without manually writing narratives.

**Acceptance Criteria:**

- [ ] `grctool evidence generate ET-0001` generates evidence for the specified task (not by itself: it writes the prompt, instructions and template; a person or agent writes the evidence and saves it with `grctool tool evidence-writer`)
- [ ] Generated evidence addresses the task's requirements and guidance (depends on the person or agent who writes it; not checked by a test)
- [ ] Evidence references related controls and policies by name and ID (depends on the person or agent who writes it)
- [ ] Output includes a reasoning section explaining how evidence supports the control (depends on the person or agent who writes it)
- [x] Evidence is saved to `evidence/ET-0001/<window>/` in the configured format (`TestFEAT009_GenerateAndUpdateShareOneLayout`)

### US-092: Bulk Evidence Generation [FEAT-009]

**As a** compliance manager preparing for an audit,
**I want to** generate evidence for all pending tasks at once
**so that** I can prepare for the audit in a single operation.

**Acceptance Criteria:**

- [x] `grctool evidence generate --all` processes all evidence tasks (run by hand on two tasks; `TestProcessBulkEvidenceGeneration` is skipped)
- [x] Progress reporting shows which tasks are being processed (run by hand)
- [ ] Individual task failures do not block remaining tasks (not tested: `TestProcessBulkEvidenceGeneration` is skipped)
- [x] Summary report shows success/failure counts and any errors (successful tasks only, run by hand)

### US-093: Evidence with Tool Data [FEAT-009]

**As a** security engineer,
**I want** evidence generation to incorporate live infrastructure data
**so that** evidence reflects current infrastructure state, not just policy descriptions.

**Acceptance Criteria:**

- [x] `--with-tool-data` flag triggers relevant tool execution before AI generation (run by hand on a Terraform task)
- [x] Tool outputs are included in the prompt context (saved in `.context/tool_outputs/` beside the prompt, not copied into it; run by hand)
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

### US-095: Configure AI Model Parameters [FEAT-009]

**As a** an advanced user,
**I want to** configure the AI model, token limits, and temperature
**so that** I can tune evidence generation for quality vs. cost.

**Acceptance Criteria:**

> The `evidence.claude.*` settings criteria were removed: the product decided against GRCTool calling a model API.

- [x] Max tool calls configurable via `evidence.generation.max_tool_calls` (default: 50)

---

## Edge Cases and Error Handling

- *(These two apply only if first-party API synthesis is added; see hx-c912ba38.)*
  Claude API unavailable: Fail with clear error; do not produce partial evidence.
  API key missing or invalid: Fail before prompt assembly with configuration guidance
- Assembled prompt written but never consumed: the evidence file simply does not
  appear; `grctool evidence evaluate` reports the task as having no evidence
- Evidence task has no related controls or policies: Generate evidence from task description and guidance alone; warn about missing context
- Tool data collection partially fails: Include available tool outputs; note missing sources in evidence
- Generated evidence exceeds format limits: Truncation with "continued in next section" markers
- Duplicate generation for same window: Overwrite with warning; previous version not preserved (git tracks history)

---

## Success Metrics

| Metric | Target | Status |
|--------|--------|--------|
| Generation success rate | ≥80% without manual intervention | Not measured |
| Evidence acceptance rate | ≥90% after single review | Not measured |
| Generation time (single task) | < 60 seconds | Not measured |
| Source attribution | 100% of evidence includes sources | Not measured |
| Reasoning transparency | 100% of evidence includes reasoning | Not measured |

---

## Dependencies

- **FEAT-005**: Configuration (output settings). GRCTool does not require a Claude API key or model parameters.
- **FEAT-007**: Synced data (evidence tasks, controls, policies for context)
- **FEAT-008**: Tool framework (infrastructure data collection)
- Narrative synthesis is not a GRCTool call to the Claude API or any model API. A human or external agent writes it from the assembled prompt.

---

## Out of Scope

- Multi-model support (only Claude AI; no OpenAI/Gemini integration)
- Evidence version control beyond git (no built-in versioning system)
- Real-time evidence generation triggered by infrastructure changes
- Collaborative evidence editing or co-authoring
- First-party LLM API synthesis (open product decision hx-c912ba38; GRCTool currently assembles prompts only)
- Evidence generation without assembled context (fully manual evidence with no prompt package)

---

## Traceability

### Related Artifacts
- **Parent PRD Section**: Core Capabilities — AI-Powered Evidence Generation; Agentic Workflow
- **Implementation**: `internal/evidence/`, `internal/services/evidence.go`, `internal/services/evidence/`, `cmd/evidence.go`

### Feature Dependencies
- **Depends On**: FEAT-005 (config), FEAT-007 (synced data), FEAT-008 (tools)
- **Depended By**: FEAT-010 (submission of generated evidence)

---
*Backfill spec: documents functionality that is already implemented in the codebase.*
