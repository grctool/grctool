// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package evidence

import (
	"fmt"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/domain"
)

// SelectEvidenceTemplate selects an appropriate evidence template based on task category
func SelectEvidenceTemplate(task *domain.EvidenceTask) string {
	// Get task category
	category := task.GetCategory()

	// Select template based on category
	switch category {
	case "Infrastructure":
		return GenerateInfrastructureTemplate()
	case "Personnel":
		return GeneratePersonnelTemplate()
	case "Process":
		return GenerateProcessTemplate()
	case "Compliance":
		return GenerateComplianceTemplate()
	case "Monitoring":
		return GenerateMonitoringTemplate()
	case "Data":
		return GenerateDataTemplate()
	default:
		return GenerateGenericTemplate()
	}
}

// Template generation functions (these provide structure guides for evidence)

func GenerateGenericTemplate() string {
	return `# Evidence Report Template

## Executive Summary
[Brief overview of compliance status and key findings]

## Control Mapping
[List of controls this evidence satisfies]

## Policy Foundations
[Related policies and governance documents]

## Technical Evidence
[Specific configurations, settings, and technical implementations]

## Compliance Analysis
[Analysis of how the evidence demonstrates compliance]

## Auditor Notes
[Additional context for auditors]

## Quality Assurance
[Verification steps and validation]
`
}

func GenerateInfrastructureTemplate() string {
	return `# Infrastructure Evidence Report

## Executive Summary
[Brief overview of infrastructure security posture]

## Control Mapping
[Controls satisfied by this infrastructure evidence]

## Policy Foundations
[Infrastructure security policies and standards]

## Infrastructure Configuration
### Cloud Resources
[Cloud infrastructure details]

### Network Security
[Network configurations and security controls]

### Access Controls
[IAM policies, roles, and permissions]

### Monitoring & Logging
[CloudTrail, logging configurations]

## Security Analysis
[Security posture assessment]

## Compliance Review
[Compliance status against requirements]

## Auditor Notes
[Additional context for infrastructure audit]
`
}

func GeneratePersonnelTemplate() string {
	return `# Personnel Evidence Report

## Executive Summary
[Overview of personnel security controls]

## Control Mapping
[Personnel-related controls]

## Policy Foundations
[HR policies, acceptable use policies]

## Personnel Security Controls
### Access Management
[User provisioning and deprovisioning]

### Training & Awareness
[Security training programs]

### Background Checks
[Background verification processes]

## Compliance Analysis
[Personnel control effectiveness]

## Auditor Notes
[Additional personnel security context]
`
}

func GenerateProcessTemplate() string {
	return `# Process Evidence Report

## Executive Summary
[Overview of process controls]

## Control Mapping
[Process-related controls]

## Policy Foundations
[Process policies and procedures]

## Process Documentation
### Standard Operating Procedures
[SOPs and process documentation]

### Change Management
[Change control processes]

### Incident Response
[Incident handling procedures]

## Compliance Analysis
[Process control effectiveness]

## Auditor Notes
[Additional process context]
`
}

func GenerateComplianceTemplate() string {
	return `# Compliance Evidence Report

## Executive Summary
[Overview of compliance program]

## Control Mapping
[Compliance controls]

## Policy Foundations
[Compliance policies and frameworks]

## Compliance Program
### Framework Alignment
[Framework mappings (SOC2, ISO27001, etc.)]

### Risk Management
[Risk assessment and treatment]

### Audit & Review
[Audit processes and findings]

## Compliance Analysis
[Compliance posture assessment]

## Auditor Notes
[Additional compliance context]
`
}

func GenerateMonitoringTemplate() string {
	return `# Monitoring Evidence Report

## Executive Summary
[Overview of monitoring capabilities]

## Control Mapping
[Monitoring-related controls]

## Policy Foundations
[Monitoring policies and standards]

## Monitoring Infrastructure
### Log Collection
[Logging systems and aggregation]

### Alerting & Detection
[Alert rules and detection mechanisms]

### Incident Detection
[Security monitoring and SIEM]

## Compliance Analysis
[Monitoring effectiveness]

## Auditor Notes
[Additional monitoring context]
`
}

func GenerateDataTemplate() string {
	return `# Data Security Evidence Report

## Executive Summary
[Overview of data security controls]

## Control Mapping
[Data security controls]

## Policy Foundations
[Data protection and privacy policies]

## Data Security Controls
### Data Classification
[Data classification scheme]

### Encryption
[Encryption at rest and in transit]

### Access Controls
[Data access restrictions]

### Data Lifecycle
[Data retention and disposal]

## Compliance Analysis
[Data security effectiveness]

## Auditor Notes
[Additional data security context]
`
}

// ============================================================================
// Comprehensive Evidence Template System
// ============================================================================
// These comprehensive templates provide detailed, auditor-ready structure for
// evidence documents. They include all necessary sections for compliance review.

// GetDefaultTemplate returns a comprehensive evidence template suitable for all evidence types
func GetDefaultTemplate() string {
	return `# Evidence Report: {{TASK_REF}} - {{TASK_NAME}}

**Evidence Reference:** {{TASK_REF}}
**Tugboat ID:** {{TUGBOAT_ID}}
**Collection Window:** {{WINDOW}}
**Collection Date:** {{DATE}}
**Period Covered:** {{PERIOD}}

---

## Executive Summary

[Provide 3-5 paragraph summary of evidence, key findings, and compliance status]

---

## Control Mapping

This evidence supports the following controls:

| Control ID | Control Name | Framework | Compliance Status |
|------------|--------------|-----------|-------------------|
| {{CONTROL_ID}} | {{CONTROL_NAME}} | {{FRAMEWORK}} | ✅ Compliant |

---

## Policy Foundation

### Primary Policy: {{POLICY_REF}} - {{POLICY_NAME}}

**Relevant Policy Sections:**

[Include key policy excerpts that establish requirements]

---

## Evidence Collection Method

[Describe how evidence was collected - automated tools, manual review, etc.]

### Tools Used:
- {{TOOL_NAME}}: {{TOOL_PURPOSE}}

---

## Technical Evidence

[Present data/findings from tools and manual collection]

### {{SECTION_NAME}}

[Data, screenshots, configurations, etc.]

---

## Compliance Analysis

[Interpret the evidence in context of control requirements]

### Control Objective

[What the control requires]

### How This Evidence Addresses the Control

[Map evidence to requirements]

---

## Quality Assurance

**Review Checklist:**
- [ ] All required evidence collected
- [ ] Evidence dated within collection window
- [ ] Control mappings verified
- [ ] Technical accuracy confirmed
- [ ] Auditor-ready formatting

---

## Auditor Notes

### Control Operating Effectiveness

**Design:** [Effective/Ineffective + justification]
**Operating Effectiveness:** [Effective/Ineffective + justification]

---

**Evidence Collection:** {{COLLECTION_TYPE}}
**Next Collection Date:** {{NEXT_DATE}}
**Control Status:** ✅ Operating Effectively
`
}

// GetInfrastructureTemplate returns a specialized template for infrastructure evidence
func GetInfrastructureTemplate() string {
	return `# Infrastructure Evidence Report: {{TASK_REF}} - {{TASK_NAME}}

**Evidence Reference:** {{TASK_REF}}
**Tugboat ID:** {{TUGBOAT_ID}}
**Collection Window:** {{WINDOW}}
**Collection Date:** {{DATE}}
**Period Covered:** {{PERIOD}}

---

## Executive Summary

[Summary of infrastructure configuration and security controls found during this evidence collection period]

### Key Findings
- [Finding 1: Summary of main infrastructure security control]
- [Finding 2: Summary of configuration state]
- [Finding 3: Summary of compliance posture]

---

## Infrastructure Overview

### Architecture
[High-level architecture description of the infrastructure being evidenced]

### Components Analyzed
[List of infrastructure components reviewed during this collection period]

- Component 1: [Description]
- Component 2: [Description]
- Component 3: [Description]

---

## Control Mapping

This evidence supports the following infrastructure security controls:

| Control ID | Control Name | Framework | Compliance Status |
|------------|--------------|-----------|-------------------|
| {{CONTROL_ID}} | {{CONTROL_NAME}} | {{FRAMEWORK}} | ✅ Compliant |

---

## Policy Foundation

### Primary Policy: {{POLICY_REF}} - {{POLICY_NAME}}

**Relevant Policy Requirements:**

[Include key policy excerpts that establish infrastructure security requirements]

---

## Configuration Evidence

### Security Controls

**Firewall Configurations:**
[Firewall rules, network segmentation, zone configurations]

**Encryption Settings:**
[Encryption at rest, in transit, key management]

**Authentication & Authorization:**
[IAM configurations, role assignments, permission boundaries]

### Access Controls

**Network Access:**
[VPN, bastion hosts, security groups, NACLs]

**Administrative Access:**
[Privileged access management, MFA requirements, session recordings]

### Monitoring & Logging

**Log Collection:**
[Centralized logging, retention policies, log sources]

**Alerting:**
[Alert configurations, incident response triggers, escalation paths]

**Audit Trails:**
[Configuration change tracking, access logs, API activity]

---

## Terraform Analysis

### Resources Analyzed
[List of Terraform resources reviewed, organized by service/component]

### Security Findings

**Resource Type:** [e.g., aws_s3_bucket]
- **Total Count:** [Number of resources]
- **Security Configuration:** [Details of security settings]
- **Compliance Status:** [Assessment against requirements]

**Resource Type:** [e.g., aws_security_group]
- **Total Count:** [Number of resources]
- **Security Configuration:** [Details of security settings]
- **Compliance Status:** [Assessment against requirements]

---

## Infrastructure as Code

### Terraform Modules Used
[List of modules and their security configurations]

### Version Control
[Git repository, branch protection, code review process]

### Deployment Controls
[CI/CD pipeline security, approval processes, rollback procedures]

---

## Compliance Assessment

### Control Objective
[What the infrastructure control requires]

### Evidence Analysis
[How the infrastructure configuration meets the control requirements]

### Gaps Identified
[Any gaps or areas needing remediation]

### Remediation Status
[Status of any identified gaps]

---

## Quality Assurance

**Technical Review Checklist:**
- [ ] Infrastructure configurations reviewed
- [ ] Security controls verified operational
- [ ] Terraform state validated
- [ ] Access controls audited
- [ ] Monitoring/logging confirmed active
- [ ] Documentation complete

---

## Auditor Notes

### Infrastructure Security Assessment

**Design Effectiveness:** [Effective/Ineffective + justification]
- Security controls are [properly/improperly] designed to meet requirements
- Infrastructure architecture [does/does not] implement defense in depth
- Configurations [align/do not align] with industry best practices

**Operating Effectiveness:** [Effective/Ineffective + justification]
- Security controls are [consistently/inconsistently] applied
- Monitoring and logging [are/are not] capturing required events
- Access controls [are/are not] functioning as designed

---

**Evidence Collection:** {{COLLECTION_TYPE}}
**Next Collection Date:** {{NEXT_DATE}}
**Infrastructure Status:** ✅ Operating Effectively
`
}

// GetPersonnelTemplate returns a specialized template for personnel/HR evidence
func GetPersonnelTemplate() string {
	return `# Personnel Evidence Report: {{TASK_REF}} - {{TASK_NAME}}

**Evidence Reference:** {{TASK_REF}}
**Tugboat ID:** {{TUGBOAT_ID}}
**Collection Window:** {{WINDOW}}
**Collection Date:** {{DATE}}
**Period Covered:** {{PERIOD}}

---

## Executive Summary

[Summary of personnel-related evidence collected during this period]

### Key Findings
- [Finding 1: Personnel count and role distribution]
- [Finding 2: Training completion status]
- [Finding 3: Access management compliance]

---

## Personnel Scope

### Roles Covered
[List of roles/positions analyzed during this collection period]

- **Role 1:** [Count] employees
- **Role 2:** [Count] employees
- **Role 3:** [Count] contractors

### Time Period
**Collection Window:** {{WINDOW}}
**Personnel Count:** [Total number of personnel in scope]

---

## Control Mapping

This evidence supports the following personnel security controls:

| Control ID | Control Name | Framework | Compliance Status |
|------------|--------------|-----------|-------------------|
| {{CONTROL_ID}} | {{CONTROL_NAME}} | {{FRAMEWORK}} | ✅ Compliant |

---

## Policy Foundation

### Primary Policy: {{POLICY_REF}} - {{POLICY_NAME}}

**Relevant Policy Requirements:**

[Include key policy excerpts that establish personnel security requirements]

---

## Onboarding Evidence

### New Hires
**Period:** {{WINDOW}}
**Total New Hires:** [Count]

**Onboarding Process Completion:**
- Background checks: [Count] completed
- Security training: [Count] completed
- Access provisioning: [Count] completed
- Policy acknowledgments: [Count] signed

### Documentation
[List of onboarding documentation reviewed]

---

## Training Evidence

### Security Awareness Training

**Training Programs:**
- **Program 1:** [Name and description]
  - Assigned: [Count] personnel
  - Completed: [Count] personnel
  - Completion Rate: [Percentage]

- **Program 2:** [Name and description]
  - Assigned: [Count] personnel
  - Completed: [Count] personnel
  - Completion Rate: [Percentage]

### Completion Records
[Summary of training completion data for the period]

### Role-Specific Training
[Specialized training for specific roles]

---

## Access Control Evidence

### User Access

**Active Users:**
- **Production Access:** [Count] users
- **Administrative Access:** [Count] users
- **Read-Only Access:** [Count] users

**Access Reviews:**
- **Review Date:** [Date]
- **Accounts Reviewed:** [Count]
- **Accounts Modified:** [Count]
- **Accounts Terminated:** [Count]

### Permissions

**Permission Assignments:**
[Summary of permission grants and role assignments]

**Privileged Access:**
[List of users with privileged access and justification]

**Multi-Factor Authentication:**
- Users with MFA enabled: [Count/Percentage]
- Users pending MFA: [Count]

---

## Offboarding Evidence

### Terminated Personnel
**Period:** {{WINDOW}}
**Total Terminations:** [Count]

**Offboarding Process Completion:**
- Access revocation: [Count] completed
- Asset return: [Count] completed
- Exit interviews: [Count] completed
- Final acknowledgments: [Count] signed

### Access Termination Timeline
[Summary of access termination timing relative to last day of employment]

---

## Background Checks

### Background Screening Results
**Period:** {{WINDOW}}
**Total Screenings:** [Count]

**Screening Components:**
- Criminal history checks: [Count]
- Employment verification: [Count]
- Education verification: [Count]
- Reference checks: [Count]

**Results:** [Summary of findings]

---

## Compliance Assessment

### Control Objective
[What the personnel control requires]

### Evidence Analysis
[How personnel processes meet the control requirements]

### Compliance Metrics
- Onboarding compliance rate: [Percentage]
- Training completion rate: [Percentage]
- Access review completion: [Percentage]
- Offboarding compliance rate: [Percentage]

---

## Quality Assurance

**Personnel Review Checklist:**
- [ ] All new hires properly onboarded
- [ ] Training requirements met
- [ ] Access controls reviewed and validated
- [ ] Terminations processed completely
- [ ] Background checks completed
- [ ] Documentation complete and signed

---

## Auditor Notes

### Personnel Security Assessment

**Design Effectiveness:** [Effective/Ineffective + justification]
- Personnel security processes are [properly/improperly] designed
- Onboarding/offboarding procedures [are/are not] comprehensive
- Training programs [do/do not] address security awareness

**Operating Effectiveness:** [Effective/Ineffective + justification]
- Personnel processes [are/are not] consistently followed
- Access controls [are/are not] properly maintained
- Documentation [is/is not] complete and timely

---

**Evidence Collection:** {{COLLECTION_TYPE}}
**Next Collection Date:** {{NEXT_DATE}}
**Personnel Security Status:** ✅ Operating Effectively
`
}

// GetProcessTemplate returns a specialized template for process/procedure evidence
func GetProcessTemplate() string {
	return `# Process Evidence Report: {{TASK_REF}} - {{TASK_NAME}}

**Evidence Reference:** {{TASK_REF}}
**Tugboat ID:** {{TUGBOAT_ID}}
**Collection Window:** {{WINDOW}}
**Collection Date:** {{DATE}}
**Period Covered:** {{PERIOD}}

---

## Executive Summary

[Summary of process evidence collected during this period]

### Key Findings
- [Finding 1: Process execution status]
- [Finding 2: Compliance with documented procedures]
- [Finding 3: Process effectiveness assessment]

---

## Process Overview

### Process Description
[Detailed description of the process being evidenced]

**Process Owner:** [Name/Role]
**Process Stakeholders:** [List of stakeholders]

### Frequency
**Execution Schedule:** [How often process executes]
**Collection Window:** {{WINDOW}}
**Total Executions This Period:** [Count]

---

## Control Mapping

This evidence supports the following process controls:

| Control ID | Control Name | Framework | Compliance Status |
|------------|--------------|-----------|-------------------|
| {{CONTROL_ID}} | {{CONTROL_NAME}} | {{FRAMEWORK}} | ✅ Compliant |

---

## Policy Foundation

### Primary Policy: {{POLICY_REF}} - {{POLICY_NAME}}

**Relevant Policy Requirements:**

[Include key policy excerpts that establish process requirements]

---

## Process Documentation

### Procedures
[Links to procedures/documentation that define this process]

- **Procedure 1:** [Name and location]
  - Version: [Version number]
  - Last Updated: [Date]
  - Approved By: [Name]

- **Procedure 2:** [Name and location]
  - Version: [Version number]
  - Last Updated: [Date]
  - Approved By: [Name]

### Workflow
[Process workflow description with key steps]

1. **Step 1:** [Description]
   - Responsible: [Role]
   - Inputs: [Required inputs]
   - Outputs: [Expected outputs]

2. **Step 2:** [Description]
   - Responsible: [Role]
   - Inputs: [Required inputs]
   - Outputs: [Expected outputs]

3. **Step 3:** [Description]
   - Responsible: [Role]
   - Inputs: [Required inputs]
   - Outputs: [Expected outputs]

---

## Process Execution Evidence

### Execution Records
[Evidence of process execution during the collection period]

**Period:** {{WINDOW}}
**Total Executions:** [Count]
**Successful Executions:** [Count]
**Failed/Incomplete Executions:** [Count]

### Sample Executions

**Execution 1:**
- Date: [Date]
- Executor: [Name]
- Result: [Success/Failure]
- Notes: [Any relevant notes]

**Execution 2:**
- Date: [Date]
- Executor: [Name]
- Result: [Success/Failure]
- Notes: [Any relevant notes]

**Execution 3:**
- Date: [Date]
- Executor: [Name]
- Result: [Success/Failure]
- Notes: [Any relevant notes]

---

## Process Artifacts

### Input Documentation
[Documentation/data used as inputs to the process]

### Output Documentation
[Documentation/data produced by the process]

### Supporting Evidence
[Additional artifacts that support process execution]

- Meeting minutes
- Approval emails
- Decision logs
- Change records
- Incident tickets

---

## Process Metrics

### Performance Indicators
[Metrics that demonstrate process effectiveness]

**Metric 1:** [Name]
- Target: [Target value]
- Actual: [Actual value]
- Status: [Met/Not Met]

**Metric 2:** [Name]
- Target: [Target value]
- Actual: [Actual value]
- Status: [Met/Not Met]

### Trend Analysis
[Analysis of process performance over time]

---

## Change Management

### Process Changes
[Any changes to the process during this period]

**Change 1:**
- Date: [Date]
- Description: [Change description]
- Reason: [Justification]
- Approved By: [Name]

---

## Compliance Assessment

### Control Objective
[What the process control requires]

### Evidence Analysis
[How process execution meets the control requirements]

**Process Adherence:**
[Assessment of adherence to documented procedures]

**Exception Handling:**
[How exceptions were identified and handled]

**Continuous Improvement:**
[Evidence of process improvement activities]

---

## Quality Assurance

**Process Review Checklist:**
- [ ] Process documentation current and approved
- [ ] Process executed per documented procedures
- [ ] Required approvals obtained
- [ ] Artifacts collected and retained
- [ ] Metrics tracked and reviewed
- [ ] Exceptions properly documented and resolved

---

## Auditor Notes

### Process Control Assessment

**Design Effectiveness:** [Effective/Ineffective + justification]
- Process design [is/is not] adequate to meet control objectives
- Procedures [are/are not] comprehensive and clear
- Roles and responsibilities [are/are not] properly defined

**Operating Effectiveness:** [Effective/Ineffective + justification]
- Process [is/is not] consistently executed as documented
- Required approvals [are/are not] obtained
- Documentation [is/is not] complete and timely
- Metrics [are/are not] tracked and reviewed

---

**Evidence Collection:** {{COLLECTION_TYPE}}
**Next Collection Date:** {{NEXT_DATE}}
**Process Status:** ✅ Operating Effectively
`
}

// GetComplianceTemplate returns a template for compliance-specific evidence
func GetComplianceTemplate() string {
	// For now, use the default template
	// Can be customized later with compliance-specific sections
	return GetDefaultTemplate()
}

// GetMonitoringTemplate returns a template for monitoring/logging evidence
func GetMonitoringTemplate() string {
	// For now, use the default template
	// Can be customized later with monitoring-specific sections
	return GetDefaultTemplate()
}

// GetDataTemplate returns a template for data management evidence
func GetDataTemplate() string {
	// For now, use the default template
	// Can be customized later with data-specific sections
	return GetDefaultTemplate()
}

// ApplyTemplateVariables replaces template placeholders with actual values
func ApplyTemplateVariables(template string, task *domain.EvidenceTask, window string) string {
	replacements := map[string]string{
		"{{TASK_REF}}":   task.ReferenceID,
		"{{TASK_NAME}}":  task.Name,
		"{{TUGBOAT_ID}}": fmt.Sprintf("%s", task.ID),
		"{{WINDOW}}":     window,
		"{{DATE}}":       time.Now().Format("2006-01-02"),
		"{{PERIOD}}":     CalculatePeriod(window),
	}

	result := template
	for key, value := range replacements {
		result = strings.ReplaceAll(result, key, value)
	}

	return result
}

// CalculatePeriod converts a window identifier into a human-readable period description
func CalculatePeriod(window string) string {
	// Parse window like "2025-Q4" and return period description
	if strings.Contains(window, "Q") {
		return fmt.Sprintf("Quarterly period %s", window)
	}
	return window
}
