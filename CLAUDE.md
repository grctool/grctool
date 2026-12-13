<!-- grctool-claude-md-start -->
# CLAUDE.md - AI Assistant Guide for GRCTool Users

## 🎯 PROJECT OVERVIEW

This project uses **GRCTool** - an automated compliance evidence collection CLI tool.

**What is GRCTool?**
- Automates evidence collection for SOC2, ISO27001, and other compliance frameworks
- Syncs policies, controls, and evidence tasks from Tugboat Logic
- Integrates with infrastructure (Terraform, GitHub, Google Workspace)
- Generates compliance evidence using AI and automated scanning

**Your Role as an AI Assistant:**
Help users navigate their compliance program, generate evidence, and understand their security controls.

## 📁 PROJECT STRUCTURE

This project is organized as follows:

**Data Directory**: data
- **data/docs/** - Synced data from Tugboat Logic
  - **policies/** - Policy documents and metadata (JSON/Markdown)
  - **controls/** - Security controls and requirements (JSON/Markdown)
  - **evidence_tasks/** - Evidence collection tasks (JSON)
- **data/evidence/** - Generated evidence files organized by task
- **data/prompts/** - Custom evidence generation prompts
- **data/.cache/** - Performance cache (can be safely deleted)

## 🔧 COMMON COMMANDS

### Initial Setup
```bash
# 1. Initialize configuration (safe to run multiple times)
grctool init

# 2. Authenticate with Tugboat Logic (browser-based)
grctool auth login

# 3. Verify authentication
grctool auth status
```

### Data Synchronization
```bash
# Sync latest data from Tugboat Logic
grctool sync

# This downloads:
# - Policies (governance documents)
# - Controls (security requirements)
# - Evidence Tasks (what evidence needs to be collected)
```

### Evidence Collection Workflow
```bash
# 1. List all evidence tasks
grctool tool evidence-task-list

# 2. Get details about a specific task
grctool tool evidence-task-details --task-ref ET-0001

# 3. Generate evidence for a task
grctool evidence generate ET-0001

# 4. Review generated evidence
grctool evidence review ET-0001
```

### Tool Discovery
```bash
# List all 25 available evidence collection tools
grctool tool --help

# Examples of available tools:
grctool tool terraform-scanner  # Enhanced Terraform configuration scanner with f...
grctool tool github-permissions  # Read who has access to a repository: collaborat...
grctool tool github-workflow-analyzer  # Read the GitHub Actions workflows of a reposito...
grctool tool atmos-stack-analyzer  # Reads Atmos stack files, compares them between ...
```

### Available Tools by Category

Each tool is listed with the command that runs it. Add `--help` for its flags.

**Evidence Analysis Tools:**
- `grctool tool control-summary-generator` - Generate focused control summaries for evidence tasks using template-based approach (prompt as data pattern)
- `grctool tool evidence-relationships` - Maps relationships between evidence tasks, controls, and policies with configurable depth analysis
- `grctool tool evidence-task-details` - Retrieves detailed information about evidence tasks including requirements, status, and metadata
- `grctool tool evidence-task-list` - List evidence tasks with filtering capabilities for programmatic access
- `grctool tool policy-summary-generator` - Generate focused policy summaries for evidence tasks using template-based approach (prompt as data pattern)
- `grctool tool prompt-assembler` - Generates comprehensive prompts for evidence collection with context and examples (template-based, no AI API calls)


**Data Source Tools:**
- `grctool tool docs-reader` - Search and analyze documentation files with keyword relevance scoring and section extraction
- `grctool tool github-deployment-access` - Read the deployment environments of a repository, who must approve a deployment, and the branch rules behind them
- `grctool tool github-permissions` - Read who has access to a repository: collaborators, teams, branch protection, environments and security settings
- `grctool tool github-review-analyzer` - Read the pull requests of a period with their reviews and checks, and compare them with the review rules
- `grctool tool github-searcher` - Search the commits, workflow files, issues and pull requests of a repository
- `grctool tool github-security-features` - Read which security features of a repository are on, its security policy, and its branch protection
- `grctool tool github-workflow-analyzer` - Read the GitHub Actions workflows of a repository: security scans, deployments, approvals, token permissions and action pinning
- `grctool tool google-workspace` - Read a Google Drive file or folder listing, or the text of a Google Doc, Sheet or Form (preview)
- `grctool tool terraform-hcl-parser` - Comprehensive HCL parser for Terraform configurations with deep structural analysis
- `grctool tool terraform-scanner` - Enhanced Terraform configuration scanner with filtering and pattern matching


**Evidence Management Tools:**
- `grctool tool evidence-writer` - Write evidence files with window management and collection planning
- `grctool tool-management evidence-generator` - Generate compliance evidence by running sub-tools and joining their reports; no model is used
- `grctool tool-management evidence-validator` - Validate evidence completeness and quality with scoring and recommendations
- `grctool tool-management grctool-run` - Execute allowlisted grctool commands with safe flag parsing and structured output capture
- `grctool tool-management storage-read` - Path-safe file reading with format auto-detection and metadata preservation
- `grctool tool-management storage-write` - Path-safe file writing with format handling and directory management
- `grctool tool-management tugboat-sync` - Wrapper for tugboat sync with structured output and selective resource syncing


**Utility Tools:**
- `grctool tool name-generator` - Generates concise, filesystem-friendly names for evidence tasks, controls, and policies by fixed rules, without a model


**Other Tools:**
- `grctool tool atmos-stack-analyzer` - Reads Atmos stack files, compares them between environments, and checks the Terraform code they use



## 🏷️ NAMING CONVENTIONS

Understanding file and reference naming:

- **Evidence Tasks**: `ET-0001`, `ET-0104` (4-digit zero-padded)
- **Policies**: `POL-0001`, `POL-0002` (4-digit zero-padded)
- **Controls**: `AC-01`, `CC-01.1`, `SO-19` (varies by framework)
- **Evidence Files**: `ET-0001-327992-access_registration.json`

## 📊 KEY CONCEPTS

### Policies
High-level governance documents that define "what" the organization does.
Example: "Access Control Policy", "Data Protection Policy"

### Controls
Specific security requirements that implement policies. Define "how" things are done.
Example: "CC6.8 - Logical access controls restrict access to authorized users"

### Evidence Tasks
Specific evidence that must be collected to prove controls are implemented.
Example: "ET-0047 - GitHub Repository Access Controls - Show team permissions"

### Tools
Automated scanners and analyzers that collect evidence from infrastructure:
- **Terraform Tools** - Infrastructure as Code security
- **GitHub Tools** - Repository access, workflows, security features
- **Google Workspace Tool** (preview) - Drive listings and the text of Docs, Sheets and Forms
- **Atmos Tools** - Multi-environment stack analysis

## 🔍 COMMON USER QUESTIONS

### "What evidence do I need to collect?"
```bash
grctool tool evidence-task-list
```
This shows all pending evidence tasks with status and assignees.

### "What controls apply to [some system]?"
```bash
# Search through synced controls
grep -r "keyword" "data/docs/controls/"

# Or ask me - I can read the control files and explain them
```

### "How do I generate evidence for GitHub access controls?"
```bash
# Use the specialized GitHub permission tool
grctool tool github-permissions --repository owner/repo
```

### "What Terraform security evidence can be collected?"
```bash
# Scan Terraform configuration
grctool tool terraform-scanner

# Or parse HCL for a security summary
grctool tool terraform-hcl-parser security ./terraform/
```

## ☁️ GOOGLE DRIVE SYNC (PREVIEW)

Preview. Google Drive sync has only run against a fake server, never against
real Google. Google may change the text slightly on the way back. GRCTool
shows a changed policy text and does not change your local policy until you
accept it.

```bash
grctool sync provider gdrive --dry-run
grctool sync provider gdrive
```

A run lists each policy whose Doc differs, with two commands:
`--accept REFERENCE=CHANGE` takes the Doc's text and
`--keep-local REFERENCE=CHANGE` sends the local text over it. Show the user
the difference and let them decide; never run either on your own.

## 🔐 AUTHENTICATION

GRCTool uses **browser-based authentication** with Tugboat Logic:

```bash
# Login (opens Safari, saves credentials securely)
grctool auth login

# Check status
grctool auth status

# Logout (clears credentials)
grctool auth logout
```

## 🎯 HELPING USERS WITH EVIDENCE

When a user asks for help with evidence collection:

1. **Understand the task**: Read the evidence task JSON file
2. **Identify applicable tools**: Suggest which grctool tools can collect this evidence
3. **Review existing evidence**: Check if evidence already exists
4. **Guide evidence generation**: Walk through tool usage
5. **Help with formatting**: Ensure evidence meets auditor requirements

### Example: Helping with ET-0047 (GitHub Repository Access)

```bash
# 1. Get task details
grctool tool evidence-task-details --task-ref ET-0047

# 2. Check what controls it maps to
# I can read: data/docs/evidence_tasks/json/ET-0047-*.json

# 3. Run the appropriate tool
grctool tool github-permissions --repository org/repo --output-format matrix

# 4. Review and format the output for compliance
```

## 📚 GETTING MORE HELP

```bash
# General help
grctool --help

# Command-specific help
grctool sync --help
grctool tool evidence-task-list --help

# Tool-specific help
grctool tool github-permissions --help
```

## ✅ CHECKLIST FOR AI ASSISTANTS

When helping users:
- [ ] Confirm data is synced (`grctool sync`)
- [ ] Verify authentication is valid (`grctool auth status`)
- [ ] Read evidence task files to understand requirements
- [ ] Suggest appropriate tools for evidence collection
- [ ] Help interpret tool output for compliance purposes
- [ ] Ensure evidence is properly documented and formatted
- [ ] Never commit secrets, tokens, or credentials

---

**Configuration Details**

- Data Directory: data
- Authentication: Browser-based (Safari)
- Tools Available: 25 evidence collection tools

**Last Updated**: Generated by `grctool init`
**Regenerate**: Run `grctool init` anytime to update this file with current configuration

<!-- command-tree -->

## Command tree

- `grctool agent-context` — Display detailed documentation for AI agents
- `grctool auth` — Manage Tugboat Logic authentication
- `grctool auth login` — Authenticate with Tugboat Logic via Safari
- `grctool auth logout` — Remove stored Tugboat Logic credentials
- `grctool auth status` — Check authentication status for all providers
- `grctool completion` — Generate the autocompletion script for the specified shell
- `grctool completion bash` — Generate the autocompletion script for bash
- `grctool completion fish` — Generate the autocompletion script for fish
- `grctool completion powershell` — Generate the autocompletion script for powershell
- `grctool completion zsh` — Generate the autocompletion script for zsh
- `grctool config` — Configuration management commands
- `grctool config init` — Initialize configuration file
- `grctool config show` — Show the current configuration with secrets redacted
- `grctool config validate` — Validate configuration file
- `grctool control` — Manage and view controls
- `grctool control add` — Create a control locally with a framework reference
- `grctool control import` — Import controls from a JSON file (one object or an array; - reads stdin)
- `grctool control link` — Link a control to evidence tasks and policies
- `grctool control list` — List all controls
- `grctool control unlink` — Remove links between a control and evidence tasks or policies
- `grctool control view` — View a control in markdown format
- `grctool evidence` — Evidence generation and management tools
- `grctool evidence collections` — List stored collections for a request or a task
- `grctool evidence download` — Download evidence submissions from a configured provider
- `grctool evidence evaluate` — Evaluate evidence against task requirements
- `grctool evidence generate` — Build the prompt and context a person or agent writes evidence from
- `grctool evidence list` — List evidence tasks
- `grctool evidence map` — Map relationships between evidence tasks, controls, and policies
- `grctool evidence migrate` — Migrate evidence directories from old naming format to new format
- `grctool evidence package` — Answer an auditor request list with an annotated list and a zip
- `grctool evidence review` — Review generated evidence
- `grctool evidence setup` — Configure collector URL for evidence submission
- `grctool evidence submit` — Upload evidence to Tugboat Logic (preview)
- `grctool evidence update` — Capture and evaluate evidence missing from the current window
- `grctool evidence verify-downloads` — Verify checksums for retrieved evidence
- `grctool evidence view` — View an evidence task in markdown format
- `grctool index` — Query the master index of compliance entities
- `grctool index list` — List entities in the master index with external IDs and sync state
- `grctool index lookup` — Resolve a provider external ID to its master-index entity
- `grctool init` — Initialize configuration file
- `grctool lifecycle` — Manage compliance entity lifecycles
- `grctool lifecycle status` — Show lifecycle status of entities
- `grctool lifecycle transition` — Transition an entity to a new lifecycle state
- `grctool migrate` — Migrate on-disk JSON files to use string IDs
- `grctool policy` — Manage and view policies
- `grctool policy add` — Create a policy locally; the reference is allocated through the ledger
- `grctool policy import` — Import policies from a JSON file (one object or an array; - reads stdin)
- `grctool policy list` — List available policies
- `grctool policy view` — View a policy in markdown format
- `grctool provider` — Manage compliance data providers
- `grctool provider status` — Show registered providers with capabilities and health
- `grctool request` — Maintain auditor requests and the local evidence-task set
- `grctool request add` — Add an auditor request without creating an evidence task
- `grctool request coverage` — Show which requests have a task and evidence, and unused tasks
- `grctool request edit` — Correct a request statement or notes
- `grctool request list` — List auditor requests for a period
- `grctool request map` — Map an existing evidence task onto a request
- `grctool request remove` — Drop a request and its mappings without deleting tasks
- `grctool request suggest` — Suggest task matches without recording them
- `grctool request task` — Add or edit a local evidence task
- `grctool request task add` — Allocate a local evidence task and map it to a request
- `grctool request task edit` — Change a task's local name, collection interval or framework
- `grctool request unmap` — Remove one mapping
- `grctool schedule` — Manage evidence collection schedules
- `grctool schedule list` — List all configured schedules
- `grctool schedule run` — Execute due schedules
- `grctool schedule status` — Show schedule status and what's due
- `grctool status` — Show evidence generation status
- `grctool status scan` — Force rescan of evidence directories
- `grctool status task` — Show detailed status for a specific evidence task
- `grctool sync` — Synchronize data from Tugboat Logic
- `grctool sync audit-log` — Query the provider sync audit trail
- `grctool sync provider` — Run a bidirectional sync cycle for a registered provider
- `grctool sync status` — Show entity-level sync freshness, conflicts, and staleness
- `grctool sync summary` — Show sync summary and statistics
- `grctool sync validate` — Validate synchronized data integrity
- `grctool terraform-index` — Manage Terraform security indices for fast evidence collection
- `grctool terraform-index build` — Build or rebuild the Terraform security index
- `grctool terraform-index clear` — Clear the Terraform security index
- `grctool terraform-index query` — Query the Terraform security index
- `grctool terraform-index status` — Show Terraform index status and health
- `grctool terraform-index validate` — Validate Terraform index integrity
- `grctool tool` — Evidence assembly tools with standardized JSON output
- `grctool tool atmos-stack-analyzer` — Read Atmos stack files, compare environments, and check their Terraform code
- `grctool tool atmos-stack-analyzer compliance` — List the SOC 2 controls that findings in Atmos stacks belong to
- `grctool tool atmos-stack-analyzer drift` — Compare the Atmos stack files of the environments
- `grctool tool atmos-stack-analyzer security` — List security findings in Atmos stacks
- `grctool tool context` — AI context generation tools
- `grctool tool context all` — Generate all context types
- `grctool tool context deps` — Generate dependency relationship graph
- `grctool tool context interfaces` — Map all Go interfaces and implementations
- `grctool tool context summary` — Generate codebase summary for AI agents
- `grctool tool control-summary-generator` — Generate focused control summaries for evidence tasks
- `grctool tool docs-reader` — Search and analyze documentation files
- `grctool tool evidence-relationships` — Map evidence task relationships
- `grctool tool evidence-task-details` — Retrieve detailed evidence task information
- `grctool tool evidence-task-list` — List evidence tasks with filtering capabilities
- `grctool tool evidence-writer` — Write evidence files with window management and collection planning
- `grctool tool github-deployment-access` — Extract deployment environment access controls and protection rules for SOC2 audit evidence
- `grctool tool github-permissions` — Extract comprehensive repository access controls and permissions for SOC2 audit evidence
- `grctool tool github-review-analyzer` — Analyze GitHub pull request reviews and approval processes for change management evidence
- `grctool tool github-searcher` — Search GitHub repositories for security evidence
- `grctool tool github-security-features` — Extract repository security feature configuration for SOC2 audit evidence
- `grctool tool github-workflow-analyzer` — Analyze GitHub Actions workflows for CI/CD security evidence and deployment controls
- `grctool tool google-workspace` — Read a Google Drive file or folder listing, or the text of a Google Doc, Sheet or Form (preview)
- `grctool tool list` — List available evidence assembly tools
- `grctool tool name-generator` — Generate concise, filesystem-friendly names for documents
- `grctool tool policy-summary-generator` — Generate focused policy summaries for evidence tasks
- `grctool tool prompt-assembler` — Generate comprehensive evidence collection prompts
- `grctool tool stats` — Show tool registry statistics
- `grctool tool terraform-hcl-parser` — Comprehensive HCL parser for Terraform manifests with infrastructure topology analysis
- `grctool tool terraform-hcl-parser analyze` — Quick Terraform HCL analysis with smart defaults
- `grctool tool terraform-hcl-parser security` — Security-focused analysis of Terraform configurations
- `grctool tool terraform-hcl-parser topology` — Analyze infrastructure topology and high availability patterns
- `grctool tool terraform-hcl-parser validate` — Validate Terraform HCL syntax and report parsing issues
- `grctool tool terraform-scanner` — Enhanced Terraform configuration scanner with filtering and pattern matching
- `grctool tool-management` — Evidence generation and management tools
- `grctool tool-management evidence-generator` — Generate evidence from multiple data sources
- `grctool tool-management evidence-validator` — Validate evidence completeness and quality
- `grctool tool-management grctool-run` — Execute allowlisted grctool commands
- `grctool tool-management storage-read` — Safe file read operations
- `grctool tool-management storage-write` — Safe file write operations
- `grctool tool-management tugboat-sync` — Wrapper for tugboat sync with JSON output
- `grctool update` — Check for and install grctool updates
- `grctool update check` — Check for available updates
- `grctool update install` — Install the latest version
- `grctool validate-data` — Check the stored policies, controls and evidence tasks
- `grctool version` — Display version information
<!-- grctool-claude-md-end -->

## 🔗 EVIDENCE SUBMISSION SETUP

GRCTool can submit evidence directly to Tugboat Logic using custom collector URLs.

### Setting Up Collector URLs

Each evidence task requires a unique collector URL from Tugboat:

```bash
# Configure collector URL (one-time setup per task)
grctool evidence setup ET-0001 --collector-url "https://openapi.tugboatlogic.com/api/v0/evidence/collector/805/"

# Interactive mode (prompts for URL)
grctool evidence setup ET-0001

# Using Tugboat task ID (as shown in Tugboat UI)
grctool evidence setup 327992 --collector-url "https://..."

# Preview changes without modifying config
grctool evidence setup ET-0001 --collector-url "https://..." --dry-run
```

### Getting Collector URLs from Tugboat

1. Log into Tugboat Logic
2. Navigate to: **Custom Integrations** > **Evidence Services**
3. Find your evidence task and click **"Copy URL"**
4. Use the copied URL with `grctool evidence setup`

The collector URL is stored in `.grctool.yaml`:
```yaml
tugboat:
  collector_urls:
    ET-0001: "https://openapi.tugboatlogic.com/api/v0/evidence/collector/805/"
    ET-0002: "https://openapi.tugboatlogic.com/api/v0/evidence/collector/806/"
```

**Note**: Collector URLs are specific to each evidence task and must be configured before submission.

## 🎨 TEMPLATE VARIABLES AND CUSTOMIZATION

GRCTool automatically substitutes template variables in policies and controls with your organization's information.

**What are Template Variables?**
- Placeholders like `{{organization.name}}` in policy documents
- Automatically replaced with your actual organization name in generated evidence
- Found in 408+ places across 40 policy documents
- Ensures consistent branding throughout compliance documentation

**Supported Template Variables:**
- `{{organization.name}}` - Organization name (e.g., "Example Organization")
- `{{Organization}}` - Alternative format (legacy support)

**Configuration:**
Template variables are configured in `.grctool.yaml`:

```yaml
interpolation:
  enabled: true  # Default: true
  variables:
    organization:
      name: "Example Organization"
```

**How It Works:**
1. **Sync**: Policies and controls are synced from Tugboat Logic with template markers intact
2. **Generation**: When generating evidence or markdown documents, templates are automatically replaced
3. **Consistency**: All generated evidence uses your configured organization name

**Adding Custom Variables:**
You can add custom template variables to the configuration:

```yaml
interpolation:
  enabled: true
  variables:
    organization:
      name: "Example Organization"
      legal_name: "Example Organization Inc."
      security_team: "security@example.com"
    custom:
      compliance_contact: "compliance@example.com"
```

Then use them in custom evidence prompts: `{{organization.security_team}}`

**Note**: Template substitution is enabled by default. All synced policy and control documents will automatically use your configured values when generating evidence or documentation.
