---
title: "Compliance Requirements and Security Framework"
phase: "01-frame"
category: "requirements"
tags: ["compliance", "soc2", "iso27001", "security", "requirements"]
related: ["product-requirements", "user-stories", "security-requirements"]
created: 2025-01-10
updated: 2026-12-12
helix_mapping: "Consolidated from 06-Compliance/ framework documents"
---

# Compliance Requirements and Security Framework

## Overview

GRCTool helps to collect compliance evidence, with primary focus on SOC 2 Type II audits and support for ISO 27001. This document outlines the compliance requirements that drive product development and feature prioritization.

Numbers here, such as task counts, coverage and automation percentages, are planning targets. None is a measured result of GRCTool, and GRCTool makes no promise about the outcome of an audit.

## SOC 2 Compliance Framework

### Trust Services Criteria

#### Security (Common Criteria)
The foundational criteria that applies to all SOC 2 audits.

**Key Control Areas:**
- Access controls and user management
- System boundaries and network security
- Risk management and governance
- System monitoring and incident response
- Change management processes

**Evidence Tasks Coverage:**
- **ET-0001 to ET-0025**: Core security controls
- **Automation Rate**: 85% with existing tools

#### Availability
Ensures systems are available for operation as committed or agreed.

**Key Control Areas:**
- System availability monitoring
- Capacity planning and management
- Backup and disaster recovery
- Infrastructure resilience

**Evidence Tasks Coverage:**
- **ET-0026 to ET-0040**: Availability controls
- **Automation Rate**: 75% (needs operations monitoring tool)

#### Processing Integrity
Ensures system processing is complete, valid, accurate, timely, and authorized.

**Key Control Areas:**
- Data validation and processing controls
- System processing monitoring
- Error detection and correction
- Automated processing verification

**Evidence Tasks Coverage:**
- **ET-0041 to ET-0060**: Processing integrity controls
- **Automation Rate**: 80% with current tools

#### Confidentiality
Information designated as confidential is protected as committed or agreed.

**Key Control Areas:**
- Data classification and handling
- Encryption at rest and in transit
- Access controls for confidential data
- Data loss prevention

**Evidence Tasks Coverage:**
- **ET-0061 to ET-0075**: Confidentiality controls
- **Automation Rate**: 90% with Terraform scanner and GitHub security features

#### Privacy
Personal information is collected, used, retained, disclosed, and disposed of in conformity with commitments.

**Key Control Areas:**
- Privacy notice and consent management
- Data subject rights and requests
- Privacy by design implementation
- Cross-border data transfer controls

**Evidence Tasks Coverage:**
- **ET-0076 to ET-0105**: Privacy controls
- **Automation Rate**: 60% (needs privacy management tool)

## Evidence Collection Requirements

### Automated Evidence Tasks (90 of 105)

#### Infrastructure & Configuration (95% Coverage)
**Requirements:**
- Terraform infrastructure analysis for security controls
- GitHub security features validation
- Network security configuration verification
- Encryption implementation evidence

**Tools:**
- `terraform-scanner` - Infrastructure security analysis
- `github-security-features` - Repository security validation
- `github-workflow-analyzer` - CI/CD security controls

#### Access Control & Identity (90% Coverage)
**Requirements:**
- User lifecycle management evidence
- Access review documentation
- Privileged access monitoring
- Permission analysis and validation

**Tools:**
- `github-permissions` - Repository access analysis
- `identity-evidence-collector` (planned) - Comprehensive identity management

#### Software Development (95% Coverage)
**Requirements:**
- Secure development lifecycle evidence
- Code review and approval processes
- Deployment control validation
- Security testing integration

**Tools:**
- `github-workflow-analyzer` - Deployment pipeline security
- `github-deployment-access` - Deployment permission validation

#### Documentation & Policies (85% Coverage)
**Requirements:**
- Policy documentation and distribution
- Training and awareness evidence
- Procedure documentation
- Governance framework evidence

**Tools:**
- `google-workspace` - Policy document management
- `evidence-generator` - Policy-based evidence generation

### Manual Evidence Tasks (15 of 105)

**High-Touch Areas Requiring Manual Collection:**

1. **Board and Management Oversight** (ET-0038, ET-0039)
   - Board meeting minutes with security discussions
   - Management attestations and certifications

2. **Third-Party Vendor Management** (ET-0012, ET-0013)
   - Vendor risk assessments
   - Contract reviews and security addendums

3. **Physical Security** (ET-0021, ET-0022)
   - Data center access logs
   - Physical security assessments

4. **Human Resources** (ET-0026, ET-0027)
   - Background check documentation
   - Employment termination procedures

5. **Legal and Regulatory** (ET-0095, ET-0096)
   - Legal compliance attestations
   - Regulatory correspondence

## ISO 27001 Support

### Information Security Management System (ISMS)

#### Control Categories
- **A.5**: Information security policies
- **A.6**: Organization of information security
- **A.7**: Human resource security
- **A.8**: Asset management
- **A.9**: Access control
- **A.10**: Cryptography
- **A.11**: Physical and environmental security
- **A.12**: Operations security
- **A.13**: Communications security
- **A.14**: System acquisition, development and maintenance
- **A.15**: Supplier relationships
- **A.16**: Information security incident management
- **A.17**: Information security aspects of business continuity management
- **A.18**: Compliance

#### Implementation Requirements
- Risk assessment and treatment methodology
- Statement of Applicability (SoA) documentation
- Security control implementation evidence
- Management review and improvement processes

## Evidence Quality Requirements

### Evidence Standards

#### Completeness
- All control activities documented with evidence
- Source attribution and traceability
- Comprehensive coverage of control requirements
- Multiple evidence sources for critical controls

#### Timeliness
- Evidence collected within appropriate periods
- Real-time or near-real-time collection where possible
- Defined retention periods for historical evidence
- Scheduled collection for periodic requirements

#### Accuracy
- Automated validation and cross-referencing
- Data integrity verification
- Source system synchronization
- Error detection and correction

#### Sufficiency
- Adequate depth of evidence for audit requirements
- Multiple evidence types per control
- Coverage of control effectiveness testing
- Documentation of control operation frequency

### Audit Preparation Requirements

#### Pre-Audit Setup (8 weeks before)
- Comprehensive evidence baseline generation
- Data completeness validation
- Gap analysis and remediation planning
- Stakeholder notification and preparation

#### Evidence Collection (4-6 weeks before)
- Evidence from the tools GRCTool has, and prompts for what a person or agent writes
- Manual evidence collection coordination
- Evidence review and validation
- Quality assurance and correction

#### Quality Review (2 weeks before)
- Evidence completeness verification
- Audit preparation checklist completion
- Stakeholder review and approval
- Final evidence package preparation

## Security Requirements

### Data Protection
- **Encryption**: All sensitive data encrypted at rest and in transit
- **Access Control**: Role-based access to evidence and systems
- **Data Classification**: Appropriate handling based on sensitivity
- **Retention**: Defined retention periods and secure disposal

### Authentication and Authorization
- **Multi-Factor Authentication**: Required for administrative access
- **Least Privilege**: Minimum necessary permissions
- **Session Management**: Secure session handling and timeout
- **Audit Logging**: Comprehensive access and activity logging

### Incident Response
- **Detection**: Automated security monitoring and alerting
- **Response**: Defined incident response procedures
- **Recovery**: Business continuity and disaster recovery plans
- **Documentation**: Comprehensive incident documentation

## Compliance Monitoring

### Continuous Evidence Collection
- Daily automated evidence collection for supported tasks
- Real-time monitoring for critical controls
- Exception detection and alerting
- Trend analysis and reporting

### Quarterly Reviews
- Comprehensive compliance assessment
- Evidence gap analysis and remediation
- Control effectiveness evaluation
- Stakeholder reporting and communication

### Annual Assessments
- Full compliance program review
- Risk assessment update
- Control framework evaluation
- Third-party assessment coordination

## Tool Integration Matrix

### Primary Evidence Collection Tools

| Evidence Area | Tool | Coverage | SOC2 Controls | ISO27001 Controls |
|---------------|------|----------|---------------|-------------------|
| Infrastructure Security | `terraform-scanner` | 95% | CC6.1, CC6.6, CC6.8 | A.12, A.13, A.14 |
| GitHub Security | `github-security-features` | 90% | CC8.1, CC3.2 | A.14, A.12 |
| Access Controls | `github-permissions` | 85% | CC6.1, CC6.2, CC6.3 | A.9 |
| CI/CD Security | `github-workflow-analyzer` | 90% | CC8.1, CC3.2 | A.14 |
| Policy Documents | `google-workspace` | 80% | CC2.1, CC2.2 | A.5, A.6 |
| System Monitoring | `terraform-hcl-parser` | 75% | CC7.1, CC7.2 | A.12, A.16 |

### Planned Integration Tools

| Tool Name | Target Coverage | Expected Completion | Primary Framework |
|-----------|----------------|-------------------|-------------------|
| `identity-evidence-collector` | 15 tasks | Q1 2025 | SOC2 Security, ISO A.9 |
| `log-monitoring-evidence-collector` | 12 tasks | Q2 2025 | SOC2 Availability, ISO A.12 |
| `security-ops-evidence-collector` | 10 tasks | Q2 2025 | SOC2 Security, ISO A.16 |
| `vendor-management-evidence-collector` | 8 tasks | Q3 2025 | SOC2 All, ISO A.15 |

## Risk Management

### High-Risk Areas

#### Identity and Access Management
- **Risk**: Inadequate access controls leading to unauthorized access
- **Controls**: Automated access reviews, privileged access monitoring
- **Evidence**: User access reports, access review documentation
- **Mitigation**: Identity evidence collector tool automation

#### Data Protection
- **Risk**: Unencrypted sensitive data exposure
- **Controls**: Encryption at rest and in transit
- **Evidence**: Encryption configuration analysis
- **Mitigation**: Terraform scanner encryption validation

#### Incident Response
- **Risk**: Inadequate incident documentation and response
- **Controls**: SIEM integration, incident tracking
- **Evidence**: Incident response documentation, alert analysis
- **Mitigation**: Security operations evidence collector

### Control Gaps

#### Current Gaps Requiring Attention
1. **Vendor Risk Management**: Manual process requiring automated tool development
2. **Physical Security**: Manual documentation and assessment required
3. **Business Continuity**: Disaster recovery testing documentation needed
4. **Privacy Management**: GDPR/CCPA compliance automation required

## Compliance Framework Evolution

### Framework Updates
- Regular monitoring of framework changes and updates
- Impact assessment of new requirements
- Tool enhancement planning for new controls
- Stakeholder communication of changes

### Multi-Framework Support
- Common control mapping across frameworks
- Shared evidence collection where applicable
- Framework-specific customization options
- Unified reporting and dashboard capabilities

## Working an Audit With GRCTool

These commands exist. The [quick start](../../../../README.md#quick-start-without-a-provider)
goes through them from a policy to a package, without any provider. The same
steps serve SOC 2 and ISO 27001; `--framework` on a control or task is a label.

| Step | Command |
|------|---------|
| Record what the auditor asked for | `grctool request add --period first-audit --statement "..."` |
| Find tasks that may answer it, and map them | `grctool request suggest --period first-audit`, `grctool request map AR-0001 ET-0001` |
| Add a task for what nothing answers | `grctool request task add --for AR-0001 --name "..."` |
| See what is still missing | `grctool request coverage --period first-audit` |
| Collect and score what tools can collect | `grctool evidence update --period first-audit` |
| Get the prompt for evidence a person or agent writes | `grctool evidence generate ET-0001 --with-tool-data` |
| Save written or manual evidence | `grctool tool evidence-writer --task-ref ET-0001 --title "..." --file access.csv --format csv --source-type manual` |
| Review the score | `grctool evidence review ET-0001` |
| See deadlines, overdue control tests and policy reviews | `grctool schedule status`, `grctool lifecycle status --period first-audit` |
| Check the local records | `grctool validate-data --detailed` |
| Build the answer for the auditor | `grctool evidence package --period first-audit --output auditor-package.zip --strict` |

`evidence generate` takes one task, or `--all` for every pending one.
`evidence package` takes the requests of one period and no framework. Approval,
redaction and the conversation with the auditor are done by people outside the
program.

### When Something Is Missing

- **A tool fails**: `grctool evidence update` names the tool and goes on with the
  other tasks. `grctool auth status` shows the sign-ins; `grctool config validate`
  checks the configuration. The Terraform tools read files; they do not connect
  to a cloud account.
- **A request has no evidence**: `grctool request coverage` names the tasks
  without evidence. Collect by hand and save with `evidence-writer`, or let the
  package say what is missing: without `--strict` a gap does not stop it.

### Proposals

None of this exists. Each needs its own feature spec before anyone builds it.

- A baseline run for a whole framework, and a report of evidence coverage by
  control or framework
- An audit-trail export over all commands (`sync audit-log` covers provider syncs)
- A mapping between frameworks, and one package for several of them
- Export of evidence to XLSX or to an auditor's own format
- Reports on control effectiveness over time, and a metrics dashboard
- Assignment and tracking of manual collection
- Incremental collection, and profiling of slow collections

## Success Metrics and KPIs

Targets. None has been measured.

### Evidence Collection Effectiveness

#### Automation Rate Targets
- **SOC 2 Security**: 90% automation target
- **SOC 2 Availability**: 85% automation target
- **SOC 2 Processing Integrity**: 88% automation target
- **SOC 2 Confidentiality**: 92% automation target
- **SOC 2 Privacy**: 70% automation target
- **ISO 27001 Technical Controls**: 90% automation target
- **ISO 27001 Administrative Controls**: 60% automation target

#### Quality Metrics
- **Evidence Completeness**: >95% of required evidence collected
- **Data Accuracy**: >99% validation success rate
- **Timeliness**: <24 hours for critical evidence updates
- **Audit Readiness**: <2 weeks preparation time

#### Business Impact Metrics
- **Audit Cost Reduction**: 50-70% versus manual approach
- **Audit Duration**: 30-50% faster completion
- **Compliance Maintenance**: 80% reduction in ongoing effort
- **Risk Reduction**: 60% faster identification and remediation

### Framework-Specific Benchmarks

#### SOC 2 Type II Performance Standards
- **Evidence Package Generation**: <4 hours for complete baseline
- **Incremental Updates**: <30 minutes for daily evidence
- **Gap Analysis**: <1 hour for comprehensive review
- **Auditor Package**: <2 hours for formatted export

#### ISO 27001 Certification Timeline
- **Initial Assessment**: 2-4 weeks using automated tools
- **Control Implementation**: 6-12 months with continuous evidence
- **Pre-certification Review**: 1-2 weeks for readiness assessment
- **Ongoing Surveillance**: <1 day per month for evidence updates

## References

- [Product Requirements](../prd/requirements.md) - Overall product vision alignment
- [User Stories](../user-stories/stories.md) - Compliance manager and auditor requirements
- [Security Requirements](../security-requirements/requirements.md) - Technical security implementation
- [Architecture Decisions](../../02-design/adr/adr-index.md) - Compliance-driven design decisions
- *evidence-task-catalog (planned)* - Complete evidence task specifications
- *framework-mapping-matrix (planned)* - Cross-framework control relationships
- *automation-coverage-report (planned)* - Current and planned automation coverage

---

*This framework guides product priorities. It describes targets, not results.*
