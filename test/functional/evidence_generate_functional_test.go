// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// generateWorkspace has two pending tasks and a completed one.
func generateWorkspace(t *testing.T, extraConfig string) string {
	t.Helper()
	dir := providerFreeWorkspace(t)
	if extraConfig != "" {
		path := filepath.Join(dir, ".grctool.yaml")
		body, err := os.ReadFile(path)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, append(body, []byte("\n"+extraConfig)...), 0o600))
	}
	for name, body := range map[string]string{
		"ET-0001_328001": `{"id":"328001","reference_id":"ET-0001","name":"Access review","description":"Show access reviews","framework":"SOC2","collection_interval":"quarter"}`,
		"ET-0002_328002": `{"id":"328002","reference_id":"ET-0002","name":"Alerting","description":"Show alerts","framework":"SOC2","collection_interval":"quarter"}`,
		"ET-0003_328003": `{"id":"328003","reference_id":"ET-0003","name":"Finished","description":"Done","framework":"SOC2","collection_interval":"quarter","completed":true}`,
	} {
		writeWorkspaceFile(t, dir, "data/docs/evidence_tasks/json/"+name+".json", body)
	}
	return dir
}

// fileTree is the content of every file below root by its relative path.
func fileTree(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		body, err := os.ReadFile(path)
		rel, _ := filepath.Rel(root, path)
		files[filepath.ToSlash(rel)] = string(body)
		return err
	}))
	return files
}

func treeNames(files map[string]string) []string {
	var names []string
	for name := range files {
		names = append(names, name)
	}
	return names
}

func TestGenerate_OutputDirHoldsTheWholeContext(t *testing.T) {
	dir := generateWorkspace(t, "")
	before := fileTree(t, filepath.Join(dir, "data"))
	out := mustRun(t, dir, "evidence", "generate", "ET-0001", "--window", "2025-Q4", "--format", "markdown",
		"--output-dir", "mydir", "--with-tool-data", "--tools", "evidence-task-details")
	assert.Equal(t, before, fileTree(t, filepath.Join(dir, "data")), "nothing is written in the data folder")
	assert.NotContains(t, out, "Replaced")

	files := fileTree(t, filepath.Join(dir, "mydir"))
	at := "ET-0001/2025-Q4/.context/"
	assert.ElementsMatch(t, []string{
		at + "assembly-prompt.md", at + "claude-instructions.md", at + "evidence-template.md", at + "tool_outputs/evidence-task-details.json",
	}, treeNames(files))
	assert.Contains(t, files[at+"tool_outputs/evidence-task-details.json"], "Access review")

	prompt := files[at+"assembly-prompt.md"]
	assert.Contains(t, prompt, "Show access reviews")
	assert.Contains(t, prompt, "```markdown")
	assert.NotContains(t, prompt, "```csv")
	assert.Contains(t, prompt, "evidence-task-details", "the prompt lists the named tool")
	assert.NotContains(t, prompt, "google-workspace", "and no other")
	instructions := files[at+"claude-instructions.md"]
	assert.Contains(t, instructions, "ET-0001_Evidence.md")
	assert.Contains(t, instructions, "Collected: .context/tool_outputs/evidence-task-details.json")
	assert.Contains(t, instructions, "evidence/ET-0001/2025-Q4/ in the data folder", "it says where evidence is read from")
}

func TestGenerate_FormatComesFromTheFlagThenTheConfiguration(t *testing.T) {
	for _, tc := range []struct {
		name, config string
		flags        []string
		csv          bool
	}{
		{"default", "", nil, true},
		{"configured", "evidence: {generation: {default_format: markdown}}\n", nil, false},
		{"flag wins", "evidence: {generation: {default_format: markdown}}\n", []string{"--format", "csv"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := generateWorkspace(t, tc.config)
			mustRun(t, dir, append([]string{"evidence", "generate", "ET-0001", "--window", "2025-Q4"}, tc.flags...)...)
			files := fileTree(t, filepath.Join(dir, "data", "evidence", "ET-0001", "2025-Q4", ".context"))
			header := "evidence_type,title,source,evidence,verification"
			for _, name := range []string{"assembly-prompt.md", "claude-instructions.md", "evidence-template.md"} {
				assert.Equal(t, tc.csv, strings.Contains(files[name], header), "%s: %s", name, files[name])
			}
			assert.Equal(t, tc.csv, strings.Contains(files["claude-instructions.md"], "ET-0001_Evidence.csv"))
		})
	}
}

func TestGenerate_AllCoversEveryPendingTask(t *testing.T) {
	dir := generateWorkspace(t, "")
	args := []string{"evidence", "generate", "--all", "--window", "2024-Q3", "--tools", "evidence-task-details", "--with-tool-data"}
	out := mustRun(t, dir, args...)
	for _, want := range []string{"Found 2 pending task(s)", "[1/2] ET-000", "[2/2] ET-000", "Successful: 2 tasks"} {
		assert.Contains(t, out, want)
	}
	assert.NotContains(t, out, "ET-0003", "a completed task is left out")
	assert.NotContains(t, out, "Replaced")

	root := filepath.Join(dir, "data", "evidence")
	files := fileTree(t, root)
	assert.Len(t, files, 8)
	for ref, text := range map[string]string{"ET-0001": "Show access reviews", "ET-0002": "Show alerts"} {
		assert.Contains(t, files[ref+"/2024-Q3/.context/assembly-prompt.md"], text)
		assert.Contains(t, files[ref+"/2024-Q3/.context/tool_outputs/evidence-task-details.json"], text, "each task has its own tool output")
	}

	// The same run again says what it replaces, and evidence stays.
	writeWorkspaceFile(t, dir, "data/evidence/ET-0001/2024-Q3/review.csv", "user,ok\n")
	again := mustRun(t, dir, args...)
	assert.Equal(t, 2, strings.Count(again, "Replaced the earlier context, written 20"), again)
	assert.Contains(t, again, "Replaced an earlier context: 2 tasks")
	assert.Equal(t, "user,ok\n", fileTree(t, root)["ET-0001/2024-Q3/review.csv"])

	// With another folder the options mean the same for every task.
	mustRun(t, dir, append(args, "--output-dir", "out", "--format", "markdown")...)
	outside := fileTree(t, filepath.Join(dir, "out"))
	assert.Len(t, outside, 8)
	for _, ref := range []string{"ET-0001", "ET-0002"} {
		assert.Contains(t, outside[ref+"/2024-Q3/.context/claude-instructions.md"], ref+"_Evidence.md")
	}
}

func TestGenerate_AllGoesOnAfterATaskThatFails(t *testing.T) {
	dir := generateWorkspace(t, "")
	writeWorkspaceFile(t, dir, "data/evidence/ET-0001/2024-Q1", "a file where the window folder belongs")
	stdout, stderr, code := runGrctool(t, dir, "evidence", "generate", "--all", "--window", "2024-Q1")
	out := stdout + stderr
	assert.Equal(t, 1, code, out)
	assert.Contains(t, out, "Successful: 1 tasks")
	assert.Contains(t, out, "Failed: 1 tasks")
	assert.Regexp(t, `(?s)Failed tasks:.*ET-0001 \(`, out)
	assert.Contains(t, out, "no context was written for 1 of 2 tasks")
	assert.FileExists(t, filepath.Join(dir, "data", "evidence", "ET-0002", "2024-Q1", ".context", "assembly-prompt.md"))
}

// A task whose file cannot be read is missing from the list of tasks, and that
// is a failure too.
func TestGenerate_AllNamesTasksItCannotRead(t *testing.T) {
	dir := generateWorkspace(t, "")
	writeWorkspaceFile(t, dir, "data/docs/evidence_tasks/json/ET-0001_328001.json", `{"id":`)
	for _, broken := range []string{"1 of 2", "2 of 2"} {
		stdout, stderr, code := runGrctool(t, dir, "evidence", "generate", "--all", "--window", "2024-Q1")
		out := stdout + stderr
		assert.Equal(t, 1, code, out)
		assert.Contains(t, stdout, "ET-0001_328001.json (cannot be read)")
		assert.Contains(t, out, "no context was written for "+broken+" tasks")
		writeWorkspaceFile(t, dir, "data/docs/evidence_tasks/json/ET-0002_328002.json", `{"id":`)
	}
}

func TestGenerate_ALimitOfZeroRunsNoTool(t *testing.T) {
	dir := generateWorkspace(t, "evidence: {generation: {max_tool_calls: 0}}\n")
	out := mustRun(t, dir, "evidence", "generate", "ET-0001", "--window", "2025-Q4", "--with-tool-data", "--tools", "evidence-task-details")
	assert.Contains(t, out, "Not run: evidence-task-details (evidence.generation.max_tool_calls is 0)")
	assert.NotContains(t, treeNames(fileTree(t, filepath.Join(dir, "data", "evidence"))), "ET-0001/2025-Q4/.context/tool_outputs/evidence-task-details.json")
}

// Tool output of an earlier run stays, and the writer is told what it is.
func TestGenerate_SaysThatEarlierToolOutputIsOld(t *testing.T) {
	dir := generateWorkspace(t, "")
	args := []string{"evidence", "generate", "ET-0001", "--window", "2025-Q4", "--tools", "evidence-task-details"}
	mustRun(t, dir, append(args, "--with-tool-data")...)
	mustRun(t, dir, args...)
	files := fileTree(t, filepath.Join(dir, "data", "evidence", "ET-0001", "2025-Q4", ".context"))
	assert.Contains(t, files, "tool_outputs/evidence-task-details.json")
	assert.Contains(t, files["claude-instructions.md"], "None was collected.")
	assert.Contains(t, files["claude-instructions.md"], "is from an earlier run and may be out of date")
	assert.NotContains(t, files["claude-instructions.md"], "Ready for synthesis")
}

// A tool that keeps a copy of its own does not when its result is collected.
func TestGenerate_ToolsSaveNoSecondCopy(t *testing.T) {
	dir := generateWorkspace(t, "")
	before := fileTree(t, filepath.Join(dir, "data"))
	mustRun(t, dir, "evidence", "generate", "--all", "--window", "2025-Q4", "--output-dir", "mydir", "--with-tool-data", "--tools", "prompt-assembler")
	assert.Equal(t, before, fileTree(t, filepath.Join(dir, "data")))
	assert.FileExists(t, filepath.Join(dir, "mydir", "ET-0001", "2025-Q4", ".context", "tool_outputs", "prompt-assembler.json"))
}

func TestGenerate_NamesToolsThatFailedOrWereNotRun(t *testing.T) {
	dir := generateWorkspace(t, "evidence: {generation: {max_tool_calls: 2}}\n")
	// storage-read has no path to read, so it fails.
	for _, selector := range []string{"ET-0001", "--all"} {
		out := mustRun(t, dir, "evidence", "generate", selector, "--window", "2025-Q4", "--with-tool-data",
			"--tools", "storage-read,evidence-task-details,evidence-task-list")
		assert.Contains(t, out, "Tool failed: storage-read: ")
		assert.Contains(t, out, "Not run: evidence-task-list (evidence.generation.max_tool_calls is 2)")
		files := fileTree(t, filepath.Join(dir, "data", "evidence", "ET-0001", "2025-Q4", ".context"))
		assert.Contains(t, files, "tool_outputs/evidence-task-details.json")
		assert.NotContains(t, files, "tool_outputs/storage-read.json")
		assert.NotContains(t, files, "tool_outputs/evidence-task-list.json")
		assert.Contains(t, files["claude-instructions.md"], "Missing, the tool failed: storage-read: ")
		assert.Contains(t, files["claude-instructions.md"], "Missing, not run: evidence-task-list")
	}
	// The limit is for each task.
	assert.FileExists(t, filepath.Join(dir, "data", "evidence", "ET-0002", "2025-Q4", ".context", "tool_outputs", "evidence-task-details.json"))

	// Without --with-tool-data nothing runs.
	mustRun(t, dir, "evidence", "generate", "ET-0001", "--window", "2025-Q3", "--tools", "evidence-task-details")
	assert.NotContains(t, strings.Join(treeNames(fileTree(t, filepath.Join(dir, "data", "evidence", "ET-0001", "2025-Q3"))), " "), "tool_outputs")
}

func TestGenerate_RefusesWhatItCannotDo(t *testing.T) {
	dir := generateWorkspace(t, "")
	// The program log is not part of it.
	require.NoError(t, os.RemoveAll(filepath.Join(dir, "Library")))
	require.NoError(t, os.RemoveAll(filepath.Join(dir, ".local"))) // nor is the state of gh
	before := fileTree(t, dir)
	for want, args := range map[string][]string{
		`--format "pdf" is not supported; use csv or markdown`: {"ET-0001", "--format", "pdf"},
		`--tools names "nonsense", which is not a tool`:        {"ET-0001", "--tools", "evidence-task-details,nonsense"},
		"--tools names evidence-writer, which changes data":    {"--all", "--with-tool-data", "--tools", "evidence-writer"},
		"give a task or --all, not both":                       {"ET-0001", "--all"},
		"accepts at most 1 arg(s)":                             {"ET-0001", "ET-0002"},
		"--output-dir data/new is inside the data folder":      {"ET-0001", "--output-dir", "data/new"},
		"--output-dir .grctool.yaml cannot be used":            {"--all", "--output-dir", ".grctool.yaml"},
		"task ID is required":                                  {},
	} {
		stdout, stderr, code := runGrctool(t, dir, append([]string{"evidence", "generate"}, args...)...)
		assert.NotEqual(t, 0, code, "%v: %s", args, stdout)
		assert.Contains(t, stderr, want)
	}
	require.NoError(t, os.RemoveAll(filepath.Join(dir, "Library")))
	require.NoError(t, os.RemoveAll(filepath.Join(dir, ".local")))
	assert.Equal(t, before, fileTree(t, dir), "nothing is written")
}

const placeholders = "{{organization.name}} {{custom.team}} [custom.team] {{Organization}} {{unknown}}"

// Every command that fills in placeholders follows interpolation.enabled.
func TestInterpolation_EveryOutputFollowsTheSetting(t *testing.T) {
	for setting, filled := range map[string]bool{"": true, "  enabled: true\n": true, "  enabled: false\n": false} {
		t.Run("set to"+strings.TrimPrefix(strings.TrimSpace(setting), "enabled:"), func(t *testing.T) {
			block := "interpolation:\n" + setting + "  variables: {organization: {name: Canary}, custom: {team: Example}}\n"
			dir := providerFreeWorkspace(t)
			path := filepath.Join(dir, ".grctool.yaml")
			body, err := os.ReadFile(path)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(path, append(body, []byte("\n"+block)...), 0o600))
			writeWorkspaceFile(t, dir, "data/docs/policies/json/POL-0001_11.json",
				`{"id":"11","reference_id":"POL-0001","name":"Access policy","description":"`+placeholders+`","content":"`+placeholders+`","controls":[{"id":"21","reference_id":"CC6.1"}]}`)
			writeWorkspaceFile(t, dir, "data/docs/controls/json/CC6.1_21.json",
				`{"id":"21","reference_id":"CC6.1","name":"Access","framework":"SOC2","description":"`+placeholders+`"}`)
			writeWorkspaceFile(t, dir, "data/docs/evidence_tasks/json/ET-0001_31.json",
				`{"id":"31","reference_id":"ET-0001","name":"Review","description":"`+placeholders+`","collection_interval":"quarter","controls":["21"]}`)

			want, other := placeholders, "Canary"
			if filled {
				// A name is matched exactly, and one that is not set stays.
				want, other = "Canary Example Example {{Organization}} {{unknown}}", "{{organization.name}}"
			}
			check := func(name, out string) {
				out = strings.Join(strings.Fields(out), " ") // long lines are wrapped
				assert.Contains(t, out, want, name)
				assert.NotContains(t, out, other, name)
			}
			check("policy view", mustRun(t, dir, "policy", "view", "POL-0001"))
			check("control view", mustRun(t, dir, "control", "view", "CC6.1"))
			check("evidence view", mustRun(t, dir, "evidence", "view", "ET-0001"))
			mustRun(t, dir, "evidence", "generate", "ET-0001", "--window", "2025-Q4", "--output-dir", "out")
			check("evidence generate", fileTree(t, filepath.Join(dir, "out"))["ET-0001/2025-Q4/.context/assembly-prompt.md"])
			check("tool prompt-assembler", mustRun(t, dir, "tool", "prompt-assembler", "--task-ref", "ET-0001"))
			// These two repeat the task text as stored and fill in the document.
			document := func(name, out string) {
				_, text, found := strings.Cut(out, " Content**: ")
				if !found {
					_, text, found = strings.Cut(out, "**Control Description**: ")
				}
				require.True(t, found, "%s: %s", name, out)
				text, _, _ = strings.Cut(text, "Provide a ")
				check(name, text)
			}
			document("tool policy-summary-generator", mustRun(t, dir, "tool", "policy-summary-generator", "--task-ref", "ET-0001", "--policy-id", "11"))
			document("tool control-summary-generator", mustRun(t, dir, "tool", "control-summary-generator", "--task-ref", "ET-0001", "--control-id", "21"))

			// The Markdown copies of a sync, from a fake Tugboat.
			f, synced := manyWorkspace(t)
			path = filepath.Join(synced, ".grctool.yaml")
			body, err = os.ReadFile(path)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(path, append(body, []byte("\n"+block)...), 0o600))
			serveMany(t, f, 1, placeholders, true)
			requireSync(t, synced)
			copies, err := filepath.Glob(filepath.Join(synced, "data", "docs", "policies", "markdown", "*.md"))
			require.NoError(t, err)
			require.Len(t, copies, 1)
			body, err = os.ReadFile(copies[0])
			require.NoError(t, err)
			check("sync", string(body))
		})
	}
}

// A context outside the data folder is no new evidence, so no event schedule
// runs and writes there after all.
func TestGenerate_OutputDirRaisesNoEvent(t *testing.T) {
	dir := eventWorkspace(t, false, true, "evidence-task-list")
	_, stderr, code := runGrctool(t, dir, "evidence", "generate", "ET-0001", "--output-dir", "out")
	require.Equal(t, 0, code, stderr)
	assert.NotContains(t, stderr, ranOnGenerate)
	_, stderr, code = runGrctool(t, dir, "evidence", "generate", "ET-0001")
	require.Equal(t, 0, code, stderr)
	assert.Equal(t, 1, strings.Count(stderr, ranOnGenerate), stderr)
}
