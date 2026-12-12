// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package sync

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type httpFailure struct{ status int }

func (e httpFailure) Error() string   { return "update failed: the whole policy text" }
func (e httpFailure) HTTPStatus() int { return e.status }

func TestLineDiff(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{" c", " d", "-e", "+E", " f", " g"},
		lineDiff("a\nb\nc\nd\ne\nf\ng\nh", "a\nb\nc\nd\nE\nf\ng\nh"))
	assert.Equal(t, []string{"+new"}, lineDiff("", "new"))
	assert.Equal(t, []string{"-gone"}, lineDiff("gone", ""))
}

func TestFieldChanges_RecordValuesOnlyWhenShortAndHarmless(t *testing.T) {
	t.Parallel()
	got := fieldChanges([]string{"content", "status", "title"},
		map[string]string{"content": "a", "status": "draft", "title": "Password Policy"},
		map[string]string{"content": "b", "status": "api_key=abc123", "title": "Passwords"})
	assert.Equal(t, []FieldChange{
		{Field: "content"}, // never copied
		{Field: "status"},  // looks like a secret
		{Field: "title", Before: "Password Policy", After: "Passwords"},
	}, got)
	for _, secret := range []string{"ghp_abcdefghij0123456789ABCD", "Bearer abcdefghijkl",
		"https://user:hunter2@host/x", "a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8"} {
		assert.False(t, auditableValue(secret), secret)
	}
}

func TestAuditMessage_DropsResponseBodiesAndSecrets(t *testing.T) {
	t.Parallel()
	got := auditMessage(fmt.Errorf("publish policy P: %w", httpFailure{status: 400}))
	assert.Equal(t, "publish policy P: HTTP 400", got)
	assert.Equal(t, "bad [redacted] here", auditMessage(errors.New("bad token=abc123 here")))
	assert.Equal(t, "[redacted] refused", auditMessage(errors.New("Authorization: Bearer abc.def refused")))
}

func TestNewFailure(t *testing.T) {
	t.Parallel()
	_, failed := NewFailure("p", &OrchestratorResult{ManualCount: 2}, nil)
	assert.False(t, failed, "a manual conflict is not a failure")

	f, failed := NewFailure("p", &OrchestratorResult{PushCount: 1, Errors: []string{"x"},
		Failures: []error{httpFailure{status: 429}}}, nil)
	require.True(t, failed)
	assert.Equal(t, ErrorClassRateLimited, f.ErrorClass)
	assert.Equal(t, FailureCounts{Pushed: 1, Errors: 1}, f.Counts)

	f, _ = NewFailure("p", nil, fmt.Errorf("detect: %w", context.Canceled))
	assert.Equal(t, ErrorClassCanceled, f.ErrorClass)
}

func TestStateStore_CorruptFileIsAnErrorAndIsLeftAlone(t *testing.T) {
	t.Parallel()
	store := NewStateStore(t.TempDir())
	require.NoError(t, store.Update("p", "policy/1", func(s *EntityState) { s.Fields = map[string]string{"a": "b"} }))
	got, err := store.Load("p")
	require.NoError(t, err)
	assert.Equal(t, "b", got["policy/1"].Fields["a"])

	path := filepath.Join(store.dir, "p.json")
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	require.ErrorContains(t, store.Update("p", "policy/1", func(*EntityState) {}), "corrupt")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Empty(t, data)
}
