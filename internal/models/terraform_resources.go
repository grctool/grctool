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

package models

import (
	"time"

	"github.com/hashicorp/hcl/v2"
)

// TerraformModule represents a complete Terraform module or configuration
type TerraformModule struct {
	FilePath          string                `json:"file_path"`
	Resources         []TerraformResource   `json:"resources"`
	DataSources       []TerraformDataSource `json:"data_sources"`
	Variables         []TerraformVariable   `json:"variables"`
	Outputs           []TerraformOutput     `json:"outputs"`
	Locals            []TerraformLocal      `json:"locals"`
	ModuleCalls       []TerraformModuleCall `json:"module_calls"`
	ProviderConfigs   []TerraformProvider   `json:"provider_configs"`
	ParsedAt          time.Time             `json:"parsed_at"`
	HCLDiagnostics    []HCLDiagnostic       `json:"hcl_diagnostics,omitempty"`
	SecurityRelevance []string              `json:"security_relevance"`
}

// TerraformResource represents a Terraform resource block
type TerraformResource struct {
	Type              string                 `json:"type"`
	Name              string                 `json:"name"`
	Config            map[string]interface{} `json:"config"`
	Provider          string                 `json:"provider,omitempty"`
	Tags              map[string]interface{} `json:"tags,omitempty"`
	FilePath          string                 `json:"file_path"`
	LineRange         *HCLRange              `json:"line_range"`
	SecurityRelevance []string               `json:"security_relevance"`
}

// TerraformDataSource represents a Terraform data source block
type TerraformDataSource struct {
	Type      string                 `json:"type"`
	Name      string                 `json:"name"`
	Config    map[string]interface{} `json:"config"`
	Provider  string                 `json:"provider,omitempty"`
	FilePath  string                 `json:"file_path"`
	LineRange *HCLRange              `json:"line_range"`
}

// TerraformVariable represents a Terraform variable declaration
type TerraformVariable struct {
	Name        string      `json:"name"`
	Type        string      `json:"type,omitempty"`
	Description string      `json:"description,omitempty"`
	Default     interface{} `json:"default,omitempty"`
	Sensitive   bool        `json:"sensitive,omitempty"`
	Nullable    bool        `json:"nullable,omitempty"`
	FilePath    string      `json:"file_path"`
	LineRange   *HCLRange   `json:"line_range"`
}

// TerraformOutput represents a Terraform output declaration
type TerraformOutput struct {
	Name        string               `json:"name"`
	Value       *TerraformExpression `json:"value"`
	Description string               `json:"description,omitempty"`
	Sensitive   bool                 `json:"sensitive,omitempty"`
	FilePath    string               `json:"file_path"`
	LineRange   *HCLRange            `json:"line_range"`
}

// TerraformLocal represents a Terraform locals block
type TerraformLocal struct {
	Name      string               `json:"name"`
	Value     *TerraformExpression `json:"value"`
	FilePath  string               `json:"file_path"`
	LineRange *HCLRange            `json:"line_range"`
}

// TerraformModuleCall represents a Terraform module call
type TerraformModuleCall struct {
	Name      string                 `json:"name"`
	Source    string                 `json:"source"`
	Version   string                 `json:"version,omitempty"`
	Config    map[string]interface{} `json:"config"`
	FilePath  string                 `json:"file_path"`
	LineRange *HCLRange              `json:"line_range"`
}

// TerraformProvider represents a Terraform provider configuration
type TerraformProvider struct {
	Name      string                 `json:"name"`
	Alias     string                 `json:"alias,omitempty"`
	Version   string                 `json:"version,omitempty"`
	Config    map[string]interface{} `json:"config"`
	FilePath  string                 `json:"file_path"`
	LineRange *HCLRange              `json:"line_range"`
}

// TerraformExpression is a value, or its source text when it is not a constant
type TerraformExpression struct {
	Raw        string      `json:"raw"`
	Value      interface{} `json:"value,omitempty"`
	IsConstant bool        `json:"is_constant"`
}

// HCLRange represents a range in HCL source code
type HCLRange struct {
	Filename string `json:"filename"`
	Start    HCLPos `json:"start"`
	End      HCLPos `json:"end"`
}

// HCLPos represents a position in HCL source code
type HCLPos struct {
	Line   int `json:"line"`
	Column int `json:"column"`
	Byte   int `json:"byte"`
}

// HCLDiagnostic represents an HCL parsing diagnostic/error
type HCLDiagnostic struct {
	Severity string    `json:"severity"`
	Summary  string    `json:"summary"`
	Detail   string    `json:"detail,omitempty"`
	Subject  *HCLRange `json:"subject,omitempty"`
	Context  *HCLRange `json:"context,omitempty"`
}

// TerraformParseResult represents the result of parsing Terraform files
type TerraformParseResult struct {
	Modules           []TerraformModule       `json:"modules"`
	Dependencies      []ResourceDependency    `json:"dependencies"`
	SecurityFindings  []SecurityFinding       `json:"security_findings"`
	InfrastructureMap *InfrastructureTopology `json:"infrastructure_map"`
	Checks            []string                `json:"checks,omitempty"` // the security checks that ran
	NotRead           []string                `json:"not_read"`         // files and lines that could not be read
	ParseSummary      *ParseSummary           `json:"parse_summary"`
	ParsedAt          time.Time               `json:"parsed_at"`
	ToolVersion       string                  `json:"tool_version"`
}

// ResourceDependency represents dependencies between resources
type ResourceDependency struct {
	From           ResourceIdentifier `json:"from"`
	To             ResourceIdentifier `json:"to"`
	DependencyType string             `json:"dependency_type"` // "explicit", "implicit", "data"
	Attribute      string             `json:"attribute,omitempty"`
}

// ResourceIdentifier uniquely identifies a Terraform resource
type ResourceIdentifier struct {
	Type     string `json:"type"` // "resource", "data", "module"
	Kind     string `json:"kind"` // e.g., "aws_instance", "aws_vpc"
	Name     string `json:"name"`
	Module   string `json:"module,omitempty"`
	FilePath string `json:"file_path"`
}

// SecurityFinding represents a security-relevant finding
type SecurityFinding struct {
	Resource       ResourceIdentifier     `json:"resource"`
	FindingType    string                 `json:"finding_type"` // "encryption", "access_control", "network", etc.
	Severity       string                 `json:"severity"`     // "high", "medium", "low", "info"
	Title          string                 `json:"title"`
	Description    string                 `json:"description"`
	Recommendation string                 `json:"recommendation,omitempty"`
	ControlCodes   []string               `json:"control_codes"` // SOC2 control codes
	Evidence       map[string]interface{} `json:"evidence"`
}

// InfrastructureTopology groups the resources by what they are for
type InfrastructureTopology struct {
	Networks         []ResourceIdentifier `json:"networks,omitempty"`
	SecurityGroups   []ResourceIdentifier `json:"security_groups,omitempty"`
	LoadBalancers    []ResourceIdentifier `json:"load_balancers,omitempty"`
	Databases        []ResourceIdentifier `json:"databases,omitempty"`
	ComputeInstances []ResourceIdentifier `json:"compute_instances,omitempty"`
	StorageSystems   []ResourceIdentifier `json:"storage_systems,omitempty"`
	IAMResources     []ResourceIdentifier `json:"iam_resources,omitempty"`
	HAAnalysis       *HAAnalysis          `json:"ha_analysis,omitempty"`
}

// HAAnalysis says which resources the code sets up more than once
type HAAnalysis struct {
	Observations          []HAObservation      `json:"observations"`
	SinglePointsOfFailure []ResourceIdentifier `json:"single_points_of_failure"`
}

// HAObservation is the setup of one resource: redundant, single, or not decided
type HAObservation struct {
	Resource ResourceIdentifier `json:"resource"`
	State    string             `json:"state"`
	Detail   string             `json:"detail"`
}

// ParseSummary represents summary statistics from parsing
type ParseSummary struct {
	FilesProcessed   int            `json:"files_processed"`
	TotalResources   int            `json:"total_resources"`
	ResourceCounts   map[string]int `json:"resource_counts_by_type"`
	ModuleCounts     int            `json:"module_counts"`
	ErrorCount       int            `json:"error_count"`
	WarningCount     int            `json:"warning_count"`
	ParseDuration    time.Duration  `json:"parse_duration"`
	SecurityFindings int            `json:"security_findings_count"`
	HAFindings       map[string]int `json:"ha_findings"`
}

// ConvertHCLRange converts an hcl.Range to our HCLRange model
func ConvertHCLRange(hclRange hcl.Range) *HCLRange {
	return &HCLRange{
		Filename: hclRange.Filename,
		Start: HCLPos{
			Line:   hclRange.Start.Line,
			Column: hclRange.Start.Column,
			Byte:   hclRange.Start.Byte,
		},
		End: HCLPos{
			Line:   hclRange.End.Line,
			Column: hclRange.End.Column,
			Byte:   hclRange.End.Byte,
		},
	}
}

// ConvertHCLDiagnostics converts HCL diagnostics to our model
func ConvertHCLDiagnostics(diagnostics hcl.Diagnostics) []HCLDiagnostic {
	var result []HCLDiagnostic
	for _, diag := range diagnostics {
		hclDiag := HCLDiagnostic{
			Summary: diag.Summary,
			Detail:  diag.Detail,
		}

		switch diag.Severity {
		case hcl.DiagError:
			hclDiag.Severity = "error"
		case hcl.DiagWarning:
			hclDiag.Severity = "warning"
		default:
			hclDiag.Severity = "info"
		}

		if diag.Subject != nil {
			hclDiag.Subject = ConvertHCLRange(*diag.Subject)
		}
		if diag.Context != nil {
			hclDiag.Context = ConvertHCLRange(*diag.Context)
		}

		result = append(result, hclDiag)
	}
	return result
}
