---
title: "Feature: Document & Audit Lifecycle Scheduler"
feature_id: "FEAT-003"
phase: "01-frame"
category: "features"
status: "Implemented"
priority: "P0"
tags: ["lifecycle", "scheduler", "evidence-collection", "audit", "orchestration"]
related: ["adr-010", "data-design", "evidence-state", "contracts"]
created: 2026-03-17
updated: 2026-12-12
---

# FEAT-003: Document & Audit Lifecycle Scheduler

## Status

| Field | Value |
|-------|-------|
| Status | Implemented |
| Priority | P0 (foundational for system-of-record operations) |
| Owner | TBD |
| Target | TBD |

**Implementation status (2026-12-03):** All four lifecycle state machines
(policy, control, evidence task, and audit period) exist in `internal/lifecycle/`.
Operator commands bind the audit-period machine. `grctool lifecycle status` and
`grctool lifecycle transition` accept entity type `audit_period` and read or
update periods through `PeriodStore`
(`<data_dir>/.state/audit_period_state.yaml`), not policy, control, or
evidence-task storage. `grctool schedule` loads those periods with
`LoadAuditPeriods` and `SetAuditPeriods`. `schedule list` and `schedule status`
show each schedule's audit period and whether it is collecting. `schedule run`
skips a schedule whose named period is not collecting unless `--force` is set,
and `--output json` lists what ran or was skipped. Scheduler run state remains
in `<data_dir>/.state/schedule_state.yaml`, and `schedule run` still executes
tool collection through the orchestrator. Policies carry `review_interval`
and `last_approved_date`. `schedule status` lists policies inside the review
reminder window (`lifecycle.policy_review_reminder`, default 30 days; the
interval default is 12 months). Controls carry `testing_cadence`. `schedule
status` flags controls whose last test is missing or older than that cadence
(default quarterly). `schedule run --control REF` runs the evidence tasks
linked to that control. Schedule `trigger` is `periodic` (cron, the default),
`event`, or `manual`. Event schedules are not cron-due; `schedule run --event
NAME` runs them, and a successful sync runs enabled schedules listening for
`post_sync`. Naming a manual schedule is the trigger, so it does not require
`--force`.

**Implementation status (2026-12-11):** US-004 and US-007 are implemented.
`grctool lifecycle status` takes `--period`, `--framework`, `--state`, and
`--output json`, and prints completion percentages overall and per control
family. A policy is complete when published, a control when effective, and an
evidence task when accepted; retired policies and deprecated controls are
excluded from the counts. An unknown period, framework, or state exits 2 and
lists the valid values. A valid filter that matches nothing prints
"No entities match the filters." and exits 0. `grctool schedule run` takes
`--parallel N` (YAML `schedules.parallel`, default 1) and `--schedule NAME`
(repeatable; the positional name still works). Exit codes are 0 success,
1 partial failure, 2 config error. A failing task does not stop the others,
and each task reports `ok`, `failed`, or `skipped`. Schedule state updates are
locked across processes (see the end of this section). `schedule status` also
gained
`--output json`, per-task schedule and last-collected columns, named intervals
(`quarterly`, `monthly`, `annual`, `weekly`, `daily`, `hourly`) in place of
cron, and startup validation of the `schedules` section.

**Implementation status (2026-12-11, later):** the three open items are done.
`task_mappings` entries take `schedule` plus `schedules`, and either `task_ref`
or `family`, `framework`, and `tag` selectors (all that are set must match; an
explicit `task_ref` wins over a group for the same task and schedule), so a
task can sit in several schedules and a schedule can select a group. Existing
single-schedule configs mean what they did. `schedule run --period NAME` runs
the tasks of schedules bound to the period, then every other task in the
period's scope that has a mapping, and reports in-scope tasks with no mapping;
the period must be collecting unless `--force`. `LocalEvidenceState` gains
`scheduled` and `collecting` (`HasEvidence`, `ParseLocalEvidenceState`); no
existing value or state file changes. `schedule run` passes `task_ref` to each
tool. Unset times are omitted and empty groups are `[]` in `schedule status
--output json`, and manual and event schedules are listed as on-demand, not
upcoming. Flag and argument errors, and config or audit period load errors, exit
2. `schedules` and `lifecycle.audit_periods` are validated whenever
configuration loads.

**Implementation status (2026-12-11, final):** policy, control, and evidence
task lifecycle state is stored in `<data_dir>/.state/lifecycle_state.yaml`
(criterion 2, as SD-003 section 8 describes): atomic writes, UTC timestamps, and
a history of each transition (from, to, time, reason). A `lifecycle_state` in an
entity's JSON from an earlier version is still read, and a value in `.state/`
wins over it. A corrupt state file is an error that names the file and is never
rewritten. `lifecycle status`, `lifecycle transition` (new `--reason`), the
completion summary, and `schedule run` all read and write that file. A sync no
longer erases lifecycle state. The evidence task machine gains
`Accepted -> Scheduled` (`next_period`) and `Collecting -> Scheduled`
(`collection_failed_retry`), so Accepted is no longer terminal; a task accepted
earlier still counts as complete after it moves to the next period, until it is
rejected. `schedule run` (including `--period`, `--control`, and post-sync runs)
moves a scheduled task to collecting when it starts, to collected on success,
and back to scheduled on failure. It does not move a task that is in any other
state: collected, validated, submitted, accepted, and rejected are left alone
(their collection still runs), because every other transition is an explicit
command. `--dry-run` changes nothing, and a corrupt state file stops the run
before anything is collected.

State files are safe across processes: every load, change and save of
`lifecycle_state.yaml`, `schedule_state.yaml` and `audit_period_state.yaml` runs
under an advisory file lock (`<file>.lock`, `flock`), so parallel `grctool`
processes cannot lose each other's updates, and a crashed process releases it.
A state file that is empty or lacks its top-level key is treated as corrupt, not
as no state. `schedule run` holds a per-task collection lock
(`.state/collecting/`) while a task is being collected, never the state file
lock. A task left in `collecting` by an interrupted run (no one holds its lock)
is taken over by the next run and settled to `collected` or `scheduled` with a
history reason ending "resumed interrupted collection". If a second run starts
while the first really is collecting a task, the second skips that task (status
`skipped`, state unchanged) and runs the rest.

**Implementation status (2026-12-12):** event-driven schedules fire on change as
well as on sync (criterion 3). `post_generate` follows a command that writes new
evidence (`evidence generate` without `--output-dir`, `evidence update`, `evidence download`, `tool
evidence-writer`, and sync attachment downloads). `post_change` follows a
command that changes a policy, control, evidence task, or auditor request; a
sync that only refreshes its bookkeeping changes nothing. A command raises each
event once, after it finishes. Event schedule output from these two goes to
stderr. A schedule run raises no events, and neither does a `grctool` process it
starts. A failing event schedule is reported on stderr and does not change the
result of the command. An event name outside `post_sync`, `post_generate`, and
`post_change` is a configuration error. `schedule run --dry-run` lists the tasks
and tools it would run (US-007).

Differences from SD-003, where the code follows the tables in this document: the
SD-003 control diagram has an `Implemented -> Implemented` `test_fail` self-loop
where this document and the code have `Tested -> Implemented`; the SD-003 audit
period diagram has an `EvidenceCollection -> EvidenceCollection`
`gap_identified` self-loop that this document's table and the code do not (the
code rejects self-loops).

## Problem Statement

Evidence collection in GRCTool was originally ad-hoc, with no formal lifecycle
model for policies, controls, or evidence tasks, and no scheduler for
evidence collection cadences. The collection schedule is also the clock for an
evidence package (FEAT-013): each collection is recorded against the period
that schedule defined, so later periods do not erase earlier ones. The gap
pass that captures and evaluates only tasks missing the current window is
`grctool evidence update`. `grctool schedule run` stays the cron trigger. It
does not select by missing evidence, and it does not evaluate.

Organizations operating under SOC 2 Type II and ISO 27001 need:

1. **Clear lifecycle phases** for every compliance artifact -- policies must be reviewed on schedule, controls must be tested periodically, and evidence must be collected within defined audit windows.
2. **Automated scheduling** so evidence collection fires at the right time without human intervention.
3. **Visibility into what is due, overdue, and complete** so compliance managers can manage by exception rather than by checklist.

Without this, evidence gaps are discovered late in audit fieldwork, policy reviews lapse, and control testing falls behind -- all of which create audit findings.

## Lifecycle Models

### Policy Lifecycle

Policies are governance documents that define organizational commitments. They follow a review-and-approval cycle.

| Phase | Description | Transitions To |
|-------|-------------|----------------|
| **Draft** | Policy is being authored or revised | Review |
| **Review** | Policy is under stakeholder review | Approved, Draft (if rejected) |
| **Approved** | Policy has been approved by governance body | Published |
| **Published** | Policy is active and in effect | Review (on schedule), Retired |
| **Retired** | Policy is no longer in effect | -- (terminal) |

Key behaviors:
- The review due date is worked out when it is shown: the latest approval date plus the review interval (12 months unless set). It is not a stored field.
- `schedule status` lists a policy whose due date is near (30 days before, unless set). Nobody is notified, and the policy does not change state.
- Each transition to Approved raises a counter, `approved_version`, in the lifecycle state. It counts approvals made with GRCTool and does not change the provider's own version text.

### Control Lifecycle

Controls are specific security requirements that implement policies. They are tested on a defined cadence.

| Phase | Description | Transitions To |
|-------|-------------|----------------|
| **Defined** | Control requirement has been documented | Implemented |
| **Implemented** | Control has been put into operation | Tested |
| **Tested** | Control has been validated as operating effectively | Effective, Implemented (if test fails) |
| **Effective** | Control is operating and has passed testing | Tested (on schedule), Deprecated |
| **Deprecated** | Control is no longer applicable | -- (terminal) |

Key behaviors:
- The next test date is worked out when it is shown: the latest test date plus the testing cadence (quarterly, semi-annual, annual). It is not a stored field.
- `schedule status` flags a control that was not tested within its cadence as overdue. It does not change the control's state. An operator records a new test with `lifecycle transition` (`Effective -> Tested`), and a failed one with `Tested -> Implemented`.
- Control testing may be automated (via evidence collection tools) or manual.

### Evidence Task Lifecycle

Evidence tasks are the atomic units of evidence collection. This extends the existing `LocalEvidenceState` enum in `internal/models/evidence_state.go`.

| Phase | Description | Transitions To |
|-------|-------------|----------------|
| **Scheduled** | Task is on the collection schedule but not yet due | Collecting (when schedule fires) |
| **Collecting** | Evidence collection is in progress (tools running) | Collected, Scheduled (on failure with retry) |
| **Collected** | Evidence files have been gathered | Validated |
| **Validated** | Evidence has passed quality checks | Submitted |
| **Submitted** | Evidence has been sent to Tugboat Logic | Accepted, Rejected |
| **Accepted** | Evidence was accepted by the auditor | Scheduled (next period) |
| **Rejected** | Evidence was rejected and needs rework | Collecting |

Key behaviors:
- The Scheduled and Collecting phases are new; the existing states (`no_evidence`, `generated`, `validated`, `submitted`, `accepted`, `rejected`) map to Collected through Rejected.
- The next collection date is worked out from the schedule when it is shown. It is not a stored field.
- `schedule run` moves a scheduled task to Collecting when it starts, to Collected on success and back to Scheduled on failure. A task left in Collecting by a killed run is settled by the next one. All other transitions are explicit commands.

### Audit Lifecycle

An audit period is the top-level container that groups evidence collection into a coherent review cycle.

| Phase | Description | Transitions To |
|-------|-------------|----------------|
| **Planning** | Audit scope, timeline, and ownership are being defined | Fieldwork |
| **Fieldwork** | Auditors are actively requesting and reviewing evidence | Evidence Collection |
| **Evidence Collection** | Organization is gathering and submitting evidence | Review |
| **Review** | Auditor is reviewing submitted evidence | Report, Evidence Collection (if gaps found) |
| **Report** | Audit report is being drafted | Remediation, Close |
| **Remediation** | Organization is addressing findings | Close |
| **Close** | Audit is complete | -- (terminal) |

Key behaviors:
- An audit period defines the time window (e.g., Q1-2026, Annual-2026) and the set of evidence tasks in scope.
- The scheduler uses the audit period to determine which tasks need evidence and by when.
- Multiple audit periods can be active simultaneously (e.g., SOC 2 annual + ISO 27001 surveillance).

## User Stories

### US-001: Define Evidence Collection Schedules

**As a** compliance manager,
**I want to** define evidence collection schedules (quarterly, annually, continuous) per task or task group,
**so that** evidence is collected automatically at the right time without manual tracking.

**Acceptance Criteria:**
- Schedules are defined in `.grctool.yaml` using cron expressions or named intervals (quarterly, monthly, annual).
- Each evidence task can be assigned to one or more schedules.
- Task groups (by control family, framework, or custom tag) can share a schedule.
- `grctool schedule list` shows all schedules with their next run time.

### US-002: Evidence Collection Deadline Dashboard

**As a** compliance manager,
**I want to** see a dashboard of upcoming evidence collection deadlines,
**so that** nothing is missed and I can manage by exception.

**Acceptance Criteria:**
- `grctool schedule status` shows tasks grouped by: overdue, due this week, due this month, upcoming.
- Output includes task ref, task name, assigned schedule, last collected date, and next due date.
- JSON output format is available for integration with external dashboards.

### US-003: Automatic Evidence Collection on Schedule

**As a** security engineer,
**I want** evidence tasks to trigger automatically when their schedule fires, collecting from all configured sources,
**so that** evidence is always current without manual intervention.

**Acceptance Criteria:**
- `grctool schedule run [schedule-name]` executes all tasks assigned to that schedule.
- Each task runs its mapped tools in the configured order with parallel execution where safe.
- Partial failures do not block other tasks; each task reports its own status.
- The command is designed to be called from external cron, systemd timers, or CI pipelines.

### US-004: Audit Lifecycle Timeline

**As an** auditor,
**I want to** see the audit lifecycle timeline showing what evidence has been collected vs. what is still pending,
**so that** I can track audit progress and identify gaps early.

**Acceptance Criteria:**
- `grctool lifecycle status` shows all entities (policies, controls, evidence tasks) with their current lifecycle phase.
- Filtering by audit period, framework, and state is supported.
- Summary statistics show percentage complete per control family and overall.

### US-005: Automatic Policy Review Reminders

**As a** CISO,
**I want** policy review reminders triggered automatically when policies approach their review date,
**so that** governance obligations are met without manual calendar tracking.

**Acceptance Criteria:**
- Policies have a `review_interval` (default: 12 months) and a `last_approved_date`. Review and test due dates use the latest of the provider's date and the last recorded transition to Approved or Tested.
- `grctool schedule status` includes policies due for review within the configured reminder window.
- The reminder threshold is configurable (default: 30 days before due date).

### US-006: Scheduled Control Testing

**As a** compliance manager,
**I want** control testing to run on a defined schedule and flag controls that have not been validated within their testing period,
**so that** control effectiveness is continuously monitored.

**Acceptance Criteria:**
- Controls have a `testing_cadence` (quarterly, semi-annual, annual).
- `grctool schedule status` flags controls whose last test date exceeds their cadence.
- `grctool schedule run` can trigger control-level testing by running all evidence tasks mapped to that control.

### US-007: YAML-Configurable and CLI-Overridable Scheduler

**As a** DevOps engineer,
**I want** the scheduler to be configurable via YAML and overridable from the CLI,
**so that** I can integrate it into our existing automation infrastructure.

**Acceptance Criteria:**
- All schedule configuration lives in `.grctool.yaml` under a `schedules` key.
- CLI flags (`--schedule`, `--dry-run`, `--parallel`) override YAML defaults.
- `grctool schedule run --dry-run` previews what would execute without running anything.
- Exit codes follow GRCTool conventions (0 = success, 1 = partial failure, 2 = config error).

## Acceptance Criteria (Feature-Level)

1. All four lifecycle models (policy, control, evidence task, audit) are implemented as state machines with validated transitions.
2. Lifecycle state is persisted in `.state/` and queryable via CLI.
3. At least three schedule types are supported: periodic (cron), event-driven (on sync/change), and manual (CLI trigger).
4. `grctool schedule run` can execute a full evidence collection cycle for an audit period.
5. Schedule configuration in `.grctool.yaml` is documented and validated at startup.
6. The scheduler produces structured output (JSON) suitable for CI/CD integration.
7. Existing `LocalEvidenceState` in `evidence_state.go` is extended, not replaced, maintaining backward compatibility.

## Dependencies

| Dependency | Description | Status |
|------------|-------------|--------|
| ADR-010 | Master index / system-of-record architecture | Accepted |
| `evidence_state.go` | Existing evidence state machine and `StateCache` | Implemented |
| Tool interface (API-002) | Tool registry for task-to-tool mapping | Implemented |
| Storage interface (API-004) | File-based storage for lifecycle state | Implemented |
| Configuration interface (API-005) | `.grctool.yaml` schema extension | Implemented |
| FEAT-004: Universal Document Provider Framework | Provides the DataProvider/SyncProvider interfaces and registry this feature builds on | In Progress |

## Risks and Mitigations

| Risk | Impact | Likelihood | Mitigation |
|------|--------|------------|------------|
| Cron expression complexity | Users misconfigure schedules, tasks run at wrong times | Medium | Provide named presets (quarterly, monthly, annual) alongside raw cron; validate expressions at config load |
| Timezone handling | Evidence collected in wrong audit window due to TZ mismatch | Medium | Store all times in UTC internally; allow `timezone` config per schedule; display in local time |
| Missed schedules (CLI is not a daemon) | Evidence not collected if no external trigger is configured | High | Document integration patterns for cron/systemd/CI; `grctool schedule status` flags overdue tasks; catch-up mode runs missed schedules |
| State file corruption | Lifecycle state lost or inconsistent | Low | Atomic writes with temp-file-rename; state is reconstructable from filesystem evidence |
| Backward compatibility | Extending `LocalEvidenceState` breaks existing state files | Low | New states are additive; existing state values remain valid; migration logic in state loader |

## References

- [Data Design: Evidence Lifecycle States](docs/helix/02-design/data-design/data-design.md)
- [Interface Contracts: Tool Interface](docs/helix/02-design/contracts/contracts.md)
- [Existing Evidence State Machine](internal/models/evidence_state.go)
- [PRD: Agentic Workflow Overview](docs/helix/01-frame/prd/requirements.md)
- [User Stories](docs/helix/01-frame/user-stories/stories.md)
