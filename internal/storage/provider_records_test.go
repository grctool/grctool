// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grctool/grctool/internal/domain"
)

// The same answers with the index of a full sync and without it.
func TestProviderRecord(t *testing.T) {
	unlinked := &domain.SyncMetadata{LastSyncTime: map[string]time.Time{}}
	ids := func(pairs ...string) map[string]string {
		out := map[string]string{}
		for i := 0; i < len(pairs); i += 2 {
			out[pairs[i]] = pairs[i+1]
		}
		return out
	}
	for name, c := range map[string]struct {
		stored         []domain.Control
		provider, want string
		found          bool
	}{
		"nothing stored":                   {nil, "tugboat", "11", false},
		"linked":                           {[]domain.Control{{ID: "x", ExternalIDs: ids("tugboat", "11")}}, "tugboat", "x", true},
		"linked, with spaces":              {[]domain.Control{{ID: "x", ExternalIDs: ids("tugboat", " 11 ")}}, "tugboat", "x", true},
		"early Tugboat record":             {[]domain.Control{{ID: "11"}}, "tugboat", "11", true},
		"number published elsewhere":       {[]domain.Control{{ID: "11", ExternalIDs: ids("accountablehq", "7")}}, "tugboat", "tugboat-11", false},
		"blank link":                       {[]domain.Control{{ID: "11", ExternalIDs: ids("tugboat", " ")}}, "tugboat", "tugboat-11", false},
		"not an early one of another":      {[]domain.Control{{ID: "11"}}, "accountablehq", "accountablehq-11", false},
		"number taken from another":        {[]domain.Control{{ID: "11", ExternalIDs: ids("accountablehq", "11")}}, "tugboat", "tugboat-11", false},
		"unlinked":                         {[]domain.Control{{ID: "11", SyncMetadata: unlinked}}, "tugboat", "tugboat-11", false},
		"linked to another Tugboat record": {[]domain.Control{{ID: "11", ExternalIDs: ids("tugboat", "12")}}, "tugboat", "tugboat-11", false},
		"number is a reference":            {[]domain.Control{{ID: "x", ReferenceID: "11"}}, "tugboat", "tugboat-11", false},
		"both IDs taken": {[]domain.Control{{ID: "11", ExternalIDs: ids("accountablehq", "11")},
			{ID: "tugboat-11", ReferenceID: "R2"}}, "tugboat", "tugboat-11-2", false},
	} {
		for _, held := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				store, _ := awkwardStore(t)
				require.NoError(t, store.Clear())
				for i := range c.stored {
					control := c.stored[i]
					if control.ReferenceID == "" {
						control.ReferenceID = "R" + control.ID
					}
					require.NoError(t, store.SaveControl(&control))
				}
				if held {
					defer store.Hold()()
				}
				record, id, err := store.ProviderControl(c.provider, "11")
				require.NoError(t, err)
				assert.Equal(t, c.want, id)
				assert.Equal(t, c.found, record != nil)
			})
		}
	}
}

func TestProviderRecord_AFileThatCannotBeRead(t *testing.T) {
	for file, blocks := range map[string]bool{
		"AC1_11_Mine.json": true, "AC1_tugboat-11_Mine.json": true, "mine.json": true, "AC1_12_Other.json": false,
	} {
		store, dir := awkwardStore(t)
		require.NoError(t, store.Clear())
		path := filepath.Join(dir, "docs", "controls", "json", file)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte("{"), 0o600))
		_, _, err := store.ProviderControl("tugboat", "11")
		if blocks {
			assert.ErrorContains(t, err, file)
		} else {
			assert.NoError(t, err, file)
		}
	}
}

func TestSavingReplacesNoOtherFile(t *testing.T) {
	for name, body := range map[string]string{"damaged": "{", "another record": `{"id":"8","name":"Mine"}`, "no ID": `{"name":"Mine"}`} {
		t.Run(name, func(t *testing.T) {
			store, dir := awkwardStore(t)
			path := filepath.Join(dir, "docs", "controls", "json", "AC7_7_Access.json")
			require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
			err := store.SaveControl(&domain.Control{ID: "7", ReferenceID: "AC7", Name: "Access"})
			assert.ErrorContains(t, err, path)
			after, readErr := os.ReadFile(path)
			require.NoError(t, readErr)
			assert.Equal(t, body, string(after))
		})
	}
}

func TestControlMatches_ANumberNamesOneControl(t *testing.T) {
	other := domain.Control{ID: "21", ExternalIDs: map[string]string{"accountablehq": "21"}}
	tugboat := domain.Control{ID: "tugboat-21", ExternalIDs: map[string]string{"tugboat": "21"}}
	published := domain.Control{ID: "c", ExternalIDs: map[string]string{"accountablehq": "21"}}
	assert.True(t, ControlMatches(other, "21"))
	assert.False(t, ControlMatches(tugboat, "21"))
	assert.False(t, ControlMatches(published, "21"))
	assert.True(t, ControlMatches(tugboat, "tugboat-21"))
	assert.True(t, ControlMatches(domain.Control{ID: "c", ExternalIDs: map[string]string{"tugboat": "21"}}, "21"))
}
