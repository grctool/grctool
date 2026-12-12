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

// terraformEnhancedCmd handles the enhanced terraform-scanner tool
var terraformEnhancedCmd = &cobra.Command{
	Use:   "terraform-scanner",
	Short: "Enhanced Terraform configuration scanner with filtering and pattern matching",
	Long: `Read the resources in the Terraform files of evidence.tools.terraform.scan_paths:
- Only some resource types (--resource-types aws_iam_role,aws_s3_*)
- Only resources whose type, name or source text matches (--pattern "encrypt|kms")
- Only resources related to a control (--control-hint CC6.8)

The selections add up: a resource must meet all of them. Each result has its
file, line numbers, settings and related controls. The report says when nothing
matches, when the limit cut it short, and which files could not be read.`,
	RunE: runTerraformEnhanced,
}

// githubSearcherCmd handles the github-searcher tool
var githubSearcherCmd = &cobra.Command{
	Use:   "github-searcher",
	Short: "Search GitHub repositories for security evidence",
	Long: `Search one repository for evidence:
- Commits by message, workflow files by content, issues and pull requests
- Only results since a date with --since
- Only issues and pull requests with all given labels with --labels

Each result has a date, an author or state, and a link. What GitHub does not let
the token search is listed as not readable. The command fails when the search
itself fails.`,
	RunE: runGitHubSearcher,
}

// docsReaderCmd handles the docs-reader tool
var docsReaderCmd = &cobra.Command{
	Use:   "docs-reader",
	Short: "Search and analyze documentation files",
	Long: `Search and analyze markdown/text files in documentation directories:
- Pattern matching with glob support (--pattern "*.md")
- Keyword-based relevance scoring
- Section extraction from markdown files
- Relevance-scored content output`,
	RunE: runDocsReader,
}

func init() {
	// Add data source tools to the tool command
	toolCmd.AddCommand(terraformEnhancedCmd)
	toolCmd.AddCommand(githubSearcherCmd)
	toolCmd.AddCommand(docsReaderCmd)

	// Terraform Enhanced flags
	terraformEnhancedCmd.Flags().StringSlice("resource-types", nil, "only these resource types, comma-separated; * matches any text (e.g., aws_iam_role,aws_s3_*)")
	terraformEnhancedCmd.Flags().String("pattern", "", "only resources whose type, name or source matches this regular expression, ignoring case (e.g., 'encrypt|kms')")
	terraformEnhancedCmd.Flags().String("control-hint", "", "only resources related to this control (e.g., CC6.8)")
	terraformEnhancedCmd.Flags().String("output-format", "json", "output format (json, csv, markdown)")
	terraformEnhancedCmd.Flags().Bool("use-cache", true, "accepted for older scripts; every run reads the files")
	terraformEnhancedCmd.Flags().Int("max-results", 100, "maximum number of results to return (1 to 1000); the report says when there are more")

	// GitHub Searcher flags
	githubSearcherCmd.Flags().String("query", "", "search query for GitHub content")
	githubSearcherCmd.Flags().String("repository", "", optionalRepository)
	githubSearcherCmd.Flags().String("search-type", "all", "search type (commit, workflow, issue, pr, all)")
	githubSearcherCmd.Flags().String("since", "", "only commits, workflow changes, and issues or pull requests opened since this date (YYYY-MM-DD)")
	githubSearcherCmd.Flags().Int("limit", 50, "maximum number of results to return in total (1 to 500)")
	githubSearcherCmd.Flags().Bool("use-cache", true, githubCacheHelp)
	githubSearcherCmd.Flags().StringSlice("labels", nil, "only issues and pull requests with all of these labels")
	_ = githubSearcherCmd.MarkFlagRequired("query") // #nosec G104 -- Cobra can only fail for an unknown flag, which this command registers above.

	// Docs Reader flags
	docsReaderCmd.Flags().String("pattern", "*.md", "glob pattern for files to search")
	docsReaderCmd.Flags().String("query", "", "search query/keywords")
	docsReaderCmd.Flags().String("docs-path", "docs/", "path to documentation directory")
	docsReaderCmd.Flags().Float64("min-relevance", 0.1, "minimum relevance score to include results")
	docsReaderCmd.Flags().Int("max-results", 20, "maximum number of results to return")
	docsReaderCmd.Flags().Bool("extract-sections", true, "extract relevant sections from markdown")
	_ = docsReaderCmd.MarkFlagRequired("query") // #nosec G104 -- Cobra can only fail for an unknown flag, which this command registers above.
}

// runTerraformEnhanced executes the enhanced terraform-scanner tool
func runTerraformEnhanced(cmd *cobra.Command, args []string) error {
	// Get parameters from flags
	params := make(map[string]interface{})

	if resourceTypes, _ := cmd.Flags().GetStringSlice("resource-types"); len(resourceTypes) > 0 {
		// Convert []string to []interface{} for tool compatibility
		rtInterface := make([]interface{}, len(resourceTypes))
		for i, rt := range resourceTypes {
			rtInterface[i] = rt
		}
		params["resource_types"] = rtInterface
	}

	if pattern, _ := cmd.Flags().GetString("pattern"); pattern != "" {
		params["pattern"] = pattern
	}

	if controlHint, _ := cmd.Flags().GetString("control-hint"); controlHint != "" {
		params["control_hint"] = controlHint
	}

	if outputFormat, _ := cmd.Flags().GetString("output-format"); outputFormat != "" {
		params["output_format"] = outputFormat
	}

	if useCache, _ := cmd.Flags().GetBool("use-cache"); cmd.Flags().Changed("use-cache") {
		params["use_cache"] = useCache
	}

	if maxResults, _ := cmd.Flags().GetInt("max-results"); cmd.Flags().Changed("max-results") || maxResults != 0 {
		params["max_results"] = maxResults
	}

	// Define validation rules
	validationRules := map[string]tools.ValidationRule{
		"resource_types": {
			Required: false,
			Type:     "array",
		},
		"pattern":      OptionalStringRule,
		"control_hint": OptionalStringRule,
		"output_format": {
			Required:      false,
			Type:          "string",
			AllowedValues: []string{"json", "csv", "markdown"},
		},
		"use_cache": BoolRule,
		"max_results": {
			Type:  "int",
			Range: &tools.NumberRange{Min: 1, Max: 1000},
		},
	}

	// Execute tool with validation
	return ValidateAndExecuteTool(cmd, "terraform_analyzer", params, validationRules)
}

// runGitHubSearcher executes the github-searcher tool
func runGitHubSearcher(cmd *cobra.Command, args []string) error {
	// Get parameters from flags
	params := make(map[string]interface{})

	if query, _ := cmd.Flags().GetString("query"); query != "" {
		params["query"] = query
	}

	if repository, _ := cmd.Flags().GetString("repository"); repository != "" {
		params["repository"] = repository
	}

	if searchType, _ := cmd.Flags().GetString("search-type"); searchType != "" {
		params["search_type"] = searchType
	}

	if since, _ := cmd.Flags().GetString("since"); since != "" {
		params["since"] = since
	}

	if limit, _ := cmd.Flags().GetInt("limit"); cmd.Flags().Changed("limit") || limit != 0 {
		params["limit"] = limit
	}

	if useCache, _ := cmd.Flags().GetBool("use-cache"); cmd.Flags().Changed("use-cache") {
		params["use_cache"] = useCache
	}

	if labels, _ := cmd.Flags().GetStringSlice("labels"); len(labels) > 0 {
		// Convert []string to []interface{} for tool compatibility
		labelsInterface := make([]interface{}, len(labels))
		for i, label := range labels {
			labelsInterface[i] = label
		}
		params["labels"] = labelsInterface
	}

	// Define validation rules
	validationRules := map[string]tools.ValidationRule{
		"query":      StringRule,
		"repository": repositoryRule,
		"search_type": {
			Required:      false,
			Type:          "string",
			AllowedValues: []string{"commit", "workflow", "issue", "pr", "all"},
		},
		"since": {
			Required: false,
			Type:     "string",
			Pattern:  `^\d{4}-\d{2}-\d{2}$`,
		},
		"limit": {
			Type:  "int",
			Range: &tools.NumberRange{Min: 1, Max: 500},
		},
		"use_cache": BoolRule,
		"labels": {
			Required: false,
			Type:     "array",
		},
	}

	// Execute tool with validation
	return ValidateAndExecuteTool(cmd, "github-searcher", params, validationRules)
}

// runDocsReader executes the docs-reader tool
func runDocsReader(cmd *cobra.Command, args []string) error {
	// Get parameters from flags
	params := make(map[string]interface{})

	if pattern, _ := cmd.Flags().GetString("pattern"); pattern != "" {
		params["pattern"] = pattern
	}

	if query, _ := cmd.Flags().GetString("query"); query != "" {
		params["query"] = query
	}

	if docsPath, _ := cmd.Flags().GetString("docs-path"); docsPath != "" {
		params["docs_path"] = docsPath
	}

	if minRelevance, _ := cmd.Flags().GetFloat64("min-relevance"); minRelevance != 0 {
		params["min_relevance"] = minRelevance
	}

	if maxResults, _ := cmd.Flags().GetInt("max-results"); maxResults != 0 {
		params["max_results"] = maxResults
	}

	if extractSections, _ := cmd.Flags().GetBool("extract-sections"); cmd.Flags().Changed("extract-sections") {
		params["extract_sections"] = extractSections
	}

	// Define validation rules
	validationRules := map[string]tools.ValidationRule{
		"pattern": OptionalStringRule,
		"query":   StringRule,
		"docs_path": {
			Required:   false,
			Type:       "path",
			PathSafety: true,
		},
		"min_relevance": {
			Required: false,
			Type:     "float",
			Range:    &tools.NumberRange{Min: 0, Max: 1},
		},
		"max_results": {
			Required: false,
			Type:     "int",
			Range:    &tools.NumberRange{Min: 1, Max: 100},
		},
		"extract_sections": BoolRule,
	}

	// Execute tool with validation
	return ValidateAndExecuteTool(cmd, "docs-reader", params, validationRules)
}
