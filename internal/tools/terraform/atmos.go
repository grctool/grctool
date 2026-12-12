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
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/models"
	"github.com/grctool/grctool/internal/naming"
)

// AtmosStack is one Terraform component of a stack file, or the file itself if
// it describes a single component at its top level.
type AtmosStack struct {
	StackName        string                 `json:"stack_name"`
	Environment      string                 `json:"environment"`
	FilePath         string                 `json:"file_path"`
	Component        string                 `json:"component"`
	ComponentPath    string                 `json:"component_path,omitempty"` // empty if no code was read
	Imports          int                    `json:"imports"`
	Workspace        string                 `json:"workspace,omitempty"`
	Variables        map[string]interface{} `json:"variables"`
	Backend          map[string]interface{} `json:"backend,omitempty"`
	SecurityFindings []StackFinding         `json:"security_findings"`
}

// StackFinding is what a check found in a stack or in its Terraform code.
type StackFinding struct {
	Type           string   `json:"type"`
	Severity       string   `json:"severity"`
	Title          string   `json:"title"`
	Description    string   `json:"description"`
	Recommendation string   `json:"recommendation"`
	Resource       string   `json:"resource,omitempty"`
	SOC2Controls   []string `json:"soc2_controls"`
}

// ConfigurationDrift is a difference between the files of two environments.
type ConfigurationDrift struct {
	StackName           string `json:"stack_name"`
	BaselineEnvironment string `json:"baseline_environment"`
	CompareEnvironment  string `json:"compare_environment"`
	DriftType           string `json:"drift_type"`
	Description         string `json:"description"`
	Severity            string `json:"severity"`
}

// AtmosStackAnalysis is the content of every report of the tool.
type AtmosStackAnalysis struct {
	AnalysisTimestamp time.Time            `json:"analysis_timestamp"`
	ScanPaths         []string             `json:"scan_paths"`
	FilesRead         int                  `json:"files_read"`
	NotRead           []string             `json:"not_read"`
	Notes             []string             `json:"notes"`
	Environments      []string             `json:"environments"`
	Stacks            []AtmosStack         `json:"stacks"`
	DriftIssues       []ConfigurationDrift `json:"drift_issues"`
	Checks            []string             `json:"checks"`
}

// AtmosAnalyzer reads Atmos stack files and the Terraform code they use.
type AtmosAnalyzer struct {
	paths  []string
	files  *Analyzer // finds the stack files
	parser *HCLParser
}

// NewAtmosAnalyzer creates a new Atmos stack analyzer
func NewAtmosAnalyzer(cfg *config.Config, log logger.Logger) *AtmosAnalyzer {
	terraform := cfg.Evidence.Tools.Terraform
	if len(terraform.IncludePatterns) == 0 {
		terraform.IncludePatterns = []string{"*.tf"}
	}
	aa := &AtmosAnalyzer{
		// The include patterns select Terraform files; a stack is a YAML file.
		files:  &Analyzer{config: &config.TerraformToolConfig{IncludePatterns: []string{"*.yaml", "*.yml"}, ExcludePatterns: terraform.ExcludePatterns}, logger: log},
		parser: &HCLParser{analyzer: &Analyzer{config: &terraform, logger: log}},
	}
	if path := cfg.Evidence.Terraform.AtmosPath; path != "" {
		aa.paths = []string{path}
	} else {
		for _, path := range terraform.ScanPaths {
			if root, _ := splitGlob(path); !slices.Contains(aa.paths, root) {
				aa.paths = append(aa.paths, root)
			}
		}
	}
	if len(aa.paths) == 0 {
		aa.paths = []string{"deploy/atmos"}
	}
	return aa
}

// Name returns the tool name
func (aa *AtmosAnalyzer) Name() string {
	return "atmos-stack-analyzer"
}

// Description returns the tool description
func (aa *AtmosAnalyzer) Description() string {
	return "Reads Atmos stack files, compares them between environments, and checks the Terraform code they use"
}

// GetClaudeToolDefinition returns the tool definition for Claude
func (aa *AtmosAnalyzer) GetClaudeToolDefinition() models.ClaudeTool {
	return models.ClaudeTool{
		Name:        aa.Name(),
		Description: aa.Description(),
		InputSchema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"environments": map[string]interface{}{
					"type":        "array",
					"description": "Specific environments to analyze (e.g., ['dev', 'staging', 'prod']). Leave empty for all environments.",
					"items": map[string]interface{}{
						"type": "string",
					},
				},
				"stack_names": map[string]interface{}{
					"type":        "array",
					"description": "Specific stack names to analyze (e.g., ['vpc', 'app', 'db']). Leave empty for all stacks.",
					"items": map[string]interface{}{
						"type": "string",
					},
				},
				"security_focus": map[string]interface{}{
					"type":        "string",
					"description": "Only findings of this kind. No check covers backup.",
					"enum":        []string{"encryption", "network", "iam", "monitoring", "backup", "all"},
					"default":     "all",
				},
				"compliance_frameworks": map[string]interface{}{
					"type":        "array",
					"description": "Frameworks to list controls for. Only SOC2 controls are mapped; the report says so for any other.",
					"items": map[string]interface{}{
						"type": "string",
					},
				},
				"include_drift_analysis": map[string]interface{}{
					"type":        "boolean",
					"description": "Compare the stack files between environments",
					"default":     true,
				},
				"output_format": map[string]interface{}{
					"type":        "string",
					"description": "Output format for the analysis results",
					"enum":        []string{"detailed_json", "summary_markdown", "compliance_csv", "drift_report"},
					"default":     "detailed_json",
				},
			},
			"required": []string{},
		},
	}
}

// atmosFocus lists the finding types that belong to a security focus.
var atmosFocus = map[string][]string{
	"encryption": {"encryption"}, "network": {"network"}, "iam": {"access_control", "secrets"}, "monitoring": {"logging"}, "backup": {},
}

var atmosChecks = []struct{ title, kind string }{
	{"Variable holds a secret", "secrets"}, {"State is not kept in an encrypted backend", "encryption"},
}

func stringList(value interface{}) []string {
	var list []string
	switch typed := value.(type) {
	case []string:
		return typed
	case []interface{}:
		for _, item := range typed {
			if text, ok := item.(string); ok {
				list = append(list, text)
			}
		}
	}
	return list
}

// Execute reads the stacks and returns the report.
func (aa *AtmosAnalyzer) Execute(ctx context.Context, params map[string]interface{}) (string, *models.EvidenceSource, error) {
	focus, _ := params["security_focus"].(string)
	if focus == "" {
		focus = "all"
	}
	if _, ok := atmosFocus[focus]; !ok && focus != "all" {
		return "", nil, fmt.Errorf("unknown security focus: %s", focus)
	}
	format, _ := params["output_format"].(string)
	if format == "" {
		format = "detailed_json"
	}
	frameworks := stringList(params["compliance_frameworks"])
	drift := true
	if value, ok := params["include_drift_analysis"].(bool); ok {
		drift = value
	}

	analysis, err := aa.analyze(ctx, stringList(params["environments"]), stringList(params["stack_names"]), focus)
	if err != nil {
		return "", nil, err
	}
	for _, framework := range frameworks {
		if framework != "SOC2" {
			analysis.Notes = append(analysis.Notes, fmt.Sprintf("%s: this tool has no mapping of its checks to %s controls.", framework, framework))
		}
	}
	if drift {
		aa.compare(analysis)
	}
	for i := range analysis.Stacks {
		stack := &analysis.Stacks[i]
		stack.Variables = mapping(redact("", copied(stack.Variables)))
		stack.Backend = mapping(redact("", copied(stack.Backend)))
	}
	var report string
	switch format {
	case "detailed_json":
		var content []byte
		content, err = json.MarshalIndent(analysis, "", "  ")
		report = string(content)
	case "summary_markdown":
		report = atmosSummary(analysis, drift)
	case "compliance_csv":
		report, err = atmosCSV(analysis, frameworks)
	case "drift_report":
		report = atmosHeader("Configuration Differences", analysis) + atmosDrift(analysis)
	default:
		err = fmt.Errorf("unsupported output format: %s", format)
	}
	if err != nil {
		return "", nil, fmt.Errorf("failed to generate Atmos report: %w", err)
	}
	findings := 0
	for _, stack := range analysis.Stacks {
		findings += len(stack.SecurityFindings)
	}
	relevance := 0.8
	if len(analysis.Stacks) == 0 {
		relevance = 0
	}
	return report, &models.EvidenceSource{
		Type: "atmos-stack-analysis", Content: report, Relevance: relevance, ExtractedAt: analysis.AnalysisTimestamp,
		Resource: fmt.Sprintf("%d Atmos stacks in %d environments", len(analysis.Stacks), len(analysis.Environments)),
		Metadata: map[string]interface{}{
			"stacks_analyzed": len(analysis.Stacks), "environments_analyzed": len(analysis.Environments), "security_focus": focus,
			"drift_issues_found": len(analysis.DriftIssues), "security_findings_total": findings, "not_read": len(analysis.NotRead),
		},
	}, nil
}

func (aa *AtmosAnalyzer) analyze(ctx context.Context, environments, names []string, focus string) (*AtmosStackAnalysis, error) {
	analysis := &AtmosStackAnalysis{
		AnalysisTimestamp: time.Now(), ScanPaths: aa.paths, NotRead: []string{}, Notes: []string{},
		Environments: []string{}, Stacks: []AtmosStack{}, DriftIssues: []ConfigurationDrift{}, Checks: []string{},
	}
	wanted := func(kind string) bool { return focus == "all" || slices.Contains(atmosFocus[focus], kind) }
	for _, check := range atmosChecks {
		if wanted(check.kind) {
			analysis.Checks = append(analysis.Checks, check.title)
		}
	}
	for _, check := range securityChecks {
		if wanted(check.kind) {
			analysis.Checks = append(analysis.Checks, check.title)
		}
	}
	if len(analysis.Checks) == 0 {
		analysis.Notes = append(analysis.Notes, "No check of this tool covers "+focus+".")
	}

	var all []AtmosStack
	var coverage Coverage
	imported := 0
	err := aa.files.walk(ctx, aa.paths, &coverage, func(path string) error {
		if !isAtmosStackFile(path) {
			return nil
		}
		stacks, err := readStackFile(path)
		if err != nil {
			return err
		}
		analysis.FilesRead++
		if len(stacks) == 0 {
			imported++
		}
		all = append(all, stacks...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	analysis.NotRead = append(analysis.NotRead, coverage.Problems...)
	if len(all) == 0 {
		message := "no Atmos stack found in " + strings.Join(aa.paths, ", ")
		if len(analysis.NotRead) > 0 {
			message += "; not read: " + strings.Join(analysis.NotRead, "; ")
		}
		return nil, fmt.Errorf("%s", message)
	}
	if imported > 0 {
		analysis.Notes = append(analysis.Notes, fmt.Sprintf("%d files hold only parts that other files import. They are not stacks of their own.", imported))
	}

	code := map[string][]models.SecurityFinding{} // by folder of the component
	imports := false
	for _, stack := range all {
		if len(environments) > 0 && !slices.Contains(environments, stack.Environment) || len(names) > 0 && !slices.Contains(names, stack.StackName) {
			continue
		}
		imports = imports || stack.Imports > 0
		findings := checkStack(&stack)
		if path := aa.componentPath(stack.Component); path != "" {
			if _, read := code[path]; !read {
				code[path] = nil
				result, err := aa.parser.Parse(ctx, ParseOptions{ScanPaths: []string{path}, Security: true})
				if err != nil {
					analysis.NotRead = append(analysis.NotRead, fmt.Sprintf("%s: %v", path, err))
				} else {
					code[path] = append([]models.SecurityFinding{}, result.SecurityFindings...)
					analysis.NotRead = append(analysis.NotRead, result.NotRead...)
				}
			}
			if code[path] != nil {
				stack.ComponentPath = path
			}
			for _, found := range code[path] {
				findings = append(findings, StackFinding{
					Type: found.FindingType, Severity: found.Severity, Title: found.Title, Description: found.Description, Recommendation: found.Recommendation,
					Resource: found.Resource.Kind + "." + found.Resource.Name, SOC2Controls: found.ControlCodes,
				})
			}
		} else if stack.Component != "" {
			analysis.NotRead = append(analysis.NotRead, fmt.Sprintf("%s: no Terraform code found for component %s", stack.FilePath, stack.Component))
		}
		stack.SecurityFindings = []StackFinding{}
		for _, finding := range findings {
			if wanted(finding.Type) {
				stack.SecurityFindings = append(stack.SecurityFindings, finding)
			}
		}
		if !slices.Contains(analysis.Environments, stack.Environment) {
			analysis.Environments = append(analysis.Environments, stack.Environment)
		}
		analysis.Stacks = append(analysis.Stacks, stack)
	}
	slices.Sort(analysis.Environments)
	if imports {
		analysis.Notes = append(analysis.Notes, "Imports are not followed. A value that a stack gets from an imported file is not in this report.")
	}
	if len(analysis.Stacks) == 0 {
		analysis.Notes = append(analysis.Notes, fmt.Sprintf("None of the %d stacks matches the selection.", len(all)))
	}
	return analysis, nil
}

var atmosStackFile = regexp.MustCompile(`(^|/)(stacks|environments)/.*\.ya?ml$|-stack\.ya?ml$`)

func isAtmosStackFile(path string) bool {
	return atmosStackFile.MatchString(filepath.ToSlash(path))
}

func mapping(value interface{}) map[string]interface{} {
	typed, _ := value.(map[string]interface{})
	return typed
}

// merged lays later settings over earlier ones, as Atmos does.
func merged(layers ...map[string]interface{}) map[string]interface{} {
	result := map[string]interface{}{}
	for _, layer := range layers {
		for key, value := range layer {
			below, above := mapping(result[key]), mapping(value)
			if below != nil && above != nil {
				value = merged(below, above)
			}
			result[key] = value
		}
	}
	return result
}

// readStackFile returns the Terraform components of a stack file. It returns
// none for a file that only holds what other files import.
func readStackFile(path string) ([]AtmosStack, error) {
	content, err := naming.ReadRegularFile(path)
	if err != nil {
		return nil, err
	}
	var file map[string]interface{}
	if err := yaml.Unmarshal(content, &file); err != nil {
		return nil, fmt.Errorf("not valid YAML: %w", err)
	}
	imports := 0
	if list, ok := file["import"].([]interface{}); ok {
		imports = len(list)
	}
	defaults := mapping(file["terraform"])
	components := mapping(mapping(file["components"])["terraform"])
	slashed := filepath.ToSlash(path)
	if strings.HasPrefix(filepath.Base(path), "_") || strings.Contains(slashed, "/catalog/") || strings.Contains(slashed, "/mixins/") {
		return nil, nil
	}

	if components == nil {
		component, _ := file["component"].(string)
		if component == "" {
			component, _ = file["terraform"].(string)
		}
		vars := mapping(file["vars"])
		if component == "" && (vars == nil || imports > 0) {
			return nil, nil
		}
		workspace, _ := file["workspace"].(string)
		return []AtmosStack{{
			StackName: stackNameFromPath(path), Environment: stackEnvironment(path, vars), FilePath: path, Component: component,
			Imports: imports, Workspace: workspace, Variables: merged(vars), Backend: mapping(file["backend"]),
		}}, nil
	}

	var stacks []AtmosStack
	for _, name := range sortedKeys(components) {
		settings := mapping(components[name])
		metadata := mapping(settings["metadata"])
		if metadata["type"] == "abstract" {
			continue
		}
		component, _ := metadata["component"].(string)
		if component == "" {
			component, _ = settings["component"].(string)
		}
		if component == "" {
			component = name
		}
		vars := merged(mapping(file["vars"]), mapping(defaults["vars"]), mapping(settings["vars"]))
		var backend map[string]interface{}
		combined := merged(defaults, settings)
		if kind, ok := combined["backend_type"].(string); ok {
			backend = merged(mapping(mapping(combined["backend"])[kind]), map[string]interface{}{"type": kind})
		} else if direct := mapping(combined["backend"]); direct != nil {
			for _, kind := range sortedKeys(direct) {
				if options := mapping(direct[kind]); options != nil {
					backend = merged(options, map[string]interface{}{"type": kind})
					break
				}
			}
		}
		stacks = append(stacks, AtmosStack{
			StackName: name, Environment: stackEnvironment(path, vars), FilePath: path, Component: component,
			Imports: imports, Variables: vars, Backend: backend,
		})
	}
	return stacks, nil
}

func stackNameFromPath(path string) string {
	name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	for _, suffix := range []string{"-stack", "_stack", ".stack"} {
		name = strings.TrimSuffix(name, suffix)
	}
	return name
}

var (
	environmentName  = regexp.MustCompile(`(?i)^(dev|development|test|testing|qa|uat|stage|staging|preprod|prod|production|sandbox|demo|dr)$`)
	environmentPaths = []*regexp.Regexp{
		regexp.MustCompile(`(?:^|/)environments/([^/]+)/`),
		regexp.MustCompile(`(?:^|/)stacks/([^/]+)\.ya?ml$`),
		regexp.MustCompile(`([^/]+)-stack\.ya?ml$`),
	}
)

// stackEnvironment names the environment of a stack: its stage, which is what
// Atmos calls it, or a name in the path.
func stackEnvironment(path string, vars map[string]interface{}) string {
	if stage, ok := vars["stage"].(string); ok && stage != "" {
		return stage
	}
	path = filepath.ToSlash(path)
	segments := strings.Split(path, "/")
	segments[len(segments)-1] = stackNameFromPath(path)
	for _, segment := range slices.Backward(segments) {
		if environmentName.MatchString(segment) {
			return segment
		}
	}
	if environment, ok := vars["environment"].(string); ok && environment != "" {
		return environment
	}
	for _, pattern := range environmentPaths {
		if match := pattern.FindStringSubmatch(path); match != nil {
			return match[1]
		}
	}
	return "unknown"
}

// componentPath returns the folder with the Terraform code of a component.
func (aa *AtmosAnalyzer) componentPath(component string) string {
	if component == "" || !filepath.IsLocal(component) {
		return ""
	}
	for _, root := range aa.paths {
		for _, folder := range []string{"components/terraform", "terraform", "../components/terraform", "../terraform"} {
			path := filepath.Join(root, folder, component)
			if info, err := os.Stat(path); err == nil && info.IsDir() {
				return path
			}
		}
	}
	return ""
}

// checkStack judges what the stack file itself sets.
func checkStack(stack *AtmosStack) []StackFinding {
	var findings []StackFinding
	public := mapping(redact("", copied(stack.Variables)))
	if secrets := literalSecrets("vars", public); len(secrets) > 0 {
		findings = append(findings, StackFinding{
			Type: atmosChecks[0].kind, Severity: "high", Title: atmosChecks[0].title, Description: strings.Join(secrets, "; "),
			Recommendation: "Keep the secret in a secret store and refer to it.", SOC2Controls: []string{"CC6.1", "CC6.8"},
		})
	}
	backend := StackFinding{
		Type: atmosChecks[1].kind, Title: atmosChecks[1].title, SOC2Controls: []string{"CC6.8"},
		Recommendation: "Configure a remote backend with encryption for the Terraform state.",
	}
	switch {
	case stack.Backend == nil && stack.Imports > 0:
		backend.Severity, backend.Title = "info", "Not decided: "+backend.Title
		backend.Description = "The stack file sets no backend, and the files it imports were not read for it."
	case stack.Backend == nil:
		backend.Severity, backend.Description = "medium", "The stack file sets no backend."
	case stack.Backend["type"] == "s3" && fmt.Sprint(stack.Backend["encrypt"]) != "true":
		backend.Severity, backend.Description = "high", "The S3 backend does not set encrypt = true."
	}
	if backend.Severity != "" {
		findings = append(findings, backend)
	}
	return findings
}

// compare looks for differences between the first environment and each other
// one.
func (aa *AtmosAnalyzer) compare(analysis *AtmosStackAnalysis) {
	if len(analysis.Environments) < 2 {
		analysis.Notes = append(analysis.Notes, fmt.Sprintf("Nothing was compared: the stacks are in %d environments.", len(analysis.Environments)))
		return
	}
	analysis.Notes = append(analysis.Notes, "The comparison is between the files. What is deployed was not read.")
	byName := map[string]map[string][]AtmosStack{}
	for _, stack := range analysis.Stacks {
		if byName[stack.StackName] == nil {
			byName[stack.StackName] = map[string][]AtmosStack{}
		}
		byName[stack.StackName][stack.Environment] = append(byName[stack.StackName][stack.Environment], stack)
	}
	first := analysis.Environments[0]
	for _, name := range sortedKeys(byName) {
		for _, environment := range analysis.Environments[1:] {
			baseline, others := byName[name][first], byName[name][environment]
			add := func(kind, severity, description string) {
				analysis.DriftIssues = append(analysis.DriftIssues, ConfigurationDrift{
					StackName: name, BaselineEnvironment: first, CompareEnvironment: environment, DriftType: kind, Severity: severity, Description: description,
				})
			}
			switch {
			case len(baseline) == 0 && len(others) == 0:
			case len(others) == 0:
				add("missing_stack", "medium", fmt.Sprintf("%s is in %s but not in %s", name, first, environment))
			case len(baseline) == 0:
				add("extra_stack", "medium", fmt.Sprintf("%s is in %s but not in %s", name, environment, first))
			default:
				for _, other := range others {
					compareStacks(baseline[0], other, add)
				}
			}
		}
	}
}

func compareStacks(baseline, other AtmosStack, add func(kind, severity, description string)) {
	files := fmt.Sprintf(" (%s, %s)", baseline.FilePath, other.FilePath)
	if baseline.Component != other.Component {
		add("component_mismatch", "high", fmt.Sprintf("Component is %q and %q%s", baseline.Component, other.Component, files))
	}
	for _, key := range sortedKeys(merged(baseline.Variables, other.Variables)) {
		before, inBaseline := baseline.Variables[key]
		after, inOther := other.Variables[key]
		switch {
		case !inOther:
			add("missing_variable", "medium", fmt.Sprintf("Variable %s is set in %s but not in %s%s", key, baseline.Environment, other.Environment, files))
		case !inBaseline:
			add("extra_variable", "medium", fmt.Sprintf("Variable %s is set in %s but not in %s%s", key, other.Environment, baseline.Environment, files))
		case !reflect.DeepEqual(before, after):
			add("different_value", "low", fmt.Sprintf("Variable %s is %s in %s and %s in %s%s", key, shown(key, before), baseline.Environment, shown(key, after), other.Environment, files))
		}
	}
}

// shown is a value as a report may show it.
func shown(key string, value interface{}) string {
	content, err := json.Marshal(redact(key, copied(value)))
	if err != nil {
		return fmt.Sprintf("a %T", value)
	}
	return string(content)
}

// copied returns a value that redact can change.
func copied(value interface{}) interface{} {
	switch typed := value.(type) {
	case map[string]interface{}:
		result := make(map[string]interface{}, len(typed))
		for key, item := range typed {
			result[key] = copied(item)
		}
		return result
	case []interface{}:
		result := make([]interface{}, len(typed))
		for i, item := range typed {
			result[i] = copied(item)
		}
		return result
	}
	return value
}

func list(text *strings.Builder, title string, items []string) {
	if len(items) == 0 {
		return
	}
	text.WriteString("## " + title + "\n\n")
	for _, item := range items {
		text.WriteString("- " + item + "\n")
	}
	text.WriteString("\n")
}

func atmosHeader(title string, analysis *AtmosStackAnalysis) string {
	var text strings.Builder
	fmt.Fprintf(&text, "# %s\n\n**Read at:** %s\n**Paths:** %s\n**Stack files read:** %d\n**Stacks:** %d\n**Environments:** %s\n\n", title,
		analysis.AnalysisTimestamp.Format(time.RFC3339), strings.Join(analysis.ScanPaths, ", "), analysis.FilesRead, len(analysis.Stacks), strings.Join(analysis.Environments, ", "))
	list(&text, "Not read", analysis.NotRead)
	list(&text, "Notes", analysis.Notes)
	return text.String()
}

func atmosDrift(analysis *AtmosStackAnalysis) string {
	if len(analysis.Environments) < 2 {
		return ""
	}
	var items []string
	for _, drift := range analysis.DriftIssues {
		items = append(items, fmt.Sprintf("**%s** (%s, %s): %s", drift.StackName, drift.DriftType, drift.Severity, drift.Description))
	}
	if len(items) == 0 {
		items = []string{"No difference found in the files of " + strings.Join(analysis.Environments, ", ") + "."}
	}
	var text strings.Builder
	list(&text, "Differences between environments", items)
	return text.String()
}

func atmosSummary(analysis *AtmosStackAnalysis, drift bool) string {
	var text strings.Builder
	text.WriteString(atmosHeader("Atmos Stacks", analysis))
	list(&text, "Checks", analysis.Checks)
	var items []string
	for _, stack := range analysis.Stacks {
		for _, finding := range stack.SecurityFindings {
			subject := ""
			if finding.Resource != "" {
				subject = finding.Resource + ": "
			}
			items = append(items, fmt.Sprintf("**%s** in %s (%s, %s): %s%s: %s %s", stack.StackName, stack.Environment, finding.Severity,
				strings.Join(finding.SOC2Controls, ", "), subject, finding.Title, finding.Description, finding.Recommendation))
		}
	}
	if len(items) == 0 && len(analysis.Stacks) > 0 && len(analysis.Checks) > 0 {
		items = []string{"These checks found nothing in what was read."}
	}
	list(&text, "Findings", items)
	if drift {
		text.WriteString(atmosDrift(analysis))
	}
	return text.String()
}

// atmosCSV has a row for each stack. What was not read has rows of its own, so
// that a stack without findings is not taken for a clean one.
func atmosCSV(analysis *AtmosStackAnalysis, frameworks []string) (string, error) {
	if len(frameworks) == 0 {
		frameworks = []string{"SOC2"}
	}
	header := []string{"Stack Name", "Environment", "Component", "File", "Terraform Code", "High", "Medium", "Low", "Not Decided"}
	for _, framework := range frameworks {
		header = append(header, framework+" Controls With Findings")
	}
	rows := [][]string{header}
	for _, stack := range analysis.Stacks {
		counts, controls := map[string]int{}, map[string]bool{}
		for _, finding := range stack.SecurityFindings {
			counts[finding.Severity]++
			for _, control := range finding.SOC2Controls {
				if finding.Severity != "info" {
					controls[control] = true
				}
			}
		}
		code := stack.ComponentPath
		if code == "" {
			code = "NOT READ"
		}
		row := []string{stack.StackName, stack.Environment, stack.Component, stack.FilePath, code}
		for _, severity := range []string{"high", "medium", "low", "info"} {
			row = append(row, fmt.Sprint(counts[severity]))
		}
		for _, framework := range frameworks {
			if framework == "SOC2" {
				row = append(row, strings.Join(sortedKeys(controls), " "))
			} else {
				row = append(row, "no mapping")
			}
		}
		rows = append(rows, row)
	}
	for _, problem := range analysis.NotRead {
		row := make([]string, len(header))
		row[0], row[1] = "NOT READ", problem
		rows = append(rows, row)
	}
	for _, note := range analysis.Notes {
		row := make([]string, len(header))
		row[0], row[1] = "NOTE", note
		rows = append(rows, row)
	}
	var text strings.Builder
	writer := csv.NewWriter(&text)
	if err := writer.WriteAll(rows); err != nil {
		return "", err
	}
	return text.String(), nil
}
