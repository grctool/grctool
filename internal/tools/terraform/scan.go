// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package terraform

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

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

var (
	blockStarts = map[string]*regexp.Regexp{
		"resource": regexp.MustCompile(`^resource\s+"([^"]+)"\s+"([^"]+)"\s*\{`),
		"module":   regexp.MustCompile(`^(module)\s+"([^"]+)"\s*\{`),
		"data":     regexp.MustCompile(`^data\s+"([^"]+)"\s+"([^"]+)"\s*\{`),
		"locals":   regexp.MustCompile(`^(locals)()\s*\{`),
	}
	assignment = regexp.MustCompile(`^\s*([a-zA-Z_][a-zA-Z0-9_]*)\s*=`)
)

// Scan reads the blocks in every configured scan path. It fails when no file
// could be read, because an empty result would look like a finding.
func (a *Analyzer) Scan(ctx context.Context, query Query) ([]models.TerraformScanResult, Coverage, error) {
	if !a.config.Enabled {
		return nil, Coverage{}, errors.New("terraform tool is not enabled")
	}
	return a.scanPaths(ctx, a.config.ScanPaths, query)
}

func (a *Analyzer) scanPaths(ctx context.Context, scanPaths []string, query Query) ([]models.TerraformScanResult, Coverage, error) {
	start := blockStarts[query.Block]
	if start == nil {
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
		found, err := a.scanBlocks(path, query.Block, start, query.Types)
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
func (a *Analyzer) scanBlocks(path, kind string, start *regexp.Regexp, types []string) ([]models.TerraformScanResult, error) {
	file, err := naming.OpenRegularFile(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	// A secret may span lines, so the text is cleaned before it is read by line.
	source, err := io.ReadAll(file)
	if err != nil {
		return nil, err
	}

	var results []models.TerraformScanResult
	var current *models.TerraformScanResult
	var content strings.Builder
	depth := 0
	scanner := bufio.NewScanner(strings.NewReader(redactText(string(source))))
	scanner.Buffer(nil, 8<<20)
	for number := 1; scanner.Scan(); number++ {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)
		if current == nil {
			match := start.FindStringSubmatch(trimmed)
			if match == nil || kind == "resource" && !a.isResourceTypeOfInterest(match[1], types) {
				continue
			}
			current = &models.TerraformScanResult{
				FilePath: path, ResourceType: match[1], ResourceName: match[2], LineStart: number,
				Configuration: map[string]interface{}{}, SecurityRelevance: []string{},
			}
			switch kind {
			case "resource":
				current.SecurityRelevance = a.getSecurityRelevance(match[1])
				current.Configuration["resource_reference"] = match[1] + "." + match[2]
			case "module":
				current.Configuration["module_reference"] = "module." + match[2]
			case "locals":
				current.ResourceName = "local_values"
			}
			content.Reset()
			depth = 0
			// A block may be on one line, with what it sets.
			trimmed = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(trimmed[len(match[0]):]), "}"))
		}
		content.WriteString(line + "\n")
		depth += strings.Count(line, "{") - strings.Count(line, "}")
		if trimmed != "" {
			a.parseResourceConfiguration(trimmed, current, assignment)
		}
		if depth <= 0 {
			current.LineEnd = number
			current.Configuration["_content"] = content.String()
			results = append(results, *current)
			current = nil
		}
	}
	if err := scanner.Err(); err != nil {
		return results, err
	}
	if current != nil {
		return results, fmt.Errorf("the block that starts at line %d has no end", current.LineStart)
	}
	return results, nil
}
