---
title: "Product Requirements and Vision"
phase: "01-frame"
category: "requirements"
tags: ["product", "vision", "goals", "compliance", "grctool"]
related: ["user-stories", "compliance-requirements", "security-requirements"]
created: 2025-01-10
updated: 2026-12-04
helix_mapping: "Consolidated from 00-Overview/product-overview.md"
---

# Product Requirements and Vision

## Product Summary

**GRCTool** is an agentic governance, risk, and compliance (GRC) command-line application that **owns the compliance system of record** and coordinates compliance workflows across pluggable external platforms. It bridges the gap between manual compliance processes and modern infrastructure automation, making evidence generation efficient, accurate, auditable, and easy to hand off between internal teams and auditors. Tugboat Logic, AccountableHQ, and Google Drive are providers GRCTool syncs with — none of them is the authority.

## Current Product Boundary

As of 2026-12-04, GRCTool's primary purpose is **ownership of the compliance
system of record**, not mirroring an external one. The provider framework,
registry, and sync orchestrator are in the tree, and `grctool provider status`
reports whatever the registry was given. AccountableHQ and Google Drive
provider implementations exist, and startup registers their factories
(`internal/providers/register`, called from `cmd/root.go` before
`InitGlobalRegistry`). There is no `internal/providers/builtin` package. The local filesystem holds the authoritative record;
external platforms hold copies.

Requirements below are current-product requirements unless explicitly marked
roadmap. Current product with named quality gaps:

- Append-only native-ID allocation via reference ledgers (atomic persistence)
- Audit-period lifecycle state machine (FEAT-003). Operator commands bind it.
  `schedule status` flags policy reviews and overdue control tests. Schedules
  are periodic, event-driven, or manual. Lifecycle filters, a completion
  summary, and the remaining scheduler CLI overrides are still open
- Evidence packages that answer an auditor request list (FEAT-013, implemented)

The items that remain roadmap are:

- Interactive adjudication of conflicts that automatic strategies cannot settle
- Multi-framework control models beyond currently supported frameworks
- First-party LLM API synthesis of evidence narratives (prompt assembly ships;
  an external agent or human writes the evidence)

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
writes. GRCTool does not merely pull data in; it pushes data out. Each provider
declares its capabilities, and the sync orchestrator honors them: Tugboat is
currently read-only, while AccountableHQ and Google Drive accept writes. No
provider is the upstream source of truth. The integration model follows a
hub-and-spoke pattern with the master index at the hub:

- **Inbound**: Import compliance artifacts from external platforms (Tugboat, spreadsheets, other GRC tools) into the master index.
- **Outbound**: Publish compliance artifacts, evidence, and status to external platforms (Tugboat submission, reporting dashboards, audit portals).
- **Sync**: Bidirectional reconciliation with conflict detection and resolution for platforms that maintain their own state.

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

Auditors ask for lists of things. Evidence tasks prepopulated by Tugboat
(or any other provider) are necessary input and routinely do not match that
list. GRCTool's job is to close the gap quickly: map what already exists,
augment what does not, collect from the systems that actually hold the
evidence, summarize it, and show when it was collected relative to that
evidence's own schedule.

### Requirements

1. **Auditor request list.** An operator can record, for an audit period, the
   list of things the auditor asked for. The list is local. It is not a
   provider payload.
2. **Map.** Each request maps to zero or more evidence tasks already in the
   master index, including tasks synced from Tugboat. The operator can see
   which requests are covered, which are only partly covered, and which
   existing tasks do not serve any request.
3. **Augment.** Where the request is not covered, the operator can add or
   adjust evidence tasks in the master index without waiting for the provider
   to create them. New tasks get GRCTool-native IDs from the ledgers.
   Augmentation does not push documents back to Tugboat.
4. **Collect from upstream.** Covered tasks are collected from the systems
   that hold the evidence (Terraform, GitHub, Google Workspace, and the other
   FEAT-008 tools), not by re-typing a provider's task text.
5. **Summarize.** Each collection produces a summary of what was gathered,
   with the tool and source attribution. Narrative synthesis, when needed,
   stays with a human or external agent (FEAT-009). GRCTool does not call a
   model API to invent the summary.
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
call a model. The per-task files, the stored summary, and the evaluation
score already exist; this command is the assembly of those pieces against
the request.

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
- **Provider sync** with Tugboat Logic (document sync read-only; evidence submit/retrieve separate), AccountableHQ, and Google Drive, plus a registry for additional providers
- **AI-augmented evidence prompt assembly** — GRCTool writes structured prompts and context; a human or external agent synthesizes the narrative
- **Infrastructure-aware analysis** with Terraform and GitHub integration
- **Relationship mapping** between policies, controls, and evidence tasks
- **Auditable, traceable outputs** with reasoning and source attribution
- **Agentic workflow orchestration** for evidence intake, review, and auditor-ready packaging

## Agentic Workflow Overview

GRCTool coordinates compliance work across teams and auditors using a predictable flow:
- **Intake**: Capture audit requests and map them to evidence tasks with ownership.
- **Collect**: Pull source data, generate drafts, and assemble evidence context.
- **Review**: Route evidence for internal approval, redaction, and quality checks.
- **Package**: Produce audit-ready bundles with traceability and metadata.
- **Respond**: Track auditor follow-ups and link clarifications to evidence history.

## Key Workflows

- **Evidence intake and triage**: Convert audit requests into owned tasks with required sources.
- **Evidence collection and enrichment**: Pull data from systems and generate AI-assisted drafts.
- **Review and approval**: Internal teams review, redact, and approve evidence packages.
- **Auditor handoff and Q&A**: Deliver audit-ready bundles with traceability and respond to follow-ups.

## Target Audience

### Primary Users

#### Compliance Managers
- **Need**: Quarterly SOC 2 evidence with minimal manual effort
- **Benefits**: Guided, repeatable evidence generation process
- **Use Cases**: Audit preparation, compliance reporting, evidence review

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
- **Value**: Risk visibility and team efficiency metrics

## Key Features

### Core Capabilities
- **Automated Browser Authentication** - Safari-based login with automatic cookie extraction (macOS)
- **Master-index sync** - Pull and (where the provider allows) push policies, controls, and evidence tasks through registered providers
- **AI-augmented evidence prompts** - Assemble task context, tool output, and source attribution for a human or external agent to synthesize
- **Evidence Analysis** - Maps relationships between evidence tasks, controls, and policies
- **Security Control Mapping** - Automated mapping of infrastructure to compliance controls
- **Multiple Output Formats** - Generate evidence in CSV or Markdown formats
- **Local Data Storage** - JSON-based storage for offline access and analysis
- **Collaboration and audit handoffs** - Track owners, review status, and audit-ready approvals

### Technology Integration
- **Terraform Analysis** for infrastructure compliance
- **GitHub Workflow Validation** for process compliance
- **SOC 2 Control Mapping** with built-in frameworks
- **Infrastructure-as-Code Awareness** for modern cloud environments

## Success Metrics

### Operational Excellence
- **Sync reliability**: >99% success rate with automatic retries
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
- **Risk**: Claude AI responses may vary in quality or relevance
- **Mitigation**: Include reasoning in outputs, multi-source aggregation, review workflows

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

### Short-term Goals (v1.0)
- **Evidence submission API** integration with Tugboat Logic
- **Comprehensive VCR test coverage** for all API interactions
- **Structured logging** throughout the application
- **Complete documentation** and user guides

### Medium-term Goals (v1.1-1.5)
- **Additional evidence tools** (Google Docs, AWS Config, etc.)
- **Batch operations** with progress tracking and parallelism
- **Performance optimization** for large datasets
- **Enhanced reporting** and analytics

### Long-term Vision (v3.x — still roadmap)
These items are **not** current product. System of record, the master index, the
provider plugin architecture, and Tugboat as one read-only document provider
(plus evidence submit/retrieve) are current — see Current Product Boundary.

- **Real-time compliance monitoring** with continuous evidence collection
- **Multi-framework support** (ISO 27001, PCI DSS, HITRUST) beyond currently supported frameworks
- **Interactive conflict adjudication** for cases automatic strategies cannot settle
- **First-party LLM API synthesis** of evidence narratives
- **Bidirectional Tugboat document sync** (Tugboat `SupportsWrite` remains false; evidence submission is a separate path)
- **Web interface** for non-technical users
- **Integration marketplace** for common tools and platforms

## Feature Registry

### Implemented (Backfilled)
| Feature | Name | Priority | Status |
|---------|------|----------|--------|
| FEAT-005 | CLI Framework & Configuration Management | P0 | Implemented |
| FEAT-006 | Browser-Based Authentication | P0 | Implemented |
| FEAT-007 | Tugboat Logic Data Synchronization | P0 | Implemented |
| FEAT-008 | Evidence Collection Tool Framework (30 tools) | P0 | Implemented |
| FEAT-009 | AI-Powered Evidence Generation | P0 | Partially Implemented (prompt assembly; synthesis external) |
| FEAT-010 | Evidence Submission & Lifecycle Management | P0 | Implemented |
| FEAT-011 | Evidence Retrieval & Archive | P1 | Implemented (gaps recorded in spec) |
| FEAT-012 | System-of-Record Operations | P0 | Implemented (gaps recorded in spec) |
| FEAT-013 | Auditor Request Mapping and Evidence Packages | P0 | Implemented |

FEAT-011 and FEAT-012 were backfilled from their feature specs
(`FEAT-011-evidence-retrieval-and-archive.md` and
`FEAT-012-system-of-record-operations.md`), which record commands that were
live and functional but unspecified. Both specs
record shipped behavior, with the gaps between shipped behavior and the intended
feature carried as unchecked acceptance criteria rather than silently claimed as
done. FEAT-011 is explicitly Tugboat-scoped as shipped: `grctool evidence
download` constructs a Tugboat client directly and requires numeric provider IDs,
so provider-neutral retrieval through `interfaces.EvidenceSubmitter` is recorded
as an unimplemented user story, not as current product.

### Planned / In Progress
| Feature | Name | Priority | Status | Notes |
|---------|------|----------|--------|-------|
| FEAT-001 | AccountableHQ Bidirectional Policy Sync | P1 | In Progress | SyncProvider in `internal/providers/accountablehq/` lists and pushes policies, controls, and evidence tasks; remaining scope is live-tenant validation (hx-c9966d70), not missing entity methods |
| FEAT-002 | Google Drive Bidirectional Sync | P1 | In Progress | Bidirectional SyncProvider in `internal/providers/gdrive/`; `grctool sync provider` runs the cycle; remaining scope is live-tenant validation (hx-c9966d70), not a missing factory in this feature |
| FEAT-003 | Document & Audit Lifecycle Scheduler | P0 | In Progress | Operator commands bind the audit-period machine. `lifecycle status` filters by period, framework, and state and prints completion percentages. `schedule run` takes `--parallel` and `--schedule` and exits 0, 1, or 2. `schedule status` flags policy reviews and overdue control tests and has JSON output. Schedules are periodic, event, or manual. Remaining: US-001 several schedules per task and task groups; extending `LocalEvidenceState`; running a whole audit period by name |
| FEAT-004 | Universal Document Provider Framework | P0 | In Progress | Append-only ledgers for policies, controls, and evidence tasks ship in `internal/registry`. Startup registers `tugboat`, `accountablehq`, and `gdrive` factories (`internal/providers/register`, called from `cmd/root.go` before `InitGlobalRegistry`). No `internal/providers/builtin` package. |

## References

- [User Stories](../user-stories/stories.md) - Detailed user stories and personas
- [Compliance Requirements](../compliance-requirements/requirements.md) - SOC2 and ISO27001 framework requirements
- [Security Requirements](../security-requirements/requirements.md) - Security and privacy requirements
- [Architecture Decisions](../../02-design/adr/adr-index.md) - Technical architecture choices
- [Product Vision](../../00-discover/product-vision.md) - Product vision and strategic direction

---

*This document represents the foundational requirements that drive all development and design decisions in GRCTool. All features and capabilities should align with these stated goals and success metrics.*
