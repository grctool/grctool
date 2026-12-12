// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/interfaces"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newProviderStatusTestCmd() (*cobra.Command, *bytes.Buffer) {
	buf := &bytes.Buffer{}
	c := &cobra.Command{}
	c.SetOut(buf)
	c.SetErr(buf)
	return c, buf
}

// TestProviderStatus_RendersUnhealthyCause verifies that both the
// human-readable table and the --json output surface why an unhealthy
// provider failed its connection test (FEAT-012 G2).
func TestProviderStatus_RendersUnhealthyCause(t *testing.T) {
	t.Parallel()

	longCause := "connection refused: dial tcp 10.0.0.1:443: i/o timeout after repeated retries"
	infos := []interfaces.ProviderInfo{
		{Name: "healthy-provider", Healthy: true},
		{Name: "broken-provider", Healthy: false, Error: longCause},
	}

	t.Run("table shows a truncated cause", func(t *testing.T) {
		t.Parallel()
		cmd, buf := newProviderStatusTestCmd()
		printProviderStatusTable(cmd, infos)

		out := buf.String()
		assert.Contains(t, out, "broken-provider")
		assert.Contains(t, out, "unhealthy")
		assert.Contains(t, out, truncateString(longCause, providerStatusCauseMaxLen))
		assert.NotContains(t, out, longCause, "the table must truncate the cause, not print it in full")

		// The healthy row must not carry a cause.
		for _, line := range bytes.Split(buf.Bytes(), []byte("\n")) {
			if bytes.Contains(line, []byte("healthy-provider")) {
				assert.NotContains(t, string(line), longCause)
			}
		}
	})

	t.Run("json preserves the full cause", func(t *testing.T) {
		t.Parallel()
		data, err := json.MarshalIndent(infos, "", "  ")
		require.NoError(t, err)

		var decoded []interfaces.ProviderInfo
		require.NoError(t, json.Unmarshal(data, &decoded))
		require.Len(t, decoded, 2)

		assert.Equal(t, "", decoded[0].Error, "healthy provider omits the error field")
		assert.Equal(t, longCause, decoded[1].Error, "json carries the untruncated cause")
		assert.Contains(t, string(data), longCause)
	})
}

func TestProviderStatus_ShowsLastChecked(t *testing.T) {
	t.Parallel()

	checked := time.Date(2026, 3, 1, 15, 4, 5, 0, time.UTC)
	cmd, buf := newProviderStatusTestCmd()
	printProviderStatusTable(cmd, []interfaces.ProviderInfo{
		{Name: "tugboat", Healthy: true, LastChecked: &checked},
		{Name: "gdrive", Healthy: true},
	})

	out := buf.String()
	assert.Contains(t, out, "LAST CHECKED")
	assert.Contains(t, out, "2026-03-01T15:04:05Z")
	for _, line := range bytes.Split(buf.Bytes(), []byte("\n")) {
		if bytes.Contains(line, []byte("gdrive")) {
			assert.Contains(t, string(line), "-")
		}
	}
}
