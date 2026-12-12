// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package gdrive

import (
	"strings"
	"testing"

	"github.com/grctool/grctool/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Text that a pull inserts or changes takes the line endings of the local
// file, whatever the export uses.
func TestPullTakesTheLocalLineEndings(t *testing.T) {
	previous := "# Title\n\nFirst paragraph.\n\nSecond paragraph.\n\nLast paragraph."
	next := "# Title\n\nFirst paragraph, edited\nover two lines.\n\nSecond paragraph.\n\nAn inserted paragraph\nover two lines.\n\nLast paragraph.\n"
	want := strings.TrimRight(next, "\n")
	crlf := func(text string) string { return strings.ReplaceAll(text, "\n", "\r\n") }
	exports := map[string]func(string) string{"LF export": func(s string) string { return s }, "CRLF export": crlf}
	locals := map[string]func(string) string{"LF file": func(s string) string { return s }, "CRLF file": crlf}
	provider := &GDriveSyncProvider{}
	for exportName, export := range exports {
		for localName, local := range locals {
			t.Run(exportName+" into "+localName, func(t *testing.T) {
				file := &domain.Policy{Content: local(previous)}
				baseline := map[string]string{"content": export(previous)}

				merged, _, err := provider.MergeExportedPolicy(file, &domain.Policy{Content: export(next)}, baseline)
				require.NoError(t, err)
				assert.Equal(t, local(want), strings.TrimRight(merged.Content, "\r\n"))

				// Without the last export, and when the edits cannot be placed.
				fallback, _ := provider.MergePull(file, &domain.Policy{Content: export(next)})
				assert.Equal(t, local(next), fallback.(*domain.Policy).Content)
				unplaced, _, err := provider.MergeExportedPolicy(file, &domain.Policy{Content: export("One new paragraph\nonly.")},
					map[string]string{"content": export("Something\n\nelse\n\nentirely.")})
				require.Error(t, err)
				assert.Equal(t, local("One new paragraph\nonly."), unplaced.Content)
			})
		}
	}
}
