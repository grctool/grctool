// Copyright 2026 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package tools

import (
	"path/filepath"
	"testing"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPromptSaveRejectsUnsafeIDs guards against stored tasks whose reference ID
// or ID contain path separators, which savePromptToFile would otherwise splice
// into the output filename and escape the prompts directory.
func TestPromptSaveRejectsUnsafeIDs(t *testing.T) {
	tests := map[string]struct {
		referenceID string
		taskID      string
		wantErr     bool
	}{
		"traversal task id":        {referenceID: "ET-0001", taskID: "../../../../out", wantErr: true},
		"traversal reference id":   {referenceID: "../../../evil", taskID: "900001", wantErr: true},
		"separator in task id":     {referenceID: "ET-0001", taskID: "..\\..\\out", wantErr: true},
		"valid ids save under dir": {referenceID: "ET-0001", taskID: "900001"},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			pat := &PromptAssemblerTool{config: &config.Config{
				Storage: config.StorageConfig{DataDir: root},
			}}

			task := &domain.EvidenceTask{ReferenceID: tt.referenceID, ID: tt.taskID, Name: "Access Review"}
			path, err := pat.savePromptToFile("prompt body", task, "markdown")

			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.FileExists(t, path)
			assert.Equal(t, filepath.Join(root, "prompts"), filepath.Dir(path))
		})
	}
}

// Ensure the unsafe-ID rejections leave nothing behind on disk.
func TestPromptSaveRejectionWritesNothing(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	pat := &PromptAssemblerTool{config: &config.Config{
		Storage: config.StorageConfig{DataDir: root},
	}}

	task := &domain.EvidenceTask{ReferenceID: "ET-0001", ID: "../escaped"}
	_, err := pat.savePromptToFile("prompt body", task, "markdown")
	require.Error(t, err)
	assert.Empty(t, nonDirFilesUnder(t, root), "rejected saves must not touch the data directory")
}
