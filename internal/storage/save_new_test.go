// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/events"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type countingFiles struct {
	*FileStorage
	loads, lists, saves int
}

func (f *countingFiles) Load(collection, id string, target any) error {
	f.loads++
	return f.FileStorage.Load(collection, id, target)
}

func (f *countingFiles) List(collection string) ([]string, error) {
	f.lists++
	return f.FileStorage.List(collection)
}

func (f *countingFiles) Save(collection, id string, data any) error {
	f.saves++
	return f.FileStorage.Save(collection, id, data)
}

func TestSavingANewRecordReadsNoOther(t *testing.T) {
	base, err := NewFileStorage(t.TempDir())
	require.NoError(t, err)
	files := &countingFiles{FileStorage: base}
	id := func(c *domain.Control) string { return c.ID }
	for i := range 50 {
		name := fmt.Sprintf("c%d", i)
		require.NoError(t, saveEntity(files, "controls", name, &domain.Control{ID: name}, id, true, files.List))
	}
	assert.Equal(t, 50, files.saves)
	assert.Zero(t, files.loads)
	assert.Zero(t, files.lists)
}

// A new record is stored exactly as the ordinary save stores it, also where
// the collection is a link or outside the data folder.
func TestSaveNewStoresWhatTheOrdinarySaveDoes(t *testing.T) {
	entities := []any{
		&domain.Policy{ID: "1", ReferenceID: "POL-0001", Name: "A policy"},
		&domain.Control{ID: "2", ReferenceID: "CC6.1", Name: "A control"},
		&domain.EvidenceTask{ID: "3", ReferenceID: "ET-0001", Name: "A task"},
	}
	files := func(root string) map[string]string {
		out := map[string]string{}
		for _, pattern := range []string{"*/*.json", "*/*/*.json"} {
			paths, err := filepath.Glob(filepath.Join(root, pattern))
			require.NoError(t, err)
			for _, path := range paths {
				data, err := os.ReadFile(path)
				require.NoError(t, err)
				info, err := os.Stat(path)
				require.NoError(t, err)
				rel, err := filepath.Rel(root, path)
				require.NoError(t, err)
				out[rel] = info.Mode().String() + string(data)
			}
		}
		return out
	}
	save := func(isNew bool, docs string) map[string]string {
		dir, root := t.TempDir(), t.TempDir()
		cfg := config.StorageConfig{DataDir: dir}
		switch docs {
		case "outside":
			cfg.Paths.Docs = root
		case "linked":
			require.NoError(t, os.Symlink(root, filepath.Join(dir, "docs")))
		default:
			root = filepath.Join(dir, "docs")
		}
		store, err := NewStorage(cfg)
		require.NoError(t, err)
		events.Take()
		for _, entity := range entities {
			if isNew {
				require.NoError(t, store.SaveNew(entity))
				continue
			}
			switch e := entity.(type) {
			case *domain.Policy:
				require.NoError(t, store.SavePolicy(e))
			case *domain.Control:
				require.NoError(t, store.SaveControl(e))
			case *domain.EvidenceTask:
				require.NoError(t, store.SaveEvidenceTask(e))
			}
		}
		assert.Equal(t, []string{events.PostChange}, events.Take())
		return files(root)
	}
	for _, docs := range []string{"inside", "outside", "linked"} {
		t.Run(docs, func(t *testing.T) {
			ordinary := save(false, docs)
			require.NotEmpty(t, ordinary)
			assert.Equal(t, ordinary, save(true, docs))
		})
	}
}

func TestSaveNewNeverReplacesAFile(t *testing.T) {
	store, err := NewStorage(config.StorageConfig{DataDir: t.TempDir()})
	require.NoError(t, err)
	require.NoError(t, store.SaveNew(&domain.Control{ID: "2", ReferenceID: "CC6.1", Name: "Same", Description: "first"}))

	err = store.SaveNew(&domain.Control{ID: "2", ReferenceID: "CC6.1", Name: "Same", Description: "second"})

	require.ErrorIs(t, err, os.ErrExist)
	stored, err := store.GetControl("2")
	require.NoError(t, err)
	assert.Equal(t, "first", stored.Description)
	require.Error(t, store.SaveNew((*domain.Policy)(nil)))
	require.Error(t, store.SaveNew("text"))
}
