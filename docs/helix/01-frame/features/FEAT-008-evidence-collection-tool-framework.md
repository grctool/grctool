---
title: "FEAT-008: Evidence Collection Tool Framework"
phase: "01-frame"
category: "features"
tags: ["tools", "terraform", "github", "google-workspace", "evidence-collection", "backfill"]
related: ["FEAT-005", "FEAT-007", "FEAT-009", "FEAT-013", "prd"]
status: "Implemented"
priority: "P0"
created: 2026-04-01
updated: 2026-04-01
backfill: true
---

# FEAT-008: Evidence Collection Tool Framework

## Status

| Field | Value |
|-------|-------|
| Status | Implemented |
| Priority | P0 |
| Implementation | `internal/tools/`, `cmd/tool*.go` |

---

## Overview

GRCTool has a registry of 31 tools that extract compliance-relevant data from infrastructure systems and prepare it for evidence. 25 of them have a command of their own: 19 under `grctool tool` and 6 under `grctool tool-management`. The other 6 are only reached by name, from a schedule or from `--tools`. Each tool encodes domain knowledge about a specific data source (Terraform, GitHub, Google Workspace) or compliance analysis task (relationship mapping, summary generation, prompt assembly). Tools are how an evidence package gathers evidence from upstream sources (FEAT-013): they do not define what the auditor asked for. The command that maintains those mappings and extends the local task set, `grctool request`, is an operator command over the master index. It is not a member of this registry. `grctool evidence update` runs tools from this registry for tasks missing the current window. That command is not a member of the registry either. Tools are invocable individually via the CLI or orchestrated by the evidence generation pipeline.

## Problem Statement

Compliance evidence collection requires extracting data from diverse infrastructure systems — Terraform configurations, GitHub repositories, Google Workspace documents — and interpreting that data through a compliance lens. Each system has its own API, authentication, data format, and relevant security attributes. Without specialized tools, compliance teams either write one-off scripts (unmaintainable, inconsistent) or manually collect screenshots and exports (slow, error-prone, non-repeatable). A standardized tool framework enables consistent, automated, auditable evidence collection across all infrastructure systems.

---

## Requirements

### Functional Requirements

- FR-001: Tool registry with dynamic registration and lookup by name
- FR-002: Standardized tool interface: `Execute(ctx, request) → (output, source, error)`
- FR-003: CLI invocation via `grctool tool <name> [flags]`, or `grctool tool-management <name>` for the management tools. `internal/tools/commands.go` is the one list of these commands; guides and prompts take them from there
- FR-004: Tool discovery via `grctool tool --help` for the commands, and `grctool tool list` for every registered name with its command, if it has one
- FR-005: Per-tool help text with usage and supported flags. Examples are in the CLI reference
- FR-006: Tool isolation — a failed tool is named and never counted as evidence. `evidence generate --with-tool-data` and `evidence-generator` go on with the other tools; `evidence update` stops that task and goes on with the next one
- FR-007: Structured output from tools suitable for AI consumption
- FR-008: Evidence source metadata attached to tool outputs (what was read, when, and figures about the result)
- FR-009: A report says what it could not read. No match is an empty result that says so; a source that could not be read at all is an error

#### Terraform Tools (8)
- FR-T01: `terraform-scanner` — resources and their configuration, selected by type, pattern or control
- FR-T02: `terraform-hcl-parser` — modules, dependencies, topology and a fixed list of security checks with their SOC 2 controls. The report names the checks, the values it could not decide and what it could not read
- FR-T03: `atmos-stack-analyzer` — Atmos stack files: differences between environments, and the same checks on the components' code. Imports are not followed
- FR-T04: `terraform-security-analyzer` (registry only) — the earlier name of `terraform-hcl-parser`
- FR-T05: `terraform_analyzer` (registry only) — the scan behind `terraform-scanner`, also for modules and data sources
- FR-T06: `terraform-security-indexer` (registry only) — resource index by security attribute; `grctool terraform-index` is its command
- FR-T07: `terraform-evidence-query` (registry only) — finds resources for a question by keywords. It calls no model
- FR-T08: `terraform_snippets` (registry only) — suggestions for code to write; not evidence

#### GitHub Tools (7)
- FR-G01: `github-permissions` — repository access controls, collaborators, teams
- FR-G02: `github-security-features` — Dependabot, SAST, secret scanning configuration
- FR-G03: `github-workflow-analyzer` — CI/CD workflow security, deployment controls, approval processes
- FR-G04: `github-review-analyzer` — pull request review compliance, approval patterns
- FR-G05: `github-deployment-access` — environment protection rules and deployment controls
- FR-G06: `github-enhanced` (registry only) — repository search with date filtering
- FR-G07: `github-searcher` — search GitHub repository for security-related issues, pull requests, and discussions

#### Google Workspace Tool (1)
- FR-W01: `google-workspace` (preview) — the listing of a Drive folder, the text of a Doc, one range of a Sheet, or the questions and response count of a Form. Permissions, sharing settings, editors, revision history and form answers are not read

#### Evidence Analysis Tools (6)
- FR-A01: `evidence-task-details` — retrieve task requirements, guidance, and metadata
- FR-A02: `evidence-task-list` — list and filter evidence tasks programmatically
- FR-A03: `evidence-relationships` — map relationships between tasks, controls, and policies
- FR-A04: `control-summary-generator` — template-based control summaries (prompt-as-data pattern)
- FR-A05: `policy-summary-generator` — template-based policy summaries
- FR-A06: `prompt-assembler` — comprehensive prompt generation with context and examples

#### Evidence Management Tools (5)
All but `evidence-writer` are commands under `grctool tool-management`.
- FR-M01: `evidence-generator` — runs the tools given to it and joins their reports. No model is called; an external writer turns the result into a narrative
- FR-M02: `evidence-validator` — checks the text of evidence files; the score counts the issues found and does not judge sufficiency
- FR-M03: `evidence-writer` — evidence file writing with window management
- FR-M04: `storage-read` — path-safe file reading with format auto-detection
- FR-M05: `storage-write` — path-safe file writing with directory management

#### Utility Tools (4)
- FR-U01: `name-generator` — filesystem-friendly naming for entities
- FR-U02: `grctool-run` (`tool-management`) — execute allowlisted grctool commands with structured output
- FR-U03: `tugboat-sync-wrapper`, command `tool-management tugboat-sync` — the same sync as `grctool sync` with structured output and selective resources
- FR-U04: `docs-reader` — documentation search with keyword relevance scoring

### Non-Functional Requirements

- **Performance**: Tool queries against indexed data return in < 100ms; full analysis tools complete within 30 seconds
- **Security**: GitHub tokens and Google credentials are never included in tool output; tool execution respects API rate limits
- **Reliability**: Individual tool failures are contained — one tool's error does not prevent other tools from executing
- **Extensibility**: New tools can be added by implementing the tool interface and registering in the registry

---

## User Stories

### US-081: Discover Available Tools [FEAT-008]

**As a** compliance engineer,
**I want to** see all available evidence collection tools and their purposes
**so that** I know what automated evidence collection is available.

**Acceptance Criteria:**

- [x] `grctool tool --help` lists the tools that run under `grctool tool`; `grctool tool list` names every registered tool with its command and description
- [x] Each tool has `--help` with usage and supported flags; the CLI reference has the examples
- [x] Tools are grouped by category in help output

### US-082: Collect Terraform Security Evidence [FEAT-008]

**As a** security engineer,
**I want to** analyze Terraform configurations for security evidence
**so that** I can prove infrastructure compliance controls are implemented.

**Acceptance Criteria:**

- [x] `terraform-scanner` applies every selection: resource types, pattern, control, number of results
- [x] `terraform-hcl-parser` maps its findings to SOC 2 controls and names the checks it ran
- [x] `terraform-index query` finds resources by control or security attribute
- [x] Configurable scan paths and include/exclude patterns
- [x] Output includes resource names, security attributes, and control mappings

### US-083: Collect GitHub Security Evidence [FEAT-008]

**As a** compliance manager,
**I want to** extract repository access controls, workflow security, and review compliance from GitHub
**so that** I can demonstrate code change management and access control evidence.

**Acceptance Criteria:**

- [x] `github-permissions` extracts collaborators, teams, and branch protection rules
- [x] `github-security-features` reports on Dependabot, SAST, and secret scanning configuration
- [x] `github-workflow-analyzer` analyzes CI/CD workflows for security controls and approval processes
- [x] `github-review-analyzer` reports on pull request review patterns and compliance
- [x] `github-deployment-access` extracts environment protection rules
- [x] Rate limiting respects GitHub API limits (30 req/min for search)

### US-084: Collect Google Workspace Evidence [FEAT-008]

**As a** compliance manager,
**I want to** extract evidence from Google Drive, Docs, Sheets, and Forms
**so that** I can show policy documents and review records.

**Acceptance Criteria:**

- [x] `google-workspace` reads name, type, owner, size and times of a Drive file, and lists a folder up to `--max-results`. The report says when there are more files
- [x] Reads the paragraphs of a Doc, one range of a Sheet, and the questions of a Form with the number of its responses. It names what it left out, and gives no creation or modification time unless Drive reported one
- [x] Service account authentication via `GOOGLE_APPLICATION_CREDENTIALS`
- [ ] Sharing settings and permissions of files, folders and shared drives (not read; `shared_drive_id` in the configuration has no effect on this tool)

### US-085: Map Evidence Relationships [FEAT-008]

**As a** compliance manager,
**I want to** see how evidence tasks, controls, and policies relate to each other
**so that** I understand evidence coverage and control gaps.

**Acceptance Criteria:**

- [x] `evidence-relationships` maps tasks → controls → policies with configurable depth
- [x] `evidence-task-list` supports filtering by status, framework, priority, assignee, category, complexity
- [x] `evidence-task-details` provides complete task requirements, guidance, and metadata
- [x] Relationship data includes reference IDs for cross-navigation

### US-086: Generate Evidence Collection Prompts [FEAT-008]

**As a** the AI evidence generation pipeline,
**I want** assembled prompts that combine task requirements, control context, policy references, and tool outputs
**so that** I can generate comprehensive, contextualized evidence.

**Acceptance Criteria:**

- [x] `prompt-assembler` generates prompts combining task description, guidance, related controls, and related policies. Every command it names can be run as written
- [x] `control-summary-generator` and `policy-summary-generator` produce focused summaries using template-based approach (no AI API calls)
- [x] Prompts include template variable substitutions for organization-specific content
- [x] Output is structured JSON suitable for AI model consumption

---

## Edge Cases and Error Handling

- Missing Terraform files at configured paths: the tool fails and names the paths. An empty report would look like a finding
- GitHub API rate limit exceeded: up to two retries. The report then names what could not be read; the tool fails if the main answer is missing
- Google service account lacks permissions: Clear error message identifying the missing scope
- Tool produces empty output: Logged as warning; does not block evidence generation pipeline
- Concurrent tool execution: Tools are stateless and safe for parallel execution

---

## Success Metrics

| Metric | Target | Status |
|--------|--------|--------|
| Tool count | 31 registered tools, 25 with a command | Met |
| Infrastructure coverage | Terraform, GitHub, Google Workspace | Met |
| Tool isolation | Zero cross-tool failure propagation | Met |
| Query performance | < 100ms for indexed queries | Met |
| API rate compliance | Zero rate limit violations in normal operation | Met |

---

## Dependencies

- **FEAT-005**: Configuration (tool-specific settings, scan paths, API tokens)
- **FEAT-006**: Authentication (GitHub and Google Workspace credentials)
- **FEAT-007**: Synced data (evidence tasks, controls, policies for analysis tools)
- **Terraform**: HCL configuration files in configured scan paths
- **GitHub API**: REST API for repository data (optional)
- **Google Workspace API**: Drive, Docs, Sheets, Forms APIs (optional)

---

## Out of Scope

- AWS Config or CloudTrail evidence collection
- Azure compliance evidence collection
- Custom tool development SDK or plugin API
- Tool execution scheduling or automation (see FEAT-003)
- Real-time infrastructure monitoring

---

## Traceability

### Related Artifacts
- **Parent PRD Section**: Core Capabilities — Technology Integration; Tool Discovery
- **Implementation**: `internal/tools/`, `cmd/tool*.go`, `cmd/tool_run.go`

### Feature Dependencies
- **Depends On**: FEAT-005 (configuration), FEAT-006 (authentication), FEAT-007 (synced data)
- **Depended By**: FEAT-009 (evidence generation orchestrates tools)

---
*Backfill spec: documents functionality that is already implemented in the codebase.*
