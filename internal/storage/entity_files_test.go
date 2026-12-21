// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newEntityStore(t *testing.T) (*Storage, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := NewStorage(config.StorageConfig{DataDir: dir})
	require.NoError(t, err)
	return st, filepath.Join(dir, "docs", "evidence_tasks", "json")
}

func jsonFiles(t *testing.T, dir string) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, "*"))
	require.NoError(t, err)
	var names []string
	for _, m := range matches {
		names = append(names, filepath.Base(m))
	}
	return names
}

// G-B2a: renaming a task leaves exactly one file.
func TestSaveEvidenceTask_RenameLeavesOneFile(t *testing.T) {
	st, dir := newEntityStore(t)
	task := &domain.EvidenceTask{ID: "local-1", ReferenceID: "ET-0001", Name: "Old name"}
	require.NoError(t, st.SaveEvidenceTask(task))

	task.Name = "New name"
	require.NoError(t, st.SaveEvidenceTask(task))

	assert.Equal(t, []string{"ET-0001_local-1_New_name.json"}, jsonFiles(t, dir))
	all, err := st.GetAllEvidenceTasks()
	require.NoError(t, err)
	require.Len(t, all, 1)
	assert.Equal(t, "New name", all[0].Name)
}

// Another task with the same reference but a different ID is a different
// entity and must not be removed by a rename.
func TestSaveEvidenceTask_RenameKeepsOtherEntities(t *testing.T) {
	st, dir := newEntityStore(t)
	require.NoError(t, st.SaveEvidenceTask(&domain.EvidenceTask{ID: "999", ReferenceID: "ET-0001", Name: "Hand placed"}))
	task := &domain.EvidenceTask{ID: "local-1", ReferenceID: "ET-0002", Name: "A"}
	require.NoError(t, st.SaveEvidenceTask(task))
	task.Name = "B"
	require.NoError(t, st.SaveEvidenceTask(task))

	assert.ElementsMatch(t, []string{"ET-0001_999_Hand_placed.json", "ET-0002_local-1_B.json"}, jsonFiles(t, dir))
}

// G-B2a: a save that fails must not destroy the existing record.
func TestSaveEvidenceTask_FailureKeepsRecord(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("directory permissions do not apply to root")
	}
	st, dir := newEntityStore(t)
	task := &domain.EvidenceTask{ID: "local-1", ReferenceID: "ET-0001", Name: "Old name"}
	require.NoError(t, st.SaveEvidenceTask(task))

	require.NoError(t, os.Chmod(dir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	task.Name = "New name"
	require.Error(t, st.SaveEvidenceTask(task))
	require.NoError(t, os.Chmod(dir, 0o755))

	assert.Equal(t, []string{"ET-0001_local-1_Old_name.json"}, jsonFiles(t, dir))
	got, err := st.GetEvidenceTask("ET-0001")
	require.NoError(t, err)
	assert.Equal(t, "Old name", got.Name)
}

// Policies and controls get the same rename behavior.
func TestSavePolicyAndControl_RenameLeavesOneFile(t *testing.T) {
	st, _ := newEntityStore(t)
	p := &domain.Policy{ID: "local-p", ReferenceID: "P1000", Name: "One"}
	require.NoError(t, st.SavePolicy(p))
	p.Name = "Two"
	require.NoError(t, st.SavePolicy(p))
	policies, err := st.GetAllPolicies()
	require.NoError(t, err)
	assert.Len(t, policies, 1)

	c := &domain.Control{ID: "local-c", ReferenceID: "C1", Name: "One"}
	require.NoError(t, st.SaveControl(c))
	c.Name = "Two"
	require.NoError(t, st.SaveControl(c))
	controls, err := st.GetAllControls()
	require.NoError(t, err)
	assert.Len(t, controls, 1)
}

// G-B2c item 4: an unparseable entity file produces a warning naming the file.
func TestGetAll_WarnsAboutUnparseableFile(t *testing.T) {
	st, dir := newEntityStore(t)
	require.NoError(t, st.SaveEvidenceTask(&domain.EvidenceTask{ID: "1", ReferenceID: "ET-0001", Name: "Good"}))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ET-0009_3_bad.json"),
		[]byte(`{"id":"3","controls":[{"a":1}]}`), 0o644))

	var warn bytes.Buffer
	prev := WarningWriter
	WarningWriter = &warn
	t.Cleanup(func() { WarningWriter = prev })

	tasks, err := st.GetAllEvidenceTasks()
	require.NoError(t, err)
	assert.Len(t, tasks, 1, "the good file still loads")
	assert.Contains(t, warn.String(), "ET-0009_3_bad.json")
	assert.Contains(t, warn.String(), "warning")

	problems, err := st.EvidenceTaskFileProblems()
	require.NoError(t, err)
	require.Len(t, problems, 1)
	assert.Equal(t, "ET-0009", problems[0].ReferenceHint())
}

func TestGetAll_WarnsForPoliciesAndControls(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStorage(config.StorageConfig{DataDir: dir})
	require.NoError(t, err)
	var warn bytes.Buffer
	prev := WarningWriter
	WarningWriter = &warn
	t.Cleanup(func() { WarningWriter = prev })

	for _, sub := range []string{"policies", "controls"} {
		d := filepath.Join(dir, "docs", sub, "json")
		require.NoError(t, os.MkdirAll(d, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(d, "broken-"+sub+".json"), []byte("{not json"), 0o644))
	}
	_, err = st.GetAllPolicies()
	require.NoError(t, err)
	_, err = st.GetAllControls()
	require.NoError(t, err)
	assert.Contains(t, warn.String(), "broken-policies.json")
	assert.Contains(t, warn.String(), "broken-controls.json")
}

// A rename that only changes the case of the name must keep the record, even on
// a case-insensitive file system where both names are one file.
func TestSaveEvidenceTask_CaseOnlyRenameKeepsRecord(t *testing.T) {
	st, dir := newEntityStore(t)
	task := &domain.EvidenceTask{ID: "local-1", ReferenceID: "ET-0001", Name: "Logical Access"}
	require.NoError(t, st.SaveEvidenceTask(task))
	task.Name = "logical access"
	require.NoError(t, st.SaveEvidenceTask(task))

	require.Len(t, jsonFiles(t, dir), 1)
	got, err := st.GetEvidenceTask("ET-0001")
	require.NoError(t, err)
	assert.Equal(t, "logical access", got.Name)
}

// filesUnder lists every regular file under root as a cleaned relative path.
func filesUnder(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	require.NoError(t, filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() {
			rel, relErr := filepath.Rel(root, path)
			if relErr != nil {
				return relErr
			}
			files = append(files, rel)
		}
		return nil
	}))
	sort.Strings(files)
	return files
}

// Security triage finding 1: an ID containing "..", a separator, or an absolute
// path must not write JSON outside its collection (or the data directory), and
// the collections must stay consistent. Valid IDs keep saving as before.
func TestSaveRejectsUnsafeEntityIDs(t *testing.T) {
	tests := map[string]struct {
		kind        string // "policy", "control", or "task"
		referenceID string
		id          string
		wantErr     bool
	}{
		"control ID traverses above the data dir": {kind: "control", referenceID: "AC-0001", id: "sheetABC#" + strings.Repeat("../", 6) + "outside", wantErr: true},
		"task reference ID traverses":             {kind: "task", referenceID: strings.Repeat("../", 4) + "etref", id: "ET1", wantErr: true},
		"single parent step in ID":                {kind: "policy", referenceID: "P-0001", id: "../sneak", wantErr: true},
		"slash inside policy ID":                  {kind: "policy", referenceID: "P-0001", id: "nested/id", wantErr: true},
		"absolute path as task ID":                {kind: "task", referenceID: "ET-0001", id: "/tmp/evil", wantErr: true},
		"dot-dot as reference ID":                 {kind: "control", referenceID: "..", id: "AC1", wantErr: true},
		"dot-prefixed reference ID":               {kind: "task", referenceID: "./ET-0001", id: "999", wantErr: true},
		"valid IDs still save":                    {kind: "task", referenceID: "ET-0001", id: "999"},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			dataDir := filepath.Join(root, "data")
			st, err := NewStorage(config.StorageConfig{DataDir: dataDir})
			require.NoError(t, err)
			before := filesUnder(t, root)

			var saveErr error
			switch tt.kind {
			case "policy":
				saveErr = st.SavePolicy(&domain.Policy{ID: tt.id, ReferenceID: tt.referenceID, Name: "N"})
			case "control":
				saveErr = st.SaveControl(&domain.Control{ID: tt.id, ReferenceID: tt.referenceID, Name: "N"})
			case "task":
				saveErr = st.SaveEvidenceTask(&domain.EvidenceTask{ID: tt.id, ReferenceID: tt.referenceID, Name: "N"})
			default:
				t.Fatalf("unknown kind %q", tt.kind)
			}

			if tt.wantErr {
				require.Error(t, saveErr)
				assert.Equal(t, before, filesUnder(t, root), "no file may be written anywhere under the storage root")
				switch tt.kind {
				case "policy":
					all, err := st.GetAllPolicies()
					require.NoError(t, err)
					assert.Empty(t, all)
				case "control":
					all, err := st.GetAllControls()
					require.NoError(t, err)
					assert.Empty(t, all)
				case "task":
					all, err := st.GetAllEvidenceTasks()
					require.NoError(t, err)
					assert.Empty(t, all)
				}
				return
			}

			require.NoError(t, saveErr)
			after := filesUnder(t, root)
			require.Len(t, after, len(before)+1)
			assert.Contains(t, after, filepath.Join("data", "docs", "evidence_tasks", "json", "ET-0001_999_N.json"))
		})
	}
}
