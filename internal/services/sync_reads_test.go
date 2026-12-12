// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package services

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/storage"
	"github.com/grctool/grctool/internal/testhelpers"
)

// How often a full sync reads a collection does not depend on how many records
// it stores or on how many of them a person has linked.
func TestSyncAll_ReadsEachCollectionAFixedNumberOfTimes(t *testing.T) {
	reads := func(count int) (perRun []int64) {
		stub := testhelpers.NewStubDataProvider("prov")
		for i := range count {
			id := fmt.Sprint(1000 + i)
			control := domain.Control{ID: id, Name: "Control " + id}
			stub.Policies[id] = providerPolicy(id, "Policy "+id)
			stub.Controls[id] = &control
			stub.Tasks[id] = &domain.EvidenceTask{ID: id, Name: "Task " + id, Controls: []string{id},
				RelatedControls: []domain.Control{control}, Answered: map[string]bool{"controls": true}}
		}
		svc, store := syncService(t, t.TempDir(), stub)
		for run := range 3 {
			if run == 2 {
				var edits storage.LinkEdits
				for id := range stub.Tasks {
					storage.EditFor(&edits.Tasks, id).Set("1001", true)
					storage.EditFor(&edits.Policies, id).Set("1002", true)
				}
				require.NoError(t, store.SaveLinkEdits(edits))
			}
			before := store.CollectionReads()
			result, err := svc.SyncAll(context.Background(), SyncOptions{Policies: true, Controls: true, Evidence: true})
			require.NoError(t, err)
			require.Empty(t, result.Errors)
			require.Equal(t, count, result.EvidenceTasks.Synced)
			perRun = append(perRun, store.CollectionReads()-before)
		}
		tasks, err := store.GetAllEvidenceTasks()
		require.NoError(t, err)
		require.Len(t, tasks, count)
		for _, task := range tasks {
			require.Contains(t, task.Controls, "1001")
		}
		return perRun
	}
	few := reads(5)
	assert.Equal(t, few, reads(60))
	for _, n := range few {
		assert.LessOrEqual(t, n, int64(15)) // three locked steps, each with one scan for references
	}
	t.Log(few)
}
