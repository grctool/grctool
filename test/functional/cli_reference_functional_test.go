// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const cliReference = "../../docs/reference/cli-commands.md"

type helpText struct {
	children  []string
	local     []string // flags under "Flags:"
	inherited []string // flags under "Global Flags:"
}

var (
	helpFlag  = regexp.MustCompile(`^\s+(?:-\w, )?--([a-z0-9-]+)`)
	docFlag   = regexp.MustCompile("^\\| `--([a-z0-9-]+)")
	docHead   = regexp.MustCompile(`^#{3,6} grctool (.+)$`)
	usedFlag  = regexp.MustCompile(`^--([a-z0-9-]+)`)
	quotedArg = regexp.MustCompile(`"[^"]*"|'[^']*'`)
)

// TestCLIReferenceMatchesBinary compares docs/reference/cli-commands.md with
// the --help output of every command, both ways.
func TestCLIReferenceMatchesBinary(t *testing.T) {
	tree := commandTree(t)

	data, err := os.ReadFile(cliReference)
	require.NoError(t, err)

	documented := map[string][]string{}
	var global []string
	section := ""
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "#") {
			section = ""
			if m := docHead.FindStringSubmatch(line); m != nil {
				section = m[1]
				_, twice := documented[section]
				assert.False(t, twice, "%q has two headings", section)
				documented[section] = []string{}
			} else if line == "## Global flags" {
				section = "(global)"
			}
			continue
		}
		if m := docFlag.FindStringSubmatch(line); m != nil {
			require.NotEmpty(t, section, "flag row outside a command section: %s", line)
			if section == "(global)" {
				global = append(global, m[1])
			} else {
				documented[section] = append(documented[section], m[1])
			}
		}
	}

	var real, written []string
	for path := range tree {
		if path != "" {
			real = append(real, path)
		}
	}
	for path := range documented {
		written = append(written, path)
	}
	assert.ElementsMatch(t, real, written, "commands in the binary and headings in the reference differ")

	assert.ElementsMatch(t, tree[""].local, append(global, "help"), "global flags differ")
	for path, flags := range documented {
		help, ok := tree[path]
		if !ok {
			continue
		}
		want := without(help.local, "help")
		sort.Strings(flags)
		sort.Strings(want)
		assert.Equal(t, want, flags, "flags of %q", path)
	}
}

// TestCLIExamplesUseRealFlags checks every grctool line in a code block of the
// README and the reference: the command exists and takes the flags shown.
func TestCLIExamplesUseRealFlags(t *testing.T) {
	tree := commandTree(t)
	for _, file := range []string{"../../README.md", cliReference} {
		data, err := os.ReadFile(file)
		require.NoError(t, err)
		inBlock := false
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "```") {
				inBlock = !inBlock
				continue
			}
			if !inBlock || !strings.HasPrefix(line, "grctool ") {
				continue
			}
			fields := strings.Fields(quotedArg.ReplaceAllString(line, "value"))[1:]
			path := ""
			for len(fields) > 0 {
				next := strings.TrimSpace(path + " " + fields[0])
				if _, ok := tree[next]; !ok {
					break
				}
				path, fields = next, fields[1:]
			}
			if !assert.NotEmpty(t, path, "%s: no such command: %s", file, line) {
				continue
			}
			if len(tree[path].children) > 0 && len(fields) > 0 && commandToken.MatchString(fields[0]) {
				// A group such as "policy" takes no arguments of its own.
				assert.Fail(t, "no such command", "%s: %s", file, line)
			}
			known := append(slices.Clone(tree[path].local), tree[path].inherited...)
			known = append(known, tree[""].local...)
			for _, field := range fields {
				if m := usedFlag.FindStringSubmatch(field); m != nil {
					assert.Contains(t, known, m[1], "%s: %s", file, line)
				}
			}
		}
	}
}

// commandTree reads --help from the binary, starting at the root (path "").
func commandTree(t *testing.T) map[string]helpText {
	t.Helper()
	bin, err := filepath.Abs(ensureBinaryExists(t))
	require.NoError(t, err)
	dir := t.TempDir()

	tree := map[string]helpText{}
	var walk func(path string)
	walk = func(path string) {
		cmd := exec.Command(bin, append(strings.Fields(path), "--help")...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "HOME="+dir)
		out, err := cmd.Output()
		require.NoError(t, err, "%s --help", path)

		var help helpText
		block := ""
		for _, line := range strings.Split(string(out), "\n") {
			switch {
			case line == "Available Commands:", line == "Flags:", line == "Global Flags:":
				block = line
			case !strings.HasPrefix(line, " "):
				block = ""
			case block == "Available Commands:":
				if name := strings.Fields(line)[0]; name != "help" {
					help.children = append(help.children, name)
				}
			default:
				m := helpFlag.FindStringSubmatch(line)
				if m == nil {
					continue
				}
				if block == "Flags:" {
					help.local = append(help.local, m[1])
				} else if block == "Global Flags:" {
					help.inherited = append(help.inherited, m[1])
				}
			}
		}
		tree[path] = help
		for _, child := range help.children {
			walk(strings.TrimSpace(path + " " + child))
		}
	}
	walk("")
	return tree
}

func without(list []string, drop string) []string {
	return slices.DeleteFunc(slices.Clone(list), func(s string) bool { return s == drop })
}
