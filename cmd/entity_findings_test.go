// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func place(t *testing.T, dataDir, kind, name, body string) {
	t.Helper()
	dir := filepath.Join(dataDir, "docs", kind, "json")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644))
}

func addPolicy(t *testing.T, name string, extra ...string) (entityResult, error) {
	t.Helper()
	out, _, err := runCreate(t, policyCmd, append([]string{"add", "--name", name}, extra...)...)
	if err != nil {
		return entityResult{}, err
	}
	return decodeResults(t, out)[0], nil
}

func addControl(t *testing.T, name, ref string) (entityResult, error) {
	t.Helper()
	out, _, err := runCreate(t, controlCmd, "add", "--name", name, "--ref", ref)
	if err != nil {
		return entityResult{}, err
	}
	return decodeResults(t, out)[0], nil
}

// Finding 2: a file with a reference and no id still holds its reference.
func TestPolicyAdd_FileWithoutIDHoldsItsReference(t *testing.T) {
	dataDir, _ := useNativeWorkspace(t)
	place(t, dataDir, "policies", "POL-0001_hand_Hand.json", `{"reference_id":"POL-0001","name":"Hand"}`)
	res, err := addPolicy(t, "Next")
	require.NoError(t, err)
	assert.Equal(t, "POL-0002", res.ReferenceID)
}

func TestRequestTaskAdd_FileWithoutIDHoldsItsReference(t *testing.T) {
	dataDir, _ := useNativeWorkspace(t)
	seedRequest(t)
	place(t, dataDir, "evidence_tasks", "ET-0001_hand_Hand.json", `{"reference_id":"ET-0001","name":"Hand"}`)
	ref, _ := taskAdd(t, "New")
	assert.Equal(t, "ET-0002", ref)
}

// Finding 3: references differing only by case are one reference.
func TestReferences_CaseInsensitive(t *testing.T) {
	dataDir, _ := useNativeWorkspace(t)
	place(t, dataDir, "policies", "pol-0001_hand_Hand.json", `{"id":"hand","reference_id":"pol-0001","name":"Hand"}`)
	res, err := addPolicy(t, "Next")
	require.NoError(t, err)
	assert.Equal(t, "POL-0002", res.ReferenceID)

	_, err = addPolicy(t, "Claims lower", "--ref", "POL-0001")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already belongs to hand")

	place(t, dataDir, "controls", "cc6.1_hand_Hand.json", `{"id":"hand","reference_id":"cc6.1","name":"Hand"}`)
	_, err = addControl(t, "Next", "CC6.1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already belongs to hand")
}

func TestRequestTaskAdd_LowerCaseLedgerRowHoldsReference(t *testing.T) {
	dataDir, _ := useNativeWorkspace(t)
	seedRequest(t)
	require.NoError(t, os.MkdirAll(filepath.Join(dataDir, "docs"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, "docs", "evidence_task_registry.csv"),
		[]byte("task_id,reference,name,framework,status,retired\nold,et-0001,Old,,,false\n"), 0o644))
	ref, _ := taskAdd(t, "New")
	assert.Equal(t, "ET-0002", ref)
}

// Finding 4: an unreadable file with no underscore still names a reference.
func TestPolicyAdd_UnreadableFileWithoutUnderscore(t *testing.T) {
	dataDir, _ := useNativeWorkspace(t)
	place(t, dataDir, "policies", "POL-0001.json", `{broken`)
	res, err := addPolicy(t, "Next")
	require.NoError(t, err)
	assert.Equal(t, "POL-0002", res.ReferenceID)
}

func TestRequestTaskAdd_UnreadableFileWithoutUnderscore(t *testing.T) {
	dataDir, _ := useNativeWorkspace(t)
	seedRequest(t)
	place(t, dataDir, "evidence_tasks", "ET-0001.json", `{broken`)
	ref, _ := taskAdd(t, "New")
	assert.Equal(t, "ET-0002", ref)
}

// Finding 5: the file name holds a reference even when the body says another.
func TestPolicyAdd_FileNameReferenceIsReserved(t *testing.T) {
	dataDir, _ := useNativeWorkspace(t)
	place(t, dataDir, "policies", "POL-0005_hand_Hand.json", `{"id":"hand","reference_id":"POL-0002","name":"Hand"}`)
	var got []string
	for i := 0; i < 5; i++ {
		res, err := addPolicy(t, "P"+string(rune('a'+i)))
		require.NoError(t, err)
		got = append(got, res.ReferenceID)
	}
	assert.NotContains(t, got, "POL-0005")
	assert.NotContains(t, got, "POL-0002")
	assert.Len(t, uniq(got), 5)
}

func uniq(in []string) map[string]bool {
	m := map[string]bool{}
	for _, s := range in {
		m[s] = true
	}
	return m
}

// Finding 6: one control per structural reference; annex and NIST forms; C<n>.
func TestControlAdd_ReferenceForms(t *testing.T) {
	_, _ = useNativeWorkspace(t)
	first, err := addControl(t, "Logical access", "CC-06.1")
	require.NoError(t, err)
	assert.Equal(t, "CC-06.1", first.ReferenceID, "the spelling typed is stored")

	for _, same := range []string{"CC6.1", "CC-6.1", "cc6.1", "CC-06.1"} {
		_, err := addControl(t, "Dup "+same, same)
		require.Error(t, err, same)
		assert.Contains(t, err.Error(), "already belongs to", same)
	}

	for _, distinct := range []string{"CC6.10", "AC-2", "AC-2(1)", "AC-2(10)", "A.5.1", "A.5.10"} {
		_, err := addControl(t, "Control "+distinct, distinct)
		require.NoError(t, err, distinct)
	}

	for _, bad := range []string{"C1", "c7", "C-3"} {
		_, err := addControl(t, "Sync series "+bad, bad)
		require.Error(t, err, bad)
		assert.Contains(t, err.Error(), "C<n> series, which provider sync issues")
	}
}

func TestPolicyAdd_CaseInsensitiveLegacyReference(t *testing.T) {
	_, _ = useNativeWorkspace(t)
	res, err := addPolicy(t, "Master derived", "--ref", "P36")
	require.NoError(t, err)
	assert.Equal(t, "P36", res.ReferenceID)
	_, err = addPolicy(t, "Again", "--ref", "p36")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already belongs to")
}

// Finding 9: an id-less import matches a stored entity by normalized name.
func TestPolicyImport_MatchesAddedPolicyByName(t *testing.T) {
	dataDir, _ := useNativeWorkspace(t)
	added, err := addPolicy(t, "Same Name")
	require.NoError(t, err)

	out, _, err := runCreate(t, policyCmd, "import", writeEntries(t, `[{"name":"same  name.","description":"updated"}]`))
	require.NoError(t, err)
	res := decodeResults(t, out)[0]
	assert.Equal(t, "updated", res.Action)
	assert.Equal(t, added.ID, res.ID)
	assert.Equal(t, added.ReferenceID, res.ReferenceID)
	assert.Len(t, entityFiles(t, dataDir, "policies"), 1)
}

func TestPolicyImport_AmbiguousNameAsksForID(t *testing.T) {
	dataDir, _ := useNativeWorkspace(t)
	_, err := addPolicy(t, "Twin")
	require.NoError(t, err)
	_, err = addPolicy(t, "twin")
	require.NoError(t, err)

	_, _, err = runCreate(t, policyCmd, "import", writeEntries(t, `[{"name":"TWIN"}]`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "2 stored policies have this name")
	assert.Contains(t, err.Error(), `add an "id"`)
	assert.Len(t, entityFiles(t, dataDir, "policies"), 2)
}

func TestControlImport_MatchesAddedControlByName(t *testing.T) {
	dataDir, _ := useNativeWorkspace(t)
	added, err := addControl(t, "Logical Access", "CC6.1")
	require.NoError(t, err)

	out, _, err := runCreate(t, controlCmd, "import", writeEntries(t, `[{"name":"logical access","reference_id":"CC-06.1","description":"x"}]`))
	require.NoError(t, err)
	res := decodeResults(t, out)[0]
	assert.Equal(t, "updated", res.Action)
	assert.Equal(t, added.ID, res.ID)
	assert.Equal(t, "CC6.1", res.ReferenceID, "stored spelling is kept")
	assert.Len(t, entityFiles(t, dataDir, "controls"), 1)
}

// Finding 7: the clash warning says the claim was rejected and names the file.
func TestRequestTaskAdd_ClashWarningNamesTheFile(t *testing.T) {
	dataDir, _ := useNativeWorkspace(t)
	seedRequest(t)
	place(t, dataDir, "evidence_tasks", "ET-0001_a_A.json", `{"id":"a","reference_id":"ET-0001","name":"A"}`)
	place(t, dataDir, "evidence_tasks", "ET-0001_b_B.json", `{"id":"b","reference_id":"ET-0001","name":"B"}`)
	before, err := os.ReadFile(filepath.Join(dataDir, "docs", "evidence_tasks", "json", "ET-0001_b_B.json"))
	require.NoError(t, err)

	ref, warn := taskAdd(t, "New")
	assert.Equal(t, "ET-0002", ref)
	assert.Contains(t, warn, "ET-0001_b_B.json")
	assert.Contains(t, warn, "claim was rejected")
	assert.Contains(t, warn, "file was not changed")
	assert.NotContains(t, warn, "bound to")

	after, err := os.ReadFile(filepath.Join(dataDir, "docs", "evidence_tasks", "json", "ET-0001_b_B.json"))
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after))
}
