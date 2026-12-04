# GRCTool

[![License](https://img.shields.io/badge/License-Apache%202.0-blue.svg)](LICENSE)
[![Go Version](https://img.shields.io/badge/Go-1.24+-00ADD8?logo=go)](go.mod)
[![Go Report Card](https://goreportcard.com/badge/github.com/grctool/grctool)](https://goreportcard.com/report/github.com/grctool/grctool)
[![GitHub Release](https://img.shields.io/github/v/release/grctool/grctool)](https://github.com/grctool/grctool/releases)
[![codecov](https://codecov.io/gh/grctool/grctool/branch/main/graph/badge.svg)](https://codecov.io/gh/grctool/grctool)
[![CI Status](https://github.com/grctool/grctool/workflows/Continuous%20Integration/badge.svg)](https://github.com/grctool/grctool/actions?query=workflow%3A%22Continuous+Integration%22)

GRCTool is the local system of record for policies, controls, and evidence. Tugboat Logic, AccountableHQ, and Google Drive are providers. The local master index is authoritative: GRCTool-native reference IDs (`POL-NNNN`, `ET-NNNN`) are the primary keys, and provider-native identifiers are external IDs. Compliance platforms are providers the CLI syncs with, not the authority it mirrors.

An audit is answered by `grctool request`, `grctool evidence update`, and `grctool evidence package`. Prompt assembly ships. GRCTool does not call a model API. A human or external agent writes the narrative.

## Table of Contents

- [Documentation](#-documentation)
- [Features](#features)
- [Demo](#-demo)
- [Quick Start](#quick-start)
- [Configuration](#configuration)
- [Usage](#usage)
- [Development](#development)
- [Contributing](#contributing)
- [Security](#security)
- [Community](#community)
- [License](#license)

## 📚 Documentation

**Complete documentation is available in the [`docs/`](docs/index.md) directory**

### User Documentation
- **Quick Start** - See [Installation](#installation) and [Initial Setup](#initial-setup) sections below
- **[User Guide](docs/)** - Full documentation for configuration and usage
- **[Product Requirements (PRD)](docs/helix/01-frame/prd/requirements.md)** - Vision, goals, and success metrics
- **[Feature Documentation](docs/features/)** - Evidence collection, integrations, and prompt assembly

### Developer Documentation
- **[Architecture Guide](docs/ARCHITECTURE.md)** - System design, patterns, and data flow
- **[Development Guide](docs/04-Development/)** - Development setup, coding standards, and testing
- **[Contributing Guide](CONTRIBUTING.md)** - How to contribute to the project
- **[Changelog](CHANGELOG.md)** - Release history and changes

### Project Policies
- **[Code of Conduct](CODE_OF_CONDUCT.md)** - Community guidelines
- **[Security Policy](SECURITY.md)** - Vulnerability reporting and security practices
- **[License](LICENSE)** - Apache 2.0 license terms

## Features

- **Local system of record**: Policies, controls, and evidence live in a local master index. Native reference IDs (`POL-NNNN`, `ET-NNNN`) are the primary keys. Provider-native identifiers are external IDs. Reference ledgers allocate those IDs append-only, and ledger persistence is atomic.
- **Providers**: Tugboat Logic, AccountableHQ, and Google Drive are registered providers. Tugboat is read-only. AccountableHQ and Google Drive are bidirectional. What a sync may do follows the capability the provider declares, not its name.
- **Auditor requests**: `grctool request` keeps the auditor's list, maps provider-prepopulated tasks onto it, and adds local tasks where the ask is not covered.
- **Evidence in the current window**: `grctool evidence update` captures evidence for mapped tasks that have none in the current collection window, summarizes it, and evaluates it.
- **Evidence package**: `grctool evidence package` answers the list with a summary of what was included and a zip with one folder of description and raw data per requested item. Each collection is recorded against that evidence's collection schedule.
- **Prompt assembly**: The CLI assembles prompts, tool outputs, and source attribution. It does not call a model API. A human or external agent writes the narrative.
- **Not in this boundary**: Interactive conflict adjudication, multi-framework expansion, first-party LLM synthesis, bidirectional Tugboat document sync, a web UI, and an integration marketplace.

## 🎬 Demo

See GRCTool in action! This screencast demonstrates the complete evidence assembly workflow from policies to infrastructure:

### What's Demonstrated

1. 📋 **Evidence Discovery** - List and examine evidence tasks
2. 🔗 **Relationship Mapping** - Connect tasks, controls, and policies
3. 📝 **Context Generation** - Create control summaries with actual file previews
4. 🐙 **GitHub Evidence** - Extract repository permissions, workflows, and security features
5. 🏗️ **Terraform Scanning** - Analyze infrastructure configurations and security controls
6. 📂 **Evidence Review** - View generated markdown evidence with previews

### Watch the Demo

**Option 1: Play locally** (recommended for best experience)

```bash
# Clone the repository
git clone https://github.com/grctool/grctool.git
cd grctool

# Install asciinema (if needed)
brew install asciinema  # macOS
# or: apt install asciinema  # Ubuntu/Debian

# Play the demo
asciinema play grctool-evidence-demo.cast
```

**Option 2: View on the web**

Upload the demo to view online:
```bash
asciinema upload grctool-evidence-demo.cast
```
This generates a shareable URL with an embedded player.

**Learn More:** See [SCREENCAST.md](SCREENCAST.md) for complete documentation, including how to:
- Convert the demo to GIF or SVG
- Recreate the recording
- Understand each step in detail

## Quick Start

### Prerequisites

- Go 1.24 or later
- No model API key. Prompt assembly ships; GRCTool does not call a model API
- Optional provider access. Tugboat Logic browser authentication uses macOS. AccountableHQ and Google Drive use their own credentials. Google Workspace evidence collection can use a Google Cloud service account (`GOOGLE_APPLICATION_CREDENTIALS`). The local master index works with every provider disconnected

### Installation

#### Option 1: Automated Installer (Recommended)

Install the latest release with a single command:

```bash
curl -fsSL https://raw.githubusercontent.com/grctool/grctool/main/scripts/install.sh | bash
```

This installs grctool to `~/.local/bin` and updates your PATH automatically.

**Custom installation options:**

```bash
# Install specific version
curl -fsSL https://raw.githubusercontent.com/grctool/grctool/main/scripts/install.sh | bash -s -- --version v0.1.0

# Install to custom directory
curl -fsSL https://raw.githubusercontent.com/grctool/grctool/main/scripts/install.sh | bash -s -- --install-dir /usr/local/bin

# Install system-wide (requires sudo)
curl -fsSL https://raw.githubusercontent.com/grctool/grctool/main/scripts/install.sh | bash -s -- --system

# Preview without installing
curl -fsSL https://raw.githubusercontent.com/grctool/grctool/main/scripts/install.sh | bash -s -- --dry-run

# Uninstall
curl -fsSL https://raw.githubusercontent.com/grctool/grctool/main/scripts/install.sh | bash -s -- --uninstall
```

**Verify installation:**
```bash
grctool version
```

### Updating

Keep grctool up to date with the latest features and bug fixes:

```bash
# Check for available updates
grctool update check

# Install the latest version
grctool update install

# Install system-wide (requires sudo)
grctool update install --system

# Skip confirmation prompt
grctool update install --yes
```

#### Option 2: Manual Build from Source

1. **Clone and build:**
   ```bash
   cd isms/grctool
   make build
   # Binary will be created at bin/grctool
   ```

2. **Optionally install to PATH:**
   ```bash
   cp bin/grctool ~/.local/bin/
   # or
   sudo cp bin/grctool /usr/local/bin/
   ```

### Initial Setup

After installation, initialize the local configuration. Provider login is optional. The master index is usable with every provider disconnected.

1. **Initialize configuration:**
   ```bash
   grctool config init
   ```

2. **Authenticate a provider when you need one.** Tugboat Logic uses browser login:
   ```bash
   grctool auth login
   ```

3. **Test that provider connection:**
   ```bash
   grctool auth status
   ```

## Configuration

The application uses a YAML configuration file (`.grctool.yaml`). See `configs/example.yaml` for a complete example.

### Basic Configuration

```yaml
tugboat:
  base_url: "https://api-my.tugboatlogic.com"
  org_id: "13888"  # Your organization ID
  timeout: "30s"
  rate_limit: 10
  auth_mode: "browser"  # Uses Safari for authentication

storage:
  data_dir: "../docs"
  cache_dir: "../docs/.cache"
  data_format: "json"

logging:
  level: "info"
  format: "text"
```

### Environment Variables

- `TUGBOAT_BASE_URL`: Override the base URL
- `TUGBOAT_ORG_ID`: Your organization ID (find in URL: /org/{org_id}/policies)
- `LOG_LEVEL`: Override the log level (debug, info, warn, error)
- `GOOGLE_APPLICATION_CREDENTIALS`: Path to Google service account credentials JSON (required for Google Workspace integration)

## Usage

### Authentication

#### Tugboat Logic Authentication

```bash
# Login using Safari browser (macOS only)
./bin/grctool auth login

# Check authentication status
./bin/grctool auth status

# Logout and remove credentials
./bin/grctool auth logout
```

#### Google Workspace Authentication (Optional)

For collecting evidence from Google Workspace documents (Drive, Docs, Sheets, Forms):

```bash
# 1. Set up Google Cloud service account and download credentials
#    See: docs/01-User-Guide/google-workspace-setup.md

# 2. Configure environment variable
export GOOGLE_APPLICATION_CREDENTIALS="/path/to/service-account-credentials.json"

# 3. Test connection
grctool tool google-workspace --document-id YOUR_TEST_DOC_ID --document-type docs
```

**Note**: Google Workspace integration requires:
- Google Cloud project with enabled APIs (Drive, Docs, Sheets, Forms)
- Service account with appropriate permissions
- Documents shared with the service account email (Viewer permission)

For complete setup instructions, see: `docs/01-User-Guide/google-workspace-setup.md`

### Data Synchronization

```bash
# Sync a connected provider. Tugboat Logic is one provider and is read-only.
./bin/grctool sync

# Sync specific data types
./bin/grctool sync --policies
./bin/grctool sync --controls
./bin/grctool sync --evidence
```

**File Storage**: Synchronized data is stored locally using a unified naming pattern:
- Pattern: `{ReferenceID}_{NumericID}_{SanitizedName}.{extension}`
- Examples:
  - `docs/policies/P136_94623_Data_Retention_and_Disposal.json`
  - `docs/controls/AC1_778771_Access_Provisioning_and_Approval.json`
  - `docs/evidence_tasks/ET1_327992_Access_Control_Registration.json`
- To migrate from old file names: Delete `docs/` directory and re-sync

### Evidence Management

```bash
# List all evidence tasks
grctool evidence list

# Filter by status
grctool evidence list --status pending

# Filter by framework
grctool evidence list --framework soc2

# Map all evidence-control-policy relationships
./bin/grctool evidence map
```

### Audit evidence

GRCTool assembles prompts and evidence packages. It does not call a model API. A human or external agent writes the narrative.

```bash
# Maintain the auditor's request list, mappings, and local task additions
grctool request

# Capture, summarize, and evaluate evidence for the current collection window
grctool evidence update

# Answer the request list with a summary and a zip of evidence
grctool evidence package
```

### Policy and Control Viewing

```bash
# List all policies
./bin/grctool policy list

# View specific policy
./bin/grctool policy view [policy-id]

# List all controls
./bin/grctool control list

# View specific control
./bin/grctool control view [control-id]
```

### Configuration Management

```bash
# Initialize configuration file
grctool config init

# Validate current configuration (placeholder)
./bin/grctool config validate
```

## Security Control Mappings

The application includes built-in mappings for common security controls:

### SOC 2 Type II Controls

- **CC6.1** - Logical Access Security Measures
  - Maps to: IAM roles, policies, groups, users
  - Files: `**/iam*.tf`, `**/aws-team-roles/**`

- **CC6.2** - Authentication and Authorization
  - Maps to: IAM users, access keys, identity center
  - Files: `**/aws-identity-center/**`, `**/aws-ssosync/**`

- **CC6.6** - Network Security Controls
  - Maps to: VPC, security groups, network ACLs
  - Files: `**/vpc/**`, `**/security-group*`

- **CC6.7** - Data Transmission Controls
  - Maps to: Load balancers, CloudFront, ACM certificates
  - Files: `**/acm/**`, `**/dns-*/**`

- **CC6.8** - Data Loss Prevention
  - Maps to: S3 policies, KMS keys, CloudTrail
  - Files: `**/s3*`, `**/kms*`, `**/cloudtrail*`

## Development

### Build Commands

```bash
# Install dependencies
make deps

# Build for current platform
make build

# Build for all platforms
make build-all

# Run unit tests (excludes integration tests)
make test

# Run integration tests (requires Tugboat Logic credentials)
make test-integration

# Run all tests (unit + integration)
make test-all

# Run with coverage (unit tests only)
make test-coverage

# Format and lint code
make fmt lint

# Run security scans
make security-scan
```

### Testing

The project uses Go's built-in testing framework with separate unit and integration tests:

- **Unit Tests**: Fast, isolated tests that don't require external dependencies
- **Integration Tests**: Tests that require Tugboat Logic API access and credentials

Integration tests are marked with build tags and excluded from normal test runs:
```go
//go:build integration
// +build integration
```

### Development Workflow

1. **Setup development environment:**
   ```bash
   make deps
   make config-init
   ```

2. **Run in development mode:**
   ```bash
   make dev  # Hot reload with air
   ```

3. **Run tests during development:**
   ```bash
   make test  # Unit tests only - fast feedback
   make test-race
   make test-coverage
   ```

4. **Check code quality:**
   ```bash
   make ci  # Runs all checks
   ```

### Project Structure

```
grctool/
├── cmd/                    # CLI commands
├── internal/
│   ├── auth/              # Browser authentication
│   ├── config/            # Configuration management
│   ├── domain/            # Domain models
│   ├── evidence/          # Evidence generation
│   ├── formatters/        # Output formatters
│   ├── storage/           # Local data storage
│   ├── tools/             # Evidence collection tools
│   └── tugboat/           # Tugboat Logic API client
├── configs/               # Configuration templates
└── .github/workflows/     # GitHub Actions
```

## GitHub Actions Integration

**Note**: The current authentication method uses browser-based login which requires manual intervention. For CI/CD pipelines, you have two options:

### Option 1: Automated Testing (Recommended)

```yaml
# .github/workflows/test.yml
name: Test

on: [push, pull_request]

jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v4
        with:
          go-version: '1.24.12'
      
      - name: Run Tests
        run: |
          cd isms/grctool
          make test  # Unit tests only - no auth required
```

### Option 2: Manual Evidence Sync

For evidence sync workflows, authentication must be handled manually:

```yaml
# .github/workflows/security-sync.yml
name: Security Evidence Sync

on:
  workflow_dispatch:  # Manual trigger only

jobs:
  sync:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v4
        with:
          go-version: '1.24.12'
      
      - name: Build Security Manager
        run: |
          cd isms/grctool
          make build
      
      # Note: Requires pre-authenticated .grctool.yaml
      # with valid cookies from 'auth login' command
      - name: Sync Evidence
        run: |
          cd isms/grctool
          # Copy authenticated config from secrets/artifacts
          # echo "${{ secrets.GRCTOOL_CONFIG }}" > .grctool.yaml
          ./bin/grctool sync
```

## Troubleshooting

### Common Issues

1. **API Connection Failed**
   - Run `./bin/grctool auth login` to authenticate
   - Check the `base_url` in your configuration
   - Ensure your Tugboat Logic instance is accessible
   - Verify authentication with `./bin/grctool auth status`

2. **Configuration Validation Failed**
   - Run `grctool config validate` for detailed errors
   - Check file paths exist and are readable
   - Verify YAML syntax in configuration file

3. **Authentication Issues**
   - Ensure Safari is installed and configured
   - Enable "Allow JavaScript from Apple Events" in Safari Developer settings
   - Try manual cookie extraction if automatic fails

4. **Evidence prompt issues**
   - Check the evidence task exists in the local record
   - Review assembled prompts in `evidence/prompts/` directory

### Debug Mode

Enable verbose logging for troubleshooting:

```bash
grctool --verbose --log-level debug [command]
```

### Log Files

Logs are written to stdout/stderr by default. For persistent logging:

```bash
grctool [command] 2>&1 | tee grctool.log
```

## Contributing

We welcome contributions! Please see our [Contributing Guide](CONTRIBUTING.md) for details on:

- Setting up your development environment
- Running tests and quality checks
- Code style and guidelines
- Submitting pull requests
- Reporting bugs

Please read our [Code of Conduct](CODE_OF_CONDUCT.md) before contributing.

## Security

GRCTool takes security seriously. Please see our [Security Policy](SECURITY.md) for:

- Reporting security vulnerabilities (responsible disclosure)
- Supported versions
- Security best practices for users and contributors
- Authentication and credential management
- Known security considerations

**To report a security vulnerability**, use [GitHub Security Advisories](https://github.com/grctool/grctool/security/advisories/new) for private disclosure - do NOT open a public issue.

## Community

### Getting Help

- **Documentation**: Browse the [docs/](docs/) directory
- **Issues**: Search [GitHub Issues](https://github.com/grctool/grctool/issues)
- **Discussions**: Join [GitHub Discussions](https://github.com/grctool/grctool/discussions)
- **GitHub Issues**: https://github.com/grctool/grctool/issues

### Reporting Issues

Found a bug? Please [open an issue](https://github.com/grctool/grctool/issues/new) with:
- Clear description of the problem
- Steps to reproduce
- Expected vs actual behavior
- Environment details (OS, Go version, GRCTool version)
- Relevant logs (use `--log-level debug`)

### Feature Requests

Have an idea? We'd love to hear it! Please [open a feature request](https://github.com/grctool/grctool/issues/new) describing:
- The use case and problem it solves
- Expected behavior
- Why this would be valuable to the community

### Release Notes

See [CHANGELOG.md](CHANGELOG.md) for detailed release history and changes.

## Acknowledgments

GRCTool is built with:
- [Cobra](https://github.com/spf13/cobra) - CLI framework
- [Viper](https://github.com/spf13/viper) - Configuration management
- [VCR](https://github.com/dnaeon/go-vcr) - HTTP testing infrastructure

Special thanks to all contributors who help make GRCTool better!

## License

This project is licensed under the Apache License 2.0 - see the [LICENSE](LICENSE) file for details.

---

**Made with ❤️ for security and compliance teams**
