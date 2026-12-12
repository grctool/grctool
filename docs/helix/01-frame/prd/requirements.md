---
title: "Product Requirements and Vision"
phase: "01-frame"
category: "requirements"
tags: ["product", "vision", "goals", "compliance", "grctool"]
related: ["user-stories", "compliance-requirements", "security-requirements"]
created: 2025-01-10
updated: 2026-12-12
helix_mapping: "Consolidated from 00-Overview/product-overview.md"
---

# Product Requirements and Vision

## Product Summary

**GRCTool** is a governance, risk, and compliance (GRC) command-line application that **owns the compliance system of record** as local files. It works with every provider disconnected. It collects evidence from infrastructure, assembles the prompts a person or outside agent writes evidence from, and packages the answer to an auditor's request list. Tugboat Logic, AccountableHQ, and Google Drive are optional providers GRCTool syncs with — none of them is the authority.

## Current Product Boundary

As of v0.1.0, GRCTool's primary purpose is **ownership of the compliance
system of record**, not mirroring an external one. The local filesystem holds
the authoritative record; external platforms hold copies. Policies, controls,
evidence tasks and auditor requests can be written locally, and an evidence
package can be built, without any provider.

Startup registers the factories of the Tugboat Logic, AccountableHQ and Google
Drive providers (`internal/providers/register`, called from `cmd/root.go` before
`InitGlobalRegistry`). `grctool provider status` reports those that are
configured.

**Previews.** Evidence upload to and download from Tugboat Logic, AccountableHQ
sync and Google Drive sync have only been tested against fake servers, never
against the real services. They are called implemented below in that sense only.

Requirements below are current-product requirements unless explicitly marked
roadmap. Part of the current product:

- Append-only native-ID allocation via reference ledgers (atomic persistence)
- Audit-period lifecycle state machine and scheduler (FEAT-003). `schedule
  status` flags policy reviews and overdue control tests. Schedules are
  periodic, event-driven, or manual. `lifecycle status` filters by period,
  framework and state and prints completion. `schedule run` takes `--schedule`,
  `--parallel` and `--dry-run`
- Auditor requests, their coverage, and evidence packages that answer them
  (FEAT-013)

The items that remain roadmap are:

- Interactive adjudication of conflicts that automatic strategies cannot settle
- Multi-framework control models beyond currently supported frameworks

GRCTool calling a model API itself is not on the roadmap; it was decided against
(FEAT-009). A person or external agent writes the evidence.

## GRCTool as System of Record

### Ownership, Not Mirroring

GRCTool owns an organization's GRC data. Policies, controls, control mappings,
and evidence tasks are first-class entities owned and managed by GRCTool, not
cached copies of a remote system. Provider records are reconciled *into* the
master index against GRCTool-native identifiers; they do not define it.

### Master Index

GRCTool provides the **master index**: the canonical registry of all compliance
artifacts. Every policy, control, control mapping, and evidence task has a
GRCTool-native identifier and lifecycle, independent of any external platform.
Provider-native identifiers are recorded as external IDs against that entity,
which is what makes the same artifact resolvable across several providers at
once. The master index is the single source of truth that all integrations read
from and write to. External systems may hold copies, but GRCTool is
authoritative.

### Bidirectional Integration Architecture

Integration points with external systems — Tugboat Logic, AccountableHQ, Google
Drive, GitHub, Terraform — are **bidirectional** where the provider supports
writes. Each provider declares its capabilities, and the sync orchestrator
honors them: Tugboat documents are read-only and evidence files are uploaded
separately (preview); AccountableHQ and Google Drive accept writes (preview);
GitHub and Terraform are only read. No provider is the upstream source of truth.
The integration model follows a hub-and-spoke pattern with the master index at
the hub:

- **Inbound**: Import policies, controls and evidence tasks from a provider, or policies and controls from JSON files, into the master index.
- **Outbound**: Publish policies, controls and evidence tasks to AccountableHQ or Google Drive, and upload evidence to Tugboat Logic (all previews).
- **Sync**: Reconciliation with conflict detection and resolution for AccountableHQ and Google Drive (previews).

### Data Sovereignty

Organizations own their compliance data locally. GRCTool stores synced
artifacts, control data, prompts, and evidence outputs on the local filesystem
in human-readable formats (JSON, YAML, Markdown), version-controlled via git.
Cloud platforms receive data selectively — organizations choose what to sync,
when to sync, and where to sync it. There is no platform lock-in: the local
master index is complete and self-contained, and any provider can be
disconnected without loss of the compliance record.

### Extensibility: Plugin-Based Integrations

GRCTool supports a plugin-based integration architecture for connecting to new compliance platforms. New providers register a factory with the provider registry and are activated through configuration; no core change is required. Each integration implements a standard adapter interface (aligned with ADR-006, hexagonal architecture) covering:

- **Import adapter**: Pull artifacts from the external system into the master index.
- **Export adapter**: Push artifacts and evidence from the master index to the external system.
- **Sync adapter**: Bidirectional reconciliation with conflict resolution.

This enables organizations to adopt GRCTool regardless of their current GRC platform, and to migrate between platforms without losing compliance data or history.

---

## Evidence Packages for an Audit

An audit is supported by **evidence packages**, not by a separate report
product and not by the raw task list a provider happened to ship.

Auditors ask for lists of things. Evidence tasks that a provider such as Tugboat
ships can be a useful start, but they are not needed, and they routinely do not
match that list. GRCTool's job is to close the gap quickly: map what already
exists, add what does not, collect from the systems that actually hold the
evidence, summarize it, and show when it was collected relative to that
evidence's own schedule.

### Requirements

1. **Auditor request list.** An operator can record, for an audit period, the
   list of things the auditor asked for. The list is local. It is not a
   provider payload.
2. **Map.** Each request maps to zero or more evidence tasks already in the
   master index, including tasks synced from Tugboat. `grctool request coverage`
   shows which requests have no task (uncovered), which are mapped but have no
   evidence in the window, which are partly covered and which of their tasks
   still lack evidence, which are covered, and which existing tasks do not serve any request.
3. **Augment.** Where the request is not covered, the operator can add or
   adjust evidence tasks in the master index without waiting for the provider
   to create them. New tasks get GRCTool-native IDs from the ledgers.
   Augmentation does not push documents back to Tugboat.
4. **Collect from upstream.** Covered tasks are collected from the systems
   that hold the evidence (Terraform, GitHub, Google Workspace, and the other
   FEAT-008 tools), not by re-typing a provider's task text.
5. **Summarize.** Each collection by `evidence update` stores a summary of what
   was gathered, with the tool and source attribution. Evidence that a schedule
   run collected or that was added by hand has no stored summary; the package
   then says "no summary stored for" the window. Narrative synthesis, when needed, stays with a human or
   external agent (FEAT-009). GRCTool does not call a model API to invent the
   summary.
6. **Time against the schedule.** Every collection is recorded with the time
   it ran and the schedule period it satisfies — the task's collection
   interval and the scheduled window (FEAT-003). A package shows coverage
   over those periods, not one undated dump.

The operator command for the request list, the mappings, and local task
additions is `grctool request`. It is local. It is not one of the collection
tools, and it is not `grctool evidence map` (that command relates tasks,
controls, and policies).

The operator command that brings collection current is `grctool evidence
update`. It selects tasks mapped to the audit period that have no evidence
in the current collection window, captures those from the FEAT-008 tools
already mapped to the task, records the summary and the window, and
evaluates the evidence. Tasks that are already current are skipped.
Evaluation does not submit, and it does not call a model API.

The response to the list is `grctool evidence package`. It writes the request
list with one added column, `included_summary`, and a zip with one folder per
requested item. The folder holds a description and a copy of the raw evidence
already collected for the mapped tasks. It does not collect, evaluate, or
call a model. It uses the per-task files and, where they exist, the stored
summary and the evaluation score. A missing one is said in the package.

### Explicitly not this requirement

- A separate "audit report" artifact that replaces the evidence package.
- Treating the Tugboat task list as the auditor's ask.
- Bidirectional document push to Tugboat.
- First-party LLM API synthesis.

## Core Problem Statement

Manual compliance evidence collection is:
- **Slow and time-consuming**: Hours spent gathering data from multiple sources
- **Error-prone**: Human mistakes in data collection and formatting
- **Scattered**: Information spread across tools, documentation, and systems
- **Difficult to maintain**: Keeping alignment between policies, controls, and evidence
- **Hard to coordinate**: Evidence requests and auditor questions bounce between teams without a shared workflow

## Solution Architecture

GRCTool provides:
- **A local master index** of policies, controls, and evidence tasks, with GRCTool-native IDs as primary keys
- **Provider sync** with Tugboat Logic (documents read-only), and as previews tested only against fake servers: Tugboat evidence upload and download, AccountableHQ, and Google Drive. A registry takes additional providers
- **Evidence prompt assembly** — GRCTool writes structured prompts and context; a human or external agent writes the narrative
- **Infrastructure-aware analysis** with Terraform and GitHub integration
- **Relationship mapping** between policies, controls, and evidence tasks
- **Traceable outputs** with source attribution
- **Audit preparation from request to package** — record requests, map them to tasks, collect, score, and package

## Audit Workflow Overview

GRCTool does part of this flow. The rest is work people do outside the program.

| Step | What GRCTool does | What people do outside it |
|------|-------------------|---------------------------|
| **Intake** | Records auditor requests and maps them to evidence tasks (`request`) | Receive the requests and decide who owns each |
| **Collect** | Runs evidence tools and assembles prompts and context (`evidence update`, `evidence generate`) | Write narratives and add evidence by hand |
| **Review** | Scores evidence and shows the score and the next command (`evidence evaluate`, `evidence review`) | Route it for approval, redact it, and approve it |
| **Package** | Writes the annotated list and the zip (`evidence package`) | Check the package and hand it over |
| **Respond** | Takes a follow-up as a new request, if someone adds it | Track follow-ups and answer the auditor |

GRCTool has no approval queue, no redaction and no follow-up tracking. Nothing
waits for an approval: `evidence submit` and `evidence package` run when they
are called.

## Key Workflows

- **Evidence intake and triage**: Record audit requests and map them to tasks. Ownership and follow-up stay with people.
- **Evidence collection**: Pull data from systems and assemble the context that evidence is written from.
- **Review**: GRCTool scores the evidence. People review, redact and approve it outside the program.
- **Auditor handoff**: Package the evidence per request. People hand it over and answer questions.

## Target Audience

### Primary Users

#### Compliance Managers
- **Need**: Quarterly SOC 2 evidence with minimal manual effort
- **Benefits**: Guided, repeatable evidence generation process
- **Use Cases**: Audit preparation, evidence review

#### Security Engineers
- **Need**: Prove control implementations with technical evidence
- **Benefits**: Automated extraction from Terraform and GitHub workflows
- **Use Cases**: Security control validation, infrastructure compliance

#### DevOps/Site Reliability Engineers
- **Need**: Validate infrastructure settings tied to compliance controls
- **Benefits**: Direct integration with existing infrastructure-as-code
- **Use Cases**: IAM validation, network security verification, encryption compliance

### Secondary Users

#### Auditors (External)
- **Benefits**: Structured, traceable outputs with clear reasoning
- **Value**: Faster audit processes with comprehensive documentation

#### Engineering Managers
- **Benefits**: Oversight of compliance status and evidence quality
- **Value**: Visibility of gaps, deadlines and scores

## Key Features

### Core Capabilities
- **Automated Browser Authentication** - Safari-based login with automatic cookie extraction (macOS)
- **Master-index sync** - Pull and (where the provider allows) push policies, controls, and evidence tasks through registered providers. Writes to a provider are previews
- **Evidence prompts** - Assemble task context, tool output, and source attribution for a human or external agent to write evidence from
- **Evidence Analysis** - Maps relationships between evidence tasks, controls, and policies
- **Security Control Mapping** - Automated mapping of infrastructure to compliance controls
- **CSV and Markdown evidence** - `evidence generate --format` sets the format the prompt asks the writer for. The command writes the prompt, not the evidence
- **Local Data Storage** - JSON-based storage for offline access and analysis
- **Audit handoffs** - Requests, coverage, scores and packages are kept locally. Ownership, approval, redaction and follow-ups are handled by people outside the program

### Technology Integration
- **Terraform Analysis** for infrastructure compliance
- **GitHub Workflow Validation** for process compliance
- **SOC 2 Control Mapping** with built-in frameworks
- **Infrastructure-as-Code Awareness** for modern cloud environments

## Success Metrics

These are targets. None has been measured on a real audit.

### Operational Excellence
- **Sync reliability**: >99% success rate
- **Evidence generation**: ≥80% success rate without manual intervention
- **Test coverage**: ≥80% for core packages with comprehensive CI/CD

### User Value
- **Time savings**: ≥60% reduction in manual evidence preparation time
- **Quality improvement**: ≥90% of generated evidence accepted after single review
- **Audit efficiency**: Time-to-audit-readiness reduced from days to hours
- **Audit response time**: Follow-up questions answered within one business day when evidence is available

### Technical Performance
- **Response time**: CLI commands complete within seconds
- **Resource efficiency**: Minimal memory and CPU usage
- **Reliability**: Deterministic behavior across environments

## Competitive Landscape

### Current Alternatives

#### Manual Processes
- **Tugboat Logic UI**: Manual evidence upload and management
- **Spreadsheet-based**: Custom Excel/Google Sheets workflows
- **Document-centric**: Word documents and file sharing

#### Commercial Solutions
- **Enterprise GRC platforms**: Heavy, expensive, slow to customize
- **Compliance automation tools**: Limited infrastructure integration
- **Custom scripts**: Organization-specific, unmaintainable solutions

### GRCTool Differentiators

#### Open and Extensible
- **Open source architecture** allows customization and contribution
- **CLI-native approach** integrates with existing developer workflows
- **Extensible tool system** for organization-specific evidence collection

#### Infrastructure-Aware
- **Native Terraform integration** understands modern infrastructure
- **GitHub workflow analysis** for DevOps process compliance
- **Cloud-native understanding** of modern security architectures

#### AI-Assisted
- **Context-aware evidence generation** using domain knowledge
- **Reasoning transparency** for audit and review processes
- **Continuous improvement** through feedback and iteration

#### Developer-Focused
- **Command-line interface** for automation and scripting
- **Configuration-as-code** for version control and reproducibility
- **Comprehensive testing** for reliability and confidence

## Risk Assessment and Mitigation

### Technical Risks

#### API Dependency Risk
- **Risk**: Tugboat Logic API changes could break functionality
- **Mitigation**: VCR-backed testing, adaptable client parsing, version compatibility

#### Platform Dependency Risk
- **Risk**: macOS-only authentication limits adoption
- **Mitigation**: Document manual authentication alternatives, plan cross-platform auth

#### AI Quality Risk
- **Risk**: Narratives written by an external agent may vary in quality or relevance
- **Mitigation**: Source attribution, automated scoring, human review before use

### Business Risks

#### Credential Security Risk
- **Risk**: Authentication credentials could be compromised
- **Mitigation**: Browser-based auth, secret redaction, no credential storage in code

#### Compliance Risk
- **Risk**: Generated evidence might not meet audit requirements
- **Mitigation**: Transparency in reasoning, source attribution, manual review processes

#### Adoption Risk
- **Risk**: Teams might not adopt CLI-based workflow
- **Mitigation**: Clear documentation, training materials, gradual rollout

## Future Vision

### Short-term Goals (before v1.0)
- **Trials against real services** for the previews: Tugboat upload and download, AccountableHQ, Google Drive
- **Complete documentation** and user guides

Evidence upload, structured logging, batch generation and parallel schedule runs
exist today. The upload is a preview.

### Medium-term Goals (v1.1-1.5)
- **Additional evidence tools** (AWS Config, etc.)
- **Performance optimization** for large datasets
- **Enhanced reporting** and analytics

### Long-term Vision (still roadmap)
These items are **not** current product. System of record, the master index, the
provider architecture, and Tugboat as a read-only document provider are current —
see Current Product Boundary.


- **Real-time compliance monitoring** with continuous evidence collection
- **Multi-framework support** (ISO 27001, PCI DSS, HITRUST) beyond currently supported frameworks
- **Interactive conflict adjudication** for cases automatic strategies cannot settle
- **Bidirectional Tugboat document sync** (Tugboat `SupportsWrite` remains false; evidence submission is a separate path)
- **Web interface** for non-technical users
- **Integration marketplace** for common tools and platforms

## Feature Registry

### Implemented (Backfilled)

**Preview** means tested only against fake servers.

| Feature | Name | Priority | Status |
|---------|------|----------|--------|
| FEAT-005 | CLI Framework & Configuration Management | P0 | Implemented |
| FEAT-006 | Browser-Based Authentication | P0 | Implemented |
| FEAT-007 | Tugboat Logic Data Synchronization | P0 | Implemented |
| FEAT-008 | Evidence Collection Tool Framework (31 tools, 25 with a command) | P0 | Implemented |
| FEAT-009 | Evidence Prompt and Context Assembly | P0 | Partially Implemented (prompt assembly; evidence is written outside the program) |
| FEAT-010 | Evidence Submission & Lifecycle Management | P0 | Implemented; upload is a preview. It needs the Tugboat base URL, organization ID, username, password, a collector URL for the task, and `TUGBOAT_API_KEY` |
| FEAT-011 | Evidence Retrieval & Archive | P1 | Implemented; download is a preview |
| FEAT-012 | System-of-Record Operations | P0 | Implemented, with the provider of each record in the validation report |
| FEAT-013 | Auditor Request Mapping and Evidence Packages | P0 | Implemented |

FEAT-011 and FEAT-012 were backfilled from their feature specs
(`FEAT-011-evidence-retrieval-and-archive.md` and
`FEAT-012-system-of-record-operations.md`), which record commands that were
live and functional but unspecified. Retrieval is provider-neutral: `grctool
evidence download` uses the one registered provider that can submit and return
evidence (`interfaces.EvidenceSubmitter`), or the one named with `--provider`.
Tugboat Logic is the only such provider today.

### Planned / In Progress
| Feature | Name | Priority | Status | Notes |
|---------|------|----------|--------|-------|
| FEAT-001 | AccountableHQ Bidirectional Policy Sync | P1 | Preview, in progress | `grctool sync provider accountablehq` lists and pushes policies, controls, and evidence tasks. Tested only against fake servers; the endpoints are assumed. Remaining: a trial against a real tenant (hx-c9966d70) |
| FEAT-002 | Google Drive Bidirectional Sync | P1 | Preview, in progress | `grctool sync provider gdrive` runs the cycle. Tested only against a fake server. Remaining: a trial against real Google (hx-c9966d70) |
| FEAT-003 | Document & Audit Lifecycle Scheduler | P0 | Implemented | All stories and criteria are implemented and tested. Policy, control, and task lifecycle state lives in `.state/lifecycle_state.yaml` with a transition history, survives sync, and is read by every lifecycle command; `schedule run` moves tasks scheduled -> collecting -> collected (or back to scheduled on failure); accepted tasks can return to scheduled for the next period |
| FEAT-004 | Universal Document Provider Framework | P0 | In Progress | Append-only ledgers for policies, controls, and evidence tasks ship in `internal/registry`. Startup registers the `tugboat`, `accountablehq`, and `gdrive` factories |

## References

- [User Stories](../user-stories/stories.md) - Detailed user stories and personas
- [Compliance Requirements](../compliance-requirements/requirements.md) - SOC2 and ISO27001 framework requirements
- [Security Requirements](../security-requirements/requirements.md) - Security and privacy requirements
- [Architecture Decisions](../../02-design/adr/adr-index.md) - Technical architecture choices
- [Product Vision](../../00-discover/product-vision.md) - Product vision and strategic direction

---

*This document represents the foundational requirements that drive all development and design decisions in GRCTool. All features and capabilities should align with these stated goals and success metrics.*
