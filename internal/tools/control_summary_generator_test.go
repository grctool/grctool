// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package tools

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestControlSummarySaveRejectsUnsafeIDs(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		referenceID string
		controlID   string
		wantErr     bool
	}{
		"traversal control id": {
			referenceID: "ET-0001",
			controlID:   "../../../../../out",
			wantErr:     true,
		},
		"traversal task reference": {
			referenceID: "../../../evil",
			controlID:   "11057785",
			wantErr:     true,
		},
		"valid ids save under summaries dir": {
			referenceID: "ET-0001",
			controlID:   "11057785",
			wantErr:     false,
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			root := t.TempDir()
			csgt := &ControlSummaryGeneratorTool{config: &config.Config{
				Storage: config.StorageConfig{DataDir: root},
			}}
			task := &domain.EvidenceTask{ReferenceID: tt.referenceID, ID: "900001", Name: "Access Review"}
			control := &domain.Control{ReferenceID: "AC-0001", ID: tt.controlID, Name: "Logical Access"}

			path, err := csgt.saveSummaryToFile("summary body", task, control)
			if tt.wantErr {
				require.Error(t, err)
				assert.Empty(t, nonDirFilesUnder(t, root), "rejected saves must not write any file")
				return
			}

			require.NoError(t, err)
			assert.FileExists(t, path)
			assert.Equal(t, filepath.Join(root, "summaries", "controls"), filepath.Dir(path))
		})
	}
}

func nonDirFilesUnder(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	require.NoError(t, filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			files = append(files, p)
		}
		return nil
	}))
	return files
}
