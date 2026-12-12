# Tool Capabilities Reference

> Complete listing of all available tools and their purposes

---

**Generated**: 2026-12-12 17:09:34 EST
**GRCTool Version**: dev
**Documentation Version**: dev

---

## Overview

GRCTool provides specialized tools for automated evidence collection. Each tool is designed for specific data sources and compliance requirements.

**Quick Command Reference**:
```bash
# List all tools
grctool tool --help

# Get tool-specific help
grctool tool <tool-name> --help
```

A tool below runs as `grctool tool <name>` unless its entry names another command.

---

## Evidence Collection Tools

### Terraform Infrastructure Tools

#### `terraform-scanner`
**Purpose**: List the resources in Terraform code with their configuration
**Use When**: You need to show how something is configured
**Evidence Tasks**: Infrastructure inventory, access controls, encryption settings

```bash
# All resources in the configured scan paths
grctool tool terraform-scanner

# Only some resource types, or only blocks that match a pattern
grctool tool terraform-scanner --resource-types aws_kms_key,aws_s3_bucket
grctool tool terraform-scanner --pattern encryption
```

#### `terraform-hcl-parser`
**Purpose**: Parse Terraform code and run a fixed list of security checks
**Use When**: You need findings, modules, dependencies or topology
**Evidence Tasks**: Security checks, configuration documentation

The report names the checks it ran and the values it could not read.

```bash
# Run the security checks on a folder
grctool tool terraform-hcl-parser security ./terraform/
```

#### `atmos-stack-analyzer`
**Purpose**: Multi-environment stack analysis (Atmos framework)
**Use When**: You use Atmos for environment management
**Evidence Tasks**: Multi-environment consistency, configuration management

```bash
# Analyze all stacks
grctool tool atmos-stack-analyzer
```

### GitHub Repository Tools

#### `github-permissions`
**Purpose**: Analyze repository and team permissions
**Use When**: Collecting access control evidence
**Evidence Tasks**: Repository access, team permissions, role assignments

```bash
# Matrix view of permissions
grctool tool github-permissions --repository owner/repo --output-format matrix

# JSON export for processing
grctool tool github-permissions --repository owner/repo --output-format json
```

#### `github-deployment-access`
**Purpose**: Analyze deployment environment access controls
**Use When**: Documenting production access restrictions
**Evidence Tasks**: Deployment controls, environment protection

#### `github-security-features`
**Purpose**: Audit GitHub security features (branch protection, code scanning)
**Use When**: Demonstrating security feature adoption
**Evidence Tasks**: Branch protection, security scanning, vulnerability management

```bash
# Check security features
grctool tool github-security-features --repository owner/repo
```

#### `github-workflow-analyzer`
**Purpose**: Analyze CI/CD workflows and security controls
**Use When**: Documenting build/deploy processes
**Evidence Tasks**: CI/CD security, workflow controls, secrets management

```bash
# Analyze workflows
grctool tool github-workflow-analyzer --repository owner/repo
```

#### `github-review-analyzer`
**Purpose**: Analyze code review practices and enforcement
**Use When**: Demonstrating code review requirements
**Evidence Tasks**: Code review enforcement, approval requirements

### Google Workspace Tools

#### `google-workspace`
**Purpose**: Read a Drive folder listing, or the text of a Google Doc, Sheet or Form (preview)
**Use When**: Policy documents, training records, reviews stored in Google Workspace
**Evidence Tasks**: Policy documentation, access review spreadsheets
**Not Read**: Permissions, sharing settings, editors, revision history, the answers in a form

```bash
# Extract policy document
grctool tool google-workspace \
  --document-id 1A2B3C4D5E6F7G8H9I0J \
  --document-type docs

# Extract access review spreadsheet
grctool tool google-workspace \
  --document-id 1K2L3M4N5O6P7Q8R9S0T \
  --document-type sheets \
  --sheet-range "Q4 2025!A1:F100"

# Questions of a training form and the number of responses
grctool tool google-workspace \
  --document-id 1U2V3W4X5Y6Z7A8B9C0D \
  --document-type forms
```

**Setup Required**: Google service account credentials (see `docs/01-User-Guide/google-workspace-setup.md`)

---

## Evidence Analysis & Discovery Tools

### `evidence-task-list`
**Purpose**: List all evidence tasks from Tugboat
**Use When**: You need to see what evidence is required

```bash
# List all tasks
grctool tool evidence-task-list

# Filter by status
grctool tool evidence-task-list --status pending
```

### `evidence-task-details`
**Purpose**: Get detailed information about a specific evidence task
**Use When**: You need to understand task requirements

```bash
grctool tool evidence-task-details --task-ref ET-0047
```

### `evidence-relationships`
**Purpose**: Show relationships between tasks, controls, and policies
**Use When**: Understanding control mappings

### `policy-summary-generator`
**Purpose**: Generate summaries of policy documents
**Use When**: Creating policy overviews for evidence

### `control-summary-generator`
**Purpose**: Generate summaries of security controls
**Use When**: Creating control documentation

### `docs-reader`
**Purpose**: Read and parse synced documentation files
**Use When**: You need to access policies/controls programmatically

---

## Evidence Management Tools

### `evidence-writer`
**Purpose**: Write evidence files with automatic metadata tracking
**Use When**: Saving generated evidence

```bash
# Write from file
grctool tool evidence-writer \
  --task-ref ET-0047 \
  --title "GitHub Permissions" \
  --file permissions.json

# Write from stdin
grctool tool github-permissions --repository org/repo | \
  grctool tool evidence-writer \
    --task-ref ET-0047 \
    --title "Permissions"
```

**Automatic Metadata**: Creates `.generation/metadata.yaml` with checksums, timestamps, and tool tracking

### `evidence-generator`
**Purpose**: Run evidence tools for a task and join their reports in one document
**Use When**: You want the reports of several tools at once
**Command**: `grctool tool-management evidence-generator`. `grctool evidence generate` writes the prompt and instructions instead.

### `evidence-validator`
**Purpose**: Validate evidence completeness and format
**Use When**: Before submitting evidence
**Command**: `grctool tool-management evidence-validator`, or `grctool evidence evaluate`

### `tugboat-sync`
**Purpose**: Sync data from Tugboat Logic API
**Use When**: Updating local data from Tugboat
**Command**: `grctool tool-management tugboat-sync`, or `grctool sync`

---

## Storage & Utility Tools

### `storage-read`
**Purpose**: Read files from GRCTool data directory
**Use When**: Accessing synced data programmatically
**Command**: `grctool tool-management storage-read`

### `storage-write`
**Purpose**: Write files to GRCTool data directory
**Use When**: Saving processed data
**Command**: `grctool tool-management storage-write`

### `name-generator`
**Purpose**: Generate standardized evidence file names
**Use When**: Maintaining naming conventions

### `grctool-run`
**Purpose**: Execute grctool commands programmatically
**Use When**: Orchestrating multiple commands
**Command**: `grctool tool-management grctool-run`

---

## Tool Selection Guide

### By Evidence Type

| Evidence Type | Recommended Tools |
|---------------|-------------------|
| **Infrastructure Security** | `terraform-scanner`, `terraform-hcl-parser` |
| **Access Controls** | `github-permissions`, `github-deployment-access` |
| **CI/CD Security** | `github-workflow-analyzer`, `github-security-features` |
| **Code Review** | `github-review-analyzer` |
| **Policy Documentation** | `google-workspace` (docs), `policy-summary-generator` |
| **Training Records** | `google-workspace` (sheets) |
| **Access Reviews** | `google-workspace` (sheets), `github-permissions` |
| **Multi-Environment** | `atmos-stack-analyzer` |

### By Automation Level

**Fully Automated** (can run without manual intervention):
- All Terraform tools
- All GitHub tools
- Evidence analysis tools

**Partially Automated** (needs configuration/authentication):
- `google-workspace` (requires service account setup)

**Manual** (requires manual document creation):
- Policy documents not in Google Workspace
- Screenshots and images
- Third-party vendor documentation

---

## Common Evidence Collection Workflows

### Workflow 1: GitHub Access Control Evidence

```bash
# 1. Generate context
grctool evidence generate ET-0047 --window 2025-Q4

# 2. Collect permissions
grctool tool github-permissions --repository org/repo > perms.json

# 3. Collect security features
grctool tool github-security-features --repository org/repo > security.json

# 4. Save evidence
grctool tool evidence-writer --task-ref ET-0047 --title "Permissions" --file perms.json
grctool tool evidence-writer --task-ref ET-0047 --title "Security" --file security.json
```

### Workflow 2: Infrastructure Security Evidence

```bash
# 1. Generate context
grctool evidence generate ET-0023 --window 2025-Q4

# 2. Run security indexer
grctool tool terraform-scanner > infra-security.json

# 3. Deep security analysis
grctool tool terraform-hcl-parser security ./terraform/ > security-analysis.json

# 4. Save evidence
grctool tool evidence-writer --task-ref ET-0023 --title "Infrastructure" --file infra-security.json
grctool tool evidence-writer --task-ref ET-0023 --title "Analysis" --file security-analysis.json
```

### Workflow 3: Policy Documentation Evidence

```bash
# 1. Generate context
grctool evidence generate ET-0001 --window 2025-Q4

# 2. Extract policy from Google Docs
grctool tool google-workspace \
  --document-id 1A2B3C4D \
  --document-type docs > policy.json

# 3. Save evidence
grctool tool evidence-writer --task-ref ET-0001 --title "Policy" --file policy.json
```

---

## Tool Discovery & Help

### List Available Tools
```bash
# Show all tools
grctool tool --help

# List with descriptions
grctool tool list
```

### Get Tool-Specific Help
```bash
# Detailed help for any tool
grctool tool <tool-name> --help

# Examples:
grctool tool github-permissions --help
grctool tool terraform-scanner --help
```

---

**Next Steps**: Consult `evidence-workflow.md` for complete workflow integration.
