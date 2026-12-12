# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added
- Policy, control, and evidence task lifecycle state is stored in `.state/lifecycle_state.yaml` with a history of each transition; `lifecycle transition` takes `--reason`. A `lifecycle_state` already in an entity's JSON is still read, and `.state/` wins over it. A corrupt state file is an error and is not overwritten
- Evidence tasks can go `accepted -> scheduled` (next period) and `collecting -> scheduled` (failed collection); accepted is no longer terminal, and an earlier acceptance still counts toward completion until the task is rejected
- `grctool schedule run` moves a scheduled task to collecting, then collected, or back to scheduled on failure; tasks in other states are collected but their state is not changed
- `task_mappings` accept `schedules` (a task in several schedules) and `family`, `framework`, or `tag` selectors (a group of tasks); existing `task_ref` and `schedule` entries are unchanged
- `grctool schedule run --period NAME` runs a full collection cycle for an audit period
- `LocalEvidenceState` adds `scheduled` and `collecting`; existing values and state files are unchanged
- `grctool lifecycle status` filters by `--period`, `--framework`, and `--state`, has `--output json`, and prints completion percentages per control family and overall (policy published, control effective, evidence task accepted). Unknown filter values exit 2
- `grctool schedule run --parallel N` and `--schedule NAME` override the YAML defaults (`schedules.parallel`). Exit codes are 0 success, 1 partial failure, 2 config error. Each task reports its own status and a failing task no longer affects the others
- `grctool schedule status --output json`, and each task row shows its schedule and last collected date
- Named schedule intervals (`quarterly`, `monthly`, `annual`, `weekly`, `daily`, `hourly`) in place of a cron expression, and startup validation of the `schedules` section
- Policy review reminders and control testing cadence on `grctool schedule status`
- Periodic, event, and manual schedule triggers, including `post_sync` after a successful sync and `schedule run --control`
- Complete evidence submission system for Tugboat Logic API integration
- Terraform git hash tracking to evidence reports for version control
- VCR recording for GitHub integration tests with rate limiting support
- Enhanced evidence task analysis with comprehensive derivation and mapping
- GitHub Search API rate limiting and `gh auth` integration for authentication
- OS-appropriate default log file paths for cross-platform compatibility
- Markdown document generation for evidence tasks
- Smart tab completion for task, policy, and control reference IDs
- Clickable Tugboat URLs in evidence task list for easier navigation
- Auto-extraction of organization ID during authentication flow
- Assignee and AEC status embeds to evidence task synchronization

### Changed
- Overhauled CLAUDE.md for improved user-focused AI assistance
- Migrated GitHub tools to environment-based VCR configuration
- Completed VCR config migration to environment-based approach for better testing
- Reorganized storage paths with configurable type/format structure
- Simplified config initialization for improved user experience
- Standardized evidence task reference IDs with collection type column

### Fixed
- Lifecycle, schedule and audit period state files are updated under a cross-process lock, so parallel `grctool` processes no longer lose updates; an empty or key-less state file is reported as corrupt instead of read as empty
- A task left in `collecting` by an interrupted `schedule run` is settled (collected or scheduled) by the next run; a task another run is collecting is skipped
- A sync no longer erases the lifecycle state of policies, controls, and evidence tasks
- `lifecycle status --period` follows links between tasks, controls, and policies from either side, and matches task references in any padding or case
- Flag, argument, config, and audit period errors in `schedule` and `lifecycle` exit 2; `--parallel 0` is rejected
- `schedule run` passes `task_ref` to each tool, and a schedule runs only its own mappings
- `schedule status --output json` omits unset times, returns `[]` for empty groups, and lists manual and event schedules separately; `schedule list` shows a next run time for schedules that have not run
- The `schedules` and `lifecycle.audit_periods` config sections are validated when configuration loads
- Concurrent schedule state updates no longer overwrite each other, and state writes use a unique temp file
- Framework code JSON mapping for Tugboat API compatibility
- Organization ID inclusion in evidence task URLs for correct navigation
- Integration test failures with VCR playback support
- Integration test expectations to match VCR cassette data

### Chore
- Added `.gitignore` entries for integration test generated artifacts
- Added VCR regeneration script and test documentation to `.gitignore`
- Updated integration test fixtures with latest run data
- Applied Go fmt formatting improvements across codebase
- Added test expectation fix utility script

### Testing
- Enhanced testing infrastructure and development documentation
- Updated integration test data and expectations for accuracy
- Relaxed integration test expectations to match VCR cassette data

## [0.1.0] - Initial Development

### Added
- Browser-based Safari authentication for macOS
- Tugboat Logic API client with OAuth2 support
- Policy, control, and evidence task synchronization
- JSON-based local data storage with caching
- Claude AI integration for evidence generation
- 29 evidence collection tools:
  - 7 Terraform tools (security analyzer, indexer, snippet extractor, etc.)
  - 6 GitHub tools (permissions, workflows, reviews, security features)
  - Google Workspace integration tools
  - Evidence assembly and utility tools
- CLI interface with Cobra framework
- Comprehensive logging with configurable levels
- Configuration management with YAML support
- Three-tier testing strategy (unit, integration, functional)
- VCR-based integration testing infrastructure
- GitHub Actions CI/CD pipeline
- Security control mapping for SOC 2 and ISO 27001
- Output formatters (CSV, Markdown, JSON)
- High-performance indexing with caching
- Tab completion for Bash, Zsh, and Fish shells

### Developer Features
- golangci-lint configuration with comprehensive rules
- Makefile with build, test, and development targets
- Hot reload development mode with Air
- Mutation testing support
- Benchmark testing infrastructure
- Code coverage reporting
- Security scanning with gosec
- Left-hook Git hooks for quality checks

---

## Release Naming Convention

Starting with version 1.0.0, releases will follow semantic versioning:

- **MAJOR** version: Incompatible API changes
- **MINOR** version: New functionality in a backwards-compatible manner
- **PATCH** version: Backwards-compatible bug fixes

## How to Update This Changelog

When contributing, please add your changes to the `[Unreleased]` section under the appropriate category:

- **Added** - New features
- **Changed** - Changes in existing functionality
- **Deprecated** - Soon-to-be removed features
- **Removed** - Removed features
- **Fixed** - Bug fixes
- **Security** - Security vulnerability fixes

Example:
```markdown
### Added
- New evidence collection tool for AWS CloudTrail analysis
```

## Links

- [Compare Unreleased Changes](https://github.com/grctool/grctool/compare/v0.1.0...HEAD)

---

**Note**: This project is currently in active development (pre-1.0). The API and features may change between releases. Once we reach version 1.0.0, we will maintain backwards compatibility according to semantic versioning principles.
