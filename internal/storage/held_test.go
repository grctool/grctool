// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
)

// awkwardStore holds records that answer to each other's names, two files of
// one record, and a file that does not load.
func awkwardStore(t *testing.T) (*Storage, string) {
	t.Helper()
	dir := t.TempDir()
	store, err := NewStorage(config.StorageConfig{DataDir: dir})
	require.NoError(t, err)
	for kind, files := range map[string]map[string]string{
		"policies": {
			"POL-0001_1_A":   `{"id":"1","reference_id":"POL-0001","name":"A"}`,
			"POL-0001_1_Old": `{"id":"1","reference_id":"POL-0001","name":"Old"}`,
			"POL-0002_2_B":   `{"id":"2","reference_id":"1","name":"B"}`,
			"POL-0003_3_C":   `{"id":"3","reference_id":"POL-001","name":"C","external_ids":{"x":"2"}}`,
			"none":           `{"name":"no id"}`,
		},
		"controls": {
			"AC-1_1_A":  `{"id":"1","reference_id":"AC-1","name":"A","external_ids":{"t":"99"}}`,
			"AC1_2_B":   `{"id":"2","reference_id":"AC1","name":"B"}`,
			"CC1.1_3_C": `{"id":"3","reference_id":"CC1.1","name":"C"}`,
			"CC1.1":     `{"id":"CC1.1","reference_id":"C9","name":"D"}`,
			"broken":    `{"id":"1",`,
		},
		"evidence_tasks": {
			"ET-0001_1_A": `{"id":"1","reference_id":"ET-0001","name":"A"}`,
			"ET-0001_2_B": `{"id":"2","reference_id":"et 1","name":"B","external_ids":{"t":"77"}}`,
			"ET-0003_3_C": `{"id":"3","reference_id":"ET-0003","name":"C","external_ids":{"t":"2","u":"77"}}`,
			"ET-0004_4_D": `{"id":"ET-0003","reference_id":"ET-0004","name":"D"}`,
		},
	} {
		folder := filepath.Join(dir, "docs", kind, "json")
		require.NoError(t, os.MkdirAll(folder, 0o700))
		for name, body := range files {
			require.NoError(t, os.WriteFile(filepath.Join(folder, name+".json"), []byte(body), 0o600))
		}
	}
	return store, dir
}

func found[T any](record *T, err error) string {
	if err != nil {
		return "error: " + err.Error()
	}
	body, _ := json.Marshal(record)
	return string(body)
}

func TestHold_FindsWhatTheWholeCollectionGives(t *testing.T) {
	store, _ := awkwardStore(t)
	asked := []string{"", " ", "1", " 1 ", "2", "3", "99", "77", "POL-0001", "POL-001", "POL_001", "pol-0001", "POL-1",
		"AC-1", "AC1", "AC-01", "CC1.1", "CC1_1", "CC-1.1", "C9", "ET-0001", "ET1", "et 1", "ET-3", "ET-0003", "ET-9", "none", "broken"}
	answers := func() map[string]string {
		out := map[string]string{}
		for _, id := range asked {
			out["policy "+id] = found(store.GetPolicy(id))
			out["control "+id] = found(store.GetControl(id))
			out["task "+id] = found(store.GetEvidenceTask(id))
			task := &domain.EvidenceTask{Controls: []string{id, "CC-01.1"}}
			require.NoError(t, store.ApplyTaskLinkEdit(task, &LinkEdit{Added: []string{"2"}, Removed: []string{id}}))
			out["links "+id] = found(task, nil)
			policy := &domain.Policy{Controls: []domain.Control{{ID: "99"}, {ReferenceID: "AC-01"}}}
			require.NoError(t, store.ApplyPolicyLinkEdit(policy, &LinkEdit{Added: []string{"3"}, Removed: []string{id}}))
			out["policy links "+id] = found(policy, nil)
		}
		return out
	}
	want := answers()

	release := store.Hold()
	before := store.CollectionReads()
	got := answers()
	assert.Equal(t, int64(3), store.CollectionReads()-before)
	release()

	assert.Equal(t, want, got)
	before = store.CollectionReads()
	_ = found(store.GetPolicy("1"))
	assert.Equal(t, int64(1), store.CollectionReads()-before, "no index is used after the release")
}

// The same saves leave the same files.
func TestHold_SavesAsWithout(t *testing.T) {
	result := func(hold bool) map[string]string {
		store, dir := awkwardStore(t)
		if hold {
			defer store.Hold()()
		}
		for round := range 2 {
			for i := range 4 {
				id := fmt.Sprint(i)
				require.NoError(t, store.SavePolicy(&domain.Policy{ID: id, ReferenceID: "POL-000" + id, Name: fmt.Sprint("renamed ", round)}))
				require.NoError(t, store.SaveControl(&domain.Control{ID: id, ReferenceID: "AC" + id, Name: strings.Repeat("x", round+1)}))
				require.NoError(t, store.SaveEvidenceTask(&domain.EvidenceTask{ID: id, ReferenceID: "ET-000" + id, Name: fmt.Sprint(round)}))
				task, err := store.GetEvidenceTask("ET-" + id)
				require.NoError(t, err)
				require.Equal(t, fmt.Sprint(round), task.Name)
			}
		}
		files := map[string]string{}
		paths, err := filepath.Glob(filepath.Join(dir, "docs", "*", "json", "*"))
		require.NoError(t, err)
		for _, path := range paths {
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			rel, err := filepath.Rel(dir, path)
			require.NoError(t, err)
			files[rel] = string(data)
		}
		return files
	}
	want := result(false)
	require.NotEmpty(t, want)
	assert.Equal(t, want, result(true))
}

func TestHold_SeesAFileThatWasEditedOrMoved(t *testing.T) {
	store, dir := awkwardStore(t)
	defer store.Hold()()
	_, err := store.GetEvidenceTask("1")
	require.NoError(t, err)
	folder := filepath.Join(dir, "docs", "evidence_tasks", "json")
	require.NoError(t, os.WriteFile(filepath.Join(folder, "ET-0001_1_A.json"), []byte(`{"id":"1","reference_id":"ET-0001","name":"edited"}`), 0o600))
	require.NoError(t, os.Rename(filepath.Join(folder, "ET-0003_3_C.json"), filepath.Join(folder, "mine.json")))

	task, err := store.GetEvidenceTask("1")
	require.NoError(t, err)
	assert.Equal(t, "edited", task.Name)
	task, err = store.GetEvidenceTask("3")
	require.NoError(t, err)
	assert.Equal(t, "C", task.Name)
	require.NoError(t, store.SaveEvidenceTask(task))
	assert.NoFileExists(t, filepath.Join(folder, "mine.json"))
}
