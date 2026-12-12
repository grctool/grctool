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

package terraform

import (
	"time"

	"github.com/grctool/grctool/internal/models"
)

// Common types shared across terraform tools

// EnhancedTerraformResult extends TerraformScanResult with additional context
type EnhancedTerraformResult struct {
	models.TerraformScanResult
	BoundedSnippet string `json:"bounded_snippet"`
	ContextLines   int    `json:"context_lines"`
}

// TerraformSnippet represents a suggested Terraform configuration snippet
type TerraformSnippet struct {
	ResourceType     string   `json:"resource_type"`
	Name             string   `json:"name"`
	Description      string   `json:"description"`
	ControlCodes     []string `json:"control_codes"`
	Configuration    string   `json:"configuration"`
	ExamplePath      string   `json:"example_path"`
	SecurityFeatures []string `json:"security_features"`
}

// Atmos-specific types for stack configuration analysis

// Security indexing types for infrastructure resource indexing

// SecurityIndex represents a comprehensive security index of infrastructure resources
type SecurityIndex struct {
	IndexTimestamp     time.Time                           `json:"index_timestamp"`
	QueryType          string                              `json:"query_type"`
	IndexedResources   []IndexedResource                   `json:"indexed_resources"`
	SecurityAttributes map[string]SecurityAttributeDetails `json:"security_attributes"`
	ControlMapping     map[string][]IndexedResource        `json:"control_mapping"`
	FrameworkMapping   map[string][]IndexedResource        `json:"framework_mapping"`
	RiskDistribution   map[string]int                      `json:"risk_distribution"`
	ComplianceCoverage float64                             `json:"compliance_coverage"`
	EnvironmentStats   map[string]EnvironmentStats         `json:"environment_stats"`
}

// IndexedResource represents a resource indexed by security attributes
type IndexedResource struct {
	ResourceID         string                 `json:"resource_id"`
	ResourceType       string                 `json:"resource_type"`
	ResourceName       string                 `json:"resource_name"`
	FilePath           string                 `json:"file_path"`
	LineRange          string                 `json:"line_range"`
	Environment        string                 `json:"environment"`
	SecurityAttributes []string               `json:"security_attributes"`
	ControlRelevance   []string               `json:"control_relevance"`
	RiskLevel          string                 `json:"risk_level"`
	ComplianceStatus   string                 `json:"compliance_status"`
	Configuration      map[string]interface{} `json:"configuration"`
	LastModified       time.Time              `json:"last_modified,omitzero"` // of the file
}

// SecurityAttributeDetails provides details about a security attribute
type SecurityAttributeDetails struct {
	AttributeName string `json:"attribute_name"`
	ResourceCount int    `json:"resource_count"`
}

// EnvironmentStats provides statistics for a specific environment
type EnvironmentStats struct {
	Environment      string         `json:"environment"`
	ResourceCount    int            `json:"resource_count"`
	RiskDistribution map[string]int `json:"risk_distribution"`
}

// SecurityIndexQuery represents a query for the security index
type SecurityIndexQuery struct {
	ControlCodes         []string `json:"control_codes"`
	SecurityAttributes   []string `json:"security_attributes"`
	ComplianceFrameworks []string `json:"compliance_frameworks"`
	RiskLevels           []string `json:"risk_levels"`
	Environments         []string `json:"environments"`
	ResourceTypes        []string `json:"resource_types"`
	IncludeMetadata      bool     `json:"include_metadata"`
}

// Evidence query types for Claude query interface

// EvidenceQuery represents a query for finding compliance evidence
type EvidenceQuery struct {
	EvidenceType         string   `json:"evidence_type"`
	NaturalLanguageQuery string   `json:"natural_language_query"`
	ControlCodes         []string `json:"control_codes"`
	EvidenceTasks        []string `json:"evidence_tasks"`
	Frameworks           []string `json:"frameworks"`
	Environments         []string `json:"environments"`
	RiskLevel            string   `json:"risk_level"`
	DetailLevel          string   `json:"detail_level"`
	IncludeRemediation   bool     `json:"include_remediation"`
}

// EvidenceQueryResult contains the results of an evidence query
type EvidenceQueryResult struct {
	QueryTimestamp  time.Time          `json:"query_timestamp"`
	EvidenceType    string             `json:"evidence_type"`
	Resources       []EvidenceResource `json:"resources"`
	Gaps            []EvidenceGap      `json:"gaps"`
	Recommendations []string           `json:"recommendations"`
	ConfidenceScore float64            `json:"confidence_score"`
	Summary         string             `json:"summary"`
}

// EvidenceResource represents a resource that provides compliance evidence
type EvidenceResource struct {
	ResourceID       string                 `json:"resource_id"`
	ResourceType     string                 `json:"resource_type"`
	ResourceName     string                 `json:"resource_name"`
	FilePath         string                 `json:"file_path"`
	LineRange        string                 `json:"line_range"`
	Environment      string                 `json:"environment"`
	ControlRelevance []string               `json:"control_relevance"`
	SecurityConfig   map[string]interface{} `json:"security_config"`
	RiskLevel        string                 `json:"risk_level"`
	ComplianceStatus string                 `json:"compliance_status"`
	EvidenceQuality  string                 `json:"evidence_quality"`
}

// EvidenceGap represents a gap in compliance evidence
type EvidenceGap struct {
	ControlCode    string `json:"control_code"`
	GapType        string `json:"gap_type"`
	Description    string `json:"description"`
	Severity       string `json:"severity"`
	Recommendation string `json:"recommendation"`
}

// QueryContext represents extracted context from natural language queries
type QueryContext struct {
	ExtractedControls     []string `json:"extracted_controls"`
	ExtractedFrameworks   []string `json:"extracted_frameworks"`
	ExtractedAttributes   []string `json:"extracted_attributes"`
	ExtractedEnvironments []string `json:"extracted_environments"`
	Intent                string   `json:"intent"`
}
