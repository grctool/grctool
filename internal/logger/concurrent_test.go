// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package logger

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
)

// Fails under -race if building a logger writes anything shared.
func TestLoggersCanBeBuiltConcurrently(t *testing.T) {
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			_, err := NewZerologLogger(&Config{Level: ErrorLevel, Format: "text", Output: "stderr"})
			assert.NoError(t, err)
		})
	}
	wg.Wait()
}
