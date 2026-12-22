---
title: "CLI Commands Reference"
type: "reference"
category: "cli"
status: "active"
---

# CLI Commands Reference

Every command and flag of `grctool`. `grctool <command> --help` prints the same flags. A functional test compares this page with the binary.

Policies, controls, evidence and requests need no provider. **Preview** means tested only against fake servers, or not end to end.

Results go to stdout, so `> file` keeps them. Progress lines, warnings, errors and prompts go to stderr. JSON and YAML output on stdout holds nothing else.

Exit codes: 0 on success, non-zero on failure. `schedule` and `lifecycle` use 2 for a bad flag, argument or configuration.

## Global flags

These work on every command.

| Flag | Meaning |
|---|---|
| `--config string` | config file (default searches $PWD then $HOME for .grctool.yaml) |
| `--log-file string` | log file location (default: OS-appropriate path) |
| `--log-file-level string` | file log level (trace, debug, info, warn, error) (default "info") |
| `--log-level string` | console log level (trace, debug, info, warn, error) (default "warn") |
| `--no-log-file` | disable file logging |
| `--verbose` | verbose output |

## Setup and configuration

<a id="init"></a>

### grctool init

Create `.grctool.yaml`, a `CLAUDE.md` guide and the guides under `.grctool/docs/`. Your own text in `CLAUDE.md` is kept. A guide file you edited is left alone; `--force` replaces it after a backup.

```bash
grctool init
grctool init --skip-claude-md
```

| Flag | Meaning |
|---|---|
| `--claude-md-output string` | CLAUDE.md output path (default "CLAUDE.md") |
| `--force` | overwrite existing configuration file |
| `--output string`, `-o` | output file path (default ".grctool.yaml") |
| `--skip-claude-md` | skip CLAUDE.md generation |

<a id="config"></a>

### grctool config

Configuration commands.

<a id="config-init"></a>

#### grctool config init

The same command as `init`.

| Flag | Meaning |
|---|---|
| `--claude-md-output string` | CLAUDE.md output path (default "CLAUDE.md") |
| `--force` | overwrite existing configuration file |
| `--output string`, `-o` | output file path (default ".grctool.yaml") |
| `--skip-claude-md` | skip CLAUDE.md generation |

<a id="template-names"></a>

#### Names in policy and control texts

Commands that show, assemble or publish a text fill in names written as `{{organization.name}}` or `[organization.name]`. The stored files keep the name.

```yaml
interpolation:
  enabled: true
  variables:
    organization:
      name: Example Inc.
    custom:
      contact: security@example.com
```

- A name is the path of its key under `variables`, joined with dots and in lower case: `{{organization.name}}`, `{{custom.contact}}`. Configuration keys are read in lower case, so `{{Organization}}`, `{{organization.Name}}` and `[Organization Name]` are not filled in from your variables.
- Spaces inside the braces do not matter. A name that is not configured stays in the text. A Drive publication refuses a text with an unknown `{{...}}`.
- `enabled: false` leaves every name as it is, in every command. Without the setting, names are filled in.

<a id="config-show"></a>

#### grctool config show

Print the configuration file as written. A value is shown only when its setting is known to be harmless, such as a switch, an endpoint or a conflict policy. Everything else is `[REDACTED]`, including API keys, credential file paths, addresses and Drive folder and sheet IDs.

```bash
grctool config show
```

<a id="config-validate"></a>

#### grctool config validate

Check the configuration and the paths it names. Exits non-zero when it fails. It warns about each `storage.paths` key that is ignored (`evidence`, `prompts`, `cache` and the other `*_cache` keys) and names the folder in use.

```bash
grctool config validate
```

<a id="version"></a>

### grctool version

Print version and build details.

```bash
grctool version
grctool version --short
```

| Flag | Meaning |
|---|---|
| `--short`, `-s` | Print only the version number |

<a id="update"></a>

### grctool update

Check for and install releases.

<a id="update-check"></a>

#### grctool update check

Ask GitHub whether a newer release exists.

```bash
grctool update check
```

<a id="update-install"></a>

#### grctool update install

Download the install script and run it.

| Flag | Meaning |
|---|---|
| `--system` | Install system-wide to /usr/local/bin (requires sudo) |
| `--yes`, `-y` | Skip confirmation prompt |

<a id="completion"></a>

### grctool completion

Print a shell completion script.

```bash
grctool completion zsh
```

<a id="completion-bash"></a>

#### grctool completion bash

For bash.

| Flag | Meaning |
|---|---|
| `--no-descriptions` | disable completion descriptions |

<a id="completion-fish"></a>

#### grctool completion fish

For fish.

| Flag | Meaning |
|---|---|
| `--no-descriptions` | disable completion descriptions |

<a id="completion-powershell"></a>

#### grctool completion powershell

For PowerShell.

| Flag | Meaning |
|---|---|
| `--no-descriptions` | disable completion descriptions |

<a id="completion-zsh"></a>

#### grctool completion zsh

For zsh.

| Flag | Meaning |
|---|---|
| `--no-descriptions` | disable completion descriptions |

<a id="agent-context"></a>

### grctool agent-context

`grctool agent-context [topic]`

Print a guide for coding agents. Topics: `directory-structure`, `evidence-workflow`, `tool-capabilities`, `status-commands`, `submission-process`, `bulk-operations`.

```bash
grctool agent-context
grctool agent-context evidence-workflow
```

| Flag | Meaning |
|---|---|
| `--version` | show documentation version |

## Policies and controls

These work with no provider.

<a id="policy"></a>

### grctool policy

Manage policies.

<a id="policy-add"></a>

#### grctool policy add

Create a policy. The reference is `POL-NNNN` unless `--ref` claims a free one. An existing policy is an error.

```bash
grctool policy add --name "Data Protection Policy" --framework SOC2
```

| Flag | Meaning |
|---|---|
| `--content-file string` | file whose text becomes the policy content |
| `--control stringArray` | control reference to link to the new policy (repeatable) |
| `--description string` | short description |
| `--framework string` | framework (SOC2, ISO27001, ...) |
| `--name string` | policy name |
| `--ref string` | claim this reference (POL-NNNN) instead of allocating one |

<a id="policy-import"></a>

#### grctool policy import

`grctool policy import <file>`

Create or update policies from a JSON file, one object or an array. `-` reads standard input. All entries are checked first; if one is rejected, nothing is written.

```bash
echo '[{"name":"Change Management Policy","content":"Changes are reviewed."}]' > policies.json
grctool policy import policies.json
```

<a id="policy-list"></a>

#### grctool policy list

List policies.

```bash
grctool policy list
grctool policy list --framework SOC2 --details
```

| Flag | Meaning |
|---|---|
| `--details` | Show detailed information for each policy |
| `--framework string` | Filter by framework (SOC2, ISO27001, etc.) |
| `--status string` | Filter by status (active, draft, deprecated, etc.) |

<a id="policy-view"></a>

#### grctool policy view

`grctool policy view [policy-id]`

Show one policy as Markdown.

```bash
grctool policy view POL-0001 --summary
```

| Flag | Meaning |
|---|---|
| `--metadata-only` | Show only metadata without policy content |
| `--output string`, `-o` | Output file path (optional) |
| `--summary` | Show summary format instead of full document |

<a id="control"></a>

### grctool control

Manage controls.

<a id="control-add"></a>

#### grctool control add

Create a control. `--ref` is required and is a framework code such as `CC6.1` or `AC1`.

```bash
grctool control add --ref CC7.1 --name "Monitoring" --framework SOC2
```

| Flag | Meaning |
|---|---|
| `--description string` | description |
| `--framework string` | framework (SOC2, ISO27001, ...) |
| `--name string` | control name |
| `--ref string` | framework reference (required) |

<a id="control-import"></a>

#### grctool control import

`grctool control import <file>`

Create or update controls from a JSON file. Each entry needs a `reference_id`. All entries are checked first.

```bash
echo '[{"reference_id":"CC8.1","name":"Change management","framework":"SOC2"}]' > controls.json
grctool control import controls.json
```

<a id="control-list"></a>

#### grctool control list

List controls.

```bash
grctool control list --framework SOC2
```

| Flag | Meaning |
|---|---|
| `--category string` | Filter by category |
| `--framework string` | Filter by framework |
| `--output string`, `-o` | Output file path |
| `--status string` | Filter by status |
| `--summary`, `-s` | Show summary format |

<a id="control-view"></a>

#### grctool control view

`grctool control view [control-id]`

Show one control, with its related evidence tasks and policies.

```bash
grctool control view CC6.1 --summary
```

| Flag | Meaning |
|---|---|
| `--details` | Show additional details |
| `--metadata-only` | Show only metadata |
| `--output string`, `-o` | Output file path |
| `--summary`, `-s` | Show summary format |

<a id="control-link"></a>

#### grctool control link

`grctool control link <control-ref>`

Link a control to evidence tasks and policies. A reference is accepted in any spelling the ledger accepts (`CC6.1`, `CC-06.1`). An unknown, ambiguous or wrong-type reference is an error that changes nothing. Linking twice says so and succeeds. No provider is needed.

```bash
grctool control link CC6.1 --task ET-0001 --policy POL-0001
```

| Flag | Meaning |
|---|---|
| `--policy stringArray` | policy reference (repeatable) |
| `--task stringArray` | evidence task reference (repeatable) |

The links are kept in the task and policy records, where `control view`, `policy view`, `evidence view`, `evidence review` and the schedule and lifecycle commands read them. For records a provider knows, changes made with `link` and `unlink` are also written to `docs/link_edits.json` and applied again whenever the record is saved, so a sync neither drops a link you added nor brings back one you removed. If that file cannot be read, `sync`, `sync validate`, `validate-data` and every save that needs it fail and name it. The JSON forms are `tool evidence-task-details` and `tool evidence-relationships`.

<a id="control-unlink"></a>

#### grctool control unlink

`grctool control unlink <control-ref>`

Remove links. Unlinking something that is not linked is an error.

```bash
grctool control unlink CC6.1 --task ET-0001
```

| Flag | Meaning |
|---|---|
| `--policy stringArray` | policy reference (repeatable) |
| `--task stringArray` | evidence task reference (repeatable) |

## Auditor requests

What the auditor asked for, and the evidence tasks that answer it. No provider is called.

<a id="request"></a>

### grctool request

Manage requests. `--output` applies to every subcommand.

| Flag | Meaning |
|---|---|
| `--output string` | output format: table or json (default "table") |

<a id="request-add"></a>

#### grctool request add

Record a request. Its ID looks like `AR-0001`.

```bash
grctool request add --period first-audit --statement "Show change reviews"
```

| Flag | Meaning |
|---|---|
| `--notes string` | optional notes |
| `--period string` | audit period |
| `--statement string` | what the auditor asked for |

<a id="request-list"></a>

#### grctool request list

List requests.

```bash
grctool request list --period first-audit
grctool request list --period first-audit --output json
```

| Flag | Meaning |
|---|---|
| `--period string` | audit period (Q1-2026, Annual-2026) |

<a id="request-edit"></a>

#### grctool request edit

`grctool request edit <request-id>`

Correct a statement or notes.

```bash
grctool request edit AR-0001 --notes "from the kickoff call"
```

| Flag | Meaning |
|---|---|
| `--notes string` | replacement notes |
| `--statement string` | replacement statement |

<a id="request-map"></a>

#### grctool request map

`grctool request map <request-id> <task-ref>`

Map an existing task onto a request.

```bash
grctool request map AR-0002 ET-0001
```

<a id="request-unmap"></a>

#### grctool request unmap

`grctool request unmap <request-id> <task-ref>`

Remove one mapping.

```bash
grctool request unmap AR-0002 ET-0001
```

<a id="request-suggest"></a>

#### grctool request suggest

Suggest matches without recording them.

```bash
grctool request suggest --period first-audit
```

| Flag | Meaning |
|---|---|
| `--period string` | audit period |

<a id="request-coverage"></a>

#### grctool request coverage

Show what is still missing for the requests of a period. Nothing is written.

| State | Meaning |
|---|---|
| uncovered | no task is mapped to the request |
| mapped, no evidence | no mapped task has evidence |
| partly covered | some mapped tasks have evidence; the tasks without are named |
| covered | every mapped task has evidence |
| unused | a task that no request of the period uses |

Evidence is looked for where `evidence update` and `evidence package` look for it: in the current window of each task, or in the one given with `--window`. Any evidence file counts, also one in `.submitted/` or `archive/`. Its quality is not judged. An invalid window exits 2.

In JSON, `Covered` lists every request that has a task, as before. `Status` is one of the three states with a task, and `Tasks` holds `TaskRef`, `Window`, `HasEvidence` and `Reason` for each one.

```bash
grctool request coverage --period first-audit
grctool request coverage --period first-audit --window 2026-Q3 --output json
```

| Flag | Meaning |
|---|---|
| `--period string` | audit period |
| `--window string` | look in this window for every task instead of each task's current window |

<a id="request-remove"></a>

#### grctool request remove

`grctool request remove <request-id>`

Drop a request and its mappings. Tasks are kept.

```bash
grctool request remove AR-0002
```

<a id="request-task"></a>

#### grctool request task

Manage your own evidence tasks.

<a id="request-task-add"></a>

##### grctool request task add

Create a task and map it to a request.

```bash
grctool request task add --for AR-0001 --name "Change reviews" --interval quarterly --control CC8.1 --framework SOC2
```

| Flag | Meaning |
|---|---|
| `--control stringArray` | control reference the task supports (repeatable) |
| `--for string` | request id the new task answers |
| `--framework string` | framework (SOC2, ISO27001, ...) |
| `--interval string` | collection interval (default "quarterly") |
| `--name string` | task name |

<a id="request-task-edit"></a>

##### grctool request task edit

`grctool request task edit <task-ref>`

Change a task name, collection interval or framework.

```bash
grctool request task edit ET-0001 --interval annual
```

| Flag | Meaning |
|---|---|
| `--framework string` | set or correct the framework |
| `--interval string` | replacement collection interval |
| `--name string` | replacement name |

## Evidence

A task's evidence is in `evidence/<ref>/<window>/` under the data directory. Folders from older versions (`<name>_<ref>_<id>`) are still read. A folder whose task cannot be told is named and left alone.

<a id="evidence"></a>

### grctool evidence

Evidence commands.

<a id="evidence-list"></a>

#### grctool evidence list

List evidence tasks.

```bash
grctool evidence list
```

| Flag | Meaning |
|---|---|
| `--aec-status strings` | filter by AEC status (enabled, disabled, na) |
| `--assignee string` | filter by assignee |
| `--category strings` | filter by category (Infrastructure, Personnel, Process, Compliance, Monitoring, Data) |
| `--collection-type strings` | filter by collection type (Manual, Automated, Hybrid) |
| `--complexity strings` | filter by complexity level (Simple, Moderate, Complex) |
| `--due-soon` | show tasks due within 7 days |
| `--framework string` | filter by framework (soc2, iso27001, etc) |
| `--overdue` | show only overdue tasks |
| `--priority strings` | filter by priority (high, medium, low) |
| `--sensitive` | show only sensitive data tasks |
| `--status strings` | filter by status (pending, completed, overdue) |

<a id="evidence-view"></a>

#### grctool evidence view

`grctool evidence view [task-id]`

Show one task.

```bash
grctool evidence view ET-0001
```

| Flag | Meaning |
|---|---|
| `--output string`, `-o` | output file path (optional) |

<a id="evidence-map"></a>

#### grctool evidence map

Print how tasks, controls and policies relate.

```bash
grctool evidence map
```

<a id="evidence-generate"></a>

#### grctool evidence generate

`grctool evidence generate [task-id]`

Build the prompt, instructions and template for a task, or with `--all` for every pending one. No model is called and no evidence is written: a person or an outside agent writes it. The prompt lists the linked controls, with reference, name and description, and the linked policies.

- The files go to `evidence/<task>/<window>/.context/` in the data folder. With `--output-dir` they go to `<output-dir>/<task>/<window>/.context/` and nothing is written in the data folder, which the directory must lie outside of. When the files of an earlier run are replaced, the command says so.
- `--format` is the format the prompt, instructions and template ask the writer for. Without it, `evidence.generation.default_format` decides, and then `csv`.
- `--with-tool-data` also runs tools and saves their output in `tool_outputs/` beside the prompt: the tools named with `--tools`, or else those that fit the task's text. At most `evidence.generation.max_tool_calls` (50 unless set; 0 runs none) run for each task. A tool that fails or is not run is named, and the rest goes on.
- `--tools` without `--with-tool-data` runs nothing. It limits the tools the prompt lists.
- Refused before anything is written: a task together with `--all`, another format, an unknown tool, and a tool that writes or calls a provider instead of reading evidence.
- With `--all`, a task that fails, or whose file cannot be read, is named and the others go on. The command then exits non-zero.

```bash
grctool evidence generate ET-0001 --window 2026-Q4 --format markdown
grctool evidence generate --all --with-tool-data --output-dir ./prompts
```

| Flag | Meaning |
|---|---|
| `--all` | build the context of every pending task |
| `--context-only` | leave out the next steps after the files are written |
| `--format string` | evidence format the writer is asked for (csv, markdown) (default "csv") |
| `--output-dir string` | folder to write to instead of the data folder |
| `--tools strings` | tools to list in the prompt, and to run with `--with-tool-data` (chosen from the task text if empty) |
| `--window string` | evidence collection window (e.g., 2025-Q4) |
| `--with-tool-data` | run the tools and save their output beside the prompt |

<a id="evidence-update"></a>

#### grctool evidence update

For mapped tasks with nothing in the current window, run their tools and evaluate. Changed files are evaluated again. It does not submit. `--period` says which tasks are in scope. With `--task` or `--all-tasks` it is not needed; a period that is given with `--task` must map that task. Without either, and with no single configured audit period covering today, the command exits 2.

```bash
grctool evidence update --period first-audit --dry-run
grctool evidence update --period first-audit
```

The current window is named by the task's collection interval in UTC (`2026-Q2`, `2026-04`, `2026-H1`, `2026`). `evidence generate`, `evidence review` and the evidence writer use the same name. An existing evidence file is never overwritten; a taken name gets a number. A collection into the current window sets the task's last collection and next due dates.

**Backfill.** With `--window` naming another window, what is collected now is stored in that window. The record keeps the real collection time, `grctool` does not check that the content is from that period, and the task's due date does not move.

**Older folders.** Earlier versions could file evidence under local time, or a half-year task under the year. Those files are not moved or re-dated. Name their window with `--window`.

| Flag | Meaning |
|---|---|
| `--all-tasks` | include tasks that are not mapped to a request |
| `--dry-run` | print the plan and write nothing |
| `--output string` | output format: table or json (default "table") |
| `--period string` | audit period whose mapped tasks are in scope (not needed with --task or --all-tasks) |
| `--task string` | limit the run to one task reference |
| `--window string` | override the current window for every selected task |

<a id="evidence-evaluate"></a>

#### grctool evidence evaluate

`grctool evidence evaluate [task-ref]`

Score the evidence in a window and save the result. A score turns out of date when the files change. A task reference needs `--window`.

```bash
grctool evidence evaluate ET-0001 --window 2026-Q4
```

| Flag | Meaning |
|---|---|
| `--all` | evaluate all evidence tasks |
| `--output string`, `-o` | output results to JSON file |
| `--save-validation` | save the results for evidence review (default true) |
| `--subfolder string` | evaluate specific subfolder only (.submitted/archive) |
| `--verbose` | show detailed evaluation information |
| `--window string` | specific window to evaluate (e.g., 2025-Q4) |

<a id="evidence-review"></a>

#### grctool evidence review

`grctool evidence review [task-id]`

Show the files, the score, the sources and what to do next. When an evaluation did not pass, it says why. With Tugboat set up (`tugboat.base_url` and `org_id`) the next step is `evidence submit`; otherwise it is `evidence package`. Evidence that was never scored shows `NOT EVALUATED` with the command that scores it.

```bash
grctool evidence review ET-0001
```

| Flag | Meaning |
|---|---|
| `--show-reasoning` | show AI reasoning process (default true) |
| `--show-sources` | show evidence sources (default true) |
| `--window string` | evidence collection window (e.g., 2025-Q4) |

<a id="evidence-package"></a>

#### grctool evidence package

Answer a request list: a zip with one folder per request, and a CSV list with an `included_summary` column beside it. `--strict` writes nothing when a request has no raw data or a folder's task cannot be told. The summary names the tool and source of each collection; for files added by hand it is what `evidence-writer` recorded, such as `manual`.

- The CSV list is written beside the zip, under the same name ending in `.csv`. Neither may replace the `--from` file or lie in the data folder. If one cannot be written, the files of an earlier run stay.
- When an evaluation did not pass, the description, the list and the output say so. `--strict` does not fail for a low score.
- Every row has its own folder. Rows that repeat a request end in `_2`, `_3` and so on.
- Every `--from` row needs as many cells as the header. With `--match-column`, only that column is matched, and it must be in the header once. Spaces around a cell are ignored.
- A row that fits two requests is refused. Add a column with the request ID and name it with `--match-column`.
- Runs that write the same zip take turns. After a killed run, the next one repairs the pair.

```bash
grctool evidence package --period first-audit --dry-run
grctool evidence package --period first-audit --output auditor-package.zip --strict
```

| Flag | Meaning |
|---|---|
| `--dry-run` | print the folders and write nothing |
| `--from string` | original request CSV; original columns are kept |
| `--match-column string` | CSV column that matches a request id or statement |
| `--output string` | zip path (required unless --dry-run) |
| `--period string` | audit period |
| `--strict` | write nothing when any row has no raw data |
| `--window string` | pack this window for every task instead of each task's current window |

<a id="evidence-collections"></a>

#### grctool evidence collections

List what past packages recorded.

```bash
grctool evidence collections --task ET-0001
```

| Flag | Meaning |
|---|---|
| `--output string` | output format: table or json (default "table") |
| `--request string` | auditor request id |
| `--task string` | evidence task reference |

<a id="evidence-migrate"></a>

#### grctool evidence migrate

Rename old-style evidence folders. Nothing is overwritten. Folders left alone are named, and the command then exits non-zero. A log of moves is written to `evidence/`.

```bash
grctool evidence migrate --dry-run
grctool evidence migrate
```

| Flag | Meaning |
|---|---|
| `--dry-run` | Preview changes without making them |
| `--force` | Continue migration even if some tasks cannot be resolved |

<a id="evidence-setup"></a>

#### grctool evidence setup

`grctool evidence setup <task-identifier>`

Save the Tugboat collector URL for a task. An upload needs more settings: see [`evidence submit`](#evidence-submit). Find the URL in Tugboat under Custom Integrations, Evidence Services, Copy URL.

```bash
grctool evidence setup ET-0001 --collector-url "https://openapi.tugboatlogic.com/api/v0/evidence/collector/805/" --dry-run
```

| Flag | Meaning |
|---|---|
| `--collector-url string` | collector URL from Tugboat UI |
| `--dry-run` | preview changes without modifying config |
| `--force` | overwrite existing URL without confirmation |

<a id="evidence-submit"></a>

#### grctool evidence submit

`grctool evidence submit [task-id]`

**Preview: tested only against a fake server.** Upload a window to the task's Tugboat collector.

An upload needs all of these. Signing in with `auth login` does not replace the username, password or key.

| Setting | What it is |
|---|---|
| `tugboat.base_url` | address of Tugboat Logic |
| `tugboat.org_id` | your organization's ID |
| `tugboat.username` | user name of the custom integration |
| `tugboat.password` | its password, or a placeholder such as `${TUGBOAT_PASSWORD}` |
| `tugboat.collector_urls` | one address per task, saved by [`evidence setup`](#evidence-setup) |
| `TUGBOAT_API_KEY` | the integration's API key; environment variable only |

- Accepted files move to `.submitted/` and are not sent again.
- `--dry-run` shows the files, dates and refusals of the run with the same flags, and writes nothing.
- `--force` retries pending and unknown uploads. When every file is accepted, it sends them all again.
- Each file is sent with the date recorded when it was collected. For a past window without such a date, nothing is sent until you give one with `--collected-date`. It must lie in the window and not in the future.
- A file that is sent again keeps the date it was sent with. `--collected-date` overrides that, and the output says so.
- Only a clear success counts as accepted. HTTP 200 that says no, HTTP 202, `pending`, an unreadable answer, a redirect, a server error and a timeout count as unknown: check the collector before you retry. A refusal (HTTP 4xx) is a failure, and the next run sends the file again.
- What counts is the latest outcome at the configured collector address. If the address changed since files of the window were sent, nothing is sent without `--force`. With it, the window's files go to the new address.
- Every file's type and size (20 MB at most) is checked before the first one is sent.
- The collector's answer to each accepted file is kept in `.submission/history.yaml`.
- A window whose own records name another task or window is not sent.
- Files in subfolders are sent under their base name. Two different files with one name in a window are refused before anything is sent.
- Submit for a shared folder from one computer at a time.

```bash
grctool evidence submit ET-0001 --window 2026-Q4 --dry-run
grctool evidence submit ET-0001 --window 2026-Q3 --collected-date 2026-09-30
```

| Flag | Meaning |
|---|---|
| `--collected-date string` | date the evidence was collected (YYYY-MM-DD, in the window), sent with every file of this run in place of any recorded one |
| `--dry-run` | preview submission without uploading to Tugboat |
| `--force` | retry pending and unknown uploads, resend accepted files when all files are accepted, or send to a changed collector address |
| `--notes string` | submission notes for auditors |
| `--skip-validation` | skip evidence validation checks |
| `--window string` | evidence collection window (e.g., 2025-Q4) |

<a id="evidence-download"></a>

#### grctool evidence download

`grctool evidence download [task-ref]`

**Preview: tested only against a fake server.** Retrieve submitted evidence into `archive/` under the window. A task with no provider ID has nothing to download. The first and last day of a window or date range are included whole. A submission withdrawn at the provider is not retrieved.

A submission with no readable collected date is not saved, because its period is unknown. To file it, name one task and the window: every undated file of that task goes there, and later `evidence download` and `sync` runs count it as saved.

```bash
grctool evidence download ET-0001 --window 2025-Q3
```

```bash
grctool evidence download ET-0001 --list-only
```

| Flag | Meaning |
|---|---|
| `--all` | download for all tasks |
| `--category string` | filter by evidence category from the configuration (or a built-in category) |
| `--end-date string` | end of date range (YYYY-MM-DD) |
| `--force` | retrieve again and replace existing files, URL documents, and text |
| `--list-only` | list submissions without downloading |
| `--output string` | output format: table, json, quiet; json needs --list-only to print a document (default "table") |
| `--provider string` | provider to retrieve evidence from |
| `--search string` | search task names by keyword pattern |
| `--start-date string` | start of date range (YYYY-MM-DD) |
| `--type string` | filter by attachment type: file, url, or text |
| `--window string` | collection window (e.g., 2025-Q3) |

<a id="evidence-verify-downloads"></a>

#### grctool evidence verify-downloads

`grctool evidence verify-downloads [task-ref]`

Check retrieved files against their recorded checksums. Exits non-zero when one changed.

```bash
grctool evidence verify-downloads
```

## Status, lifecycle and schedules

<a id="status"></a>

### grctool status

Show evidence state for all tasks.

```bash
grctool status
grctool status --filter generated
```

| Flag | Meaning |
|---|---|
| `--automation string` | Filter by automation level (fully_automated, partially_automated, manual_only) |
| `--filter string` | Filter by state (no_evidence, generated, validated, submitted, accepted) |
| `--verbose` | Show detailed information |

<a id="status-scan"></a>

#### grctool status scan

Read the evidence folders again.

```bash
grctool status scan
```

<a id="status-task"></a>

#### grctool status task

`grctool status task [task-ref]`

Show one task by window.

```bash
grctool status task ET-0001
```

<a id="lifecycle"></a>

### grctool lifecycle

States for policies, controls, evidence tasks and audit periods.

<a id="lifecycle-status"></a>

#### grctool lifecycle status

`grctool lifecycle status [entity-type]`

Show states and how much is complete. Exit 2 for a bad filter.

```bash
grctool lifecycle status
grctool lifecycle status policy --output json
```

| Flag | Meaning |
|---|---|
| `--framework string` | only entities of this framework |
| `--output string` | output format: json (default: human text) |
| `--period string` | only entities in this audit period's scope |
| `--state string` | only entities in this lifecycle state |

<a id="lifecycle-transition"></a>

#### grctool lifecycle transition

`grctool lifecycle transition <entity-type> <entity-id> <new-state>`

Move an entity to a new state. Approving a policy makes the next `approved_version`. Types: `policy`, `control`, `evidence_task`, `audit_period`.

```bash
grctool lifecycle transition policy POL-0001 review --reason "ready for review"
```

| Flag | Meaning |
|---|---|
| `--reason string` | reason recorded with the transition |

<a id="schedule"></a>

### grctool schedule

Evidence collection schedules, defined under `schedules` in `.grctool.yaml`. GRCTool runs nothing in the background: call `schedule run` from cron or CI.

<a id="schedule-list"></a>

#### grctool schedule list

List configured schedules.

```bash
grctool schedule list
```

<a id="schedule-status"></a>

#### grctool schedule status

Show what is due, policy reviews and control tests. Reviews and tests are due from the latest of the provider's date and the approval or test recorded with `lifecycle transition`.

```bash
grctool schedule status
grctool schedule status --output json
```

| Flag | Meaning |
|---|---|
| `--output string` | output format: json (default: human text) |

<a id="schedule-run"></a>

#### grctool schedule run

`grctool schedule run [schedule-name]`

Run due schedules, or one by name. Exit codes: 0 success, 1 a task failed, 2 configuration error. A provider sync schedule is Preview.

```bash
grctool schedule run --dry-run
grctool schedule run
```

| Flag | Meaning |
|---|---|
| `--control string` | run evidence tasks mapped to this control reference |
| `--dry-run` | show what would execute without running |
| `--event string` | run enabled schedules listening for this event |
| `--force` | run even if not due or the audit period is not collecting |
| `--output string` | output format: json (default: human text) |
| `--parallel int` | evidence tasks to collect at once (default: schedules.parallel in .grctool.yaml, else 1) |
| `--period string` | run a full collection cycle for this audit period |
| `--schedule stringArray` | run this schedule by name; repeat to run several (same as the positional name) |

## Local data and checks

<a id="index"></a>

### grctool index

Query every policy, control and task.

<a id="index-list"></a>

#### grctool index list

List entities with their provider IDs.

```bash
grctool index list --native
```

| Flag | Meaning |
|---|---|
| `--json` | Output in JSON format |
| `--native` | Select entities that have no external IDs |
| `--provider string` | Filter to entities with external ID from this provider |
| `--type string` | Filter by entity type (policies, controls, evidence-tasks) |

<a id="index-lookup"></a>

#### grctool index lookup

Find an entity by a provider's ID. Exits non-zero when nothing matches. When a local file that may hold the record cannot be read, the command fails and names it.

```bash
grctool index lookup --provider tugboat --external-id 327992
```

| Flag | Meaning |
|---|---|
| `--external-id string` | The provider-native external ID to resolve (required) |
| `--json` | Output in JSON format |
| `--provider string` | Provider that issued the external ID (required) |
| `--type string` | Restrict the search to one entity type (policy, control, evidence_task) |

<a id="migrate"></a>

### grctool migrate

Change numeric IDs in stored JSON to strings. Run once on data from before v0.0.5.

```bash
grctool migrate --dry-run
```

| Flag | Meaning |
|---|---|
| `--data-dir string` | override data directory (default: from config) |
| `--dry-run` | report what would change without modifying files |

<a id="validate-data"></a>

### grctool validate-data

Check the policies, controls and tasks in the local data folder, whether they came from a provider or were written here. No provider is called. The report counts the records and issues of each provider by the provider IDs stored with the records, and the records without a provider. A record that two providers have counts for both. `--detailed` and `--json` name the record and its ID at each provider for every issue. Exits non-zero on a critical issue (an unreadable `docs/link_edits.json` is one), or below `--fail-below`.

```bash
grctool validate-data --detailed
```

| Flag | Meaning |
|---|---|
| `--detailed` | show detailed validation results |
| `--fail-below float` | fail when the completeness score is below this percent (0 does not fail on score; omit the flag to use validation.fail_below from config) |
| `--json` | output results as JSON |
| `--output string` | output file path for detailed report |

## Providers and sync

Every provider is optional. AccountableHQ and Google Drive are **Preview** and have only been tested against fake servers.

<a id="auth"></a>

### grctool auth

Tugboat Logic sign-in.

<a id="auth-login"></a>

#### grctool auth login

Sign in with Safari (macOS only).

```bash
grctool auth login
```

| Flag | Meaning |
|---|---|
| `--save-to string` | Save credentials to specific file (default: current config) |
| `--skip-validation` | Save credentials even if credential validation fails (not recommended) |
| `--timeout duration` | Authentication timeout (default 5m0s) |

<a id="auth-status"></a>

#### grctool auth status

Show the state of each credential.

```bash
grctool auth status
```

<a id="auth-logout"></a>

#### grctool auth logout

Remove the stored Tugboat credentials.

```bash
grctool auth logout
```

<a id="provider"></a>

### grctool provider

Configured providers.

<a id="provider-status"></a>

#### grctool provider status

Show registered providers and whether they answer.

```bash
grctool provider status
```

| Flag | Meaning |
|---|---|
| `--json` | Output in JSON format |

<a id="sync"></a>

### grctool sync

Download policies, controls and evidence tasks from Tugboat Logic, and the files submitted there. It needs `tugboat.base_url`.

Every `sync` reads every record of the types you ask for: GRCTool knows no request for changes only. The file of a record that did not change is not written again.

When a listing fails or a record cannot be stored, the rest is still synced and saved. The output names what failed, the sync is recorded as partial, and the command exits non-zero. A local file that cannot be read is never written over. A listed record that such a file may hold is not stored until you repair or move the file. A record that links to one it may hold is stored with the links it had.

`sync` follows the page information in Tugboat's answers. When it contradicts itself (a page repeats, an announced page is missing, or more or fewer records arrive than were counted), the records that did arrive are stored, and the sync counts as partial.

A record of yours is Tugboat's when its `external_ids` name the Tugboat ID, or when an early version stored it under that number. The number alone decides only for a record with no external IDs and no sync history at all. When another record already uses the number as its ID, the Tugboat record gets its own, `tugboat-<number>`, and links to it use that.

Submitted files are saved as `evidence download` saves them: under a safe name, checked, without replacing a file of yours, and not downloaded again while unchanged. A task's files are filed under the reference of its local record. A file that could not be saved (for example one with no readable collected date) is counted and named, and the command exits non-zero. A submission withdrawn at the provider is not retrieved; a copy saved earlier is kept.

A list answer from Tugboat does not carry every field of a record. `sync` changes only what an answer carries and keeps the rest of your record. A field that is sent empty is cleared. A value that GRCTool works out itself fills an empty field and is marked in the file, under `sync_metadata.derived`. While the mark fits, the value follows its source. These are a task's status (from "completed"), next due date, priority, framework, category, complexity and collection type, and a policy's description (from the summary) and content (from the current version). A value that a provider sent or that you changed has no mark and stays. The same holds for values stored before 0.1.0.

The links from tasks to controls come with the task list, and an answer that carries links replaces all of them. If it holds an entry without a usable ID, the old links stay and the sync counts as partial. Tugboat sends no links between policies and controls, so those are the ones you made.

Links that you added or removed with `control link` and `control unlink` are applied to the synced records. When Tugboat's answer differs from such a change, your change is kept and one line for each record says so. A `docs/link_edits.json` that cannot be read stops `sync` before anything is written.

```bash
grctool sync --dry-run
```

| Flag | Meaning |
|---|---|
| `--controls` | sync controls only |
| `--dry-run` | show what would be synced without making changes |
| `--evidence` | sync evidence tasks only |
| `--force` | same as a sync without it: every sync reads every record |
| `--incremental` | same as a sync without it: every sync reads every record and writes only those that changed |
| `--policies` | sync policies only |
| `--procedures` | not supported: the command stops without syncing anything |

<a id="sync-provider"></a>

#### grctool sync provider

`grctool sync provider [name]`

**Preview.** Sync AccountableHQ or Google Drive.

**Preview. Google Drive sync has only run against a fake server, never against real Google. Google may change the text slightly on the way back. GRCTool shows a changed policy text and does not change your local policy until you accept it.**

```bash
grctool sync provider accountablehq --dry-run
grctool sync provider gdrive --direction outbound
```

- A dry run writes nothing.
- A plain Drive sync reports local edits to linked records and does not send them. `--direction outbound` sends them.
- **Drive policy text waits for you.** No run changes the name or content of an existing local policy from its Doc by itself, and no run overwrites a Doc that was edited. The run lists the policy, the lines that would change (long differences are shortened) and two commands: `--accept REF=CHANGE` takes the Doc's text, `--keep-local REF=CHANGE` sends the local text over it.
- `CHANGE` stands for exactly what was shown. If the Doc or the policy changed since, that policy is left alone, the new difference is shown and the command fails. Both flags may be repeated; neither has an "all".
- `--keep-local` sends the named policies and does nothing else: nothing is imported, created or sent for any other record, and the auditor folder is not refreshed. It cannot be combined with `--accept`, `--all`, `--direction`, `--conflict-policy`, `--link`, `--unlink` or `--retry-create`; `--dry-run` previews it.
- `conflict_policy`, `policy_conflict_policies`, `--conflict-policy`, `--direction`, schedules and the first sync of a linked Doc do neither. Where `remote_wins`, `local_wins` or `newest_wins` would overwrite a side, the change waits and the output says so. A dry run shows the same report.
- A waiting change is not an error. It is listed on each run until you settle it. A local edit to a policy whose Doc has not changed is sent with `--direction outbound` as before.
- New Docs still become new policies, and Sheet rows still update controls and evidence tasks.
- **Fields and links.** A pull changes only the fields the provider holds. A field that AccountableHQ leaves out of an answer keeps its local value; one it sends empty is cleared. AccountableHQ holds no links, so it changes none. The Drive control sheet shows links in "Mapped Policies" and "Mapped Evidence Tasks"; editing those cells changes no local link. A Drive pull keeps the line endings of the local file.
- **Conflicts.** When both sides changed, the default `manual` policy shows both and changes nothing. Set `conflict_policy` in the provider settings or `sync.conflict_policy`, or pass `--conflict-policy`. After an upgrade, expect conflicts where GRCTool cannot prove a local record unedited. Where no last synced copy exists, no setting, schedule or `newest_wins` decides: make both copies agree, or pass `--conflict-policy local_wins` or `remote_wins`, which then decides every conflict of that run.
- **Lost creates.** A create with no clear answer is not sent again and is not linked for you. HTTP 429 is a refusal, and that create is sent again. Look in the provider. If the record is there, `--link REF=ID`. If it is not, `--retry-create REF`.
- **Incomplete listings.** When a listing may be incomplete (AccountableHQ ignoring paging and giving no total, for example), the output says why. No record is reported as deleted from it and none is created. Look in the provider: `--link REF=ID` links a record that is there, and `--retry-create REF` sends one create for one that is not.
- **Unreadable files.** While a local file of a record type cannot be read, no remote record of that type is imported and the command exits non-zero, naming the file. The other records are synced.
- **Missing records.** A linked record the provider no longer lists fails every run until you restore it or `--unlink` it. `--unlink REF --retry-create REF` publishes it again. An unlinked record is not published again by itself.
- `--link`, `--unlink` and `--retry-create` cannot be used with `--all` or, for the first two, `--dry-run`. `--retry-create` is refused with `--direction inbound`.
- Deleting a record on one side does not delete it on the other.
- AccountableHQ has no conditional writes: an edit made there between GRCTool's read and its write is overwritten.

**Google Drive settings** (under the provider's `settings`):

- `credentials_file`, `root_folder_id`, and `impersonate_user` if you need it.
- Nothing is sent until you switch a type on: `scope_policies_enabled`, `scope_controls_enabled`, `scope_evidence_tasks_enabled`, or an include filter such as `scope_policies_include`.
- Filters per type: `scope_<type>_include`, `_exclude`, `_tags_include`, `_tags_exclude`, `_statuses_exclude`.
- Auditor folder: `auditor_folder: "true"` (listing `auditor_emails` also switches it on), `auditor_folder_name`, `auditor_exclude`, `auditor_exclude_statuses`, `auditor_exclude_tags`, `auditor_notify`, `auditor_revoke_unlisted`. Copies that an earlier version put there are not withdrawn.

| Flag | Meaning |
|---|---|
| `--accept strings` | Google Drive: apply a waiting change to a local policy, as REFERENCE=CHANGE as the report prints it |
| `--all` | Sync every registered sync provider |
| `--conflict-policy string` | Conflict resolution policy: manual, local_wins, remote_wins, newest_wins (default manual). Where no last synced copy exists, only local_wins or remote_wins given here decides; it applies to every conflict in this run |
| `--direction string` | Sync one way only: inbound (import), outbound (publish), or bidirectional (default) |
| `--dry-run` | Report what would be synced without writing anything |
| `--json` | Output in JSON format |
| `--keep-local strings` | Google Drive: send a local policy over a waiting change, as REFERENCE=CHANGE as the report prints it, and do nothing else |
| `--since string` | Has no effect for AccountableHQ and Google Drive: every record is compared |
| `--skip-auditor` | Skip the Google Drive auditor folder refresh |
| `--link strings` | Link a local record to a remote one before syncing, as REFERENCE=REMOTE_ID (Preview) |
| `--retry-create strings` | Allow one new create of an unlinked record, after a lost answer or an unlink (Preview) |
| `--unlink strings` | Remove the link of a record before syncing; it is not published again without --retry-create (Preview) |

<a id="sync-status"></a>

#### grctool sync status

Show each entity's last sync, conflicts and staleness. The last sync is the last time a sync saw the record, also when nothing in it had changed.

```bash
grctool sync status
grctool sync status --conflicts
```

| Flag | Meaning |
|---|---|
| `--conflicts` | Show only entities with unresolved conflicts |
| `--json` | Output in JSON format |
| `--provider string` | Filter to entities for this provider (tugboat, accountablehq, gdrive) |
| `--stale` | Show only stale entities |
| `--stale-after string` | Staleness threshold (Go duration, or a number with a 'd' day suffix) (default "7d") |
| `--type string` | Filter by entity type (policy, control, evidence_task) |

<a id="sync-summary"></a>

#### grctool sync summary

Show counts and data age.

```bash
grctool sync summary
```

<a id="sync-audit-log"></a>

#### grctool sync audit-log

Show what past provider syncs did.

```bash
grctool sync audit-log --runs
```

| Flag | Meaning |
|---|---|
| `--actor string` | Filter by the actor that ran the sync |
| `--conflicts` | Show only conflict operations |
| `--direction string` | Filter by direction: inbound, outbound, bidirectional, none |
| `--entity-id string` | Filter by entity ID or provider-side external ID |
| `--entity-type string` | Filter by entity type: policy, control, evidence_task |
| `--errors` | Show only failed operations |
| `--json` | Output in JSON format |
| `--limit int` | Maximum entries to show (0 for all) (default 50) |
| `--operation string` | Filter by operation: pull, push, conflict_resolved, conflict_manual, error |
| `--policy string` | Filter by policy ID (shorthand for --entity-type policy --entity-id) |
| `--provider string` | Filter by provider name (e.g. accountablehq) |
| `--run string` | Show only this run ID (e.g. 20260318-040000) |
| `--runs` | List sync runs and their summaries instead of individual entries |
| `--since string` | Only entries at or after this time (YYYY-MM-DD, RFC3339, or a duration such as 168h) |
| `--until string` | Only entries at or before this time (YYYY-MM-DD, RFC3339, or a duration such as 24h) |

<a id="sync-validate"></a>

#### grctool sync validate

Check local files; with Tugboat configured, compare the number of records linked to Tugboat with Tugboat's. Exits non-zero when a file is corrupt or missing, `docs/link_edits.json` included. Each broken link is listed. A task with no framework gets a note only when nothing linked to it has one either.

```bash
grctool sync validate
```

| Flag | Meaning |
|---|---|
| `--controls` | validate controls only |
| `--evidence` | validate evidence tasks only |
| `--framework string` | validate specific framework only |
| `--json` | output validation results as JSON |
| `--policies` | validate policies only |

## Terraform index

<a id="terraform-index"></a>

### grctool terraform-index

Build and query an index of the security attributes of your Terraform code. The paths to scan are `evidence.tools.terraform.scan_paths` in the configuration; the index is kept under the cache directory.

<a id="terraform-index-build"></a>

#### grctool terraform-index build

Scan the configured paths and write the index.

```bash
grctool terraform-index build
```

| Flag | Meaning |
|---|---|
| `--force` | Force rebuild even if index is fresh |
| `--output string` | also write a copy of the index to this path |
| `--paths strings` | Additional paths to scan (supplements config) |

<a id="terraform-index-status"></a>

#### grctool terraform-index status

Show the index, if there is one.

<a id="terraform-index-query"></a>

#### grctool terraform-index query

Query an existing index.

| Flag | Meaning |
|---|---|
| `--attribute string` | Query by security attribute (e.g., encryption) |
| `--control string` | Query by SOC2 control code (e.g., CC6.8) |
| `--environment string` | Query by environment (e.g., prod, staging) |
| `--output string`, `-o` | Output format (summary\|json\|csv\|markdown) (default "summary") |
| `--resource-type string` | Query by Terraform resource type (e.g., aws_kms_key) |

<a id="terraform-index-validate"></a>

#### grctool terraform-index validate

Check an existing index.

<a id="terraform-index-clear"></a>

#### grctool terraform-index clear

Delete the index.

| Flag | Meaning |
|---|---|
| `--yes`, `-y` | Skip confirmation prompt |

## Evidence tools

`tool` commands print JSON. Terraform tools need `evidence.tools.terraform.enabled: true` and `scan_paths`. GitHub tools need a GitHub token or a `gh` login.

<a id="tool"></a>

### grctool tool

Flags here apply to every `tool` subcommand.

| Flag | Meaning |
|---|---|
| `--output string` | output format (json) (default "json") |
| `--quiet` | quiet mode - compact JSON output |
| `--task-ref string` | task reference (ET-101, 328001, etc.) |

<a id="tool-list"></a>

#### grctool tool list

List registered tools.

```bash
grctool tool list
```

<a id="tool-stats"></a>

#### grctool tool stats

Count registered tools.

```bash
grctool tool stats
```

<a id="tool-evidence-task-list"></a>

#### grctool tool evidence-task-list

Tasks as JSON.

```bash
grctool tool evidence-task-list
```

| Flag | Meaning |
|---|---|
| `--aec-status strings` | filter by AEC status (enabled, disabled, na) |
| `--assignee string` | filter by assignee name |
| `--category strings` | filter by category (Infrastructure, Personnel, Process, Compliance, Monitoring, Data) |
| `--collection-type strings` | filter by collection type (Manual, Automated, Hybrid) |
| `--complexity strings` | filter by complexity level (Simple, Moderate, Complex) |
| `--due-soon` | show tasks due within 7 days |
| `--framework string` | filter by framework (soc2, iso27001, etc) |
| `--limit int` | maximum number of tasks to return (0 = no limit) |
| `--overdue` | show only overdue tasks |
| `--priority strings` | filter by priority (high, medium, low) |
| `--sensitive` | show only sensitive data tasks |
| `--status strings` | filter by status (pending, completed, overdue) |

<a id="tool-evidence-task-details"></a>

#### grctool tool evidence-task-details

One task.

```bash
grctool tool evidence-task-details --task-ref ET-0001
```

| Flag | Meaning |
|---|---|
| `--task-ref string` | task reference (ET-101, ET101, or numeric ID) |

<a id="tool-evidence-relationships"></a>

#### grctool tool evidence-relationships

Links between a task, controls and policies.

```bash
grctool tool evidence-relationships --task-ref ET-0001
```

| Flag | Meaning |
|---|---|
| `--depth int` | analysis depth (1=direct, 2=extended, 3=full) (default 2) |
| `--include-controls` | include control relationships (default true) |
| `--include-policies` | include policy relationships (default true) |
| `--task-ref string` | task reference (ET-101, ET101, or numeric ID) |

<a id="tool-evidence-writer"></a>

#### grctool tool evidence-writer

Write a file into a task's current window.

```bash
echo "user,role" > users.csv
grctool tool evidence-writer --task-ref ET-0001 --title "User list" --file users.csv --format csv --source-type manual
```

| Flag | Meaning |
|---|---|
| `--content string` | Evidence content (or use --file or stdin) |
| `--controls strings` | Control references this evidence addresses (comma-separated) |
| `--file string` | Read evidence content from file |
| `--format string` | Output format: markdown or csv (default "markdown") |
| `--reasoning string` | Why this evidence is relevant and what it demonstrates |
| `--source-location string` | Source location (file path, URL, or description) |
| `--source-type string` | Type of evidence source: terraform, github, google_docs, manual, screenshot, api, database |
| `--status string` | Evidence collection status: complete, partial, pending (default "complete") |
| `--summary string` | Brief summary for the collection plan |
| `--task-ref string` | Evidence task reference (e.g., ET1, ET-101, 327992) |
| `--title string` | Evidence document title |
| `--update-plan` | Whether to update the collection plan (default true) |

<a id="tool-prompt-assembler"></a>

#### grctool tool prompt-assembler

Assemble the prompt for a task.

```bash
grctool tool prompt-assembler --task-ref ET-0001
```

| Flag | Meaning |
|---|---|
| `--context-level string` | context level (minimal, standard, comprehensive) (default "standard") |
| `--include-examples` | include example evidence (default true) |
| `--output-format string` | output format (markdown, csv, json) (default "markdown") |
| `--save-to-file` | save prompt to file (default true) |
| `--task-ref string` | task reference (ET-101, ET101, or numeric ID) |

<a id="tool-policy-summary-generator"></a>

#### grctool tool policy-summary-generator

Summarize a policy for a task.

```bash
grctool tool policy-summary-generator --task-ref ET-0001 --policy-id POL-0001
```

| Flag | Meaning |
|---|---|
| `--output-format string` | output format (markdown, json) (default "markdown") |
| `--policy-id string` | policy ID (POL-001, 94641, etc.) |
| `--save-to-file` | save summary to file (default true) |
| `--task-ref string` | task reference (ET-101, ET101, or numeric ID) |

<a id="tool-control-summary-generator"></a>

#### grctool tool control-summary-generator

Summarize a control for a task.

```bash
grctool tool control-summary-generator --task-ref ET-0001 --control-id CC6.1
```

| Flag | Meaning |
|---|---|
| `--control-id string` | control ID (CC1.1, 11057785, etc.) |
| `--output-format string` | output format (markdown, json) (default "markdown") |
| `--save-to-file` | save summary to file (default true) |
| `--task-ref string` | task reference (ET-101, ET101, or numeric ID) |

<a id="tool-docs-reader"></a>

#### grctool tool docs-reader

Search Markdown files.

```bash
grctool tool docs-reader --docs-path . --query access
```

| Flag | Meaning |
|---|---|
| `--docs-path string` | path to documentation directory (default "docs/") |
| `--extract-sections` | extract relevant sections from markdown (default true) |
| `--max-results int` | maximum number of results to return (default 20) |
| `--min-relevance float` | minimum relevance score to include results (default 0.1) |
| `--pattern string` | glob pattern for files to search (default "*.md") |
| `--query string` | search query/keywords |

<a id="tool-name-generator"></a>

#### grctool tool name-generator

Suggest a file name for a stored evidence task, control or policy from its name, by fixed rules; no model is called.

```bash
grctool tool name-generator --document-type policy --reference-id POL-0001
```

| Flag | Meaning |
|---|---|
| `--batch-mode` | name every stored document of the type; --reference-id is not needed |
| `--document-type string` | document type: evidence, control, or policy |
| `--reference-id string` | document reference ID (ET-101, AC-1, POL-001, etc.) |

<a id="tool-terraform-scanner"></a>

#### grctool tool terraform-scanner

Find Terraform resources. Comments are not read. When a file has an error, the blocks before the error are listed, and the report names the file and says that it is incomplete. This needs at least one file without an error; otherwise the command fails. Secrets that it can recognise are left out of the report. It cannot recognise every secret, so check a report before you share it.

```bash
grctool tool terraform-scanner --resource-types aws_kms_key
```

| Flag | Meaning |
|---|---|
| `--control-hint string` | only resources related to this control (e.g., CC6.8) |
| `--max-results int` | maximum number of results to return (1 to 1000); the report says when there are more (default 100) |
| `--output-format string` | output format (json, csv, markdown) (default "json") |
| `--pattern string` | only resources whose type, name or source matches this regular expression, ignoring case (e.g., 'encrypt\|kms') |
| `--resource-types strings` | only these resource types, comma-separated; * matches any text (e.g., aws_iam_role,aws_s3_*) |
| `--use-cache` | accepted for older scripts; every run reads the files (default true) |

<a id="tool-terraform-hcl-parser"></a>

#### grctool tool terraform-hcl-parser

Parse Terraform files and run a fixed list of security checks. The report names the checks, the values it could not decide, and what it could not read. A resource counts as redundant only when the code shows at least two instances of it.

| Flag | Meaning |
|---|---|
| `--analyze-ha` | Say which resources are set up more than once (default true) |
| `--analyze-security` | Run the security checks (default true) |
| `--control-mapping strings` | Only the checks and relations of these SOC 2 controls (e.g., CC6.1,CC6.8) |
| `--include-diagnostics` | List the errors and warnings of the HCL parser for each file (detailed format) |
| `--include-modules` | List module calls, and what depends on them (default true) |
| `--output-format string` | Output format: detailed, summary, or security-only (default "summary") |
| `--scan-paths strings` | Files or folders to read; * and ** match names (required) |

<a id="tool-terraform-hcl-parser-analyze"></a>

##### grctool tool terraform-hcl-parser analyze

`grctool tool terraform-hcl-parser analyze [paths...]`

Security and availability analysis.

```bash
grctool tool terraform-hcl-parser analyze ./tf
```

| Flag | Meaning |
|---|---|
| `--format string` | Output format: detailed, summary, security-only (default "summary") |
| `--high-availability` | Say which resources are set up more than once (default true) |
| `--security` | Run the security checks (default true) |

<a id="tool-terraform-hcl-parser-security"></a>

##### grctool tool terraform-hcl-parser security

`grctool tool terraform-hcl-parser security [paths...]`

Security findings. Give a path.

```bash
grctool tool terraform-hcl-parser security ./tf
```

| Flag | Meaning |
|---|---|
| `--controls strings` | Only the checks of these controls (e.g., CC6.8,CC7.1) |

<a id="tool-terraform-hcl-parser-topology"></a>

##### grctool tool terraform-hcl-parser topology

`grctool tool terraform-hcl-parser topology [paths...]`

Resource topology.

```bash
grctool tool terraform-hcl-parser topology ./tf
```

| Flag | Meaning |
|---|---|
| `--format string` | Output format: detailed or summary (default "summary") |

<a id="tool-terraform-hcl-parser-validate"></a>

##### grctool tool terraform-hcl-parser validate

`grctool tool terraform-hcl-parser validate [paths...]`

Syntax check.

```bash
grctool tool terraform-hcl-parser validate ./tf
```

| Flag | Meaning |
|---|---|
| `--include-warnings` | Also list the warnings of the HCL parser |

<a id="tool-atmos-stack-analyzer"></a>

#### grctool tool atmos-stack-analyzer

Read the Atmos stack files below the Terraform scan paths, compare environments, and check the Terraform code of the components. Imports are not followed, and nothing is read from a cloud account. Secrets that it can recognise are left out. Without any stack the command fails.

```bash
grctool tool atmos-stack-analyzer
```

| Flag | Meaning |
|---|---|
| `--compliance-frameworks strings` | Frameworks to list controls for (only SOC2 is mapped) |
| `--environments strings` | Specific environments to analyze (e.g., dev,staging,prod). Leave empty for all environments |
| `--include-drift-analysis` | Compare the stack files between environments (default true) |
| `--output-format string` | Output format: detailed_json, summary_markdown, compliance_csv, drift_report (default "detailed_json") |
| `--security-focus string` | Only findings of this kind: encryption, network, iam, monitoring, backup (no check covers it), all (default "all") |
| `--stack-names strings` | Specific stack names to analyze (e.g., vpc,app,db). Leave empty for all stacks |

<a id="tool-atmos-stack-analyzer-compliance"></a>

##### grctool tool atmos-stack-analyzer compliance

How many findings each stack has, and the SOC 2 controls they belong to. No other framework is mapped, and there is no score. `--compliance-frameworks` is required.

```bash
grctool tool atmos-stack-analyzer compliance --compliance-frameworks SOC2
```

| Flag | Meaning |
|---|---|
| `--compliance-frameworks strings` | Frameworks to list controls for (required; only SOC2 is mapped) |
| `--output-format string` | Output format for compliance report (default "compliance_csv") |

<a id="tool-atmos-stack-analyzer-drift"></a>

##### grctool tool atmos-stack-analyzer drift

Differences between the stack files of the environments. What is deployed is not read.

```bash
grctool tool atmos-stack-analyzer drift
```

| Flag | Meaning |
|---|---|
| `--environments strings` | Specific environments to compare for drift |
| `--stack-names strings` | Specific stacks to analyze for drift |

<a id="tool-atmos-stack-analyzer-security"></a>

##### grctool tool atmos-stack-analyzer security

Findings in the stacks and in their Terraform code.

```bash
grctool tool atmos-stack-analyzer security
```

| Flag | Meaning |
|---|---|
| `--compliance-frameworks strings` | Compliance frameworks to check against |
| `--security-focus string` | Security domain to focus on (default "all") |

<a id="tool-github-permissions"></a>

#### grctool tool github-permissions

Repository access. A list that GitHub refuses to show is "not readable" and has no count.

```bash
grctool tool github-permissions --repository owner/repo
```

| Flag | Meaning |
|---|---|
| `--include-org-members` | include the members of the organization that owns the repository (default true) |
| `--output-format string` | output format (detailed, matrix: tables only, summary: counts only) (default "detailed") |
| `--repository string` | repository in format 'owner/repo' (e.g., 'octocat/Hello-World') |
| `--use-cache` | use GitHub answers kept for up to 30 minutes (default true) |

<a id="tool-github-deployment-access"></a>

#### grctool tool github-deployment-access

Deployment environment rules.

```bash
grctool tool github-deployment-access --repository owner/repo
```

| Flag | Meaning |
|---|---|
| `--environment string` | only this environment |
| `--include-branch-rules` | include the protection of the default and protected branches (default true) |
| `--output-format string` | output format (detailed, matrix: tables only, summary: counts only) (default "detailed") |
| `--repository string` | repository in format 'owner/repo' (e.g., 'octocat/Hello-World') |

<a id="tool-github-security-features"></a>

#### grctool tool github-security-features

Repository security settings. What GitHub refuses to show is "not readable", not "disabled" or "none".

```bash
grctool tool github-security-features --repository owner/repo
```

| Flag | Meaning |
|---|---|
| `--include-compliance-mapping` | list the SOC 2 criteria each feature relates to |
| `--include-policy-analysis` | include the security policy file (SECURITY.md) (default true) |
| `--output-format string` | output format (detailed, matrix: tables only, summary: counts only) (default "detailed") |
| `--repository string` | repository in format 'owner/repo' (e.g., 'octocat/Hello-World') |

<a id="tool-github-workflow-analyzer"></a>

#### grctool tool github-workflow-analyzer

GitHub Actions workflows. The report names the files it could not read, and says nothing about them. The command fails when it cannot tell whether the repository has workflows, or when no workflow that was asked for can be read.

```bash
grctool tool github-workflow-analyzer
```

| Flag | Meaning |
|---|---|
| `--analysis-type string` | type of workflow analysis (security, deployment, approval, full) (default "full") |
| `--check-branch-protection` | include the protection of the default and protected branches (default true) |
| `--filter-workflows stringArray` | only workflows whose name or file matches this pattern (e.g., '*deploy*'); repeat for more |
| `--include-content` | add the content of each workflow file |
| `--repository string` | repository in format 'owner/repo' (default: evidence.tools.github.repository) |
| `--use-cache` | use GitHub answers kept for up to 30 minutes (default true) |

<a id="tool-github-review-analyzer"></a>

#### grctool tool github-review-analyzer

Pull request reviews. When the rules of a branch cannot all be read, the tool does not say that a pull request meets them: the answer is "no" or "unknown". Skipped and neutral checks are counted apart from passed ones.

```bash
grctool tool github-review-analyzer --analysis-period 90d
```

| Flag | Meaning |
|---|---|
| `--analysis-period string` | period in which a pull request was opened, closed or merged (30d, 90d, 180d, 1y) (default "90d") |
| `--check-compliance` | compare merged pull requests with the review rules of their branch (default true) |
| `--detailed-metrics` | include figures for each reviewer and the time to the first review (default true) |
| `--include-security-prs` | list security-related pull requests in a section of their own (default true) |
| `--max-prs int` | maximum number of pull requests to read, newest change first (1 to 1000) (default 200) |
| `--repository string` | repository in format 'owner/repo' (default: evidence.tools.github.repository) |
| `--state string` | PR state to analyze (open, closed, merged, all) (default "all") |
| `--use-cache` | use GitHub answers kept for up to 30 minutes (default true) |

<a id="tool-github-searcher"></a>

#### grctool tool github-searcher

Search commits, workflow files, issues and pull requests. The command fails when GitHub refuses every search that applies. `schedule` and `evidence update` search for the name of the task.

```bash
grctool tool github-searcher --query security
```

| Flag | Meaning |
|---|---|
| `--labels strings` | only issues and pull requests with all of these labels |
| `--limit int` | maximum number of results to return in total (1 to 500) (default 50) |
| `--query string` | search query for GitHub content |
| `--repository string` | repository in format 'owner/repo' (default: evidence.tools.github.repository) |
| `--search-type string` | search type (commit, workflow, issue, pr, all) (default "all") |
| `--since string` | only commits, workflow changes, and issues or pull requests opened since this date (YYYY-MM-DD) |
| `--use-cache` | use GitHub answers kept for up to 30 minutes (default true) |

<a id="tool-google-workspace"></a>

#### grctool tool google-workspace

**Preview.** Read a Drive folder, Doc, Sheet or Form with a service account.

```bash
grctool tool google-workspace --document-id YOUR_DOCUMENT_ID --document-type docs
```

| Flag | Meaning |
|---|---|
| `--credentials-path string` | Path to Google service account credentials JSON file |
| `--document-id string` | Google document ID (from URL or share link) |
| `--document-type string` | Type of Google document: drive, docs, sheets, forms (default "drive") |
| `--include-metadata` | Include what Google returned about the document, such as owner and times (drive) or the revision ID (docs) (default true) |
| `--include-revisions` | No effect: revision history is not read, and the report says so |
| `--max-results int` | For a Drive folder: how many files to list (1 to 1000) (default 20) |
| `--search-query string` | For a Drive folder: only files whose text contains this |
| `--sheet-range string` | For sheets: range to extract (e.g., 'A1:D10', 'Sheet1!A:Z') |

<a id="tool-context"></a>

#### grctool tool context

Describe a Go codebase for an agent.

| Flag | Meaning |
|---|---|
| `--output-dir string` | output directory for context cache (default ".ai-context") |
| `--pretty` | pretty print JSON output (default true) |
| `--save` | save output to cache files (default true) |

<a id="tool-context-summary"></a>

##### grctool tool context summary

Codebase summary.

```bash
grctool tool context summary
```

| Flag | Meaning |
|---|---|
| `--include-metrics` | include detailed metrics (default true) |

<a id="tool-context-interfaces"></a>

##### grctool tool context interfaces

Go interfaces.

```bash
grctool tool context interfaces
```

| Flag | Meaning |
|---|---|
| `--include-methods` | include method signatures (default true) |

<a id="tool-context-deps"></a>

##### grctool tool context deps

Dependencies.

```bash
grctool tool context deps
```

| Flag | Meaning |
|---|---|
| `--include-internal` | include internal package dependencies (default true) |

<a id="tool-context-all"></a>

##### grctool tool context all

All of the above.

```bash
grctool tool context all
```

## Tool management

Helpers for agents and automation.

<a id="tool-management"></a>

### grctool tool-management

Helper commands.

<a id="tool-management-evidence-generator"></a>

#### grctool tool-management evidence-generator

Run evidence tools for a task and join their reports; no model is called. `terraform` runs `terraform-scanner`, `github` runs `github-permissions`, and `docs` runs `docs-reader` with the task's name as the query. A file is written only when every tool succeeded. A tool that fails is listed under `not_collected`, and the command then ends with an error.

```bash
grctool tool-management evidence-generator --task-ref ET-0001 --tools terraform
```

| Flag | Meaning |
|---|---|
| `--format string` | output format (markdown, csv, json) (default "markdown") |
| `--output-dir string` | directory to save generated evidence |
| `--prompt-file string` | path to prompt file |
| `--task-ref string` | evidence task reference (e.g., ET1, ET42) |
| `--tools strings` | tools to run (default [terraform,github,docs]) |

<a id="tool-management-evidence-validator"></a>

#### grctool tool-management evidence-validator

Check the text of one evidence file, or of every file in the newest window of a task. A file must be inside the data directory. The scores come from the issues found; they do not say whether the evidence is sufficient.

```bash
grctool tool-management evidence-validator --task-ref ET-0001
```

| Flag | Meaning |
|---|---|
| `--evidence-file string` | path to evidence file |
| `--task-ref string` | evidence task reference |
| `--validation-level string` | validation level (basic, standard, comprehensive) (default "standard") |

<a id="tool-management-storage-read"></a>

#### grctool tool-management storage-read

Read a file under the data directory.

```bash
grctool tool-management storage-read --path docs/policy_registry.csv
```

| Flag | Meaning |
|---|---|
| `--format string` | force format detection (json, yaml, markdown, text) |
| `--path string` | file path to read (required) |
| `--with-metadata` | include metadata in response |

<a id="tool-management-storage-write"></a>

#### grctool tool-management storage-write

Write a file under the data directory.

```bash
grctool tool-management storage-write --path notes/example.txt --content "hello"
```

| Flag | Meaning |
|---|---|
| `--content string` | content to write (required) |
| `--create-dirs` | create parent directories if needed (default true) |
| `--format string` | content format (auto-detected if empty) |
| `--path string` | file path to write (required) |

<a id="tool-management-grctool-run"></a>

#### grctool tool-management grctool-run

Run one of a short list of commands: `sync`, `evidence`, `policy`, `control`, `config`. Put the subcommand first in `--args`, then its flags. `sync` takes flags only. Only listed subcommands and flags are run.

It runs the program it is part of, never another `grctool` found on `PATH`. If it
cannot find its own file, it fails.

```bash
grctool tool-management grctool-run --command evidence --args list
```

| Flag | Meaning |
|---|---|
| `--args strings` | command arguments |
| `--capture-output` | capture stdout/stderr (default true) |
| `--command string` | grctool command to execute (required) |
| `--timeout int` | command timeout in seconds (default 300) |

<a id="tool-management-tugboat-sync"></a>

#### grctool tool-management tugboat-sync

Run the same sync as `grctool sync` and print its result as JSON. A sync that is not complete ends with an error.

| Flag | Meaning |
|---|---|
| `--json-output` | return JSON output (default true) |
| `--resources strings` | what to sync: policies, controls, evidence_tasks, relationships (part of the last two) or all (default [policies,controls,evidence_tasks]) |
| `--stats-only` | return only sync statistics |
