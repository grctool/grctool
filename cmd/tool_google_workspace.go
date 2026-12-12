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

// googleWorkspaceCmd handles the google-workspace tool
var googleWorkspaceCmd = &cobra.Command{
	Use:   "google-workspace",
	Short: "Read a Google Drive file or folder listing, or the text of a Google Doc, Sheet or Form (preview)",
	Long: `Preview: this has only run against a fake server, never against real Google.

Read one Google document with a service account. By document type:
- drive, a folder: name, type, ID, owner, size and modification time of its
  files, up to --max-results. Subfolders are listed but not opened.
- drive, a file: name, type, owner, size, creation and modification time. For a
  Google Doc, Sheet or Form also its content, as below.
- docs: the title, the revision ID and the text of the paragraphs, not of tables
- sheets: the values of one range; without --sheet-range columns A to Z of the
  first sheet
- forms: the questions and their kind, how many responses there are, and the ID
  and times of up to five. The answers are not read.

Permissions, sharing settings, editors and the revision history are not read.
The report lists what it left out.`,
	RunE: runGoogleWorkspace,
}

func init() {
	// Add Google Workspace tool to the tool command
	toolCmd.AddCommand(googleWorkspaceCmd)

	// Google Workspace direct access flags
	googleWorkspaceCmd.Flags().String("document-id", "", "Google document ID (from URL or share link)")
	googleWorkspaceCmd.Flags().String("document-type", "drive", "Type of Google document: drive, docs, sheets, forms")
	googleWorkspaceCmd.Flags().Bool("include-metadata", true, "Include what Google returned about the document, such as owner and times (drive) or the revision ID (docs)")
	googleWorkspaceCmd.Flags().Bool("include-revisions", false, "No effect: revision history is not read, and the report says so")
	googleWorkspaceCmd.Flags().String("sheet-range", "", "For sheets: range to extract (e.g., 'A1:D10', 'Sheet1!A:Z')")
	googleWorkspaceCmd.Flags().String("search-query", "", "For a Drive folder: only files whose text contains this")
	googleWorkspaceCmd.Flags().Int("max-results", 20, "For a Drive folder: how many files to list (1 to 1000)")
	googleWorkspaceCmd.Flags().String("credentials-path", "", "Path to Google service account credentials JSON file")
	_ = googleWorkspaceCmd.MarkFlagRequired("document-id") // #nosec G104 -- Cobra can only fail for an unknown flag, which this command registers above.
}

// runGoogleWorkspace executes the google-workspace tool
func runGoogleWorkspace(cmd *cobra.Command, args []string) error {
	// Get parameters from flags
	params := make(map[string]interface{})

	if documentID, _ := cmd.Flags().GetString("document-id"); documentID != "" {
		params["document_id"] = documentID
	}

	if documentType, _ := cmd.Flags().GetString("document-type"); documentType != "" {
		params["document_type"] = documentType
	}

	if credentialsPath, _ := cmd.Flags().GetString("credentials-path"); credentialsPath != "" {
		params["credentials_path"] = credentialsPath
	}

	// Build extraction rules from flags
	extractionRules := make(map[string]interface{})

	if includeMetadata, _ := cmd.Flags().GetBool("include-metadata"); cmd.Flags().Changed("include-metadata") {
		extractionRules["include_metadata"] = includeMetadata
	}

	if includeRevisions, _ := cmd.Flags().GetBool("include-revisions"); cmd.Flags().Changed("include-revisions") {
		extractionRules["include_revisions"] = includeRevisions
	}

	if sheetRange, _ := cmd.Flags().GetString("sheet-range"); sheetRange != "" {
		extractionRules["sheet_range"] = sheetRange
	}

	if searchQuery, _ := cmd.Flags().GetString("search-query"); searchQuery != "" {
		extractionRules["search_query"] = searchQuery
	}

	if maxResults, _ := cmd.Flags().GetInt("max-results"); cmd.Flags().Changed("max-results") {
		extractionRules["max_results"] = maxResults
	}

	if len(extractionRules) > 0 {
		params["extraction_rules"] = extractionRules
	}

	// Define validation rules
	validationRules := map[string]tools.ValidationRule{
		"document_id": {
			Required:  true,
			Type:      "string",
			MinLength: 1,
			MaxLength: 200,
		},
		"document_type": {
			Required:      false,
			Type:          "string",
			AllowedValues: []string{"drive", "docs", "sheets", "forms"},
		},
		"credentials_path": OptionalPathRule,
		"extraction_rules": {
			Required: false,
			Type:     "object",
		},
	}

	// Execute tool with validation
	return ValidateAndExecuteTool(cmd, "google-workspace", params, validationRules)
}
