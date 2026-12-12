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
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/function"
	"github.com/zclconf/go-cty/cty/function/stdlib"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/models"
	"github.com/grctool/grctool/internal/naming"
)

// HCLParser reads Terraform code into its blocks, and judges what they set.
type HCLParser struct {
	analyzer *Analyzer
}

// ParseOptions selects what Parse reads and analyzes.
type ParseOptions struct {
	ScanPaths   []string // empty means the configured paths
	Modules     bool     // module calls, and the dependencies on them
	Security    bool
	HA          bool
	Controls    []string // only these controls; empty means all
	Diagnostics bool     // also the warnings of the HCL parser
}

// Unevaluated is the source text of a value that depends on something else,
// such as a variable. Its result is not known from the code.
type Unevaluated string

// NewHCLParser creates a new HCL parser
func NewHCLParser(cfg *config.Config, log logger.Logger) *HCLParser {
	return &HCLParser{analyzer: NewAnalyzer(cfg, log)}
}

// block is a resource, data source or module call with what it sets.
type block struct {
	id     models.ResourceIdentifier
	line   int
	config map[string]interface{}
	uses   []use
}

// use is a reference from an attribute to another block.
type use struct {
	kind, class, name string // as in models.ResourceIdentifier
	attribute         string
}

// Parse reads the .tf files in the scan paths. It fails when it can read none.
func (h *HCLParser) Parse(ctx context.Context, options ParseOptions) (*models.TerraformParseResult, error) {
	started := time.Now()
	paths := options.ScanPaths
	if len(paths) == 0 {
		paths = h.analyzer.config.ScanPaths
	}
	if len(paths) == 0 {
		paths = []string{"."}
	}
	summary := &models.ParseSummary{ResourceCounts: map[string]int{}, HAFindings: map[string]int{}}
	result := &models.TerraformParseResult{
		ParsedAt: started, ToolVersion: "1.1.0", ParseSummary: summary, NotRead: []string{},
		Modules: []models.TerraformModule{}, Dependencies: []models.ResourceDependency{}, SecurityFindings: []models.SecurityFinding{},
	}
	var blocks []block
	var coverage Coverage
	err := h.analyzer.walk(ctx, paths, &coverage, func(path string) error {
		if !strings.EqualFold(filepath.Ext(path), ".tf") {
			return nil
		}
		source, err := naming.ReadRegularFile(path)
		if err != nil {
			return err
		}
		file := parseSource(source, path)
		summary.FilesProcessed++
		summary.WarningCount += len(file.warnings)
		summary.ErrorCount += len(file.errors)
		module := models.TerraformModule{FilePath: path, ParsedAt: started, SecurityRelevance: []string{}}
		for _, diagnostic := range file.errors {
			line := 0
			if diagnostic.Subject != nil {
				line = diagnostic.Subject.Start.Line
			}
			coverage.Problems = append(coverage.Problems, fmt.Sprintf("%s:%d: %s: %s", path, line, diagnostic.Summary, diagnostic.Detail))
		}
		if file.dropped > 0 {
			coverage.Problems = append(coverage.Problems, fmt.Sprintf("%s: blocks that end on line %d or later are left out because of the error", path, file.dropped))
		}
		if options.Diagnostics {
			module.HCLDiagnostics = models.ConvertHCLDiagnostics(append(slices.Clone(file.errors), file.warnings...))
		}
		blocks = append(blocks, h.readFile(file, &module, options)...)
		summary.TotalResources += len(module.Resources)
		summary.ModuleCounts += len(module.ModuleCalls)
		for _, resource := range module.Resources {
			summary.ResourceCounts[resource.Type]++
		}
		result.Modules = append(result.Modules, module)
		return nil
	})
	if err != nil {
		return nil, err
	}
	result.NotRead = append(result.NotRead, coverage.Problems...)
	switch {
	case len(blocks) == 0 && len(result.NotRead) > 0 && (!options.Diagnostics || summary.FilesProcessed == 0):
		return nil, fmt.Errorf("no Terraform code could be read: %s", strings.Join(result.NotRead, "; "))
	case summary.FilesProcessed == 0:
		return nil, fmt.Errorf("no .tf file found in %s", strings.Join(paths, ", "))
	}

	result.Dependencies = append(result.Dependencies, dependencies(blocks)...)
	made := slices.DeleteFunc(slices.Clone(blocks), func(b block) bool {
		return b.config["count"] != nil && none(b.config["count"]) || b.config["for_each"] != nil && none(b.config["for_each"])
	})
	result.InfrastructureMap = topology(blocks)
	if options.Security {
		for _, check := range securityChecks {
			if !selected(check.controls, options.Controls) {
				continue
			}
			result.Checks = append(result.Checks, check.title)
			for _, b := range made {
				result.SecurityFindings = append(result.SecurityFindings, check.run(b)...)
			}
		}
		rank := []string{"high", "medium", "low", "info"}
		sort.SliceStable(result.SecurityFindings, func(i, j int) bool {
			return slices.Index(rank, result.SecurityFindings[i].Severity) < slices.Index(rank, result.SecurityFindings[j].Severity)
		})
		summary.SecurityFindings = len(result.SecurityFindings)
	}
	if options.HA {
		analysis := highAvailability(made)
		result.InfrastructureMap.HAAnalysis = analysis
		for _, observation := range analysis.Observations {
			summary.HAFindings[observation.State]++
		}
	}
	summary.ParseDuration = time.Since(started)
	return result, nil
}

// readFile puts the blocks of a file in its module, and returns those that can
// depend on each other.
func (h *HCLParser) readFile(file *sourceFile, module *models.TerraformModule, options ParseOptions) []block {
	var blocks []block
	controls := map[string]bool{}
	for _, b := range file.blocks {
		where := models.ConvertHCLRange(hcl.RangeBetween(b.TypeRange, b.CloseBraceRange))
		label := func(i int) string {
			if i < len(b.Labels) {
				return b.Labels[i]
			}
			return ""
		}
		config := file.readBody(b.Body)
		text := func(key string) string {
			switch value := config[key].(type) {
			case nil:
				return ""
			default:
				return fmt.Sprint(value)
			}
		}
		isTrue := func(key string) bool { value, _ := config[key].(bool); return value }
		found := func(kind, class, name string) {
			blocks = append(blocks, block{
				id:   models.ResourceIdentifier{Type: kind, Kind: class, Name: name, FilePath: module.FilePath},
				line: b.TypeRange.Start.Line, config: config, uses: uses(b.Body, ""),
			})
		}
		switch b.Type {
		case "resource":
			relevance := []string{}
			for _, control := range h.analyzer.getSecurityRelevance(label(0)) {
				if selected([]string{control}, options.Controls) {
					relevance = append(relevance, control)
					controls[control] = true
				}
			}
			resource := models.TerraformResource{
				Type: label(0), Name: label(1), Config: config, FilePath: module.FilePath, LineRange: where,
				Provider: text("provider"), SecurityRelevance: relevance,
			}
			resource.Tags, _ = config["tags"].(map[string]interface{})
			module.Resources = append(module.Resources, resource)
			found("resource", label(0), label(1))
		case "data":
			module.DataSources = append(module.DataSources, models.TerraformDataSource{
				Type: label(0), Name: label(1), Config: config, FilePath: module.FilePath, LineRange: where,
			})
			found("data", label(0), label(1))
		case "module":
			if options.Modules {
				module.ModuleCalls = append(module.ModuleCalls, models.TerraformModuleCall{
					Name: label(0), Source: text("source"), Version: text("version"), Config: config, FilePath: module.FilePath, LineRange: where,
				})
				found("module", "", label(0))
			}
		case "variable":
			variable := models.TerraformVariable{
				Name: label(0), Type: text("type"), Description: text("description"), Default: config["default"],
				Sensitive: isTrue("sensitive"), Nullable: config["nullable"] != false, FilePath: module.FilePath, LineRange: where,
			}
			module.Variables = append(module.Variables, variable)
		case "output":
			module.Outputs = append(module.Outputs, models.TerraformOutput{
				Name: label(0), Description: text("description"), Sensitive: isTrue("sensitive"),
				Value: expression(config["value"]), FilePath: module.FilePath, LineRange: where,
			})
		case "locals":
			for _, name := range sortedKeys(config) {
				module.Locals = append(module.Locals, models.TerraformLocal{
					Name: name, Value: expression(config[name]), FilePath: module.FilePath,
					LineRange: models.ConvertHCLRange(b.Body.Attributes[name].SrcRange),
				})
			}
		case "provider":
			module.ProviderConfigs = append(module.ProviderConfigs, models.TerraformProvider{
				Name: label(0), Alias: text("alias"), Version: text("version"), Config: config, FilePath: module.FilePath, LineRange: where,
			})
		}
	}
	module.SecurityRelevance = append(module.SecurityRelevance, sortedKeys(controls)...)
	return blocks
}

// evaluation knows the functions that policies are written with. Variables are
// left out: their values are not in the code.
var evaluation = &hcl.EvalContext{Functions: map[string]function.Function{
	"jsonencode": stdlib.JSONEncodeFunc, "tostring": stdlib.MakeToFunc(cty.String), "tobool": stdlib.MakeToFunc(cty.Bool),
	"tolist": stdlib.MakeToFunc(cty.List(cty.DynamicPseudoType)), "toset": stdlib.MakeToFunc(cty.Set(cty.DynamicPseudoType)),
	"concat": stdlib.ConcatFunc, "lower": stdlib.LowerFunc, "upper": stdlib.UpperFunc,
}}

// readBody reads the attributes of a block, and its nested blocks as lists.
func (f *sourceFile) readBody(body *hclsyntax.Body) map[string]interface{} {
	config := map[string]interface{}{}
	for name, attribute := range body.Attributes {
		config[name] = f.readValue(name, attribute.Expr)
	}
	for _, nested := range body.Blocks {
		name, inner := nested.Type, nested.Body
		if nested.Type == "dynamic" && len(nested.Labels) == 1 {
			name = nested.Labels[0]
			if given := nested.Body.Attributes["for_each"]; given != nil && none(f.readValue("for_each", given.Expr)) {
				continue // the code makes no such block
			}
			for _, content := range nested.Body.Blocks {
				if content.Type == "content" {
					inner = content.Body
				}
			}
		}
		values := f.readBody(inner)
		if len(nested.Labels) > 0 && nested.Type != "dynamic" {
			values["_labels"] = nested.Labels
		}
		list, _ := config[name].([]interface{})
		config[name] = append(list, values)
	}
	redactPair(config)
	return config
}

func (f *sourceFile) readValue(name string, expr hclsyntax.Expression) interface{} {
	if f.removed(expr.Range()) {
		return redacted
	}
	value, diagnostics := expr.Value(evaluation)
	if !diagnostics.HasErrors() && value.IsWhollyKnown() && !f.removedIn(expr.Range()) {
		return redact(name, goValue(value))
	}
	// Some parts of a list or an object may be known.
	switch typed := expr.(type) {
	case *hclsyntax.TupleConsExpr:
		list := []interface{}{}
		for _, item := range typed.Exprs {
			list = append(list, f.readValue(name, item))
		}
		return list
	case *hclsyntax.ObjectConsExpr:
		object := map[string]interface{}{}
		for _, item := range typed.Items {
			key := f.key(item)
			object[key] = f.readValue(key, item.ValueExpr)
		}
		return object
	}
	return Unevaluated(f.clean(expr.Range().Start.Byte, expr.Range().End.Byte))
}

// none reports whether a for_each or count is known to make nothing.
func none(value interface{}) bool {
	switch typed := value.(type) {
	case []interface{}:
		return len(typed) == 0
	case map[string]interface{}:
		return len(typed) == 0
	}
	size, known := wholeNumber(value)
	return known && size == 0
}

// wholeNumber reads a number, which Terraform also takes as a text.
func wholeNumber(value interface{}) (int64, bool) {
	switch typed := value.(type) {
	case int64:
		return typed, true
	case string:
		size, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
		return size, err == nil
	}
	return 0, false
}

func goValue(value cty.Value) interface{} {
	if value.IsNull() || !value.IsKnown() {
		return nil
	}
	valueType := value.Type()
	switch {
	case valueType == cty.String:
		return value.AsString()
	case valueType == cty.Number:
		if whole, accuracy := value.AsBigFloat().Int64(); accuracy == 0 {
			return whole
		}
		number, _ := value.AsBigFloat().Float64()
		return number
	case valueType == cty.Bool:
		return value.True()
	case valueType.IsListType(), valueType.IsTupleType(), valueType.IsSetType():
		list := []interface{}{}
		for it := value.ElementIterator(); it.Next(); {
			_, item := it.Element()
			list = append(list, goValue(item))
		}
		return list
	case valueType.IsMapType(), valueType.IsObjectType():
		object := map[string]interface{}{}
		for it := value.ElementIterator(); it.Next(); {
			key, item := it.Element()
			object[key.AsString()] = goValue(item)
		}
		return object
	}
	return nil
}

func expression(value interface{}) *models.TerraformExpression {
	if text, ok := value.(Unevaluated); ok {
		return &models.TerraformExpression{Raw: string(text)}
	}
	return &models.TerraformExpression{Raw: fmt.Sprint(value), Value: value, IsConstant: true}
}

// uses lists the references in a block, in the order of its attributes.
func uses(body *hclsyntax.Body, prefix string) []use {
	var list []use
	for _, name := range sortedKeys(body.Attributes) {
		for _, traversal := range hclsyntax.Variables(body.Attributes[name].Expr) {
			parts := []string{traversal.RootName()}
			for _, step := range traversal[1:] {
				attribute, ok := step.(hcl.TraverseAttr)
				if !ok {
					break
				}
				parts = append(parts, attribute.Name)
			}
			reference := use{attribute: prefix + name}
			switch {
			case slices.Contains([]string{"var", "local", "each", "count", "path", "self", "terraform"}, parts[0]):
				continue
			case parts[0] == "module" && len(parts) > 1:
				reference.kind, reference.name = "module", parts[1]
			case parts[0] == "data" && len(parts) > 2:
				reference.kind, reference.class, reference.name = "data", parts[1], parts[2]
			case len(parts) > 1 && parts[0] != "data" && parts[0] != "module":
				reference.kind, reference.class, reference.name = "resource", parts[0], parts[1]
			default:
				continue
			}
			if !slices.Contains(list, reference) {
				list = append(list, reference)
			}
		}
	}
	for _, nested := range body.Blocks {
		for _, reference := range uses(nested.Body, prefix+nested.Type+".") {
			if !slices.Contains(list, reference) {
				list = append(list, reference)
			}
		}
	}
	return list
}

// dependencies are the references whose target is declared in the same folder,
// which is one Terraform module.
func dependencies(blocks []block) []models.ResourceDependency {
	declared := map[string]models.ResourceIdentifier{}
	key := func(path, kind, class, name string) string {
		return strings.Join([]string{filepath.Dir(path), kind, class, name}, "\x00")
	}
	for _, b := range blocks {
		declared[key(b.id.FilePath, b.id.Type, b.id.Kind, b.id.Name)] = b.id
	}
	var list []models.ResourceDependency
	for _, b := range blocks {
		for _, u := range b.uses {
			target, ok := declared[key(b.id.FilePath, u.kind, u.class, u.name)]
			if !ok || target == b.id {
				continue
			}
			kind := "implicit"
			if u.attribute == "depends_on" {
				kind = "explicit"
			}
			list = append(list, models.ResourceDependency{From: b.id, To: target, DependencyType: kind, Attribute: u.attribute})
		}
	}
	return list
}

// topology groups the resources by what they are for.
func topology(blocks []block) *models.InfrastructureTopology {
	result := &models.InfrastructureTopology{}
	groups := []struct {
		list  *[]models.ResourceIdentifier
		types []string
	}{
		{&result.SecurityGroups, []string{"aws_security_group", "aws_security_group_rule", "aws_vpc_security_group_*", "aws_network_acl*", "google_compute_firewall", "azurerm_network_security_*"}},
		{&result.LoadBalancers, []string{"aws_lb", "aws_alb", "aws_elb", "google_compute_*forwarding_rule", "azurerm_lb", "azurerm_application_gateway"}},
		{&result.Networks, []string{"aws_vpc", "aws_subnet", "aws_route*", "aws_internet_gateway", "aws_nat_gateway", "aws_vpn_*", "aws_vpc_peering_*", "google_compute_network", "google_compute_subnetwork", "azurerm_virtual_network", "azurerm_subnet"}},
		{&result.Databases, []string{"aws_db_instance", "aws_rds_cluster*", "aws_dynamodb_table", "aws_elasticache_*", "aws_redshift_cluster", "google_sql_database_instance", "azurerm_*sql_server", "azurerm_*sql_flexible_server"}},
		{&result.ComputeInstances, []string{"aws_instance", "aws_autoscaling_group", "aws_launch_*", "aws_ecs_*", "aws_eks_*", "aws_lambda_function", "google_compute_instance*", "google_container_*", "azurerm_*virtual_machine*", "azurerm_kubernetes_cluster*"}},
		{&result.StorageSystems, []string{"aws_s3_bucket", "aws_ebs_volume", "aws_efs_file_system", "google_storage_bucket", "azurerm_storage_account"}},
		{&result.IAMResources, []string{"aws_iam_*", "google_*_iam_*", "google_service_account", "azurerm_role_*"}},
	}
	for _, b := range blocks {
		if b.id.Type != "resource" {
			continue
		}
		for _, group := range groups {
			if matchesType(b.id.Kind, group.types) {
				*group.list = append(*group.list, b.id)
				break
			}
		}
	}
	return result
}

// matchesType reports whether a resource type matches one of the patterns.
func matchesType(name string, patterns []string) bool {
	return slices.ContainsFunc(patterns, func(pattern string) bool {
		matched, _ := filepath.Match(pattern, name)
		return matched
	})
}

// selected reports whether one of the controls is wanted. No wish means all.
func selected(controls, wanted []string) bool {
	return len(wanted) == 0 || slices.ContainsFunc(controls, func(control string) bool { return slices.Contains(wanted, control) })
}

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
