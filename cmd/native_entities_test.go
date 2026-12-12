// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/grctool/grctool/internal/storage"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// nativeConfig is a provider-free workspace. It carries a dummy tugboat block
// only because config loading still requires one.
const nativeConfig = `
tugboat:
  base_url: "https://tugboat.invalid"
  org_id: "test"
storage:
  data_dir: "__DATA__"
`

func useNativeWorkspace(t *testing.T) (dataDir, cfgPath string) {
	t.Helper()
	dir := t.TempDir()
	dataDir = filepath.Join(dir, "data")
	cfgPath = filepath.Join(dir, ".grctool.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte(strings.ReplaceAll(nativeConfig, "__DATA__", dataDir)), 0o600))
	t.Setenv("HOME", dir)
	// Put back whatever configuration earlier tests left in viper; some tests
	// in this package still depend on it.
	prevSettings, prevFile := viper.AllSettings(), viper.ConfigFileUsed()
	viper.Reset()
	viper.SetConfigFile(cfgPath)
	require.NoError(t, viper.ReadInConfig())
	t.Cleanup(func() {
		viper.Reset()
		if prevFile != "" {
			viper.SetConfigFile(prevFile)
		}
		_ = viper.MergeConfigMap(prevSettings)
	})
	return dataDir, cfgPath
}

func taskFiles(t *testing.T, dataDir string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dataDir, "docs", "evidence_tasks", "json"))
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func seedRequest(t *testing.T) {
	t.Helper()
	out := runTaskCmd(t, newRequestCmd(), "add", "--period", "2026-Q4", "--statement", "Show access reviews")
	require.Contains(t, out, "AR-0001")
}

func runTaskCmd(t *testing.T, root *cobra.Command, args ...string) string {
	t.Helper()
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs(args)
	require.NoError(t, root.Execute(), errOut.String())
	return out.String()
}

func taskAdd(t *testing.T, name string) (ref string, stderr string) {
	t.Helper()
	root := newRequestCmd()
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs([]string{"task", "add", "--for", "AR-0001", "--name", name})
	require.NoError(t, root.Execute(), errOut.String())
	var res struct {
		TaskRef string `json:"task_ref"`
	}
	require.NoError(t, json.Unmarshal(out.Bytes(), &res))
	return res.TaskRef, errOut.String()
}

// G-B2a: `request task add` must not issue a reference a hand-placed file uses.
func TestRequestTaskAdd_SkipsHandPlacedReference(t *testing.T) {
	dataDir, _ := useNativeWorkspace(t)
	seedRequest(t)
	dir := filepath.Join(dataDir, "docs", "evidence_tasks", "json")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ET-0001_999_Hand_placed.json"),
		[]byte(`{"id":"999","reference_id":"ET-0001","name":"Hand placed"}`), 0o644))

	ref, _ := taskAdd(t, "New task")
	assert.Equal(t, "ET-0002", ref)

	ref, _ = taskAdd(t, "Another task")
	assert.Equal(t, "ET-0003", ref)
}

// G-B2a: a file that cannot be parsed still holds the reference in its name.
func TestRequestTaskAdd_UnparseableFileStillHoldsItsReference(t *testing.T) {
	dataDir, _ := useNativeWorkspace(t)
	seedRequest(t)
	dir := filepath.Join(dataDir, "docs", "evidence_tasks", "json")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ET-0001_3_broken.json"), []byte(`{"id":"3",`), 0o644))

	var warn bytes.Buffer
	prev := storage.WarningWriter
	storage.WarningWriter = &warn
	t.Cleanup(func() { storage.WarningWriter = prev })

	ref, _ := taskAdd(t, "New task")
	assert.Equal(t, "ET-0002", ref)
	assert.Contains(t, warn.String(), "ET-0001_3_broken.json")
}

// G-B2a: a rename leaves one file for the task, with the same reference.
func TestRequestTaskEdit_RenameLeavesOneFile(t *testing.T) {
	dataDir, _ := useNativeWorkspace(t)
	seedRequest(t)
	ref, _ := taskAdd(t, "Old name")
	require.Equal(t, "ET-0001", ref)

	runTaskCmd(t, newRequestCmd(), "task", "edit", "ET-0001", "--name", "New name")

	files := taskFiles(t, dataDir)
	require.Len(t, files, 1, "got %v", files)
	assert.Contains(t, files[0], "New_name")
	assert.True(t, strings.HasPrefix(files[0], "ET-0001_"))
}

// runDetailsTool runs the evidence-task-details command body with --task-ref
// and returns what it printed on stdout and the error the process would exit on.
func runDetailsTool(t *testing.T, taskRef string) (string, error) {
	t.Helper()
	initToolRegistry()
	require.NoError(t, evidenceTaskDetailsCmd.Flags().Set("task-ref", taskRef))
	t.Cleanup(func() { _ = evidenceTaskDetailsCmd.Flags().Set("task-ref", "") })

	// Tool commands print through fmt.Println; capture os.Stdout.
	orig := os.Stdout
	r, w, perr := os.Pipe()
	require.NoError(t, perr)
	os.Stdout = w
	defer func() { os.Stdout = orig }()

	err := evidenceTaskDetailsCmd.RunE(evidenceTaskDetailsCmd, nil)
	require.NoError(t, w.Close())
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(r)
	return buf.String(), err
}

// G-B2b: evidence tools accept a native task by its ET reference.
func TestEvidenceTaskDetails_AcceptsNativeTaskByReference(t *testing.T) {
	useNativeWorkspace(t)
	seedRequest(t)
	ref, _ := taskAdd(t, "Native task")
	require.Equal(t, "ET-0001", ref)

	out, err := runDetailsTool(t, "ET-0001")
	require.NoError(t, err, out)
	var res struct {
		OK bool `json:"ok"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &res), out)
	assert.True(t, res.OK, out)
	assert.Contains(t, out, "ET-0001")
}

// G-B2b: a tool result with ok:false exits non-zero.
func TestToolFailureExitsNonZero(t *testing.T) {
	useNativeWorkspace(t)

	out, err := runDetailsTool(t, "ET-9999")
	var res struct {
		OK bool `json:"ok"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &res), out)
	require.False(t, res.OK, out)
	require.Error(t, err)
	assert.Equal(t, ExitPartialFailure, ExitCodeFor(err))
}
