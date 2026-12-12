// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSync_BaseURLOnlyDoesNotQueryHardcodedOrg guards the sync path that
// used to call TestConnection before org_id was checked. A base_url-only
// config must not send a request for a hard-coded or empty org. Dry-run
// still prints the local preview.
func TestSync_BaseURLOnlyDoesNotQueryHardcodedOrg(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		t.Errorf("unexpected request %s %s", r.Method, r.URL.RequestURI())
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"results":[]}`))
	}))
	defer server.Close()

	t.Run("dry-run", func(t *testing.T) {
		requests = 0
		buf := runSyncWithBaseURL(t, server.URL, "--dry-run")
		assert.Contains(t, buf, "would sync")
		assert.Equal(t, 0, requests)
	})

	t.Run("real sync", func(t *testing.T) {
		requests = 0
		buf := runSyncWithBaseURL(t, server.URL)
		assert.Contains(t, buf, "org_id")
		assert.NotContains(t, buf, "13888")
		assert.Equal(t, 0, requests)
	})
}

func runSyncWithBaseURL(t *testing.T, baseURL string, args ...string) string {
	t.Helper()
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.Set("tugboat.base_url", baseURL)
	viper.Set("storage.data_dir", t.TempDir())

	cmd := &cobra.Command{Use: "sync", RunE: runSync}
	cmd.Flags().Bool("incremental", false, "")
	cmd.Flags().Bool("policies", false, "")
	cmd.Flags().Bool("procedures", false, "")
	cmd.Flags().Bool("evidence", false, "")
	cmd.Flags().Bool("controls", false, "")
	cmd.Flags().Bool("dry-run", false, "")
	cmd.Flags().Bool("force", false, "")
	cmd.SetArgs(args)

	buf := &bytes.Buffer{}
	cmd.SetOut(buf)
	cmd.SetErr(buf)
	err := cmd.Execute()
	if len(args) > 0 && args[0] == "--dry-run" {
		require.NoError(t, err, buf.String())
	} else {
		require.Error(t, err, buf.String())
		buf.WriteString(err.Error())
	}
	return buf.String()
}
