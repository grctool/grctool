// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

// Command detectsecrets looks for credentials in the files it is given, or in
// every file git tracks. It exits 1 when it finds one and 2 when it could not
// read everything. It names the place and never prints the value.
package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// secretRule finds one kind of credential. Its last group that matched is the
// value, which is what allowed values are compared with.
type secretRule struct {
	name    string
	pattern *regexp.Regexp
}

// assigned is what stands between a name and its value in code, shell, YAML and
// JSON, where a quote can close the name.
const assigned = "\\\\?[\"'`]?\\s*(?::=|=>|[:=])\\s*"

var secretRules = []secretRule{
	{"API key or token", regexp.MustCompile(`(?i)(?:api[_-]?key|access[_-]?token|auth[_-]?token|secret[_-]?access[_-]?key)` + assigned + "\\\\?[\"'`]?" + `([a-z0-9_\-/+=]{32,})`)},
	{"secret", regexp.MustCompile(`(?i)secret` + assigned + "\\\\?[\"'`]?" + `([a-z0-9_\-]{16,})`)},
	{"password", regexp.MustCompile(`(?i)(?:password|passwd|pwd)` + assigned + `(?:\\"([^"\\]{8,})\\"|"((?:\\.|[^"\\]){8,})"|'([^']{8,})'|` + "`([^`]{8,})`)")},
	{"bearer token", regexp.MustCompile(`(?i)bearer\s+([a-z0-9_\-.]{20,})`)},
	{"password in a URL", regexp.MustCompile(`(?i)(?:postgres|postgresql|mysql|mongodb|mongodb\+srv|redis|amqp)://[^:/@\s]*:([^@/\s]+)@`)},
	{"AWS access key", regexp.MustCompile(`\b((?:AKIA|ASIA)[0-9A-Z]{16})\b`)},
	{"AWS access key", regexp.MustCompile(`(?i)aws[_-]?access[_-]?key[_-]?id` + assigned + "\\\\?[\"'`]?" + `((?-i:[A-Z0-9]{20}))`)},
	{"Google API key", regexp.MustCompile(`(AIza[0-9A-Za-z_\-]{35})`)},
	{"GitHub token", regexp.MustCompile(`(gh[pousr]_[a-zA-Z0-9]{36}|github_pat_[a-zA-Z0-9_]{40,})`)},
	{"Slack token", regexp.MustCompile(`(xox[baprs]-[0-9a-zA-Z]{10,})`)},
	{"Stripe key", regexp.MustCompile(`((?:sk|pk|rk)_(?:test|live)_[0-9a-zA-Z]{24,})`)},
	{"Square token", regexp.MustCompile(`(sq0[a-z]{3}-[0-9A-Za-z\-_]{22,43})`)},
	{"Twilio key", regexp.MustCompile(`\b(SK[0-9a-fA-F]{32})\b`)},
	{"private key", regexp.MustCompile(`-----BEGIN (?:[A-Z]+ )*PRIVATE KEY(?: BLOCK)?-----(?:\\n|\s)*([^\s\\]*)`)},
}

// placeholder is a whole value that only names where the real one comes from.
var placeholder = regexp.MustCompile(`^(?:\$\{[^}]*\}|\$\([^)]*\)|\{\{[^}]*\}\}|<[^>]*>)$`)

// Documentation shows what credentials look like, and the others hold hashes or
// pictures. Nothing else is left out.
var skippedExtensions = []string{".md", ".txt", ".sum", ".lock", ".pdf", ".png", ".jpg", ".jpeg", ".gif", ".svg", ".ico"}

type finding struct {
	path string
	line int
	rule string
}

// scan lists the credentials in the text of one file.
func scan(path string, text []byte) []finding {
	var found []finding
	for _, rule := range secretRules {
		for _, at := range rule.pattern.FindAllSubmatchIndex(text, -1) {
			var value string
			for group := 2; group < len(at); group += 2 {
				if at[group] >= 0 {
					value = string(text[at[group]:at[group+1]])
				}
			}
			if placeholder.MatchString(value) || slices.Contains(madeUp[filepath.ToSlash(filepath.Clean(path))], value) {
				continue
			}
			found = append(found, finding{path, 1 + bytes.Count(text[:at[0]], []byte("\n")), rule.name})
		}
	}
	return found
}

// trackedFiles lists what git tracks, whatever characters the names hold.
func trackedFiles() ([]string, error) {
	out, err := exec.Command("git", "ls-files", "-z").Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-files: %w", err)
	}
	return strings.FieldsFunc(string(out), func(r rune) bool { return r == 0 }), nil
}

// readPath reads a file, or where a link points: git stores only that.
func readPath(path string) ([]byte, error) {
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 { // #nosec G703 -- the files to check are the argument
		target, err := os.Readlink(path)
		return []byte(target), err
	}
	return os.ReadFile(path) // #nosec G304 G703 -- the files to check are the argument
}

func run(paths []string, out io.Writer) int {
	if len(paths) == 0 {
		var err error
		if paths, err = trackedFiles(); err != nil {
			fmt.Fprintln(out, err)
			return 2
		}
	}
	found, unread, read := 0, 0, 0
	for _, path := range paths {
		if slices.Contains(skippedExtensions, strings.ToLower(filepath.Ext(path))) {
			continue
		}
		text, err := readPath(path)
		if err != nil {
			fmt.Fprintln(out, err)
			unread++
			continue
		}
		read++
		for _, f := range scan(path, text) {
			fmt.Fprintf(out, "%s:%d: %s\n", f.path, f.line, f.rule)
			found++
		}
	}
	switch {
	case found > 0:
		fmt.Fprintf(out, "❌ %d possible credentials. Remove them, and replace any that was real.\nA made-up value for a test goes into madeUp in internal/devtools/detectsecrets/allowed.go.\n", found)
		return 1
	case unread > 0:
		fmt.Fprintf(out, "❌ %d files could not be read\n", unread)
		return 2
	}
	fmt.Fprintf(out, "✓ No credentials found in %d files\n", read)
	return 0
}

func main() { os.Exit(run(os.Args[1:], os.Stdout)) }
