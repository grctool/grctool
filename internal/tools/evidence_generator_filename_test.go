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
	"time"

	"github.com/grctool/grctool/internal/logger"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSaveEvidenceToFileRejectsUnsafeTaskID guards against a task ID containing
// path separators splicing an escape into the saved evidence filename. Stored
// IDs are validated at save time; this is the writer-level backstop.
func TestSaveEvidenceToFileRejectsUnsafeTaskID(t *testing.T) {
	gen := &EvidenceGeneratorTool{logger: logger.NewNoop()}
	outDir := t.TempDir()

	tests := map[string]struct {
		taskID  string
		wantErr bool
	}{
		"traversal task id":   {taskID: "../../../../etc/passwd", wantErr: true},
		"separator task id":   {taskID: `sub\dir`, wantErr: true},
		"clean task id saves": {taskID: "ET-0001"},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			result := &EvidenceGenerationResult{
				TaskID:      tt.taskID,
				Content:     "evidence body",
				Format:      "markdown",
				GeneratedAt: time.Date(2026, 6, 26, 12, 0, 0, 0, time.UTC),
			}
			path, err := gen.saveEvidenceToFile(result, outDir)
			if tt.wantErr {
				assert.ErrorContains(t, err, "evidence task id")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, outDir, filepath.Dir(path))
			assert.Contains(t, filepath.Base(path), "evidence_task_ET-0001_")
		})
	}
}
