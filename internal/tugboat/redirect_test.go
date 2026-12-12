// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package tugboat

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/interfaces"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An upload answered with a redirect is not sent a second time.
func TestSubmitEvidence_DoesNotFollowARedirect(t *testing.T) {
	uploads := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if uploads++; uploads == 1 {
			http.Redirect(w, r, "/again", http.StatusTemporaryRedirect)
			return
		}
		_, _ = w.Write([]byte(`{"success": true}`))
	}))
	defer server.Close()
	t.Setenv("TUGBOAT_API_KEY", "test-key")
	file := filepath.Join(t.TempDir(), "evidence.csv")
	require.NoError(t, os.WriteFile(file, []byte("a,b\n"), 0o600))
	client := NewClient(&config.TugboatConfig{BaseURL: server.URL, Username: "user", Password: "pass",
		Timeout: 5 * time.Second}, nil)

	_, err := client.SubmitEvidence(context.Background(), &SubmitEvidenceRequest{
		CollectorURL: server.URL + "/collector/1/", FilePath: file, CollectedDate: time.Now()})

	assert.ErrorContains(t, err, "307")
	assert.ErrorIs(t, err, interfaces.ErrUploadOutcomeUnknown)
	assert.Equal(t, 1, uploads)
}
