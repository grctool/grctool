// Copyright 2024 GRCTool Authors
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

package cmd

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Security triage finding 2: installs must come from checksum-verified release
// assets pinned to a tag, and fail closed with manual instructions when a
// release publishes no verifiable installer.

func sampleRelease() *GitHubRelease {
	return &GitHubRelease{
		TagName: "v1.2.3",
		HTMLURL: "https://github.com/grctool/grctool/releases/tag/v1.2.3",
		Assets: []GitHubReleaseAsset{
			{Name: "grctool_1.2.3_darwin_arm64.tar.gz", BrowserDownloadURL: "https://github.com/grctool/grctool/releases/download/v1.2.3/grctool_1.2.3_darwin_arm64.tar.gz"},
			{Name: "grctool_1.2.3_linux_arm64.tar.gz", BrowserDownloadURL: "https://github.com/grctool/grctool/releases/download/v1.2.3/grctool_1.2.3_linux_arm64.tar.gz"},
			{Name: "checksums.txt", BrowserDownloadURL: "https://github.com/grctool/grctool/releases/download/v1.2.3/checksums.txt"},
		},
	}
}

func TestSelectReleaseAssets(t *testing.T) {
	tests := map[string]struct {
		release    *GitHubRelease
		goos       string
		goarch     string
		wantErr    bool
		errHasText []string
	}{
		"complete release selects platform archive and checksums": {
			release: sampleRelease(), goos: "darwin", goarch: "arm64",
		},
		"missing checksums fails closed with manual path": {
			release: &GitHubRelease{TagName: "v1.2.3", HTMLURL: "https://github.com/grctool/grctool/releases/tag/v1.2.3", Assets: []GitHubReleaseAsset{{Name: "grctool_1.2.3_darwin_arm64.tar.gz", BrowserDownloadURL: "https://github.com/grctool/grctool/releases/download/v1.2.3/grctool_1.2.3_darwin_arm64.tar.gz"}}},
			goos:    "darwin", goarch: "arm64", wantErr: true,
			errHasText: []string{"verifiable installer", "checksums.txt", "Manual install", "https://github.com/grctool/grctool/releases/tag/v1.2.3"},
		},
		"missing archive fails closed": {
			release: &GitHubRelease{TagName: "v1.2.3", HTMLURL: "https://github.com/grctool/grctool/releases/tag/v1.2.3", Assets: []GitHubReleaseAsset{{Name: "checksums.txt", BrowserDownloadURL: "https://github.com/grctool/grctool/releases/download/v1.2.3/checksums.txt"}}},
			goos:    "linux", goarch: "amd64", wantErr: true,
			errHasText: []string{"verifiable installer"},
		},
		"unsupported platform points at the release page": {
			release: sampleRelease(), goos: "windows", goarch: "amd64", wantErr: true,
			errHasText: []string{"https://github.com/grctool/grctool/releases/tag/v1.2.3"},
		},
		"nil release rejected": {
			release: nil, goos: "linux", goarch: "amd64", wantErr: true,
			errHasText: []string{"no release information"},
		},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			installer, err := selectReleaseAssets(tt.release, tt.goos, tt.goarch)
			if tt.wantErr {
				require.Error(t, err)
				for _, text := range tt.errHasText {
					require.Contains(t, err.Error(), text)
				}
				return
			}
			require.NoError(t, err)
			require.Equal(t, "grctool_1.2.3_darwin_arm64.tar.gz", installer.archiveName)
			require.Equal(t, "https://github.com/grctool/grctool/releases/download/v1.2.3/grctool_1.2.3_darwin_arm64.tar.gz", installer.archiveURL)
			require.Equal(t, "https://github.com/grctool/grctool/releases/download/v1.2.3/checksums.txt", installer.checksumsURL)
			require.Equal(t, "v1.2.3", installer.tag)
		})
	}
}

func TestVerifyArchiveChecksum(t *testing.T) {
	const archiveName = "grctool_1.2.3_linux_arm64.tar.gz"
	archive := []byte("fake archive bytes")
	good := mustHexSum(archive)

	tests := map[string]struct {
		checksums string
		wantErr   string
	}{
		"matching entry":           {checksums: good + "  " + archiveName + "\nother  other.tar.gz\n"},
		"path-qualified name":      {checksums: good + "  ./" + archiveName + "\n"},
		"mismatch rejected":        {checksums: strings.Repeat("0", 64) + "  " + archiveName + "\n", wantErr: "checksum mismatch"},
		"missing entry rejected":   {checksums: good + "  other.tar.gz\n", wantErr: "no " + archiveName + " entry"},
		"malformed entry rejected": {checksums: "deadbeef  " + archiveName + "\n", wantErr: "malformed checksum entry"},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := verifyArchiveChecksum(archive, tt.checksums, archiveName)
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func TestCheckReleaseRedirectStaysOnGitHubHTTPSOrigins(t *testing.T) {
	original, err := http.NewRequest(http.MethodGet, "https://github.com/grctool/grctool/releases/download/v1.2.3/grctool_1.2.3_linux_arm64.tar.gz", nil)
	require.NoError(t, err)
	for candidate, allowed := range map[string]bool{
		"https://objects.githubusercontent.com/grctool/assets/archive.tar.gz":       true,
		"https://raw.githubusercontent.com/grctool/grctool/main/README.md":          true,
		"http://objects.githubusercontent.com/grctool/assets/archive.tar.gz":        false,
		"https://github.com.evil.example/archive.tar.gz":                            false,
		"https://user@github.com/grctool/grctool/releases/download/v1.2.3/x.tar.gz": false,
	} {
		redirect, err := http.NewRequest(http.MethodGet, candidate, nil)
		require.NoError(t, err)
		if allowed {
			require.NoError(t, checkReleaseRedirect(redirect, []*http.Request{original}), candidate)
		} else {
			require.Error(t, checkReleaseRedirect(redirect, []*http.Request{original}), candidate)
		}
	}
}

type tarMember struct {
	name string
	data []byte
	link string // non-empty makes this member a symlink
}

func buildTestArchive(t *testing.T, members ...tarMember) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, m := range members {
		if m.link != "" {
			require.NoError(t, tw.WriteHeader(&tar.Header{Name: m.name, Typeflag: tar.TypeSymlink, Linkname: m.link, Mode: 0o777}))
			continue
		}
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: m.name, Typeflag: tar.TypeReg, Size: int64(len(m.data)), Mode: 0o644}))
		_, err := tw.Write(m.data)
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	return buf.Bytes()
}

func TestExtractBinaryTakesOnlyPlainGrctoolMember(t *testing.T) {
	archive := buildTestArchive(t,
		tarMember{name: "../../../evil.sh", data: []byte("#!/bin/sh\necho pwned\n")},
		tarMember{name: "grctool-link", link: "/etc/passwd"},
		tarMember{name: "README.md", data: []byte("docs")},
		tarMember{name: "grctool", data: []byte("#!/bin/sh\nexit 0\n")},
	)

	path, cleanup, err := extractBinary(archive)
	require.NoError(t, err)
	defer cleanup()
	require.Equal(t, "grctool", filepath.Base(path))
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o755), info.Mode().Perm())
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "#!/bin/sh\nexit 0\n", string(data))

	// No traversal member escaped the staging directory.
	entries, err := os.ReadDir(filepath.Dir(path))
	require.NoError(t, err)
	require.Len(t, entries, 1)
}

func TestExtractBinaryRejectsArchivesWithoutBinary(t *testing.T) {
	archive := buildTestArchive(t, tarMember{name: "README.md", data: []byte("docs")})
	_, cleanup, err := extractBinary(archive)
	require.ErrorContains(t, err, "no grctool binary")
	cleanup()

	_, cleanup, err = extractBinary([]byte("not gzip"))
	require.Error(t, err)
	cleanup()
}

func TestCompareVersions(t *testing.T) {
	tests := []struct {
		name     string
		v1       string
		v2       string
		expected int
	}{
		{
			name:     "equal versions",
			v1:       "1.0.0",
			v2:       "1.0.0",
			expected: 0,
		},
		{
			name:     "v1 less than v2",
			v1:       "1.0.0",
			v2:       "1.0.1",
			expected: -1,
		},
		{
			name:     "v1 greater than v2",
			v1:       "1.1.0",
			v2:       "1.0.1",
			expected: 1,
		},
		{
			name:     "major version difference",
			v1:       "2.0.0",
			v2:       "1.9.9",
			expected: 1,
		},
		{
			name:     "with v prefix",
			v1:       "v1.0.0",
			v2:       "v1.0.1",
			expected: -1,
		},
		{
			name:     "different lengths",
			v1:       "1.0",
			v2:       "1.0.0",
			expected: 0,
		},
		{
			name:     "pre-release version",
			v1:       "1.0.0-beta",
			v2:       "1.0.0",
			expected: 0, // Simple comparison ignores pre-release
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := compareVersions(tt.v1, tt.v2)
			if result != tt.expected {
				t.Errorf("compareVersions(%q, %q) = %d, want %d", tt.v1, tt.v2, result, tt.expected)
			}
		})
	}
}

// Security triage finding 3: components must compare numerically so that
// digit-width crossings rank correctly (0.1.10 > 0.1.9).
func TestCompareVersionsDigitWidth(t *testing.T) {
	tests := map[string]struct {
		v1       string
		v2       string
		expected int
	}{
		"audit case 0.1.9 vs 0.1.10":        {v1: "0.1.9", v2: "0.1.10", expected: -1},
		"audit case reversed":               {v1: "0.1.10", v2: "0.1.9", expected: 1},
		"bug-audit case 0.9.0 vs 0.10.0":    {v1: "0.9.0", v2: "0.10.0", expected: -1},
		"bare parts 99 vs 100":              {v1: "99", v2: "100", expected: -1},
		"middle part crossing":              {v1: "1.99.0", v2: "1.100.0", expected: -1},
		"leading zeros compare numerically": {v1: "0.1.09", v2: "0.1.10", expected: -1},
		"equal wide versions":               {v1: "0.1.10", v2: "0.1.10", expected: 0},
		"non-numeric keeps string order":    {v1: "1.0.x", v2: "1.0.2", expected: 1},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			result := compareVersions(tt.v1, tt.v2)
			require.Equal(t, tt.expected, result, "compareVersions(%q, %q)", tt.v1, tt.v2)
		})
	}
}

func TestUpdateCommand(t *testing.T) {
	// Test that commands are registered
	if updateCmd == nil {
		t.Fatal("updateCmd is nil")
	}

	if checkCmd == nil {
		t.Fatal("checkCmd is nil")
	}

	if installCmd == nil {
		t.Fatal("installCmd is nil")
	}

	// Verify command structure
	if updateCmd.Use != "update" {
		t.Errorf("updateCmd.Use = %q, want %q", updateCmd.Use, "update")
	}

	// Verify subcommands are added
	var hasCheck, hasInstall bool
	for _, cmd := range updateCmd.Commands() {
		switch cmd.Use {
		case "check":
			hasCheck = true
		case "install":
			hasInstall = true
		}
	}

	if !hasCheck {
		t.Error("update command missing 'check' subcommand")
	}

	if !hasInstall {
		t.Error("update command missing 'install' subcommand")
	}
}

func TestInstallCommandFlags(t *testing.T) {
	// Test that install command has expected flags
	yesFlag := installCmd.Flags().Lookup("yes")
	if yesFlag == nil {
		t.Error("install command missing --yes flag")
	}

	systemFlag := installCmd.Flags().Lookup("system")
	if systemFlag == nil {
		t.Error("install command missing --system flag")
	}
}

func TestInstallBinaryReplacesDestinationAtomically(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(t.TempDir(), "grctool-verified")
	require.NoError(t, os.WriteFile(src, []byte("new-binary"), 0o755))

	// A previously installed binary sits at the destination; replacing it must
	// stage beside it and rename, never open the live target for writing.
	dest := filepath.Join(dir, "grctool")
	require.NoError(t, os.WriteFile(dest, []byte("old-binary"), 0o755))

	require.NoError(t, installBinary(src, dir, false))

	got, err := os.ReadFile(dest)
	require.NoError(t, err)
	require.Equal(t, "new-binary", string(got))
	info, err := os.Stat(dest)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o755), info.Mode().Perm())

	leftovers, err := filepath.Glob(filepath.Join(dir, ".grctool-replace-*"))
	require.NoError(t, err)
	require.Empty(t, leftovers, "temporary staging files must not survive")
}
