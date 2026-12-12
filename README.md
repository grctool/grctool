# GRCTool

[![License](https://img.shields.io/badge/License-Apache%202.0-blue.svg)](LICENSE)
[![Go Version](https://img.shields.io/badge/Go-1.26+-00ADD8?logo=go)](go.mod)
[![CI Status](https://github.com/grctool/grctool/workflows/Continuous%20Integration/badge.svg)](https://github.com/grctool/grctool/actions?query=workflow%3A%22Continuous+Integration%22)

GRCTool is a command line manager for your security documents: policies,
controls, evidence tasks and auditor requests, and the links between them. It
keeps them as files in a directory you own.

**You need no compliance platform, account or API key to use it.** Tugboat
Logic, AccountableHQ and Google Drive are optional providers.

GRCTool calls no AI model. It builds the prompt and the context for a task. You,
or your agent, write the narrative.

## Install

The commands below are for v0.1.0. It is not released yet, so build from source.
You need Go 1.26 or newer.

```bash
git clone https://github.com/grctool/grctool.git
cd grctool
make build
export PATH="$PWD/build:$PATH"
grctool version
```

Released versions can be installed with the
[install script](scripts/install.sh), and updated with `grctool update check` and
`grctool update install`.

## Quick start without a provider

This goes from a policy to a package for your auditor. Paste it line by line.

```bash
mkdir grc-demo && cd grc-demo
grctool init

echo "Access is granted by role and reviewed every quarter." > access-policy.md
grctool policy add --name "Access Control Policy" --framework SOC2 --content-file access-policy.md
grctool control add --ref CC6.1 --name "Logical access" --framework SOC2

grctool request add --period first-audit --statement "Show the current access list"
grctool request task add --for AR-0001 --name "Access list" --control CC6.1
# The control also answers to the policy. Both links show in `control view CC6.1`.
grctool control link CC6.1 --policy POL-0001

printf 'user,role\nana,admin\nben,read-only\n' > access-list.csv
grctool tool evidence-writer --task-ref ET-0001 --title "Access list" --file access-list.csv --format csv --source-type manual

grctool evidence update --period first-audit
grctool evidence review ET-0001
grctool evidence package --period first-audit --output auditor-package.zip --strict
```

You now have `auditor-package.zip`: the request list with a summary column, and
one folder for each request with a description and a copy of the raw evidence.
The same list is also written to `auditor-package.csv`.

With Tugboat Logic set up, `evidence review` suggests `evidence submit` instead
of `evidence package`.

## What it does

**Ready** features are covered by tests that run the built program. **Preview**
features have only been tested against fake servers, or not end to end. Check
their results before you rely on them.

| Feature | Commands | Status |
|---|---|---|
| Policies and controls, added by hand or imported from JSON | `policy`, `control` | Ready |
| Auditor requests, mapped to evidence tasks | `request` | Ready |
| Links between controls, evidence tasks and policies | `control link`, `control unlink`, `control view` | Ready |
| Evidence files, evaluation and review | `tool evidence-writer`, `evidence evaluate`, `evidence review` | Ready |
| Auditor package | `evidence package` | Ready |
| Lifecycle states and audit periods | `lifecycle` | Ready |
| Scheduled evidence collection | `schedule` | Ready |
| Context and prompt for a task (no model is called) | `evidence generate` | Ready |
| Local data checks | `sync validate`, `validate-data` | Ready |
| Terraform evidence tools | `tool terraform-scanner`, `tool terraform-hcl-parser` | Ready |
| GitHub evidence tools (need a GitHub token) | `tool github-permissions` and others | Ready |
| Google Workspace evidence tool | `tool google-workspace` | Preview |
| Tugboat Logic: download policies, controls and tasks | `auth`, `sync` | Ready |
| Tugboat Logic: upload and download evidence, save submitted files | `evidence submit`, `evidence download`, `sync` | Preview |
| AccountableHQ sync | `sync provider accountablehq` | Preview |
| Google Drive sync and auditor folder | `sync provider gdrive` | Preview |

Known gaps:

- Tugboat sends no links between policies and controls. Make them with
  `control link`.
- A link changed by hand and differently in Tugboat is not reported as a
  conflict: your change is kept and `sync` says so.
- Editing the link columns of a Google Drive sheet changes no local link.
- `tool name-generator --batch-mode` is not implemented, and control and policy
  names come from the reference only.
- `control view`, `policy view` and `evidence view` have no JSON output. Use
  `tool evidence-task-details` or `tool evidence-relationships`.

## Providers

The local files are the record. A provider is a place to copy from or to.

Tugboat uploads, AccountableHQ and Google Drive **have only been tested against
fake servers**. Try them on a copy of your data first.

### Tugboat Logic

Add to `.grctool.yaml`, then sign in. Browser sign-in uses Safari on macOS.

```yaml
tugboat:
  base_url: https://app.tugboatlogic.com
  auth_mode: browser
```

```bash
grctool auth login
grctool sync
```

To upload evidence (preview), also set `tugboat.org_id`, `tugboat.username` and
`tugboat.password`, a collector URL for each task with `grctool evidence setup`,
and the environment variable `TUGBOAT_API_KEY`. See
[Submitting evidence](docs/reference/cli-commands.md#evidence-submit).

### AccountableHQ (Preview)

The API endpoints GRCTool calls are assumed from common REST patterns. They have
not been checked against AccountableHQ.

```yaml
providers:
  providers:
    - name: accountablehq
      type: accountablehq
      enabled: true
      settings:
        base_url: https://your-accountablehq-api.example
        api_key: ${ACCOUNTABLEHQ_API_KEY}
```

```bash
grctool provider status
grctool sync provider accountablehq --dry-run
grctool sync provider accountablehq
```

### Google Drive (Preview)

**Preview. Google Drive sync has only run against a fake server, never against
real Google. Google may change the text slightly on the way back. GRCTool
shows a changed policy text and does not change your local policy until you
accept it.**

Policies become Google Docs. Controls and evidence tasks become rows in Google
Sheets. You need a Google Cloud service account that can edit one Drive folder.

**Nothing is sent until you switch a record type on.**

```yaml
providers:
  providers:
    - name: gdrive
      type: gdrive
      enabled: true
      settings:
        credentials_file: /path/to/service-account.json
        root_folder_id: your-folder-id
        scope_policies_enabled: "true"
        scope_controls_enabled: "true"
```

```bash
grctool sync provider gdrive --dry-run
grctool sync provider gdrive --direction outbound
```

A plain `sync provider gdrive` never changes the name or text of a policy you
already have, and no run overwrites a Doc that was edited. When a Doc differs,
the run shows the lines that would change and two commands:

```bash
grctool sync provider gdrive --accept POL-0001=3f9a1c2b4d5e      # take the Doc's text
grctool sync provider gdrive --keep-local POL-0001=3f9a1c2b4d5e  # send yours over it
```

Copy the whole command from the report. The part after `=` stands for the
change that was shown: if the Doc or your policy has changed since, nothing
happens and the new difference is shown. `--keep-local` does nothing but send
the named policies. No `conflict_policy`, direction or schedule does either for
you.

New Docs still become new policies, and changed Sheet rows still update
controls and evidence tasks. A plain sync reports your local edits to linked
records and does not send them; `--direction outbound` does. A pull keeps your
file's line endings.

Conflicts, lost creates, incomplete listings and missing records are explained in
[Provider sync](docs/reference/cli-commands.md#sync-provider).

## Configuration

`grctool init` writes `.grctool.yaml` with every section present as a commented
example. GRCTool looks for it in the current directory, then your home
directory. `--config` names another file.

```yaml
storage:
  data_dir: ./data      # policies, controls, evidence and state live here
logging:
  level: info
  format: text
```

Texts can hold names such as `{{organization.name}}`. Set them under
`interpolation.variables`, or leave them unfilled with
`interpolation.enabled: false`. See
[the names GRCTool recognises](docs/reference/cli-commands.md#template-names).

| Environment variable | Use |
|---|---|
| `TUGBOAT_BASE_URL`, `TUGBOAT_ORG_ID` | Override the Tugboat settings |
| `TUGBOAT_API_KEY` | Upload evidence to Tugboat |
| `LOG_LEVEL` | Override the log level |
| `GOOGLE_APPLICATION_CREDENTIALS` | Service account file for Google tools and Drive |

Any provider setting can name an environment variable as `${NAME}`.

```bash
grctool config validate
grctool config show
```

Keep your data directory in version control or back it up. That includes
`.state/`, which holds lifecycle and sync history that cannot be rebuilt.

The data folder and each folder directly in it may be links, for example to keep
`evidence/` on another disk. Links inside the evidence folder are refused.

## More

- [Command reference](docs/reference/cli-commands.md)
- [Changelog](CHANGELOG.md), including what to check before you upgrade
- [Google Workspace setup](docs/01-User-Guide/google-workspace-setup.md)
- [Architecture](docs/ARCHITECTURE.md) and [feature specs](docs/helix/01-frame/features)
- [Contributing](CONTRIBUTING.md), [Code of Conduct](CODE_OF_CONDUCT.md)
- [Security policy](SECURITY.md). Report vulnerabilities through
  [GitHub Security Advisories](https://github.com/grctool/grctool/security/advisories/new),
  not in a public issue.

Licensed under [Apache 2.0](LICENSE).
