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
