// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package logger

import (
	"context"
	"fmt"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSafeText(t *testing.T) {
	for in, want := range map[string]string{
		"no address":                         "no address",
		"https://h.test/a/b":                 "https://h.test/a/b",
		"https://h.test?k=s3cret":            "https://h.test",
		"https://u:s3cret@h.test:8/a?k=v#f":  "https://h.test:8/a",
		"https://u:s3c/ret@h.test/a":         "https://h.test/a",
		"https://u:s3@cret@h.test/a":         "https://h.test/a",
		"https://h.test/users/a@b.test":      "https://h.test/users/a@b.test",
		"https://h.test:8443/users/a@b.test": "https://h.test:8443/users/a@b.test",
		`Get "https://u:s3cret@h.test/a?k=v": connection refused (HTTP://h.test/?s3cret)`: `Get "https://h.test/a": connection refused (HTTP://h.test/`,
	} {
		assert.Equal(t, want, SafeText(in), in)
	}
	assert.Equal(t, "/next", SafeURLText("/next?token=s3cret"))
}

func TestSafeErrorKeepsTheCause(t *testing.T) {
	assert.NoError(t, SafeError(nil))
	err := fmt.Errorf("request failed: %w", SafeError(&url.Error{Op: "Get", URL: "https://h.test/?k=s3cret", Err: context.Canceled}))
	assert.ErrorIs(t, err, context.Canceled)
	assert.NotContains(t, err.Error(), "s3cret")
	var requestErr *url.Error
	assert.ErrorAs(t, err, &requestErr)
}
