// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package naming

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWindowFilesRefuseSourcesOutsideTheEvidenceRoot(t *testing.T) {
	root := t.TempDir()
	window := filepath.Join(root, "ET-0001", "2026-Q1")
	require.NoError(t, os.MkdirAll(window, 0700))
	outside := filepath.Join(t.TempDir(), "outside.txt")
	require.NoError(t, os.WriteFile(outside, []byte("private"), 0600))
	if err := os.Symlink(outside, filepath.Join(window, "link.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	files, err := TaskWindowFiles(root, "ET-0001", "2026-Q1")
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Equal(t, "link.txt", files[0].Name)
	require.Error(t, files[0].Err)
}

func TestWindowFilesLeaveOutSubmissionBookkeeping(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		path := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	}
	write("kept.csv", "a")
	write(".submitted/kept.csv", "a")
	write(".submitted/half.csv", "h")
	require.NoError(t, os.WriteFile(UploadReceipt(filepath.Join(dir, ".submitted"), "half.csv"), []byte("sum"), 0o600))
	write(".submission/upload-cache/sum/cached.csv", "c")
	write(".retrieval-1-2/content", "s")
	write("._kept.csv", "f")
	write("archive/url_reference_1.txt", "URL: https://example.invalid\n")
	write("archive/url_reference_2.txt", MissingDocumentHeader+"URL: x\n")
	write("archive/file.pdf"+ProvenanceSuffix, "{}")
	write("notes"+ProvenanceSuffix, "a file of this name outside archive/ is evidence")

	files, err := WindowFiles(dir)
	require.NoError(t, err)
	var names []string
	for _, file := range files {
		names = append(names, file.State+":"+file.Name)
	}
	assert.ElementsMatch(t, []string{
		StateSubmitted + ":kept.csv",
		StateArchive + ":archive/url_reference_1.txt",
		StateCurrent + ":kept.csv",
		StateCurrent + ":notes" + ProvenanceSuffix,
	}, names)

	sums, err := SumFiles(files)
	require.NoError(t, err)
	assert.Len(t, sums, 3, "the same bytes under one name count once")
}

func TestOriginalNameOfARenamedUpload(t *testing.T) {
	sum := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	for name, want := range map[string]string{
		"a_0123456789ab.csv":       "a.csv",
		"dir/a_0123456789ab_2.csv": "dir/a.csv",
		"a_0123456789ab":           "a",
		"a_ffffffffffff.csv":       "a_ffffffffffff.csv",
	} {
		assert.Equal(t, want, OriginalName(WindowFile{Name: name, State: StateSubmitted}, sum), name)
		assert.Equal(t, name, OriginalName(WindowFile{Name: name, State: StateCurrent}, sum), name)
	}
}
