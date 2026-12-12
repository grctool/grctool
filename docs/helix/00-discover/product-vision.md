---
title: "Product Vision: GRCTool"
phase: "00-discover"
category: "product-vision"
tags: ["vision", "compliance", "automation", "grctool"]
status: "Approved"
created: 2025-01-10
updated: 2026-12-04
---

# Product Vision: GRCTool

## Mission

Eliminate the manual toil of compliance evidence collection by providing security teams with an intelligent, infrastructure-aware CLI that automates the bridge between what organizations build and what auditors need to see.

## Vision Statement

GRCTool is the **system of record** for an organization's GRC data — a compliance engineer's command line that owns policies, controls, and evidence locally, understands your infrastructure (Terraform, GitHub, Google Workspace), and knows your compliance framework (SOC 2, ISO 27001). What an auditor receives is an **evidence package**: collected, summarized evidence that answers the list of things they asked for, stamped to the collection schedule of each piece of evidence. Provider-prepopulated evidence tasks (today, from Tugboat) are a starting corpus, not that list. GRCTool maps those tasks onto the auditor's asks, augments the local task set where the ask is not covered, gathers evidence from upstream sources, and summarizes it. Narrative synthesis stays with a human or external agent. Compliance platforms are providers GRCTool syncs with, not the authority it mirrors. First-party model-API synthesis is not current product.

## Current Product Boundary

As of 2026-12-04, GRCTool's primary purpose is **ownership of the compliance
system of record**, not mirroring an external one. The shipped product is
multi-provider in code: the provider framework, registry, and sync orchestrator
are in the tree, and Tugboat Logic, AccountableHQ, and Google Drive provider
implementations exist alongside one another. Config installs those types:
`cmd/root.go` calls `register.Install` before `InitGlobalRegistry`. There is
no `internal/providers/builtin` package. Local storage is the authoritative store —
GRCTool-native reference IDs (`POL-NNNN`, `ET-NNNN`) are the primary keys, and
provider-native identifiers are recorded as external IDs against them.

Current product, with named quality gaps rather than roadmap status:

- **Append-only native-ID allocation** via reference ledgers (`POL-NNNN`,
  `ET-NNNN`, control references). Ledger persistence is atomic.
- **Audit-period lifecycle state machine** (FEAT-003). Operator commands bind
  that machine: `grctool lifecycle` and `grctool schedule` read and update
  audit periods. `schedule status` flags policies due for review and controls
  past their testing cadence. A schedule is periodic, event-driven (including
  after sync), or manual.
- **Evidence packages for an audit** (FEAT-013, implemented).
  An evidence package answers an auditor's request list. The operator
  maintains that list, the mappings onto evidence tasks, and local additions
  to the task set with `grctool request`. Tasks prepopulated by a provider
  are mapped onto that list and augmented locally where they do not cover
  the ask. `grctool evidence update` captures evidence for mapped tasks that
  have none in the current collection window, summarizes it, and evaluates
  it. `grctool evidence package` answers the list: the request with a summary
  column of what was included, and a zip with one folder of description and
  raw data per requested item. Each collection is recorded against that
  evidence's collection schedule.

What this boundary does **not** yet include, and which remains roadmap:

- Conflict resolution beyond the configured automatic strategies — manual
  conflict adjudication is reported, not interactively resolved
- Multi-framework control models beyond the currently supported frameworks
- First-party LLM API synthesis of evidence narratives (prompt assembly ships;
  an external agent or human writes the evidence)

Providers vary in capability, and each declares what it supports: Tugboat is
read-only (`SupportsWrite: false`), while AccountableHQ and Google Drive are
bidirectional sync providers. Capability, not provider identity, determines
what a sync may do.

## Problem Space

### The Compliance Evidence Gap

Modern SaaS companies invest heavily in security infrastructure — infrastructure-as-code, CI/CD pipelines, access controls, monitoring — but struggle to *prove* these investments to auditors. The evidence gap between what's implemented and what's documented costs teams weeks of manual effort per audit cycle.

### Why Now

1. **Infrastructure-as-code maturity**: Terraform, GitHub Actions, and cloud-native tooling create machine-readable security configurations that can be automatically analyzed
2. **AI capability**: Large language models can synthesize technical evidence into auditor-readable narratives with source attribution
3. **Compliance burden growth**: SOC 2, ISO 27001, HIPAA, and other frameworks demand increasingly comprehensive evidence from growing infrastructure footprints
4. **Developer workflow integration**: CLI-first tools that integrate with git, CI/CD, and existing workflows see higher adoption than heavyweight GRC platforms

## Target Users

| Persona | Primary Need | Key Value |
|---------|-------------|-----------|
| **Compliance Manager** | Quarterly evidence with minimal manual effort | Guided, repeatable evidence generation |
| **Security Engineer** | Prove control implementations with technical evidence | Automated extraction from infrastructure |
| **DevOps/SRE** | Validate infrastructure settings tied to controls | Direct integration with IaC |
| **Auditor** | Structured, traceable outputs with reasoning | Faster audit with comprehensive documentation |
| **CISO/Executive** | Risk visibility and compliance status | Oversight and efficiency metrics |

## Value Propositions

### For Compliance Teams
- **80% reduction in manual evidence collection** through automated tool execution and AI-augmented prompt assembly
- **Single source of truth** for policies, controls, and evidence — the local master index is authoritative across every connected compliance platform
- **Repeatable, auditable process** that eliminates tribal knowledge dependencies

### For Security Engineers
- **Infrastructure-native compliance** — evidence extracted directly from Terraform, GitHub, and cloud configurations
- **30 specialized collection tools** covering infrastructure, access controls, CI/CD, and security features
- **CLI-first workflow** that integrates with existing development toolchains

### For Organizations
- **Data sovereignty** — all compliance data stored locally in human-readable formats, version-controlled via git
- **No platform lock-in** — the master index is complete and self-contained; external platforms are integration targets, and any one of them can be disconnected without losing the compliance record
- **Extensible architecture** — a provider framework with a registry and standardized adapter interfaces; new platforms are added as providers without changing the core

## Strategic Direction

### Phase 1: Compliance Automation (Delivered — v1.x)
GRCTool automates evidence collection with deep infrastructure integration:
- Browser-based authentication and data synchronization
- 31 evidence collection tools across Terraform, GitHub, and Google Workspace (preview)
- AI-augmented evidence prompt assembly, evaluation, review, and submission
  (synthesis is performed by a human or external agent)
- Local storage with caching and template interpolation

### Phase 2: System of Record (Current — v2.x)
GRCTool is the canonical registry for all compliance artifacts:
- Master index with GRCTool-native identifiers for all entities, and
  provider-native IDs recorded as external identifiers
- Bidirectional sync with multiple platforms (Tugboat, AccountableHQ, Google Drive)
  through the provider registry (Tugboat document sync is read-only). Factory
  registration from config is not wired in this tree
- Universal document provider framework with standardized adapter interfaces
- Append-only native-ID allocation via reference ledgers
- Audit lifecycle scheduling, including the audit-period state machine
  bound through `grctool lifecycle` and `grctool schedule`
- Evidence packages that answer an auditor's request list: map provider
  tasks, augment gaps, collect from upstream sources, summarize, and record
  collection time against each task's schedule. Mapping and local task
  additions are `grctool request`. Filling and evaluating the current window
  is `grctool evidence update`. The response to the list is `grctool evidence
  package` *(implemented in FEAT-013)*

### Phase 3: Compliance Platform (Future — v3.x)
GRCTool evolves into a full compliance orchestration platform:
- Multi-framework support (SOC 2, ISO 27001, PCI DSS, HITRUST)
- Real-time compliance monitoring with continuous evidence collection
- Web interface for non-technical users
- Integration marketplace for community-contributed tools and adapters

## Design Principles

1. **CLI-first, automation-friendly**: Every capability is scriptable and composable. No operation requires a GUI.
2. **Infrastructure-aware**: Evidence tools understand the semantics of Terraform, GitHub Actions, and cloud-native tooling — not just file contents.
3. **AI-augmented, human-governed**: GRCTool assembles structured prompts, tool outputs, and source attribution; a human or external agent synthesizes the narrative; humans review and approve. Reasoning and sources are always transparent. GRCTool does not call a model API as current product.
4. **Local-first, provider-optional**: The authoritative record lives on the local filesystem in git-friendly formats. Every external platform is an optional provider — GRCTool must remain fully usable with all of them disconnected.
5. **Framework-agnostic, tool-rich**: The tool framework supports any compliance framework. Specialized tools encode domain knowledge for specific infrastructure.
6. **Provider-neutral core**: No compliance platform is privileged in the domain model. Provider-specific behavior lives behind the DataProvider/SyncProvider interfaces and is declared through capabilities.

## Success Metrics

| Metric | Target | Rationale |
|--------|--------|-----------|
| Sync reliability | >99% success rate | Data integrity is foundational |
| Evidence prompt completeness | ≥80% of tasks produce a reviewable prompt package without manual context assembly | Core value proposition while synthesis remains external |
| Time savings vs. manual | ≥60% reduction | Justifies adoption |
| Evidence acceptance rate | ≥90% after single review | Quality threshold |
| Tool coverage | ≥80% of evidence tasks addressable | Breadth of automation |
| Time-to-audit-readiness | Days → hours | Organizational impact |

## Competitive Position

GRCTool occupies a unique position at the intersection of **developer tooling** and **compliance automation**:

- **vs. Enterprise GRC platforms** (ServiceNow, Archer): Lighter, faster, infrastructure-native, open-source
- **vs. Compliance automation SaaS** (Drata, Vanta): CLI-first, local-first, no vendor lock-in, deeper IaC integration
- **vs. Manual processes** (spreadsheets, docs): 80% time savings, automated tool execution, AI-augmented evidence assembly
- **vs. Custom scripts**: Maintained, tested, extensible, with domain knowledge built in

---

*This vision document establishes the strategic direction for GRCTool. All product requirements, feature specifications, and architecture decisions should align with this vision.*
