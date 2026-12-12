// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package sync

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/storage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// countingStore counts how often a whole collection is loaded.
type countingStore struct {
	*storage.Storage
	loads int
}

func (s *countingStore) GetAllPolicies() ([]domain.Policy, error) {
	s.loads++
	return s.Storage.GetAllPolicies()
}

func (s *countingStore) GetPolicy(id string) (*domain.Policy, error) {
	s.loads++
	return s.Storage.GetPolicy(id)
}

func (s *countingStore) GetPolicyByExternalID(provider, id string) (*domain.Policy, error) {
	s.loads++
	return s.Storage.GetPolicyByExternalID(provider, id)
}

func (s *countingStore) RecordFiles(kind string) ([]any, []string, []string, error) {
	if kind == "policy" {
		s.loads++
	}
	return s.Storage.RecordFiles(kind)
}

func TestUnchangedRecordsLoadTheCollectionOnce(t *testing.T) {
	s := newTextSync(t, false)
	s.p.records = map[string]map[string]string{}
	require.NoError(t, s.storage.SavePolicy(&domain.Policy{ID: "P1", ReferenceID: "POL-0001", Name: "Access", Content: "x"}))
	for i := 2; i <= 30; i++ {
		require.NoError(t, s.storage.SavePolicy(&domain.Policy{ID: fmt.Sprintf("P%d", i),
			ReferenceID: fmt.Sprintf("POL-%04d", i), Name: fmt.Sprintf("Policy %d", i), Content: "x"}))
	}
	require.Empty(t, s.run().Errors)
	require.Len(t, s.p.records, 30)

	store := &countingStore{Storage: s.storage}
	s.o.storage = store
	result, err := s.o.SyncProvider(context.Background(), "fake", time.Time{})

	require.NoError(t, err)
	require.Empty(t, result.Errors)
	assert.Equal(t, 1, store.loads)
}

// An edit made while the run is going is seen before anything is sent.
func TestAnEditDuringTheRunIsNotSentOver(t *testing.T) {
	s := newTextSync(t, false)
	s.p.records = map[string]map[string]string{}
	require.NoError(t, s.storage.SavePolicy(&domain.Policy{ID: "P1", ReferenceID: "POL-0001", Name: "Access", Content: "x"}))
	require.Empty(t, s.run().Errors)
	s.edit("first edit")
	// The first read is the listing; the second follows the load of the file.
	reads := 0
	s.p.onRead = func() {
		if reads++; reads == 2 {
			s.edit("second edit")
		}
	}
	writes := len(s.p.writes)

	result := s.outbound()

	assert.Contains(t, fmt.Sprint(result.Notes), "changed locally during the sync")
	assert.Len(t, s.p.writes, writes)
	assert.Equal(t, "second edit", s.local().Content)
}
