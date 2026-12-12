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
	"fmt"

	"github.com/grctool/grctool/internal/tools"
	"github.com/spf13/cobra"
)

// terraformAtmosCmd represents the atmos-stack-analyzer command
var terraformAtmosCmd = &cobra.Command{
	Use:   "atmos-stack-analyzer",
	Short: "Read Atmos stack files, compare environments, and check their Terraform code",
	Long: `Reads the Atmos stack files below evidence.tools.terraform.scan_paths: YAML
files in a folder named stacks or environments, and files whose name ends in
-stack.yaml.

The report has the Terraform components of each stack with their variables,
the differences between environments, and what the checks found in the stack
files and in the Terraform code of the components. Secrets that it can
recognise are left out.

Imports are not followed and nothing is read from a cloud account. The report
names what could not be read. The command fails if there is no stack at all.

The environment is the stage variable of a stack, or else a name in its path.

Output formats: detailed_json, summary_markdown, compliance_csv, drift_report`,
	RunE: runTerraformAtmos,
}

// terraformAtmosFlags defines the command-line flags
type terraformAtmosFlags struct {
	environments         []string
	stackNames           []string
	securityFocus        string
	complianceFrameworks []string
	includeDriftAnalysis bool
	outputFormat         string
}

var terraformAtmosOpts = terraformAtmosFlags{}

func init() {
	toolCmd.AddCommand(terraformAtmosCmd)

	// Environment and stack selection
	terraformAtmosCmd.Flags().StringSliceVar(&terraformAtmosOpts.environments, "environments", nil,
		"Specific environments to analyze (e.g., dev,staging,prod). Leave empty for all environments")
	terraformAtmosCmd.Flags().StringSliceVar(&terraformAtmosOpts.stackNames, "stack-names", nil,
		"Specific stack names to analyze (e.g., vpc,app,db). Leave empty for all stacks")

	// Analysis options
	terraformAtmosCmd.Flags().StringVar(&terraformAtmosOpts.securityFocus, "security-focus", "all",
		"Only findings of this kind: encryption, network, iam, monitoring, backup (no check covers it), all")
	terraformAtmosCmd.Flags().StringSliceVar(&terraformAtmosOpts.complianceFrameworks, "compliance-frameworks", nil,
		"Frameworks to list controls for (only SOC2 is mapped)")
	terraformAtmosCmd.Flags().BoolVar(&terraformAtmosOpts.includeDriftAnalysis, "include-drift-analysis", true,
		"Compare the stack files between environments")

	// Output options
	terraformAtmosCmd.Flags().StringVar(&terraformAtmosOpts.outputFormat, "output-format", "detailed_json",
		"Output format: detailed_json, summary_markdown, compliance_csv, drift_report")
}

// runTerraformAtmos executes the atmos stack analyzer tool
func runTerraformAtmos(cmd *cobra.Command, args []string) error {
	// Validate parameters
	if err := validateTerraformAtmosParams(); err != nil {
		return fmt.Errorf("invalid parameters: %w", err)
	}

	// Build tool parameters
	params := map[string]interface{}{
		"environments":           terraformAtmosOpts.environments,
		"stack_names":            terraformAtmosOpts.stackNames,
		"security_focus":         terraformAtmosOpts.securityFocus,
		"compliance_frameworks":  terraformAtmosOpts.complianceFrameworks,
		"include_drift_analysis": terraformAtmosOpts.includeDriftAnalysis,
		"output_format":          terraformAtmosOpts.outputFormat,
	}

	// Execute tool
	validationRules := map[string]tools.ValidationRule{
		"security_focus": {
			Required:      true,
			Type:          "string",
			AllowedValues: []string{"encryption", "network", "iam", "monitoring", "backup", "all"},
		},
		"output_format": {
			Required:      true,
			Type:          "string",
			AllowedValues: []string{"detailed_json", "summary_markdown", "compliance_csv", "drift_report"},
		},
		"include_drift_analysis": BoolRule,
	}

	return ValidateAndExecuteTool(cmd, "atmos-stack-analyzer", params, validationRules)
}

// validateTerraformAtmosParams validates the command parameters
func validateTerraformAtmosParams() error {
	// Validate security focus
	validSecurityFocus := map[string]bool{
		"encryption": true,
		"network":    true,
		"iam":        true,
		"monitoring": true,
		"backup":     true,
		"all":        true,
	}
	if !validSecurityFocus[terraformAtmosOpts.securityFocus] {
		return fmt.Errorf("invalid security focus '%s', must be one of: encryption, network, iam, monitoring, backup, all",
			terraformAtmosOpts.securityFocus)
	}

	// Validate output format
	validFormats := map[string]bool{
		"detailed_json":    true,
		"summary_markdown": true,
		"compliance_csv":   true,
		"drift_report":     true,
	}
	if !validFormats[terraformAtmosOpts.outputFormat] {
		return fmt.Errorf("invalid output format '%s', must be one of: detailed_json, summary_markdown, compliance_csv, drift_report",
			terraformAtmosOpts.outputFormat)
	}

	// Validate compliance frameworks if provided
	if len(terraformAtmosOpts.complianceFrameworks) > 0 {
		validFrameworks := map[string]bool{
			"SOC2":     true,
			"ISO27001": true,
			"PCI":      true,
			"HIPAA":    true,
			"GDPR":     true,
			"NIST":     true,
		}

		for _, framework := range terraformAtmosOpts.complianceFrameworks {
			if !validFrameworks[framework] {
				return fmt.Errorf("invalid compliance framework '%s'", framework)
			}
		}
	}

	return nil
}

// terraformAtmosDriftCmd analyzes configuration drift between environments
var terraformAtmosDriftCmd = &cobra.Command{
	Use:   "drift",
	Short: "Compare the Atmos stack files of the environments",
	Long: `Compares the stack files of the first environment, in alphabetical order, with
each other one: stacks and variables that one of them does not have, other
components, and other values. What is deployed is not read.

Example:
  grctool tool atmos-stack-analyzer drift
  grctool tool atmos-stack-analyzer drift --environments dev,staging,prod
  grctool tool atmos-stack-analyzer drift --stack-names vpc,app`,
	RunE: runTerraformAtmosDrift,
}

func init() {
	terraformAtmosCmd.AddCommand(terraformAtmosDriftCmd)

	terraformAtmosDriftCmd.Flags().StringSliceVar(&terraformAtmosOpts.environments, "environments", nil,
		"Specific environments to compare for drift")
	terraformAtmosDriftCmd.Flags().StringSliceVar(&terraformAtmosOpts.stackNames, "stack-names", nil,
		"Specific stacks to analyze for drift")
}

// runTerraformAtmosDrift executes drift analysis
func runTerraformAtmosDrift(cmd *cobra.Command, args []string) error {
	// Configure for drift analysis
	terraformAtmosOpts.securityFocus = "all"
	terraformAtmosOpts.includeDriftAnalysis = true
	terraformAtmosOpts.outputFormat = "drift_report"
	terraformAtmosOpts.complianceFrameworks = nil

	return runTerraformAtmos(cmd, args)
}

// terraformAtmosSecurityCmd focuses on security analysis
var terraformAtmosSecurityCmd = &cobra.Command{
	Use:   "security",
	Short: "List security findings in Atmos stacks",
	Long: `Lists what the checks find in the stacks and in the Terraform code of their
components. The report names the checks and what it could not read.

Example:
  grctool tool atmos-stack-analyzer security
  grctool tool atmos-stack-analyzer security --security-focus encryption
  grctool tool atmos-stack-analyzer security --compliance-frameworks SOC2,ISO27001`,
	RunE: runTerraformAtmosSecurity,
}

func init() {
	terraformAtmosCmd.AddCommand(terraformAtmosSecurityCmd)

	terraformAtmosSecurityCmd.Flags().StringVar(&terraformAtmosOpts.securityFocus, "security-focus", "all",
		"Security domain to focus on")
	terraformAtmosSecurityCmd.Flags().StringSliceVar(&terraformAtmosOpts.complianceFrameworks, "compliance-frameworks", nil,
		"Compliance frameworks to check against")
}

// runTerraformAtmosSecurity executes security-focused analysis
func runTerraformAtmosSecurity(cmd *cobra.Command, args []string) error {
	// Configure for security analysis
	terraformAtmosOpts.includeDriftAnalysis = false
	terraformAtmosOpts.outputFormat = "summary_markdown"

	return runTerraformAtmos(cmd, args)
}

// terraformAtmosComplianceCmd focuses on compliance mapping
var terraformAtmosComplianceCmd = &cobra.Command{
	Use:   "compliance",
	Short: "List the SOC 2 controls that findings in Atmos stacks belong to",
	Long: `Lists for each stack how many findings it has and which SOC 2 controls they
belong to. Only SOC 2 controls are mapped; the report says so for any other
framework. It gives no score.

Example:
  grctool tool atmos-stack-analyzer compliance
  grctool tool atmos-stack-analyzer compliance --compliance-frameworks SOC2
  grctool tool atmos-stack-analyzer compliance --compliance-frameworks SOC2,ISO27001 --output-format compliance_csv`,
	RunE: runTerraformAtmosCompliance,
}

func init() {
	terraformAtmosCmd.AddCommand(terraformAtmosComplianceCmd)

	terraformAtmosComplianceCmd.Flags().StringSliceVar(&terraformAtmosOpts.complianceFrameworks, "compliance-frameworks", nil,
		"Frameworks to list controls for (required; only SOC2 is mapped)")
	terraformAtmosComplianceCmd.Flags().StringVar(&terraformAtmosOpts.outputFormat, "output-format", "compliance_csv",
		"Output format for compliance report")

	// The commands share their options, and registering a flag sets its default.
	terraformAtmosOpts.outputFormat = "detailed_json"

	_ = terraformAtmosComplianceCmd.MarkFlagRequired("compliance-frameworks") // #nosec G104 -- Cobra can only fail for an unknown flag, which this command registers above.
}

// runTerraformAtmosCompliance executes compliance analysis
func runTerraformAtmosCompliance(cmd *cobra.Command, args []string) error {
	// Configure for compliance analysis
	terraformAtmosOpts.outputFormat, _ = cmd.Flags().GetString("output-format")
	if !cmd.Flags().Changed("output-format") {
		terraformAtmosOpts.outputFormat = "compliance_csv"
	}
	terraformAtmosOpts.securityFocus = "all"
	terraformAtmosOpts.includeDriftAnalysis = false

	return runTerraformAtmos(cmd, args)
}
