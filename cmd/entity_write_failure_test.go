// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func ledgerRows(t *testing.T, dataDir, file string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dataDir, "docs", file))
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) <= 1 {
		return nil
	}
	return lines[1:]
}

// Review 2, unconfirmed suspicion 1: import is documented as all or nothing. A
// write that fails after validation (here a read-only directory) used to leave
// the ledger rows behind with no file: references burned, and `policy add`
// numbering with a gap. It now puts everything back and says so.
func TestPolicyImport_ReadOnlyDirectoryLeavesNothingBehind(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dataDir, _ := useNativeWorkspace(t)
	jsonDir := filepath.Join(dataDir, "docs", "policies", "json")
	require.NoError(t, os.MkdirAll(jsonDir, 0o755))
	require.NoError(t, os.Chmod(jsonDir, 0o555))
	t.Cleanup(func() { _ = os.Chmod(jsonDir, 0o755) })

	in := writeEntries(t, `[{"name":"Alpha"},{"name":"Beta"}]`)
	_, _, err := runCreate(t, policyCmd, "import", in)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nothing was changed")
	assert.Empty(t, ledgerRows(t, dataDir, "policy_registry.csv"), "ledger rows were left behind")
	assert.Empty(t, entityFiles(t, dataDir, "policies"))

	// Once the directory is writable the same command succeeds from POL-0001.
	require.NoError(t, os.Chmod(jsonDir, 0o755))
	out, _, err := runCreate(t, policyCmd, "import", in)
	require.NoError(t, err)
	res := decodeResults(t, out)
	require.Len(t, res, 2)
	assert.Equal(t, "POL-0001", res[0].ReferenceID)
	assert.Equal(t, "POL-0002", res[1].ReferenceID)
}

// A failure after some files were written, and over a stored record that the
// import updates: the written file goes, the updated file returns to its old text.
func TestPolicyImport_FailureMidWriteRestoresFilesAndLedger(t *testing.T) {
	dataDir, _ := useNativeWorkspace(t)
	first, err := addPolicy(t, "Gamma", "--description", "original text")
	require.NoError(t, err)
	beforeFiles := entityFiles(t, dataDir, "policies")
	require.Len(t, beforeFiles, 1)
	gammaPath := filepath.Join(dataDir, "docs", "policies", "json", beforeFiles[0])
	gammaBefore, err := os.ReadFile(gammaPath)
	require.NoError(t, err)
	ledgerBefore := ledgerRows(t, dataDir, "policy_registry.csv")

	// Block the temporary file the third entry is written through with a directory.
	blocked := filepath.Join(dataDir, "docs", "policies", "json",
		fmt.Sprintf("POL-0003_%s_Beta.json.tmp", "local-"+entityHash("policy", normalizeName("Beta"))))
	require.NoError(t, os.MkdirAll(blocked, 0o755))
	defer os.RemoveAll(blocked)

	in := writeEntries(t, fmt.Sprintf(`[
		{"id":%q,"name":"Gamma","description":"changed text"},
		{"name":"Alpha"},
		{"name":"Beta"}]`, first.ID))
	_, _, err = runCreate(t, policyCmd, "import", in)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nothing was changed")

	gammaAfter, err := os.ReadFile(gammaPath)
	require.NoError(t, err)
	assert.Equal(t, string(gammaBefore), string(gammaAfter), "the updated record was not restored")
	assert.Equal(t, ledgerBefore, ledgerRows(t, dataDir, "policy_registry.csv"), "ledger rows were left behind")
	var names []string
	for _, n := range entityFiles(t, dataDir, "policies") {
		if !strings.Contains(n, "Beta") {
			names = append(names, n)
		}
	}
	assert.Equal(t, beforeFiles, names, "a file written before the failure was left behind")
}

// When the undo itself cannot run, the second run of the same command finishes
// the import: the stored rows are matched by id, name or reference.
func TestPolicyImport_RerunAfterPartialWriteFinishesWithoutDuplicates(t *testing.T) {
	dataDir, _ := useNativeWorkspace(t)
	in := writeEntries(t, `[{"name":"Alpha"},{"name":"Beta"}]`)
	_, _, err := runCreate(t, policyCmd, "import", in)
	require.NoError(t, err)
	// State left by a failed write whose undo also failed: ledger rows exist,
	// the second file does not.
	for _, n := range entityFiles(t, dataDir, "policies") {
		if strings.Contains(n, "Beta") {
			require.NoError(t, os.Remove(filepath.Join(dataDir, "docs", "policies", "json", n)))
		}
	}
	out, _, err := runCreate(t, policyCmd, "import", in)
	require.NoError(t, err)
	res := decodeResults(t, out)
	require.Len(t, res, 2)
	assert.Equal(t, "POL-0001", res[0].ReferenceID)
	assert.Equal(t, "POL-0002", res[1].ReferenceID)
	assert.Len(t, entityFiles(t, dataDir, "policies"), 2)
	assert.Len(t, ledgerRows(t, dataDir, "policy_registry.csv"), 2)
}
