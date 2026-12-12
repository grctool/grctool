// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// grctool-run runs the program it is part of, under whatever name that was
// started, and never another grctool found on PATH.
func TestGrctoolRunRunsItsOwnProgram(t *testing.T) {
	bin, err := filepath.Abs(ensureBinaryExists(t))
	require.NoError(t, err)
	dir := feat003Workspace(t)
	other := t.TempDir()
	ran := filepath.Join(other, "ran")
	require.NoError(t, os.WriteFile(filepath.Join(other, "grctool"), []byte("#!/bin/sh\necho x > '"+ran+"'\necho OTHER PROGRAM\n"), 0o700))
	link := filepath.Join(dir, "gt")
	require.NoError(t, os.Symlink(bin, link))

	for _, program := range []string{bin, link} {
		cmd := exec.Command(program, "--config", filepath.Join(dir, ".grctool.yaml"),
			"tool-management", "grctool-run", "--command", "evidence", "--args", "review,ET-9999")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "HOME="+dir, "PATH="+other+string(os.PathListSeparator)+os.Getenv("PATH"))
		out, _ := cmd.CombinedOutput()
		// The inner command fails, and its own message says which program ran.
		assert.NotContains(t, string(out), "OTHER PROGRAM")
		assert.Contains(t, string(out), "ET-9999")
		assert.NoFileExists(t, ran)
	}
}
