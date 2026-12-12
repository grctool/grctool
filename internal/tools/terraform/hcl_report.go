// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package terraform

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/models"
)

// GenerateReport writes the parse result as detailed (JSON), summary or
// security-only (Markdown).
func (h *HCLParser) GenerateReport(result *models.TerraformParseResult, format string) (string, error) {
	var out strings.Builder
	switch format {
	case "detailed":
		data, err := json.MarshalIndent(result, "", "  ")
		if err != nil {
			return "", fmt.Errorf("failed to write the detailed report: %w", err)
		}
		return string(data), nil
	case "summary":
		summary := result.ParseSummary
		out.WriteString("# Terraform Infrastructure Analysis Summary\n\n")
		fmt.Fprintf(&out, "**Generated:** %s\n\n## Parse Summary\n\n", result.ParsedAt.Format(time.RFC3339))
		fmt.Fprintf(&out, "- **Files Processed:** %d\n- **Total Resources:** %d\n- **Module Calls:** %d\n- **Errors:** %d\n- **Warnings:** %d\n\n",
			summary.FilesProcessed, summary.TotalResources, summary.ModuleCounts, summary.ErrorCount, summary.WarningCount)
		writeNotRead(&out, result)
		if len(summary.ResourceCounts) > 0 {
			out.WriteString("## Resources\n\n| Type | Count |\n|---|---|\n")
			for _, name := range sortedKeys(summary.ResourceCounts) {
				fmt.Fprintf(&out, "| %s | %d |\n", cell(name), summary.ResourceCounts[name])
			}
			out.WriteString("\n")
		}
		writeAvailability(&out, result)
		writeDependencies(&out, result)
		writeFindings(&out, result)
	case "security-only":
		fmt.Fprintf(&out, "# Terraform Security Analysis Report\n\n**Generated:** %s\n**Files Processed:** %d\n**Total Resources:** %d\n\n",
			result.ParsedAt.Format(time.RFC3339), result.ParseSummary.FilesProcessed, result.ParseSummary.TotalResources)
		writeNotRead(&out, result)
		writeFindings(&out, result)
	default:
		return "", fmt.Errorf("unsupported output format %q: use detailed, summary or security-only", format)
	}
	return out.String(), nil
}

func writeNotRead(out *strings.Builder, result *models.TerraformParseResult) {
	if len(result.NotRead) == 0 {
		return
	}
	out.WriteString("## Not read\n\nThis report is incomplete:\n\n")
	for _, problem := range result.NotRead {
		fmt.Fprintf(out, "- %s\n", problem)
	}
	out.WriteString("\n")
}

func writeAvailability(out *strings.Builder, result *models.TerraformParseResult) {
	analysis := result.InfrastructureMap.HAAnalysis
	if analysis == nil {
		return
	}
	out.WriteString("## High Availability\n\n")
	if len(analysis.Observations) == 0 {
		out.WriteString("The code has no database, cache, load balancer or auto scaling group of a type that this analysis knows.\n\n")
		return
	}
	out.WriteString("| Resource | Setup | Setting |\n|---|---|---|\n")
	for _, observation := range analysis.Observations {
		fmt.Fprintf(out, "| %s | %s | %s |\n", address(observation.Resource), observation.State, cell(observation.Detail))
	}
	out.WriteString("\n")
}

func writeDependencies(out *strings.Builder, result *models.TerraformParseResult) {
	if len(result.Dependencies) == 0 {
		return
	}
	out.WriteString("## Dependencies\n\n| Resource | Depends on | Through |\n|---|---|---|\n")
	for _, dependency := range result.Dependencies {
		fmt.Fprintf(out, "| %s | %s | %s |\n", address(dependency.From), address(dependency.To), cell(dependency.Attribute))
	}
	out.WriteString("\n")
}

func writeFindings(out *strings.Builder, result *models.TerraformParseResult) {
	if len(result.Checks) == 0 {
		out.WriteString("No security check ran: none was asked for, or none relates to the chosen controls.\n")
		return
	}
	if len(result.SecurityFindings) == 0 {
		fmt.Fprintf(out, "## Security Findings\n\nThe %d checks below found nothing.\n\n", len(result.Checks))
	} else {
		fmt.Fprintf(out, "## Security Findings (%d)\n\n", len(result.SecurityFindings))
	}
	for _, finding := range result.SecurityFindings {
		fmt.Fprintf(out, "### [%s] %s\n\n- **Resource:** %s\n- **File:** %s:%v\n- **Setting:** %s\n- **Controls:** %s\n- **Recommendation:** %s\n\n",
			finding.Severity, finding.Title, address(finding.Resource), finding.Resource.FilePath, finding.Evidence["line"],
			finding.Description, strings.Join(finding.ControlCodes, ", "), finding.Recommendation)
	}
	out.WriteString("## Checks\n\nOnly these checks ran. They do not cover every resource type or every risk.\n\n")
	for _, check := range result.Checks {
		fmt.Fprintf(out, "- %s\n", check)
	}
}

// address is the name that Terraform uses for a block.
func address(id models.ResourceIdentifier) string {
	switch id.Type {
	case "module":
		return "module." + id.Name
	case "data":
		return "data." + id.Kind + "." + id.Name
	}
	return id.Kind + "." + id.Name
}

func cell(text string) string {
	return strings.NewReplacer("|", `\|`, "\n", " ").Replace(text)
}

// CalculateRelevance is higher for more code, and for code with findings.
func (h *HCLParser) CalculateRelevance(result *models.TerraformParseResult) float64 {
	relevance := 0.5
	if result.ParseSummary.FilesProcessed >= 5 {
		relevance += 0.1
	}
	if result.ParseSummary.TotalResources >= 20 {
		relevance += 0.2
	}
	if result.ParseSummary.SecurityFindings >= 5 {
		relevance += 0.1
	}
	return relevance
}
