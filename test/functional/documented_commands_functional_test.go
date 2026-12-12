// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

var commandToken = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// TestDocumentedCommandsHaveHelp runs --help for every command named in the
// README and in the guides `grctool init` writes.
func TestDocumentedCommandsHaveHelp(t *testing.T) {
	bin := ensureBinaryExists(t)
	dir := t.TempDir()

	initCmd := exec.Command(bin, "init", "--output", filepath.Join(dir, ".grctool.yaml"))
	initCmd.Dir = dir
	initCmd.Env = append(os.Environ(), "HOME="+dir)
	initOut, err := initCmd.CombinedOutput()
	require.NoError(t, err, string(initOut))
	require.NotContains(t, string(initOut), "Warning")

	readme, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	require.NoError(t, err)
	claude, err := os.ReadFile(filepath.Join(dir, "CLAUDE.md"))
	require.NoError(t, err)
	docs := readTree(t, filepath.Join(dir, ".grctool", "docs"))
	text := string(readme) + "\n" + string(claude) + "\n" + docs

	paths := documentedCommandPaths(text)
	require.NotEmpty(t, paths)
	require.Contains(t, paths, "config init")
	require.Contains(t, paths, "tool terraform-scanner")
	require.NotContains(t, text, "grctool tool terraform-security-indexer")
	require.NotContains(t, text, "grctool tool terraform-security-analyzer")
	require.NotContains(t, text, "grctool tool terraform-atmos-analyzer")
	require.NotContains(t, text, "grctool evidence validate")

	var failed []string
	for _, path := range paths {
		args := append(strings.Fields(path), "--help")
		cmd := exec.Command(bin, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "HOME="+dir)
		out, err := cmd.CombinedOutput()
		if err != nil {
			failed = append(failed, path+"\n"+string(out))
		}
	}
	require.Empty(t, failed)

	// --help hides a command that is missing a required argument. Run the
	// security examples the way they are written.
	require.NotContains(t, docs, "grctool tool terraform-hcl-parser security\n")
	require.NotContains(t, docs, "grctool tool terraform-hcl-parser security >")
	security := regexp.MustCompile(`grctool tool terraform-hcl-parser security\s+(\S+)`)
	matches := security.FindAllStringSubmatch(docs, -1)
	require.NotEmpty(t, matches)
	for _, match := range matches {
		pathArg := match[1]
		cmd := exec.Command(bin, "tool", "terraform-hcl-parser", "security", pathArg)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "HOME="+dir)
		out, err := cmd.CombinedOutput()
		require.NotContains(t, string(out), "requires at least 1 arg", "example %s failed: %v", match[0], err)
	}
}

func readTree(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || !strings.HasSuffix(path, ".md") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		b.Write(data)
		b.WriteByte('\n')
		return nil
	})
	require.NoError(t, err)
	return b.String()
}

func documentedCommandPaths(text string) []string {
	seen := map[string]struct{}{}
	var paths []string
	add := func(snippet string) {
		for _, path := range commandPathsIn(snippet) {
			if _, ok := seen[path]; ok {
				continue
			}
			seen[path] = struct{}{}
			paths = append(paths, path)
		}
	}

	rest := text
	for {
		start := strings.Index(rest, "```")
		if start < 0 {
			break
		}
		rest = rest[start+3:]
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			rest = rest[nl+1:]
		}
		end := strings.Index(rest, "```")
		if end < 0 {
			add(rest)
			break
		}
		add(rest[:end])
		rest = rest[end+3:]
	}

	inline := regexp.MustCompile("`([^`\\n]*grctool[^`\\n]*)`")
	for _, match := range inline.FindAllStringSubmatch(text, -1) {
		add(match[1])
	}

	sort.Strings(paths)
	return paths
}

func commandPathsIn(snippet string) []string {
	lines := strings.Split(snippet, "\n")
	var paths []string
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		for strings.HasSuffix(strings.TrimSpace(line), `\`) && i+1 < len(lines) {
			i++
			line = strings.TrimSuffix(strings.TrimSpace(line), `\`) + " " + strings.TrimSpace(lines[i])
		}
		rest := line
		for {
			idx := strings.Index(rest, "grctool")
			if idx < 0 {
				break
			}
			// A mention in the middle of a word, or after ordinary prose, is not a command.
			if idx > 0 {
				prev := rest[idx-1]
				if (prev >= 'a' && prev <= 'z') || (prev >= 'A' && prev <= 'Z') || prev == '_' || prev == '-' {
					rest = rest[idx+len("grctool"):]
					continue
				}
				if !invocationPrefix(rest[:idx]) {
					rest = rest[idx+len("grctool"):]
					continue
				}
			}
			rest = rest[idx+len("grctool"):]
			fields := strings.Fields(rest)
			var parts []string
			for _, field := range fields {
				field = strings.Trim(field, "`\"'")
				if field == "" || stopsCommandPath(field) {
					break
				}
				if !commandToken.MatchString(field) {
					break
				}
				parts = append(parts, field)
			}
			if len(parts) == 0 {
				continue
			}
			paths = append(paths, strings.Join(parts, " "))
		}
	}
	return paths
}

// invocationPrefix reports whether the text before a grctool token is a
// shell prefix (start of line, a pipe, or a path such as ./bin/grctool)
// rather than a sentence.
func invocationPrefix(prefix string) bool {
	fields := strings.Fields(prefix)
	if len(fields) == 0 {
		return true
	}
	last := strings.Trim(fields[len(fields)-1], "`\"'(")
	switch last {
	case "|", "||", "&&", ";", "--", "then":
		return true
	}
	if strings.HasPrefix(last, "-") || strings.HasSuffix(last, "/") || strings.Contains(last, "/") {
		return true
	}
	return false
}

func stopsCommandPath(field string) bool {
	if strings.HasPrefix(field, "-") || strings.HasPrefix(field, "<") || strings.HasPrefix(field, "$") ||
		strings.HasPrefix(field, "{") || strings.HasPrefix(field, "[") || strings.HasPrefix(field, "(") {
		return true
	}
	switch field {
	case "|", ">", ">>", "&", "&&", "||", "...", "2>&1":
		return true
	}
	return strings.ContainsAny(field, "/=\\.")
}
