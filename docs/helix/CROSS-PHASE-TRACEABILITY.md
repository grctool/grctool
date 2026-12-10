---
title: "Cross-Phase Traceability"
phase: "cross-phase"
category: "governance"
tags: ["traceability", "helix", "specs", "alignment"]
created: 2026-04-02
updated: 2026-12-04
---

# Cross-Phase Traceability

This document maps GRCTool's specifications across the HELIX phases so that any
requirement can be traced from intent to implementation, and any code change can
be traced back to its governing decision.

## HELIX Phase Flow

Specifications flow forward through the HELIX phases. Each phase refines the
prior one and is governed by it:

`Vision -> PRD -> Features -> ADRs / Solution Designs -> Tests -> Build -> Iterate`

- **Vision** — long-term product direction.
- **PRD** (`01-frame/prd/`) — product requirements derived from the vision.
- **Features** (`01-frame/features/`) — FEAT-NNN specs with user stories and
  acceptance criteria.
- **Architecture / ADRs** (`02-design/adr/`) — durable architectural decisions.
- **Solution Designs** (`02-design/solution-designs/`) — SD-NNN designs for
  specific features.
- **Tests / Build** — implementation and its test coverage under `internal/`,
  `cmd/`, and the test suites.
- **Iterate** (`06-iterate/`) — alignment reviews that record drift, gaps, and
  corrections.

## Authority Order

When two artifacts disagree, the higher-authority artifact wins. Resolve the
lower one (or escalate to amend the higher). Order, highest first:

1. Vision
2. PRD
3. Feature Specs / User Stories
4. Architecture / ADRs
5. Solution Designs
6. Tests
7. Implementation Plans
8. Code

## Traceability Matrix

Values below are extracted from the feature frontmatter, `adr-index.md`, and the
solution-design frontmatter. "Governing ADR(s)" lists the architectural
decisions each feature implements or depends on; entries marked *(implied)* are
not declared in the feature's `related` field but follow directly from its
documented decision domain.

| Feature | Status | Governing ADR(s) | Solution Design | Notes |
|---------|--------|------------------|-----------------|-------|
| FEAT-001 AccountableHQ Bidirectional Policy Sync | In Progress | ADR-010 | SD-001 | Lists and pushes policies, controls, and evidence tasks (`internal/providers/accountablehq`). Remaining scope is live-tenant validation (hx-c9966d70), not missing entity methods. |
| FEAT-002 Google Drive Bidirectional Sync | In Progress | ADR-010, ADR-006 | SD-002 | Bidirectional SyncProvider in `internal/providers/gdrive/`; `grctool sync provider` runs the cycle. Remaining scope is live-tenant validation (hx-c9966d70), not a missing factory in this feature. |
| FEAT-003 Document & Audit Lifecycle Scheduler | In Progress (operator commands bind the audit-period machine) | ADR-010 | SD-003 | `grctool lifecycle` and `grctool schedule` read and update audit periods. `schedule status` flags policy reviews and overdue control tests. Triggers are periodic, event, and manual. Remaining: US-004 filters and completion summary; US-007 `--parallel`, `--schedule`, and partial-failure exit codes. |
| FEAT-004 Universal Document Provider Framework | In Progress | ADR-010, ADR-006, ADR-011 | SD-004 | Append-only ledgers for policies, controls, and evidence tasks ship in `internal/registry`. Startup registers `tugboat`, `accountablehq`, and `gdrive` factories (`internal/providers/register`, called from `cmd/root.go` before `InitGlobalRegistry`). No `internal/providers/builtin` package. |
| FEAT-005 CLI Framework & Configuration | Implemented (P0) | ADR-002, ADR-001 *(implied)* | — | Backfilled. Implemented in `cmd/`, `internal/config/`. |
| FEAT-006 Browser-Based Authentication | Implemented (P0) | ADR-003 *(implied)* | — | Backfilled. Implemented in `internal/auth/`, `cmd/auth.go`. |
| FEAT-007 Tugboat Data Synchronization | Implemented (P0) | ADR-004, ADR-006 *(implied)* | — | Backfilled. Implemented in `internal/services/sync.go`, `internal/tugboat/`, `internal/storage/`. |
| FEAT-008 Evidence Collection Tool Framework | Implemented (P0) | ADR-006 *(implied)* | — | Backfilled. Tool registry in `internal/tools/`, `cmd/tool*.go`. |
| FEAT-009 AI-Powered Evidence Generation | Partially Implemented (P0) | ADR-009 *(implied)* | — | Prompt assembly ships in `internal/evidence/`, `internal/services/evidence/`. No model API. Synthesis stays with a human or external agent. Bead hx-c912ba38 is closed on that decision. |
| FEAT-010 Evidence Submission & Lifecycle | Implemented (P0) | ADR-009, ADR-004 *(implied)* | — | Backfilled. Implemented in `internal/services/submission/`, `internal/tugboat/`. |
| FEAT-011 Evidence Retrieval & Archive | Implemented (P1; gaps recorded in spec) | ADR-010, ADR-004, ADR-006 *(implied)*, ADR-002 *(implied)* | — | Spec: `docs/helix/01-frame/features/FEAT-011-evidence-retrieval-and-archive.md` (bead hx-cf6e30c6). Implemented in `cmd/evidence_download.go`, `internal/tugboat/submissions.go`, `internal/naming/evidence_paths.go`. Tugboat-scoped as shipped; provider-neutral retrieval through `interfaces.EvidenceSubmitter` is US-117, unimplemented. |
| FEAT-012 System-of-Record Operations | Implemented (P0; gaps recorded in spec) | ADR-010, ADR-011, ADR-006 *(implied)*, ADR-002 *(implied)* | SD-004 | Spec: `docs/helix/01-frame/features/FEAT-012-system-of-record-operations.md` (bead hx-88741cf6). Operator surface of SD-004 / FEAT-004 CD-1..CD-4: `cmd/index.go`, `cmd/provider.go`, `cmd/sync_status.go`, `cmd/validate_data.go`. Realizes FEAT-004 US-005/US-006/US-007 at the CLI. `validate-data` re-framed provider-neutral (bead hx-c4c74c89). |
| FEAT-013 Auditor Request Mapping and Evidence Packages | Implemented (P0) | ADR-010, ADR-009 *(implied)* | — | Implemented in `cmd/request.go`, `cmd/evidence_update.go`, `cmd/evidence_package.go`, and `internal/requests`. `grctool request` maps and augments tasks (US-129..US-133). `grctool evidence update` (US-134) captures mapped tasks missing the current window and evaluates them. `grctool evidence package` (US-135) answers the list with an annotated request and a zip of one folder per item. Collection uses FEAT-008; the scorer is FEAT-010; schedule periods come from FEAT-003; prose synthesis stays FEAT-009. |

Solution designs exist only for the four in-flight system-of-record features
(FEAT-001 through FEAT-004). The backfilled features (FEAT-005 through FEAT-012)
document already-shipped behavior and trace directly to ADRs without an
intermediate solution design of their own — FEAT-012 is the exception, being the
operator surface of SD-004 rather than a design in its own right.

## Live Gap & Alignment Analysis

Point-in-time traceability and gap analysis — drift between specs and code,
acceptance-criteria status, and corrective actions — is recorded in:

`docs/helix/06-iterate/alignment-reviews/`

Current reviews: `AR-2026-03-18-post-implementation.md`,
`AR-2026-03-18-repo.md`, `AR-2026-04-01-repo.md`, `AR-2026-06-17-repo.md`,
`AR-2026-12-04-repo.md`. The matrix above is a static
index; the alignment reviews are the authoritative record of current
spec-to-implementation alignment.
