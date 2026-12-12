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

func TestEvidenceWindowDir(t *testing.T) {
	const old = "Access_review_ET-0001_328001"
	const native = "Vendor_review_ET-0001_local-99"
	tests := map[string]struct {
		files []string // files to create under the evidence root
		dirs  []string // empty directories to create
		want  string
	}{
		"new window uses the reference": {want: "ET-0001/2026-Q4"},
		"a new window does not follow an older folder": {
			files: []string{old + "/2026-Q3/a.md"}, want: "ET-0001/2026-Q4"},
		"old-style window is kept": {files: []string{old + "/2026-Q4/a.md"}, want: old + "/2026-Q4"},
		"old-style native window is kept": {
			files: []string{native + "/2026-Q4/.context/p.md"}, want: native + "/2026-Q4"},
		"old-style outranks the reference when both hold evidence": {
			files: []string{old + "/2026-Q4/a.md", "ET-0001/2026-Q4/b.md"}, want: old + "/2026-Q4"},
		"pipeline state does not outrank evidence": {
			files: []string{old + "/2026-Q4/.context/p.md", "ET-0001/2026-Q4/b.md"}, want: "ET-0001/2026-Q4"},
		"submitted files are evidence": {
			files: []string{old + "/2026-Q4/.submitted/a.md"}, dirs: []string{"ET-0001/2026-Q4"}, want: old + "/2026-Q4"},
		"another task is not used": {
			files: []string{"Other_ET-0002_5/2026-Q4/a.md"}, want: "ET-0001/2026-Q4"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			for _, f := range tt.files {
				path := filepath.Join(root, filepath.FromSlash(f))
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
				require.NoError(t, os.WriteFile(path, []byte("x"), 0o600))
			}
			for _, d := range tt.dirs {
				require.NoError(t, os.MkdirAll(filepath.Join(root, filepath.FromSlash(d)), 0o755))
			}
			got, err := EvidenceWindowDir(root, "ET-0001", "2026-Q4")
			require.NoError(t, err)
			assert.Equal(t, filepath.Join(root, filepath.FromSlash(tt.want)), got)
		})
	}
	for _, bad := range [][2]string{{"", "2026"}, {"ET-0001", ".."}, {"ET-0001", "a/b"}, {"../x", "2026"}} {
		_, err := EvidenceWindowDir(t.TempDir(), bad[0], bad[1])
		assert.Error(t, err, "%q", bad)
	}
}

func TestExtractTaskRefNativeDirectory(t *testing.T) {
	assert.Equal(t, "ET-0002", ExtractTaskRef("Vendor_risk_ET-0002_local-1765500000000"))
}
