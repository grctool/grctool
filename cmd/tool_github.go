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

package cmd

import (
	"github.com/grctool/grctool/internal/tools"
	"github.com/spf13/cobra"
)

// repositoryRule is the form of a --repository value.
var repositoryRule = tools.ValidationRule{
	Type:      "string",
	Pattern:   `^[a-zA-Z0-9_.-]+/[a-zA-Z0-9_.-]+$`,
	MinLength: 3,
	MaxLength: 140,
}

const (
	repositoryHelp        = "repository in format 'owner/repo' (e.g., 'octocat/Hello-World')"
	optionalRepository    = "repository in format 'owner/repo' (default: evidence.tools.github.repository)"
	githubReportFormats   = "output format (detailed, matrix: tables only, summary: counts only)"
	githubCacheHelp       = "use GitHub answers kept for up to 30 minutes"
	githubRefusalHelpText = `

What GitHub does not let the token read is listed in the report as not readable,
never as none. The command fails when GitHub cannot be read at all.`
)

// githubPermissionsCmd handles the github-permissions tool
var githubPermissionsCmd = &cobra.Command{
	Use:   "github-permissions",
	Short: "Extract comprehensive repository access controls and permissions for SOC2 audit evidence",
	Long: `Read who has access to a repository:
- People with access, their role, and whether it is direct or through a team
- Teams with their role and members
- Protection of the default branch and of every protected branch, with rulesets
- Deployment environments with their reviewers and branch policy
- Which security features are on
- Members and owners of the organization, if one owns the repository

The token needs push access to the repository.` + githubRefusalHelpText,
	RunE: runGitHubPermissions,
}

// githubDeploymentAccessCmd handles the github-deployment-access tool
var githubDeploymentAccessCmd = &cobra.Command{
	Use:   "github-deployment-access",
	Short: "Extract deployment environment access controls and protection rules for SOC2 audit evidence",
	Long: `Read who may deploy to the environments of a repository:
- Required reviewers, people and teams, with the members of each team
- Wait timers, self-review and administrator bypass
- The branches and tags each environment deploys from
- Protection of the default branch and of every protected branch` + githubRefusalHelpText,
	RunE: runGitHubDeploymentAccess,
}

// githubSecurityFeaturesCmd handles the github-security-features tool
var githubSecurityFeaturesCmd = &cobra.Command{
	Use:   "github-security-features",
	Short: "Extract repository security feature configuration for SOC2 audit evidence",
	Long: `Read which security features of a repository are on:
- Dependabot alerts and security updates
- Secret scanning, push protection and code scanning
- Dependency graph, private vulnerability reporting and security advisories
- The security policy file with its last change
- Protection of the default branch and of every protected branch

Most settings need a token with admin access to the repository.` + githubRefusalHelpText,
	RunE: runGitHubSecurityFeatures,
}

// githubWorkflowAnalyzerCmd handles the github-workflow-analyzer tool
var githubWorkflowAnalyzerCmd = &cobra.Command{
	Use:   "github-workflow-analyzer",
	Short: "Analyze GitHub Actions workflows for CI/CD security evidence and deployment controls",
	Long: `Read the GitHub Actions workflow files on the default branch:
- Steps that run a known security tool, and whether they can fail the job
- Dependabot configuration
- Token permissions, actions not fixed to a commit, and names of secrets in use
- Jobs that deploy, with the reviewers of their environment
- Protection of the default branch and of every protected branch` + githubRefusalHelpText,
	RunE: runGitHubWorkflowAnalyzer,
}

// githubReviewAnalyzerCmd handles the github-review-analyzer tool
var githubReviewAnalyzerCmd = &cobra.Command{
	Use:   "github-review-analyzer",
	Short: "Analyze GitHub pull request reviews and approval processes for change management evidence",
	Long: `Read the pull requests that were opened, closed or merged in a period:
- Author, state, who merged and who approved each one
- Security-related pull requests, found by label and title
- Merged pull requests compared with the review rules of their branch
- The checks that ran on the last commit
- Figures for each reviewer and the time to the first review` + githubRefusalHelpText,
	RunE: runGitHubReviewAnalyzer,
}

func init() {
	// Add GitHub tools to the tool command
	toolCmd.AddCommand(githubPermissionsCmd)
	toolCmd.AddCommand(githubDeploymentAccessCmd)
	toolCmd.AddCommand(githubSecurityFeaturesCmd)
	toolCmd.AddCommand(githubWorkflowAnalyzerCmd)
	toolCmd.AddCommand(githubReviewAnalyzerCmd)

	// GitHub Permissions flags
	githubPermissionsCmd.Flags().String("repository", "", repositoryHelp)
	githubPermissionsCmd.Flags().String("output-format", "detailed", githubReportFormats)
	githubPermissionsCmd.Flags().Bool("include-org-members", true, "include the members of the organization that owns the repository")
	githubPermissionsCmd.Flags().Bool("use-cache", true, githubCacheHelp)
	_ = githubPermissionsCmd.MarkFlagRequired("repository") // #nosec G104 -- This command has registered its repository flag above.

	// GitHub Deployment Access flags
	githubDeploymentAccessCmd.Flags().String("repository", "", repositoryHelp)
	githubDeploymentAccessCmd.Flags().String("environment", "", "only this environment")
	githubDeploymentAccessCmd.Flags().String("output-format", "detailed", githubReportFormats)
	githubDeploymentAccessCmd.Flags().Bool("include-branch-rules", true, "include the protection of the default and protected branches")
	_ = githubDeploymentAccessCmd.MarkFlagRequired("repository") // #nosec G104 -- This command has registered its repository flag above.

	// GitHub Security Features flags
	githubSecurityFeaturesCmd.Flags().String("repository", "", repositoryHelp)
	githubSecurityFeaturesCmd.Flags().String("output-format", "detailed", githubReportFormats)
	githubSecurityFeaturesCmd.Flags().Bool("include-policy-analysis", true, "include the security policy file (SECURITY.md)")
	githubSecurityFeaturesCmd.Flags().Bool("include-compliance-mapping", false, "list the SOC 2 criteria each feature relates to")
	_ = githubSecurityFeaturesCmd.MarkFlagRequired("repository") // #nosec G104 -- This command has registered its repository flag above.

	// GitHub Workflow Analyzer flags
	githubWorkflowAnalyzerCmd.Flags().String("repository", "", optionalRepository)
	githubWorkflowAnalyzerCmd.Flags().String("analysis-type", "full", "type of workflow analysis (security, deployment, approval, full)")
	githubWorkflowAnalyzerCmd.Flags().Bool("include-content", false, "add the content of each workflow file")
	githubWorkflowAnalyzerCmd.Flags().StringArray("filter-workflows", []string{}, "only workflows whose name or file matches this pattern (e.g., '*deploy*'); repeat for more")
	githubWorkflowAnalyzerCmd.Flags().Bool("check-branch-protection", true, "include the protection of the default and protected branches")
	githubWorkflowAnalyzerCmd.Flags().Bool("use-cache", true, githubCacheHelp)

	// GitHub Review Analyzer flags
	githubReviewAnalyzerCmd.Flags().String("repository", "", optionalRepository)
	githubReviewAnalyzerCmd.Flags().String("analysis-period", "90d", "period in which a pull request was opened, closed or merged (30d, 90d, 180d, 1y)")
	githubReviewAnalyzerCmd.Flags().String("state", "all", "PR state to analyze (open, closed, merged, all)")
	githubReviewAnalyzerCmd.Flags().Bool("include-security-prs", true, "list security-related pull requests in a section of their own")
	githubReviewAnalyzerCmd.Flags().Bool("detailed-metrics", true, "include figures for each reviewer and the time to the first review")
	githubReviewAnalyzerCmd.Flags().Bool("check-compliance", true, "compare merged pull requests with the review rules of their branch")
	githubReviewAnalyzerCmd.Flags().Int("max-prs", 200, "maximum number of pull requests to read, newest change first (1 to 1000)")
	githubReviewAnalyzerCmd.Flags().Bool("use-cache", true, githubCacheHelp)
}

// runGitHubPermissions executes the github-permissions tool
func runGitHubPermissions(cmd *cobra.Command, args []string) error {
	// Get parameters from flags
	params := make(map[string]interface{})

	if repository, _ := cmd.Flags().GetString("repository"); repository != "" {
		params["repository"] = repository
	}

	if outputFormat, _ := cmd.Flags().GetString("output-format"); outputFormat != "" {
		params["output_format"] = outputFormat
	}

	if includeOrgMembers, _ := cmd.Flags().GetBool("include-org-members"); cmd.Flags().Changed("include-org-members") {
		params["include_org_members"] = includeOrgMembers
	}

	if useCache, _ := cmd.Flags().GetBool("use-cache"); cmd.Flags().Changed("use-cache") {
		params["use_cache"] = useCache
	}

	// Define validation rules
	validationRules := map[string]tools.ValidationRule{
		"repository": repositoryRule,
		"output_format": {
			Required:      false,
			Type:          "string",
			AllowedValues: []string{"detailed", "matrix", "summary"},
		},
		"include_org_members": BoolRule,
		"use_cache":           BoolRule,
	}

	// Execute tool with validation
	return ValidateAndExecuteTool(cmd, "github-permissions", params, validationRules)
}

// runGitHubDeploymentAccess executes the github-deployment-access tool
func runGitHubDeploymentAccess(cmd *cobra.Command, args []string) error {
	// Get parameters from flags
	params := make(map[string]interface{})

	if repository, _ := cmd.Flags().GetString("repository"); repository != "" {
		params["repository"] = repository
	}

	if environment, _ := cmd.Flags().GetString("environment"); environment != "" {
		params["environment"] = environment
	}

	if outputFormat, _ := cmd.Flags().GetString("output-format"); outputFormat != "" {
		params["output_format"] = outputFormat
	}

	if includeBranchRules, _ := cmd.Flags().GetBool("include-branch-rules"); cmd.Flags().Changed("include-branch-rules") {
		params["include_branch_rules"] = includeBranchRules
	}

	// Define validation rules
	validationRules := map[string]tools.ValidationRule{
		"repository":  repositoryRule,
		"environment": OptionalStringRule,
		"output_format": {
			Required:      false,
			Type:          "string",
			AllowedValues: []string{"detailed", "matrix", "summary"},
		},
		"include_branch_rules": BoolRule,
	}

	// Execute tool with validation
	return ValidateAndExecuteTool(cmd, "github-deployment-access", params, validationRules)
}

// runGitHubSecurityFeatures executes the github-security-features tool
func runGitHubSecurityFeatures(cmd *cobra.Command, args []string) error {
	// Get parameters from flags
	params := make(map[string]interface{})

	if repository, _ := cmd.Flags().GetString("repository"); repository != "" {
		params["repository"] = repository
	}

	if outputFormat, _ := cmd.Flags().GetString("output-format"); outputFormat != "" {
		params["output_format"] = outputFormat
	}

	if includePolicyAnalysis, _ := cmd.Flags().GetBool("include-policy-analysis"); cmd.Flags().Changed("include-policy-analysis") {
		params["include_policy_analysis"] = includePolicyAnalysis
	}

	if includeComplianceMapping, _ := cmd.Flags().GetBool("include-compliance-mapping"); cmd.Flags().Changed("include-compliance-mapping") {
		params["include_compliance_mapping"] = includeComplianceMapping
	}

	// Define validation rules
	validationRules := map[string]tools.ValidationRule{
		"repository": repositoryRule,
		"output_format": {
			Required:      false,
			Type:          "string",
			AllowedValues: []string{"detailed", "matrix", "summary"},
		},
		"include_policy_analysis":    BoolRule,
		"include_compliance_mapping": BoolRule,
	}

	// Execute tool with validation
	return ValidateAndExecuteTool(cmd, "github-security-features", params, validationRules)
}

// runGitHubWorkflowAnalyzer executes the github-workflow-analyzer tool
func runGitHubWorkflowAnalyzer(cmd *cobra.Command, args []string) error {
	// Get parameters from flags
	params := make(map[string]interface{})

	if repository, _ := cmd.Flags().GetString("repository"); repository != "" {
		params["repository"] = repository
	}

	if analysisType, _ := cmd.Flags().GetString("analysis-type"); analysisType != "" {
		params["analysis_type"] = analysisType
	}

	if includeContent, _ := cmd.Flags().GetBool("include-content"); cmd.Flags().Changed("include-content") {
		params["include_content"] = includeContent
	}

	if filterWorkflows, _ := cmd.Flags().GetStringArray("filter-workflows"); len(filterWorkflows) > 0 {
		params["filter_workflows"] = filterWorkflows
	}

	if checkBranchProtection, _ := cmd.Flags().GetBool("check-branch-protection"); cmd.Flags().Changed("check-branch-protection") {
		params["check_branch_protection"] = checkBranchProtection
	}

	if useCache, _ := cmd.Flags().GetBool("use-cache"); cmd.Flags().Changed("use-cache") {
		params["use_cache"] = useCache
	}

	// Define validation rules
	validationRules := map[string]tools.ValidationRule{
		"repository": repositoryRule,
		"analysis_type": {
			Required:      false,
			Type:          "string",
			AllowedValues: []string{"security", "deployment", "approval", "full"},
		},
		"include_content":         BoolRule,
		"filter_workflows":        {Required: false, Type: "array"},
		"check_branch_protection": BoolRule,
		"use_cache":               BoolRule,
	}

	// Execute tool with validation
	return ValidateAndExecuteTool(cmd, "github-workflow-analyzer", params, validationRules)
}

// runGitHubReviewAnalyzer executes the github-review-analyzer tool
func runGitHubReviewAnalyzer(cmd *cobra.Command, args []string) error {
	// Get parameters from flags
	params := make(map[string]interface{})

	if repository, _ := cmd.Flags().GetString("repository"); repository != "" {
		params["repository"] = repository
	}

	if analysisPeriod, _ := cmd.Flags().GetString("analysis-period"); analysisPeriod != "" {
		params["analysis_period"] = analysisPeriod
	}

	if state, _ := cmd.Flags().GetString("state"); state != "" {
		params["state"] = state
	}

	if includeSecurityPRs, _ := cmd.Flags().GetBool("include-security-prs"); cmd.Flags().Changed("include-security-prs") {
		params["include_security_prs"] = includeSecurityPRs
	}

	if detailedMetrics, _ := cmd.Flags().GetBool("detailed-metrics"); cmd.Flags().Changed("detailed-metrics") {
		params["detailed_metrics"] = detailedMetrics
	}

	if checkCompliance, _ := cmd.Flags().GetBool("check-compliance"); cmd.Flags().Changed("check-compliance") {
		params["check_compliance"] = checkCompliance
	}

	if maxPRs, _ := cmd.Flags().GetInt("max-prs"); cmd.Flags().Changed("max-prs") {
		params["max_prs"] = maxPRs
	}

	if useCache, _ := cmd.Flags().GetBool("use-cache"); cmd.Flags().Changed("use-cache") {
		params["use_cache"] = useCache
	}

	// Define validation rules
	validationRules := map[string]tools.ValidationRule{
		"repository": repositoryRule,
		"analysis_period": {
			Required:      false,
			Type:          "string",
			AllowedValues: []string{"30d", "90d", "180d", "1y"},
		},
		"state": {
			Required:      false,
			Type:          "string",
			AllowedValues: []string{"open", "closed", "merged", "all"},
		},
		"include_security_prs": BoolRule,
		"detailed_metrics":     BoolRule,
		"check_compliance":     BoolRule,
		"max_prs": {
			Type:  "int",
			Range: &tools.NumberRange{Min: 1, Max: 1000},
		},
		"use_cache": BoolRule,
	}

	// Execute tool with validation
	return ValidateAndExecuteTool(cmd, "github-review-analyzer", params, validationRules)
}
