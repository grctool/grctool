# Changelog

All notable changes to this project are listed here. The project is before 1.0:
commands and file formats can still change between releases.

## [0.1.0] - Unreleased

GRCTool keeps your policies, controls, evidence tasks and auditor requests in
local files. No compliance platform is needed. Tugboat Logic, AccountableHQ and
Google Drive are optional providers.

### Before you upgrade

Back up your data directory first. Set aside an hour to check the points below
if you have a workspace from v0.0.5.

**Tools and configuration**

- Building from source needs Go 1.26 or newer.
- `TUGBOAT_BASE_URL`, `TUGBOAT_ORG_ID` and `LOG_LEVEL` now override the
  configuration file. They were ignored before. Unset any you did not mean.
- Without configured variables, `{{organization.name}}` and `[Organization Name]`
  stay in the text. Earlier versions put a fixed company name there. Set
  `interpolation.variables.organization.name` to fill in yours.
- `interpolation.enabled: false` now leaves names such as
  `{{organization.name}}` unfilled in every command. It was ignored before,
  except by Google Drive sync. Without the setting they are filled in, as before.
- `evidence generate` does what its flags say, also with `--all`: `--output-dir`
  writes there and not in the data folder, `--format` decides what the prompt
  asks for, `--with-tool-data` runs the tools, and
  `evidence.generation.max_tool_calls` limits them. They were ignored in part
  before. Without `--format` or a configured format the prompt now asks for CSV,
  as the help always said. An unknown tool, another format, or a task together
  with `--all` is refused. `--all` exits non-zero when a task failed.
- The `schedules` and `lifecycle.audit_periods` settings are checked every time
  the configuration loads. A bad entry now stops any command.
- `config show` prints only settings that are known to be harmless, such as
  switches, endpoints and conflict policies. Keys, credential file paths,
  addresses and Drive folder IDs show as `[REDACTED]`.
- `tool-management grctool-run` wants the subcommand first in `--args`, then
  the flags: `--args list,--status,pending`.
- Commands print their results to stdout. Many used stderr, so
  `control list > file` wrote an empty file. Progress lines, warnings, errors
  and prompts go to stderr, and JSON output on stdout is nothing but JSON.
  Change any script that read results from stderr.
- `init` keeps your own text in `CLAUDE.md` and adds its guide between two
  marker lines. A guide written by v0.0.5 is copied aside and replaced. A guide
  file you edited is left alone unless you pass `--force`, which backs it up.

**Sign-in and size limits**

- `auth login` saves nothing when the check of the captured credentials fails.
  `--skip-validation` saves them anyway.
- `auth login` reads cookies only from a Safari tab on the exact host of your
  Tugboat web address.
- A file of more than 20 MB is not downloaded, and evidence validation now
  rejects it. The validation limit was 50 MB.
- A Tugboat or AccountableHQ list of more than 1,000 pages is reported as
  incomplete.
- `auth logout` also removes cached sign-in tokens.

**Evidence to collect again**

- Evidence from `github-permissions`, `github-deployment-access`,
  `github-security-features`, `github-workflow-analyzer` and
  `github-review-analyzer` holds no data. Before this version these tools wrote
  a fixed line such as "Detailed permissions report" and nothing from GitHub.
  `evidence review` names such files, and `evidence evaluate` fails the window.
  Delete the files and run the tool or `evidence update` again.
- `terraform-scanner` ignored `--resource-types`, `--pattern`, `--control-hint`
  and `--max-results`, so a report made with them lists every resource. Run it
  again. Scan paths with `**`, which the default has, matched no file; they work
  now. A scan that can read no file fails instead of reporting no resources.
  Its reports also held passwords and keys that are written in the Terraform
  code. Those it can recognise, by the name of the setting or by a known form
  such as an AWS key or a password in a URL, are now left out, also when the
  value runs over several lines. Settings such as `http_tokens = "required"`
  stay. It cannot recognise every secret: check reports, also stored ones,
  before you share them.
- `terraform-scanner` listed resources in comments and in broken code. It now
  lists only whole blocks of valid code. It names each file with an error and
  says that the report is incomplete.
- `terraform-hcl-parser` reported "No security findings" whatever the code said.
  It now runs a fixed list of checks and names them. A value it cannot decide
  from the code is listed as not decided.
- `terraform-security-analyzer`, a tool name for schedules and tool mappings,
  is now another name for `terraform-hcl-parser` and runs its checks. A report
  from the old tool cannot be compared with a new one. Put
  `terraform-hcl-parser` in your mappings.
- `atmos-stack-analyzer` showed a compliance score that meant nothing, ignored
  `--environments`, `--stack-names` and `--compliance-frameworks`, and said
  there was no drift when it had found no stack. The score is gone. Its reports
  could hold passwords from stack variables: check stored ones before you share
  them.
- `tool-management evidence-generator` and `tugboat-sync` could report success
  for tools that had failed and for a sync that had not run. They now fail.
  `evidence-generator` writes a file only when every tool succeeded. Files that
  an earlier version wrote after a failure are not accepted: `evidence review`
  names them, `evidence evaluate` fails the window, and `evidence update` reports
  the task as failed. Delete them and collect again.
  `evidence-validator --task-ref` gave a fixed score; it now reads the files.
- `google-workspace` gave the time of the run as the creation and modification
  time of a Doc, Sheet or Form. It now gives the times Drive reports, or none.
- The GitHub tools now need a GitHub token, and fail when GitHub cannot be
  read. What the token may not read is listed in the report as not readable,
  and its count in the metadata is null. Such a gap is never reported as none,
  disabled or compliant.
- `github-searcher` and `github-enhanced` in a schedule or in `evidence update`
  now search for the name of the task. They had no search words before and
  collected nothing.

**Evidence folders**

- New evidence goes to `evidence/<ref>/<window>/`, for example
  `evidence/ET-0001/2026-Q4/`. Older folders are still read.
- GRCTool decides which task a folder belongs to from the files it wrote there,
  and otherwise from the folder name. If those disagree, or the name fits two
  tasks, it cannot tell. It names the folder, says how to settle it, and does
  not read, move or write it.
- A folder whose own records name another task or window is not scored,
  reviewed, packaged or uploaded. These are the collection plan, the generation
  metadata and the submission records. GRCTool names the file that disagrees and
  where to move the folder. Folders without such records work as before.
- `evidence migrate` renames old folders. It never overwrites. It names each
  folder it left alone and exits non-zero.

**Files and links on disk**

- New files that GRCTool keeps, and evidence packages, can be read by their
  owner only. A file it replaces keeps its permissions, so records and evidence
  from an earlier version stay as they were. `CLAUDE.md` is still shared, and a
  report or export you name with `--output` follows your umask. Sign-in caches
  and configuration files that can hold credentials are always owner-only.
- The data folder, and each folder directly in it such as `docs` or `evidence`,
  may be a link. A link inside the evidence folder is refused, even one that
  points back into it. Move the files in, or link the whole evidence folder.
- `storage.paths.evidence`, `prompts`, `cache` and the other `*_cache` keys do
  not choose a folder. Setting one now prints a warning that names the folder
  in use.

**Submitting and packaging**

- Uploading to Tugboat Logic is a preview, tested only against fake servers. It
  needs `tugboat.base_url`, `org_id`, `username`, `password`, a collector URL
  for the task, and `TUGBOAT_API_KEY` in the environment.
- A collector that answers with a redirect is refused, and the upload counts as
  unknown: it may have arrived.
- `evidence submit` skips files the collector already accepted. `--force` retries
  uploads that are pending or unknown. When every file is accepted, `--force`
  sends them all again.
- `evidence submit` sends the date recorded when the evidence was collected.
  Earlier versions sent today's date, which filed a late upload in the wrong
  period. For a past window with no recorded date in it, nothing is sent until
  you give one with `--collected-date YYYY-MM-DD`.
- A file that is sent again keeps the date it was sent with before.
  `--collected-date` overrides it, and the output names both dates.
- A recorded date counts only for the bytes it was recorded for. After you
  replace a file, its old date is not sent. Records from v0.0.5 without a
  checksum still count.
- Only a clear success counts as accepted: HTTP 200 or 201 that does not say
  otherwise in its body. A refusal (HTTP 4xx) is a failure, and the next run
  sends the file again. All else is unknown: HTTP 200 that says no, HTTP 202,
  `pending`, a contradiction, an unreadable answer, a server error (HTTP 5xx)
  and a timeout. FEAT-010 has the full table.
- If an upload's outcome is unknown, check the collector before you retry.
- If a task's collector address changed since files of the window were sent,
  nothing goes to the new one without `--force`. The history keeps a digest of
  the address, not the address. Uploads by earlier versions have no digest and
  still count as sent. What counts for a file is its latest outcome at the
  configured address; one accepted elsewhere is not shown as accepted.
- `evidence submit --dry-run` shows what the run would send with the same flags:
  the files, their dates and why others are left out. It writes nothing.
- `submit` checks the type and the size of every file before it sends the first.
- `.submission/history.yaml` keeps the collector's own answer for each accepted
  file: its message, status and ID. Credentials in it are removed.
- Run `submit` for one shared folder from one computer at a time.
- `submit` also sends files in subfolders, under their base name. It stops on an
  unreadable file or a linked subfolder. Two different files with one name in a
  window are refused before anything is sent.
- `evidence package` includes files that `submit` moved to `.submitted/` and
  recorded as accepted. `--strict` writes nothing when a request has no raw data
  or a folder's task cannot be told.
- `evidence package` gives every row of `--from` its own folder. Rows that repeat
  a request end in `_2`, `_3` and so on. They shared one folder before.
- `evidence package` refuses an `--output` that would replace the `--from` file
  or write inside the data folder, or that ends in `.csv`. If the zip or the list
  cannot be written, the files of an earlier run are still there.
- A `--from` row with more or fewer cells than the header is refused, with its
  row number. So are a `--match-column` that is in the header twice and a row
  that fits two requests; the first one was taken before.
- Two `evidence package` runs for one output take turns, so the zip and the list
  beside it are always of the same run. After a killed run, the next one repairs
  the pair.
- A score passes only when `evidence review` says pass. A warning was stored and
  packaged as a pass. A package and its list now say so when a score did not
  pass; `--strict` still does not fail for it. Scores stored by earlier versions are read the same way.
- Scoring a file is no longer shown as collecting it. Evidence added by hand,
  with no recorded collection, shows `Collected: not recorded`.
- `evidence review` says `NOT EVALUATED` for evidence nobody has scored. It said
  it was ready.
- A stored score turns **out of date** when files are added, changed or removed.
  Run `evidence update` or `evidence evaluate` again.

**Exit codes and checks**

- `schedule` and `lifecycle` exit 2 for a bad flag, argument, configuration or
  audit period. `schedule run` exits 1 when some task failed.
- `schedule status` counts a policy approval or control test that you recorded
  with `lifecycle transition`, and uses the latest of that and the provider's
  date. Each approval of a policy makes a new `approved_version` in
  `.state/lifecycle_state.yaml`. `lifecycle transition audit_period` records its
  `--reason`.
- `evidence update` exits 2 when no audit period covers today and you pass no
  `--period`, `--task` or `--all-tasks`.
- `sync` exits non-zero when a listing failed or is not complete, or when a
  record, its links, a submitted file or a task's list of them could not be
  saved. What did succeed stays saved. A failed listing used to exit 0.
- `sync provider` exits non-zero while a local file of a record type it syncs
  cannot be read. What such a file holds takes no part in the sync.
- `index lookup` names a local file it cannot read instead of saying that
  nothing matches.
- `sync --procedures` is refused before anything is contacted. It synced nothing
  and reported success.
- `sync validate` exits non-zero when a local file is corrupt or missing.
- `validate-data` exits non-zero on a critical issue, or when the score is below
  `--fail-below` or `validation.fail_below`.

**Submitted files and links**

- `sync` now saves the files submitted in Tugboat Logic. Earlier versions could
  report success and save none. The first run may download many files.
- `sync` and `evidence download` no longer retrieve a submission withdrawn at
  the provider, and no longer file one with an unreadable collected date in the
  current quarter. `download` did both before. The undated one is counted as not
  saved, and `sync` exits non-zero until you place it with
  `evidence download <ref> --window <window>`. Copies already saved are kept.
- Only a task's Tugboat link names it in Tugboat. A number that another provider
  gave is no longer used, so another task's files are not saved under it. Tasks
  that v0.0.5 synced from Tugboat keep working without a link.
- `evidence download` finds Tugboat also when another provider, such as
  AccountableHQ, is listed under `providers.providers`.
- `evidence download --window` and `--end-date` include submissions collected at
  any time on the last day. With `--list-only --output json`, a task without a
  provider ID gives the usual document with an empty list, and `quiet` prints
  nothing for it.
- An earlier full `sync` could erase what a Tugboat list answer does not carry,
  including links. The next full `sync` brings back the links from tasks to
  controls, and the content, tags and other fields that the lists carry. It
  brings back nothing that only a detail answer holds, and Tugboat sends no
  links between policies and controls. Restore those from your backup or version
  control, or add them with `control link`.

**Records from Tugboat Logic**

- Two providers may give unrelated records the same number. `sync` now finds its
  record by provider and number. Before, it could overwrite an AccountableHQ
  record of that number, and the next provider sync sent Tugboat's text there. A
  Tugboat record whose number is in use is stored as `tugboat-<number>`. Records
  an earlier sync already mixed up are not separated for you.
- A record without any external ID counts as Tugboat's, by its number, only when
  nothing in it says that it has or had a link to another provider. v0.0.5
  records name their Tugboat ID and are not affected.
- Spaces around an external ID make no difference, in any command.
- A value GRCTool works out itself, such as a task's status, priority or next
  due date, or a policy description taken from the summary, is now marked under
  `sync_metadata.derived` in the file. Only a marked value follows its source. A
  value that Tugboat or another provider sent, or that you changed, stays. So
  does every value stored before this version, unless it is empty. A policy's
  text follows its current version only when Tugboat sends that version's text.
- The links of a task are stored as IDs and as copies of the controls. Both are
  now replaced together, whichever form Tugboat sends. An empty list removes the
  links however it is written. When a list holds an entry without a usable ID, or
  a linked record may be in a local file that cannot be read, the old links stay,
  `sync` names the record and exits non-zero, and the next sync completes it.
- `sync` reads every page that Tugboat announces, also when a page is shorter
  than asked for. When the pages contradict each other (a page repeats, is
  missing, or the count does not fit), what did arrive is stored and the sync is
  not complete. It used to stop early and report success, or never end.
- `sync validate` compares only Tugboat's records with Tugboat's count, and no
  longer asks for documents of records that Tugboat does not know.
- A local record file that cannot be read is not written over. `sync` names it,
  syncs the rest and exits non-zero. A record it may hold is not stored until
  you repair or move the file.
- The file of a record that did not change is not written. Its
  `last_sync_time` is therefore the sync that last changed it. `sync status` and
  `index list` show when it was last seen.
- `--incremental` and `--force` do the same as a plain `sync`: every sync reads
  every record. The help now says so.
- `index list` and `index lookup` no longer take a blank external ID for a link.
- `sync` removes half-written documents that a stopped `sync` left more than an
  hour ago.

**Provider sync (AccountableHQ and Google Drive, both Preview)**

- A field that AccountableHQ leaves out of an answer keeps its local value. One
  it sends empty is cleared.
- The first sync after an upgrade may report conflicts. Where GRCTool cannot
  prove a local record is unedited, it asks. It no longer trusts edit times.
  No `conflict_policy`, per-document setting or schedule answers for you, and
  `newest_wins` never does. Make both copies agree, or run `sync provider` with
  `--conflict-policy local_wins` or `remote_wins`. The output prints the command.
- A create with no clear answer is not sent again and is not linked for you.
  HTTP 429 (too many requests) is a clear refusal, so that create is sent again.
  Use `--link REF=ID` to link it, `--unlink REF` to remove a link, and
  `--retry-create REF` to allow one new create.
- A linked record that is missing at the provider fails every run until you
  restore or unlink it.
- While a listing may be incomplete, nothing new is created there. Look in the
  provider, then use `--link REF=ID`, or `--retry-create REF` for one create.
- While a local record file cannot be read, no remote record of that type is
  imported.
- **Google Drive sync.** Preview. Google Drive sync has only run against a fake server, never
  against real Google. Google may change the text slightly on the way back.
  GRCTool shows a changed policy text and does not change your local policy
  until you accept it.
  An earlier version wrote a changed Doc into a policy you had not edited. Now
  every such change waits for `--accept REF=CHANGE`, as the report prints it.
  A Doc edit is also no longer overwritten by `local_wins` or `newest_wins`:
  `--keep-local REF=CHANGE` sends your text over it. No conflict policy,
  direction or schedule does either for you.
- **Google Drive sends nothing until you switch a record type on**, with
  `scope_<type>_enabled` or an include filter.
- Copies that an earlier version put in a Drive auditor folder are not
  withdrawn. Remove them by hand if the auditor should not see them.
- A schedule that has task mappings, has `scope: evidence`, or names Tugboat
  collects evidence, even if it also names a provider. Other schedules with a
  `provider` label sync that provider.

### Security

- With `tugboat.log_api_requests` on, or in any GitHub tool, a debug log held
  any secret in a URL, and a trace log also the password, API key, tokens,
  cookies and evidence sent. Requests are now logged with a few harmless headers, without bodies, and
  with URLs cut before the query. If you ever logged at debug or trace level,
  delete those log files and replace the credentials.
- Path traversal in `evidence download`: a file name sent by the provider could
  write outside the evidence folder. Fixed. Affects v0.0.5 and earlier.
- Path traversal in a full `sync`: the same names were joined to the evidence
  folder unchecked. Fixed. v0.0.4 wrote a file outside the folder in a test
  against a fake server. v0.0.5 has the same code but, in that test, skipped
  every task before reaching it.
- Updated Go and dependencies to clear the known vulnerabilities GRCTool could
  reach.
- Updated `google.golang.org/grpc` to v1.83.2 and `github.com/yuin/goldmark` to
  v1.7.17.

### Added

- `policy add`, `policy import`, `control add` and `control import` create
  records with no provider. New policy references look like `POL-0001`.
- `control link` and `control unlink` connect controls to evidence tasks and
  policies. `request task add --control` and `--framework`, `request task edit
  --framework` and `policy add --control` set them when a record is made.
  `control view` shows related policies, `policy view` linked controls, and
  `tool evidence-task-details` adds `control_references`.
- `config show` and `config validate` work without a provider.
- `evidence verify-downloads` checks retrieved files against their checksums.
- `lifecycle status` filters by period, framework and state, and shows how much
  is complete. `--output json` is available.
- `lifecycle transition --reason`, with a history of each change.
- `schedule run --period`, `--parallel` and `--schedule`, named intervals such as
  `quarterly`, and groups of tasks by family, framework or tag.
- `post_generate` and `post_change` schedule events.
- `evidence download <ref> --window <window>` files a submission that has no
  readable collected date.
- `sync provider --link`, `--unlink` and `--retry-create` (Preview).
- Alerts for failed syncs, in the log and optionally to a webhook (Preview).
- Google Drive: policy Docs, control and evidence Sheets, and a choice of which
  record types to sync (Preview).
  Preview. Google Drive sync has only run against a fake server, never
  against real Google. Google may change the text slightly on the way back.
  GRCTool shows a changed policy text and does not change your local policy
  until you accept it.

### Changed

- GRCTool works with every provider disconnected. Tugboat settings are only
  needed for `sync` from Tugboat and for `auth`.
- AccountableHQ and Google Drive sync compare content, not timestamps, and read
  a record again before writing it (Preview).
- Storing many records is much faster: an import or a provider sync of 1,000 new
  records takes seconds, not up to a minute. A full Tugboat `sync` of 1,000 tasks
  spends about ten seconds on local files, not minutes. It still asks Tugboat
  about each task, at most `tugboat.rate_limit` requests a second (10 unless set).
- `request coverage` tells requests that are only mapped from those with
  evidence: `covered`, `partly covered` with the tasks without evidence, and
  `mapped, no evidence`. `--window` looks at another window. JSON keeps its
  fields; `Covered` still lists every mapped request and adds `Status` and
  `Tasks`.
- `validate-data` counts records and issues for each provider and the records
  without one, and names the provider and its ID for each issue. JSON keeps its
  fields.
- Lifecycle state is stored in `.state/lifecycle_state.yaml` in the data
  directory. An accepted evidence task can be scheduled again.

### Fixed

- A sync no longer erases lifecycle state.
- `evidence generate` says when it replaced an earlier context.
- A Tugboat `sync` and an AccountableHQ pull change only what the answer
  carries. They no longer empty links, tags, assignees, framework, content and
  other fields of your records.
- Tugboat tasks arrive with their linked controls, assignees and tags.
- `sync` says when it keeps a link you changed by hand against Tugboat's answer.
- The Drive control sheet lists every linked evidence task.
- Drive pulls keep the line endings of the local file.
- `tool-management grctool-run` runs its own program, not another `grctool`
  found on `PATH`.
- A damaged `docs/link_edits.json` is named by `sync`, `sync validate`,
  `validate-data` and every save that needs it.
- `evidence review` gives the real reason a task did not pass.
- The prompt from `evidence generate` lists the linked controls and policies.
- An incomplete provider listing is reported with its reason.
- The `sync provider` help shows Google Drive settings the program reads.
- `sync` saves submitted files under the task's reference, by the same rules as
  `evidence download`.
- `terraform-index` commands read the workspace configuration. `build --paths`
  is used, and `--output` writes a copy of the index.
- `sync validate` lists what it found, and no longer warns about a framework for
  a task whose linked control or policy has one.
- `evidence review` suggests `evidence package` when Tugboat is not set up, and
  the package summary names the recorded source.
- `evidence update` no longer asks for `--period` when `--task` or `--all-tasks`
  names what to run.
- `tool name-generator --help` no longer says it uses a model, and the generated
  guides list only tools that a command runs.
- Two `grctool` processes no longer overwrite each other's updates.
- A corrupt state or entity file is reported, not read as empty.
- Evidence that was deleted or changed no longer keeps its old score.
- `evidence submit` keeps your edits to a file that changed during upload.
- `tool --help` shows flags and no longer creates directories.
- A token that was never checked is no longer shown as expired.
- The `CLAUDE.md` guide names the `docs/` and `evidence/` folders when the
  configuration does not set them.

## [0.0.5] - 2026-12-10

### Before you upgrade

- IDs in stored JSON became strings. Run `grctool migrate` once on an existing
  data directory.

### Added

- A local index of policies, controls and evidence tasks (`index list`,
  `index lookup`).
- Providers: Tugboat Logic, AccountableHQ and Google Drive (`provider status`,
  `sync provider`, `sync audit-log`, `sync status`).
- Auditor requests (`request`), `evidence update`, `evidence package` and
  `evidence collections`.
- `evidence download`, with a record of where each file came from.
- Lifecycle states and audit periods (`lifecycle`).
- Evidence collection schedules (`schedule`), with policy review and control
  testing reminders.

### Changed

- A provider pull keeps your GRCTool reference IDs.

### Security

- Evidence files are written with tighter permissions.
- Sensitive fields are removed from logs.

## [0.0.4] - 2025-11-17

### Added

- `evidence generate` builds the context and prompt for a task, one task or all
  (`--all`). GRCTool calls no model: you or your agent write the evidence.
- `evidence evaluate`, `evidence setup`, `evidence migrate` and `status`.
- `agent-context`, documentation for coding agents.
- Template variables such as `{{organization.name}}` in policies.
- GitHub tools can use your `gh` login.

### Changed

- Evidence folders are named after the task.
- The `wip`, `ready` and `submitted` folders were replaced by one window folder.

### Removed

- `evidence analyze`. Use `evidence generate`.

### Fixed

- The GitHub deployment environment tool used a query that did not work.
- Template variables are filled in evidence summaries.

## [0.0.3] - 2025-10-23

### Added

- `evidence submit` uploads files to a Tugboat Logic evidence collector. Before
  this release it did not upload anything.
- A Google Workspace setup guide.

## [0.0.2] - 2025-10-23

### Added

- An install script, with `update check` and `update install`.

## [0.0.1] - 2025-10-23

First release.

- Sync of policies, controls and evidence tasks from Tugboat Logic, with browser
  login on macOS.
- Evidence tools for Terraform, GitHub and Google Workspace.
- Local JSON storage, with CSV, Markdown and JSON output.
- Task lists with assignees, status and links to Tugboat.
- Shell completion.

[0.0.5]: https://github.com/grctool/grctool/releases/tag/v0.0.5
[0.0.4]: https://github.com/grctool/grctool/releases/tag/v0.0.4
[0.0.3]: https://github.com/grctool/grctool/releases/tag/v0.0.3
[0.0.2]: https://github.com/grctool/grctool/releases/tag/v0.0.2
[0.0.1]: https://github.com/grctool/grctool/releases/tag/v0.0.1
