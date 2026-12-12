// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func runCreate(t *testing.T, parent *cobra.Command, args ...string) (string, string, error) {
	t.Helper()
	// Flags persist between Execute calls on the shared commands; reset them.
	for _, sub := range parent.Commands() {
		sub.Flags().VisitAll(func(f *pflag.Flag) {
			// Set appends to a list flag, so a list is emptied instead.
			if list, ok := f.Value.(pflag.SliceValue); ok {
				_ = list.Replace(nil)
			} else {
				_ = f.Value.Set(f.DefValue)
			}
			f.Changed = false
		})
	}
	var out, errOut bytes.Buffer
	rootCmd.SetOut(&out)
	rootCmd.SetErr(&errOut)
	rootCmd.SetArgs(append([]string{parent.Name()}, args...))
	t.Cleanup(func() { rootCmd.SetOut(nil); rootCmd.SetErr(nil); rootCmd.SetArgs(nil) })
	err := rootCmd.Execute()
	return out.String(), errOut.String(), err
}

func writeEntries(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "in.json")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
	return path
}

func entityFiles(t *testing.T, dataDir, kind string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dataDir, "docs", kind, "json"))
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

func decodeResults(t *testing.T, out string) []entityResult {
	t.Helper()
	var res []entityResult
	require.NoError(t, json.Unmarshal([]byte(out), &res), out)
	return res
}

func TestPolicyAdd_AllocatesPOLReferences(t *testing.T) {
	dataDir, _ := useNativeWorkspace(t)
	content := filepath.Join(t.TempDir(), "p.md")
	require.NoError(t, os.WriteFile(content, []byte("# Access\nBody"), 0o644))

	out, _, err := runCreate(t, policyCmd, "add", "--name", "Access Control", "--content-file", content)
	require.NoError(t, err)
	res := decodeResults(t, out)
	require.Len(t, res, 1)
	assert.Equal(t, "POL-0001", res[0].ReferenceID)
	assert.Equal(t, "created", res[0].Action)

	out, _, err = runCreate(t, policyCmd, "add", "--name", "Second")
	require.NoError(t, err)
	assert.Equal(t, "POL-0002", decodeResults(t, out)[0].ReferenceID)
	assert.Len(t, entityFiles(t, dataDir, "policies"), 2)
}

func TestPolicyAdd_SkipsHandPlacedAndRejectsTakenRef(t *testing.T) {
	dataDir, _ := useNativeWorkspace(t)
	dir := filepath.Join(dataDir, "docs", "policies", "json")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "POL-0001_77_Hand.json"),
		[]byte(`{"id":"77","reference_id":"POL-0001","name":"Hand"}`), 0o644))

	out, _, err := runCreate(t, policyCmd, "add", "--name", "New")
	require.NoError(t, err)
	assert.Equal(t, "POL-0002", decodeResults(t, out)[0].ReferenceID)

	_, _, err = runCreate(t, policyCmd, "add", "--name", "Clash", "--ref", "POL-0001")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already belongs to 77")
	assert.Len(t, entityFiles(t, dataDir, "policies"), 2, "the rejected add wrote nothing")
}

func TestPolicyImport_AllocatesKeepsAndIsIdempotent(t *testing.T) {
	dataDir, _ := useNativeWorkspace(t)
	file := writeEntries(t, `[
	  {"name":"No reference","framework":"SOC2"},
	  {"id":"ext-9","reference_id":"POL-0007","name":"Has reference"}
	]`)
	out, _, err := runCreate(t, policyCmd, "import", file)
	require.NoError(t, err)
	res := decodeResults(t, out)
	require.Len(t, res, 2)
	assert.Equal(t, "POL-0001", res[0].ReferenceID)
	assert.Equal(t, "POL-0007", res[1].ReferenceID)

	// Re-import: same entities, updated, no duplicates, same references.
	out, _, err = runCreate(t, policyCmd, "import", file)
	require.NoError(t, err)
	again := decodeResults(t, out)
	assert.Equal(t, "updated", again[0].Action)
	assert.Equal(t, "updated", again[1].Action)
	assert.Equal(t, res[0].ReferenceID, again[0].ReferenceID)
	assert.Equal(t, res[0].ID, again[0].ID)
	assert.Len(t, entityFiles(t, dataDir, "policies"), 2)
}

func TestPolicyImport_RejectsAllOrNothing(t *testing.T) {
	dataDir, _ := useNativeWorkspace(t)
	_, _, err := runCreate(t, policyCmd, "add", "--name", "Existing")
	require.NoError(t, err) // POL-0001

	file := writeEntries(t, `[
	  {"name":"Good one"},
	  {"id":"other","reference_id":"POL-0001","name":"Steals a reference"},
	  {"reference_id":"nonsense","name":"Malformed reference"},
	  {"reference_id":"POL-0005"}
	]`)
	_, _, err = runCreate(t, policyCmd, "import", file)
	require.Error(t, err)
	msg := err.Error()
	assert.Contains(t, msg, "3 of 4")
	assert.Contains(t, msg, "entry 2 (Steals a reference): reference POL-0001 already belongs to")
	assert.Contains(t, msg, `entry 3 (Malformed reference): reference "nonsense" is not valid`)
	assert.Contains(t, msg, "entry 4: name is required")
	assert.Len(t, entityFiles(t, dataDir, "policies"), 1, "nothing from the rejected import was written")
}

func TestPolicyImport_RejectsMarkdownAndDuplicateEntries(t *testing.T) {
	useNativeWorkspace(t)
	_, _, err := runCreate(t, policyCmd, "import", writeEntries(t, "# A policy\ntext"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Markdown is not imported")

	_, _, err = runCreate(t, policyCmd, "import", writeEntries(t, `[{"name":"Same"},{"name":"same"}]`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "same entity as entry 1")
}

func TestControlAdd_RequiresFrameworkReference(t *testing.T) {
	dataDir, _ := useNativeWorkspace(t)
	_, _, err := runCreate(t, controlCmd, "add", "--name", "No ref")
	require.Error(t, err, "--ref is required")

	_, _, err = runCreate(t, controlCmd, "add", "--name", "Bad", "--ref", "whatever 1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is not a framework code")

	out, _, err := runCreate(t, controlCmd, "add", "--name", "Logical access", "--ref", "CC6.1")
	require.NoError(t, err)
	assert.Equal(t, "CC6.1", decodeResults(t, out)[0].ReferenceID)

	_, _, err = runCreate(t, controlCmd, "add", "--name", "Other", "--ref", "CC6.1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already belongs to")
	assert.Len(t, entityFiles(t, dataDir, "controls"), 1)
}

func TestControlImport_NoReferenceRejectedNoCNumbers(t *testing.T) {
	dataDir, _ := useNativeWorkspace(t)
	file := writeEntries(t, `[{"reference_id":"CC1.1","name":"First"},{"name":"No reference"}]`)
	_, _, err := runCreate(t, controlCmd, "import", file)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "entry 2 (No reference): reference_id is required")
	assert.Empty(t, entityFiles(t, dataDir, "controls"))

	ok := writeEntries(t, `{"reference_id":"CC1.1","name":"First"}`)
	out, _, err := runCreate(t, controlCmd, "import", ok)
	require.NoError(t, err)
	first := decodeResults(t, out)[0]
	assert.Equal(t, "CC1.1", first.ReferenceID)

	out, _, err = runCreate(t, controlCmd, "import", ok)
	require.NoError(t, err)
	assert.Equal(t, "updated", decodeResults(t, out)[0].Action)
	assert.Equal(t, first.ID, decodeResults(t, out)[0].ID)
	assert.Len(t, entityFiles(t, dataDir, "controls"), 1)
}

// A different entity cannot take a control reference that is already used.
func TestControlImport_ReferenceOfDifferentEntityRejected(t *testing.T) {
	useNativeWorkspace(t)
	_, _, err := runCreate(t, controlCmd, "import", writeEntries(t, `{"id":"a","reference_id":"AC1","name":"One"}`))
	require.NoError(t, err)
	_, _, err = runCreate(t, controlCmd, "import", writeEntries(t, `{"id":"b","reference_id":"AC1","name":"Two"}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reference AC1 already belongs to a")
	// Same id, different reference: references do not change.
	_, _, err = runCreate(t, controlCmd, "import", writeEntries(t, `{"id":"a","reference_id":"AC2","name":"One"}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not change")
}
