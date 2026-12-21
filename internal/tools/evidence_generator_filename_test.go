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
