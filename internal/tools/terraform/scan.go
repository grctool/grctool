// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package terraform

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"

	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/models"
	"github.com/grctool/grctool/internal/naming"
)

// Coverage says what a scan read, and what it could not.
type Coverage struct {
	Files    int      `json:"files_read"`
	Problems []string `json:"not_read"`
}

// Query selects the blocks that a scan returns.
type Query struct {
	Block string   // resource, module, data or locals
	Types []string // only these resource types; * matches any text
	Files []string // only files that match one of these patterns
}

// blockLabels is the number of names that each kind of block has.
var blockLabels = map[string]int{"resource": 2, "module": 1, "data": 2, "locals": 0}

// assignment is the start of a line that sets something.
var assignment = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*\s*=`)

// Scan reads the blocks in every configured scan path. It fails when no file
// could be read, because an empty result would look like a finding.
func (a *Analyzer) Scan(ctx context.Context, query Query) ([]models.TerraformScanResult, Coverage, error) {
	if !a.config.Enabled {
		return nil, Coverage{}, errors.New("terraform tool is not enabled")
	}
	return a.scanPaths(ctx, a.config.ScanPaths, query)
}

func (a *Analyzer) scanPaths(ctx context.Context, scanPaths []string, query Query) ([]models.TerraformScanResult, Coverage, error) {
	if _, known := blockLabels[query.Block]; !known {
		return nil, Coverage{}, fmt.Errorf("unsupported block type: %s", query.Block)
	}
	var results []models.TerraformScanResult
	var coverage Coverage
	seen := 0
	err := a.walk(ctx, scanPaths, &coverage, func(path string) error {
		seen++
		if len(query.Files) > 0 && !a.matchesPatterns(path, query.Files) {
			return nil
		}
		found, err := a.scanBlocks(path, query.Block, query.Types)
		results = append(results, found...)
		if err == nil {
			coverage.Files++
		}
		return err
	})
	if err != nil {
		return nil, coverage, err
	}
	for _, problem := range coverage.Problems {
		a.logger.Warn("Terraform scan is incomplete", logger.String("problem", problem))
	}
	if coverage.Files == 0 && len(coverage.Problems) > 0 {
		return nil, coverage, fmt.Errorf("no Terraform file could be read: %s", strings.Join(coverage.Problems, "; "))
	}
	// An empty report would look like a finding. A file selection that matches
	// none of the files is different: that is an empty result.
	if seen == 0 {
		return nil, coverage, fmt.Errorf("no Terraform file found in %s", strings.Join(scanPaths, ", "))
	}
	return results, coverage, nil
}

// walk calls visit once for each file below the scan paths that the
// configuration includes. What cannot be read goes to the coverage.
func (a *Analyzer) walk(ctx context.Context, scanPaths []string, coverage *Coverage, visit func(string) error) error {
	problem := func(path string, err error) {
		var pathErr *fs.PathError
		if errors.As(err, &pathErr) {
			err = pathErr.Err
		}
		coverage.Problems = append(coverage.Problems, fmt.Sprintf("%s: %v", path, err))
	}
	if len(scanPaths) == 0 {
		problem("evidence.tools.terraform.scan_paths", errors.New("no path is set"))
	}
	seen := map[string]bool{}
	for _, scanPath := range scanPaths {
		root, matches := splitGlob(scanPath)
		// A scan path may be a link to the code.
		real, err := filepath.EvalSymlinks(root)
		if err != nil {
			problem(root, err)
			continue
		}
		err = filepath.WalkDir(real, func(path string, entry fs.DirEntry, err error) error {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			if relative, relErr := filepath.Rel(real, path); relErr == nil {
				path = filepath.Join(root, relative)
			}
			if err != nil {
				problem(path, err)
				if entry != nil && entry.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if entry.IsDir() {
				if entry.Name() == ".terraform" {
					return filepath.SkipDir
				}
				return nil
			}
			if seen[path] || !matches(path) || !a.matchesPatterns(path, a.config.IncludePatterns) || a.matchesPatterns(path, a.config.ExcludePatterns) {
				return nil
			}
			seen[path] = true
			if err := visit(path); err != nil {
				problem(path, err)
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("failed to walk path %s: %w", scanPath, err)
		}
	}
	return nil
}

// splitGlob returns the folder to walk for a scan path, and which files below
// it belong to the scan path. ** matches any number of folders.
func splitGlob(scanPath string) (string, func(string) bool) {
	scanPath = filepath.Clean(scanPath)
	if !strings.ContainsAny(scanPath, "*?[") {
		return scanPath, func(string) bool { return true }
	}
	if _, err := os.Lstat(scanPath); err == nil {
		return scanPath, func(string) bool { return true } // a name with these characters
	}
	root := scanPath
	for strings.ContainsAny(root, "*?[") {
		root = filepath.Dir(root)
	}
	expression, err := regexp.Compile(`^` + globExpression(scanPath) + `(/.*)?$`)
	return root, func(path string) bool { return err == nil && expression.MatchString(filepath.ToSlash(path)) }
}

// globExpression is the regular expression for a path pattern.
func globExpression(pattern string) string {
	pattern = filepath.ToSlash(pattern)
	var out strings.Builder
	for i := 0; i < len(pattern); i++ {
		switch {
		case strings.HasPrefix(pattern[i:], "**/"):
			out.WriteString(`(.*/)?`)
			i += 2
		case strings.HasPrefix(pattern[i:], "**"):
			out.WriteString(`.*`)
			i++
		case pattern[i] == '*':
			out.WriteString(`[^/]*`)
		case pattern[i] == '?':
			out.WriteString(`[^/]`)
		case pattern[i] == '[' && strings.Contains(pattern[i:], "]"):
			end := i + strings.Index(pattern[i:], "]")
			out.WriteString(pattern[i : end+1])
			i = end
		default:
			out.WriteString(regexp.QuoteMeta(string(pattern[i])))
		}
	}
	return out.String()
}

// scanBlocks reads the blocks of one kind from a file. The blocks before an
// error are returned with it.
func (a *Analyzer) scanBlocks(path, kind string, types []string) ([]models.TerraformScanResult, error) {
	source, err := naming.ReadRegularFile(path)
	if err != nil {
		return nil, err
	}
	file := parseSource(source, path)
	var results []models.TerraformScanResult
	for _, b := range file.blocks {
		if b.Type != kind {
			continue
		}
		if len(b.Labels) != blockLabels[kind] {
			return results, fmt.Errorf("line %d: a %s block needs %d names and has %d; nothing from there on was read", b.TypeRange.Start.Line, kind, blockLabels[kind], len(b.Labels))
		}
		result := models.TerraformScanResult{
			FilePath: path, LineStart: b.TypeRange.Start.Line, LineEnd: b.CloseBraceRange.End.Line, SecurityRelevance: []string{},
		}
		reference := ""
		switch kind {
		case "resource":
			result.ResourceType, result.ResourceName = b.Labels[0], b.Labels[1]
			result.SecurityRelevance = a.getSecurityRelevance(b.Labels[0])
			reference = b.Labels[0] + "." + b.Labels[1]
		case "data":
			result.ResourceType, result.ResourceName = b.Labels[0], b.Labels[1]
		case "module":
			result.ResourceType, result.ResourceName = "module", b.Labels[0]
			reference = "module." + b.Labels[0]
		case "locals":
			result.ResourceType, result.ResourceName = "locals", "local_values"
		}
		if kind == "resource" && !a.isResourceTypeOfInterest(result.ResourceType, types) {
			continue
		}
		result.Configuration = file.settings(b)
		if reference != "" {
			result.Configuration[kind+"_reference"] = reference
		}
		results = append(results, result)
	}
	return results, file.problem()
}

// settings lists what a block and the blocks in it set, as it is written in the
// code. A value over more than one line is given by its first line. The whole
// source is in _content, and the lines that name a policy, security, encryption
// or access are in security_config.
func (f *sourceFile) settings(b *hclsyntax.Block) map[string]interface{} {
	config := map[string]interface{}{}
	lineEnd := func(from int) int {
		if i := bytes.IndexByte(f.text[from:], '\n'); i >= 0 {
			return from + i
		}
		return len(f.text)
	}
	type setting struct{ start, value, end int }
	var found []setting
	lines := map[int]bool{}
	items := func(node hclsyntax.Node) hcl.Diagnostics {
		if object, ok := node.(*hclsyntax.ObjectConsExpr); ok {
			for _, item := range object.Items {
				key := item.KeyExpr.Range()
				// A line gives one setting, the first one on it.
				if !lines[key.Start.Line] {
					lines[key.Start.Line] = true
					found = append(found, setting{key.Start.Byte, item.ValueExpr.Range().Start.Byte, item.ValueExpr.Range().End.Byte})
				}
			}
		}
		return nil
	}
	var read func(body *hclsyntax.Body)
	read = func(body *hclsyntax.Body) {
		for _, attribute := range body.Attributes {
			lines[attribute.NameRange.Start.Line] = true
			found = append(found, setting{attribute.NameRange.Start.Byte, attribute.Expr.Range().Start.Byte, attribute.Expr.Range().End.Byte})
			_ = hclsyntax.VisitAll(attribute.Expr, items)
		}
		for _, nested := range body.Blocks {
			read(nested.Body)
		}
	}
	read(b.Body)
	// The last one counts when a name is set more than once.
	slices.SortFunc(found, func(a, b setting) int { return a.start - b.start })
	for _, s := range found {
		name := assignment.Find(f.text[s.start:lineEnd(s.start)])
		if name == nil {
			continue
		}
		value := strings.TrimSpace(f.uncommented(s.value, min(s.end, lineEnd(s.value))))
		config[strings.TrimSpace(strings.TrimSuffix(string(name), "="))] = strings.Trim(value, `"'`)
	}

	start := bytes.LastIndexByte(f.text[:b.TypeRange.Start.Byte], '\n') + 1
	end := lineEnd(b.CloseBraceRange.Start.Byte)
	config["_content"] = strings.ReplaceAll(f.clean(start, end), "\r\n", "\n") + "\n"
	var relevant []string
	for at := b.OpenBraceRange.End.Byte; at < b.CloseBraceRange.Start.Byte; {
		next := min(lineEnd(at), b.CloseBraceRange.Start.Byte)
		line := strings.TrimSpace(f.uncommented(at, next))
		lower := strings.ToLower(line)
		if slices.ContainsFunc([]string{"policy", "security", "encryption", "access"}, func(word string) bool { return strings.Contains(lower, word) }) {
			relevant = append(relevant, line)
		}
		at = next + 1
	}
	if len(relevant) > 0 {
		config["security_config"] = strings.Join(relevant, "\n")
	}
	return config
}
