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

package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/models"
	"github.com/grctool/grctool/internal/tools/terraform"
)

// TerraformTool provides Terraform configuration scanning capabilities for evidence collection
type TerraformTool struct {
	config  *config.TerraformToolConfig
	logger  logger.Logger
	scanner *terraform.Analyzer
}

// NewTerraformTool creates a new TerraformTool
func NewTerraformTool(cfg *config.Config, log logger.Logger) Tool {
	return &TerraformTool{
		config:  &cfg.Evidence.Tools.Terraform,
		logger:  log,
		scanner: terraform.NewAnalyzer(cfg, log),
	}
}

// Name returns the tool name
func (tt *TerraformTool) Name() string {
	return "terraform_analyzer"
}

// Description returns the tool description
func (tt *TerraformTool) Description() string {
	return "Analyzes Terraform configuration files for security, modules, data sources, and compliance"
}

// GetClaudeToolDefinition returns the tool definition for Claude
func (tt *TerraformTool) GetClaudeToolDefinition() models.ClaudeTool {
	return models.ClaudeTool{
		Name:        tt.Name(),
		Description: tt.Description(),
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"analysis_type": map[string]interface{}{
					"type":        "string",
					"description": "Type of analysis to perform",
					"enum":        []string{"security_controls", "resource_types", "compliance_check", "security_issues", "modules", "data_sources", "locals"},
					"default":     "security_controls",
				},
				"resource_types": map[string]interface{}{
					"type":        "array",
					"description": "Only these resource types (e.g., aws_iam_role, aws_s3_*). * matches any text",
					"items": map[string]interface{}{
						"type": "string",
					},
				},
				"security_controls": map[string]interface{}{
					"type":        "array",
					"description": "Security controls to find evidence for (e.g., encryption, access_control, logging)",
					"items": map[string]interface{}{
						"type": "string",
					},
				},
				"file_patterns": map[string]interface{}{
					"type":        "array",
					"description": "File patterns to filter analysis (e.g., security.tf, main.tf)",
					"items": map[string]interface{}{
						"type": "string",
					},
				},
				"standards": map[string]interface{}{
					"type":        "array",
					"description": "Compliance standards to check (e.g., SOC2, PCI)",
					"items": map[string]interface{}{
						"type": "string",
					},
				},
				"control_codes": map[string]interface{}{
					"type":        "array",
					"description": "Security control codes to find evidence for (e.g., CC6.1, CC6.8)",
					"items": map[string]interface{}{
						"type": "string",
					},
				},
				"pattern": map[string]interface{}{
					"type":        "string",
					"description": "Only blocks whose type, name or source text matches this regular expression. Case is ignored",
				},
				"control_hint": map[string]interface{}{
					"type":        "string",
					"description": "Only resources related to this control (e.g., CC6.8)",
				},
				"max_results": map[string]interface{}{
					"type":        "integer",
					"description": "Return at most this many results (1 to 1000) and say when there are more",
				},
				"output_format": map[string]interface{}{
					"type":        "string",
					"description": "Output format: csv, markdown, or json",
					"enum":        []string{"csv", "markdown", "json"},
					"default":     "csv",
				},
			},
			"required": []string{},
		},
	}
}

// terraformAnalyses are the values of analysis_type, with the kind of block each reads.
var terraformAnalyses = map[string]string{
	"security_controls": "resource", "resource_types": "resource", "compliance_check": "resource", "security_issues": "resource",
	"modules": "module", "data_sources": "data", "locals": "locals",
}

// terraformSelection is what a caller asked for.
type terraformSelection struct {
	analysis     string
	types        []string
	controls     []string
	files        []string
	standards    []string
	controlCodes []string
	hint         string
	pattern      *regexp.Regexp
	limit        int // 0 is no limit
}

// stringList reads an array parameter, from a command or from JSON.
func stringList(params map[string]interface{}, key string) ([]string, error) {
	switch value := params[key].(type) {
	case nil:
		return nil, nil
	case []string:
		return value, nil
	case []interface{}:
		list := make([]string, 0, len(value))
		for _, item := range value {
			text, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("%s must be an array of strings", key)
			}
			list = append(list, text)
		}
		return list, nil
	}
	return nil, fmt.Errorf("%s must be an array", key)
}

func readTerraformSelection(params map[string]interface{}) (*terraformSelection, error) {
	s := &terraformSelection{analysis: "security_controls"}
	if value, ok := params["analysis_type"].(string); ok && value != "" {
		s.analysis = value
	}
	if terraformAnalyses[s.analysis] == "" {
		return nil, fmt.Errorf("invalid analysis_type: %s", s.analysis)
	}
	for key, into := range map[string]*[]string{
		"resource_types": &s.types, "security_controls": &s.controls, "file_patterns": &s.files, "standards": &s.standards, "control_codes": &s.controlCodes,
	} {
		list, err := stringList(params, key)
		if err != nil {
			return nil, err
		}
		*into = list
	}
	s.hint, _ = params["control_hint"].(string)
	if pattern, ok := params["pattern"].(string); ok && pattern != "" {
		expression, err := regexp.Compile("(?i)" + pattern)
		if err != nil {
			return nil, fmt.Errorf("pattern %q is not a regular expression: %w", pattern, err)
		}
		s.pattern = expression
	}
	switch value := params["max_results"].(type) {
	case nil:
	case int:
		s.limit = value
	case float64:
		s.limit = int(value)
	default:
		return nil, fmt.Errorf("max_results must be a number")
	}
	if _, given := params["max_results"]; given && (s.limit < 1 || s.limit > 1000) {
		return nil, fmt.Errorf("max_results must be between 1 and 1000")
	}
	return s, nil
}

// controlKey is a control code without the differences in how people write it.
func controlKey(code string) string {
	return strings.NewReplacer("-", "", "_", "", " ", "").Replace(strings.ToUpper(code))
}

// wants reports whether a result is in the selection. The kind of block, the
// resource types and the files are selected while scanning.
func (s *terraformSelection) wants(tt *TerraformTool, result models.TerraformScanResult) bool {
	relatesTo := func(codes ...string) bool {
		for _, related := range result.SecurityRelevance {
			for _, code := range codes {
				// CC6 covers CC6.1 and the rest of its group.
				if key := controlKey(code); controlKey(related) == key || strings.HasPrefix(controlKey(related), key+".") {
					return true
				}
			}
		}
		return false
	}
	if s.hint != "" && !relatesTo(s.hint) || len(s.controlCodes) > 0 && !relatesTo(s.controlCodes...) {
		return false
	}
	if s.pattern != nil {
		content, _ := result.Configuration["_content"].(string)
		if !s.pattern.MatchString(result.ResourceType+"."+result.ResourceName) && !s.pattern.MatchString(content) {
			return false
		}
	}
	switch s.analysis {
	case "security_controls":
		return len(s.controls) == 0 || tt.relatesToControl(result, s.controls)
	case "compliance_check":
		return len(s.standards) == 0 || slices.ContainsFunc(s.standards, func(standard string) bool {
			return tt.isComplianceRelevant(result, strings.ToLower(standard))
		})
	case "security_issues":
		return tt.hasSecurityIssues(result)
	}
	return true
}

// text describes the selection for the report.
func (s *terraformSelection) text() []string {
	var parts []string
	for _, one := range []struct {
		name string
		list []string
	}{{"resource types", s.types}, {"security controls", s.controls}, {"files", s.files}, {"standards", s.standards}, {"control codes", s.controlCodes}} {
		if len(one.list) > 0 {
			parts = append(parts, one.name+": "+strings.Join(one.list, ", "))
		}
	}
	if s.hint != "" {
		parts = append(parts, "control: "+s.hint)
	}
	if s.pattern != nil {
		parts = append(parts, "pattern: "+strings.TrimPrefix(s.pattern.String(), "(?i)"))
	}
	return parts
}

// terraformScan is the outcome of one run.
type terraformScan struct {
	results   []models.TerraformScanResult
	matched   int // before the limit
	coverage  terraform.Coverage
	selection *terraformSelection
	gitHash   string
}

const noTerraformMatch = "No Terraform resources found matching the criteria."

// notes say what a reader must know before relying on the results.
func (s *terraformScan) notes() []string {
	var notes []string
	if s.matched == 0 {
		notes = append(notes, noTerraformMatch)
	}
	if len(s.results) < s.matched {
		notes = append(notes, fmt.Sprintf("INCOMPLETE: %d of %d matches are shown. Raise the limit to see the rest.", len(s.results), s.matched))
	}
	if s.matched == 0 || len(s.coverage.Problems) > 0 {
		notes = append(notes, fmt.Sprintf("Files read: %d", s.coverage.Files))
	}
	if selected := s.selection.text(); len(selected) > 0 && s.matched == 0 {
		notes = append(notes, "Selection: "+strings.Join(selected, "; "))
	}
	for _, problem := range s.coverage.Problems {
		notes = append(notes, "NOT READ: "+problem)
	}
	return notes
}

// Execute runs the Terraform analyzer with the given parameters
func (tt *TerraformTool) Execute(ctx context.Context, params map[string]interface{}) (string, *models.EvidenceSource, error) {
	tt.logger.Debug("Executing Terraform analyzer", logger.Field{Key: "params", Value: params})
	selection, err := readTerraformSelection(params)
	if err != nil {
		return "", nil, err
	}
	outputFormat := "csv"
	if of, ok := params["output_format"].(string); ok && of != "" {
		outputFormat = of
	}
	gitHash, _ := params["terraform_git_hash"].(string)

	found, coverage, err := tt.scanner.Scan(ctx, terraform.Query{Block: terraformAnalyses[selection.analysis], Types: selection.types, Files: selection.files})
	if err != nil {
		return "", nil, fmt.Errorf("failed to perform %s analysis: %w", selection.analysis, err)
	}
	if selection.analysis == "security_controls" && len(selection.files) > 0 {
		found = tt.cleanExternalReferences(found)
	}
	scan := &terraformScan{coverage: coverage, selection: selection, gitHash: gitHash, results: []models.TerraformScanResult{}}
	for _, result := range found {
		if selection.wants(tt, result) {
			scan.results = append(scan.results, result)
		}
	}
	sort.SliceStable(scan.results, func(i, j int) bool {
		a, b := scan.results[i], scan.results[j]
		return cmp.Or(strings.Compare(a.ResourceType, b.ResourceType), strings.Compare(a.ResourceName, b.ResourceName),
			strings.Compare(a.FilePath, b.FilePath), cmp.Compare(a.LineStart, b.LineStart)) < 0
	})
	scan.matched = len(scan.results)
	if selection.limit > 0 && scan.matched > selection.limit {
		scan.results = scan.results[:selection.limit]
	}

	report, err := tt.report(scan, outputFormat)
	if err != nil {
		return "", nil, fmt.Errorf("failed to generate report: %w", err)
	}
	metadata := map[string]interface{}{
		"analysis_type":     selection.analysis,
		"resource_count":    len(scan.results),
		"matched_count":     scan.matched,
		"truncated":         len(scan.results) < scan.matched,
		"files_read":        coverage.Files,
		"not_read":          coverage.Problems,
		"scan_paths":        tt.config.ScanPaths,
		"format":            outputFormat,
		"security_controls": selection.controls,
		"file_patterns":     selection.files,
		"standards":         selection.standards,
	}
	if len(selection.types) > 0 {
		metadata["resource_types"] = selection.types
	}
	if selection.hint != "" {
		metadata["control_hint"] = selection.hint
	}
	if selection.pattern != nil {
		metadata["pattern"] = params["pattern"]
	}
	if gitHash != "" {
		metadata["terraform_git_hash"] = gitHash
	}
	return report, &models.EvidenceSource{
		Type:        "terraform_analyzer",
		Resource:    fmt.Sprintf("Analyzed %d Terraform resources (%s)", len(scan.results), selection.analysis),
		Content:     report,
		Relevance:   tt.calculateRelevance(scan.results),
		ExtractedAt: time.Now(),
		Metadata:    metadata,
	}, nil
}

func (tt *TerraformTool) report(scan *terraformScan, format string) (string, error) {
	switch format {
	case "csv":
		return tt.generateCSVReport(scan), nil
	case "markdown":
		return tt.generateMarkdownReport(scan), nil
	case "json":
		return tt.generateJSONReport(scan)
	}
	return "", fmt.Errorf("unsupported format: %s", format)
}

// settings lists the configuration of a block in a fixed order, without its source.
func settings(result models.TerraformScanResult) []string {
	keys := make([]string, 0, len(result.Configuration))
	for key, value := range result.Configuration {
		if key != "_content" && value != "" {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return keys
}

// generateCSVReport writes notes as comment lines before the header.
func (tt *TerraformTool) generateCSVReport(scan *terraformScan) string {
	var report strings.Builder
	if scan.gitHash != "" {
		fmt.Fprintf(&report, "# Terraform Repository Commit: %s\n", scan.gitHash)
	}
	for _, note := range scan.notes() {
		fmt.Fprintf(&report, "# %s\n", strings.Join(strings.Fields(note), " "))
	}
	report.WriteString("Resource Type,Resource Name,File Path,Line Range,Security Controls,Key Configuration\n")
	for _, result := range scan.results {
		var configuration []string
		for _, key := range settings(result) {
			configuration = append(configuration, fmt.Sprintf("%s=%v", key, result.Configuration[key]))
		}
		fmt.Fprintf(&report, "%s,%s,%s,%d-%d,%s,%s\n",
			tt.escapeCSV(result.ResourceType), tt.escapeCSV(result.ResourceName), tt.escapeCSV(result.FilePath), result.LineStart, result.LineEnd,
			tt.escapeCSV(strings.Join(result.SecurityRelevance, ";")), tt.escapeCSV(strings.Join(configuration, "; ")))
	}
	return report.String()
}

func (tt *TerraformTool) generateMarkdownReport(scan *terraformScan) string {
	var report strings.Builder
	report.WriteString("# Enhanced Terraform Security Configuration Evidence\n\n")
	fmt.Fprintf(&report, "Generated: %s\n", time.Now().Format(time.RFC3339))
	if scan.gitHash != "" {
		fmt.Fprintf(&report, "Terraform Repository Commit: `%s`\n", scan.gitHash)
	}
	fmt.Fprintf(&report, "Total Resources: %d\n\n", len(scan.results))
	for _, note := range scan.notes() {
		fmt.Fprintf(&report, "%s\n\n", note)
	}
	previous := ""
	for _, resource := range scan.results {
		if resource.ResourceType != previous {
			previous = resource.ResourceType
			fmt.Fprintf(&report, "## %s\n\n", previous)
		}
		fmt.Fprintf(&report, "### %s\n\n**File:** `%s` (lines %d-%d)\n\n", resource.ResourceName, resource.FilePath, resource.LineStart, resource.LineEnd)
		if len(resource.SecurityRelevance) > 0 {
			fmt.Fprintf(&report, "**Security Controls:** `%s`\n\n", strings.Join(resource.SecurityRelevance, "`, `"))
		}
		if keys := settings(resource); len(keys) > 0 {
			report.WriteString("**Configuration:**\n\n")
			for _, key := range keys {
				fmt.Fprintf(&report, "- **%s:** `%v`\n", key, resource.Configuration[key])
			}
			report.WriteString("\n")
		}
	}
	return report.String()
}

func (tt *TerraformTool) generateJSONReport(scan *terraformScan) (string, error) {
	byType := make(map[string][]models.TerraformScanResult)
	files := make(map[string]bool)
	for _, result := range scan.results {
		byType[result.ResourceType] = append(byType[result.ResourceType], result)
		files[result.FilePath] = true
	}
	summary := map[string]interface{}{
		"total_resources":      len(scan.results),
		"matched_resources":    scan.matched,
		"resource_types_count": len(byType),
		"total_files":          len(files),
		"files_read":           scan.coverage.Files,
		"scanned_at":           time.Now().Format(time.RFC3339),
	}
	if notes := scan.notes(); len(notes) > 0 {
		summary["notes"] = notes
	}
	if scan.gitHash != "" {
		summary["terraform_git_hash"] = scan.gitHash
	}
	output, err := json.MarshalIndent(map[string]interface{}{"results": scan.results, "scan_summary": summary, "resource_types": byType}, "", "  ")
	if err != nil {
		return "", fmt.Errorf("failed to marshal JSON: %w", err)
	}
	return string(output), nil
}

// relatesToControl matches control codes, and the words encryption,
// access_control and logging.
func (tt *TerraformTool) relatesToControl(result models.TerraformScanResult, controls []string) bool {
	words := map[string][]string{"encryption": {"encrypt", "kms", "s3"}, "access_control": {"iam", "security_group"}, "logging": {"cloudtrail", "log"}}
	resourceType := strings.ToLower(result.ResourceType)
	for _, control := range controls {
		control = strings.ToLower(control)
		for _, related := range result.SecurityRelevance {
			if strings.Contains(strings.ToLower(related), control) {
				return true
			}
		}
		if slices.ContainsFunc(words[control], func(word string) bool { return strings.Contains(resourceType, word) }) {
			return true
		}
	}
	return false
}

// calculateRelevance calculates the relevance score based on scan results
func (tt *TerraformTool) calculateRelevance(results []models.TerraformScanResult) float64 {
	if len(results) == 0 {
		return 0.0
	}

	// Base relevance on number of results and security relevance
	relevance := 0.5 // Base score

	// More results increase relevance
	if len(results) >= 10 {
		relevance += 0.2
	} else if len(results) >= 5 {
		relevance += 0.1
	}

	// Check for high-value resource types
	highValueTypes := map[string]bool{
		"aws_iam_role":                      true,
		"aws_iam_policy":                    true,
		"aws_s3_bucket":                     true,
		"aws_security_group":                true,
		"aws_kms_key":                       true,
		"aws_cloudtrail":                    true,
		"aws_config_configuration_recorder": true,
	}

	highValueCount := 0
	for _, result := range results {
		if highValueTypes[result.ResourceType] {
			highValueCount++
		}
	}

	if highValueCount >= 5 {
		relevance += 0.3
	} else if highValueCount >= 2 {
		relevance += 0.2
	} else if highValueCount >= 1 {
		relevance += 0.1
	}

	// Cap at 1.0
	if relevance > 1.0 {
		relevance = 1.0
	}

	return relevance
}

// escapeCSV escapes a string for CSV format
func (tt *TerraformTool) escapeCSV(value string) string {
	// If value contains comma, newline, or quote, wrap in quotes and escape internal quotes
	if strings.Contains(value, ",") || strings.Contains(value, "\n") || strings.Contains(value, "\"") {
		value = strings.ReplaceAll(value, "\"", "\"\"")
		return "\"" + value + "\""
	}
	return value
}

// isComplianceRelevant checks if a resource is relevant for compliance standards
func (tt *TerraformTool) isComplianceRelevant(result models.TerraformScanResult, standard string) bool {
	resourceType := strings.ToLower(result.ResourceType)

	switch standard {
	case "soc2":
		return strings.Contains(resourceType, "encrypt") ||
			strings.Contains(resourceType, "iam") ||
			strings.Contains(resourceType, "security_group") ||
			strings.Contains(resourceType, "cloudtrail") ||
			strings.Contains(resourceType, "backup")
	case "pci":
		return strings.Contains(resourceType, "encrypt") ||
			strings.Contains(resourceType, "security_group") ||
			strings.Contains(resourceType, "waf") ||
			strings.Contains(resourceType, "lb")
	default:
		return true // For unknown standards, include all resources
	}
}

// hasSecurityIssues checks if a resource might have security issues
func (tt *TerraformTool) hasSecurityIssues(result models.TerraformScanResult) bool {
	resourceType := strings.ToLower(result.ResourceType)

	// Check for commonly problematic resource types
	problematicTypes := []string{
		"insecure", "public", "open", "permissive", "wildcard",
	}

	for _, problematic := range problematicTypes {
		if strings.Contains(resourceType, problematic) ||
			strings.Contains(strings.ToLower(result.ResourceName), problematic) {
			return true
		}
	}

	// Check configuration for security issues
	for key, value := range result.Configuration {
		keyLower := strings.ToLower(key)
		valueStr := fmt.Sprintf("%v", value)
		valueLower := strings.ToLower(valueStr)

		// Check for overly permissive configurations
		if (strings.Contains(keyLower, "cidr") && strings.Contains(valueLower, "0.0.0.0/0")) ||
			(strings.Contains(keyLower, "action") && valueLower == "*") ||
			(strings.Contains(keyLower, "resource") && valueLower == "*") ||
			(strings.Contains(keyLower, "public") && (valueLower == "true" || valueLower == "1")) {
			return true
		}
	}

	return false
}

// cleanExternalReferences removes or sanitizes references to external resources
func (tt *TerraformTool) cleanExternalReferences(results []models.TerraformScanResult) []models.TerraformScanResult {
	// Build a set of resource references that exist in these results
	resourceSet := make(map[string]bool)
	for _, result := range results {
		resourceRef := fmt.Sprintf("%s.%s", result.ResourceType, result.ResourceName)
		resourceSet[resourceRef] = true
	}

	// Clean configuration values that reference external resources
	for i, result := range results {
		cleanedConfig := make(map[string]interface{})
		for key, value := range result.Configuration {
			if key == "_content" || key == "resource_reference" || key == "module_reference" {
				// Keep these special keys as-is
				cleanedConfig[key] = value
				continue
			}

			valueStr := fmt.Sprintf("%v", value)
			// Check if value contains references to external resources
			if tt.containsExternalReferences(valueStr, resourceSet) {
				// Replace external references with sanitized version
				cleanedConfig[key] = tt.sanitizeExternalReferences(valueStr)
			} else {
				cleanedConfig[key] = value
			}
		}
		results[i].Configuration = cleanedConfig
	}

	return results
}

// containsExternalReferences checks if a value contains references to resources not in the resource set
func (tt *TerraformTool) containsExternalReferences(value string, resourceSet map[string]bool) bool {
	// Look for patterns like aws_vpc.main, module.vpc, etc.
	refPattern := regexp.MustCompile(`\b(aws_\w+|azurerm_\w+|google_\w+|module)\.[a-zA-Z_][a-zA-Z0-9_]*`)
	matches := refPattern.FindAllString(value, -1)

	for _, match := range matches {
		if !resourceSet[match] {
			// Found an external reference
			return true
		}
	}

	return false
}

// sanitizeExternalReferences removes or replaces external references in a value
func (tt *TerraformTool) sanitizeExternalReferences(value string) string {
	// Replace external resource references with [EXTERNAL_REF]
	refPattern := regexp.MustCompile(`\b(aws_\w+|azurerm_\w+|google_\w+|module)\.[a-zA-Z_][a-zA-Z0-9_]*`)
	return refPattern.ReplaceAllString(value, "[EXTERNAL_REF]")
}
