// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package accountablehq

import (
	"context"
	"io"
	"net/http"
	"testing"

	"github.com/grctool/grctool/internal/testhelpers"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetPolicy_KeepsVersionOwnerAndApproval(t *testing.T) {
	t.Parallel()
	server, client := newTestServer(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"data":{"id":"pol-1","title":"Access","version":3,"owner":"ciso@example.test",
			"approval_status":"approved","approved_at":"2026-02-03T04:05:06Z","updated_at":"2026-03-01T00:00:00Z"}}`)
	})
	defer server.Close()

	got, err := NewAccountableHQSyncProvider(client, testhelpers.NewStubLogger()).GetPolicy(context.Background(), "pol-1")
	require.NoError(t, err)
	assert.Equal(t, "Access", got.Name)
	assert.Equal(t, 3, got.VersionNum)
	assert.Equal(t, "3", got.Version)
	assert.Equal(t, "ciso@example.test", got.Owner)
	assert.Equal(t, "approved", got.ApprovalStatus)
	require.NotNil(t, got.LastApprovedAt)
	assert.Equal(t, "2026-02-03T04:05:06Z", got.LastApprovedAt.UTC().Format("2006-01-02T15:04:05Z"))
	assert.Equal(t, "2026-03-01T00:00:00Z", got.UpdatedAt.UTC().Format("2006-01-02T15:04:05Z"))
}
