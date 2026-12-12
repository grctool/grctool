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

//go:build !unix

package filelock

import (
	"fmt"
	"sync"
	"time"
)

// Without flock only exclusion inside this process is provided.
var (
	mu   sync.Mutex
	held = map[string]bool{}
)

type memHandle struct{ path string }

func (h memHandle) unlock() error {
	mu.Lock()
	delete(held, h.path)
	mu.Unlock()
	return nil
}

func (h memHandle) isFile(string) bool { return true }

func lockFile(path string, timeout time.Duration) (handle, error) {
	deadline := time.Now().Add(timeout)
	for {
		mu.Lock()
		if !held[path] {
			held[path] = true
			mu.Unlock()
			return memHandle{path}, nil
		}
		mu.Unlock()
		if !time.Now().Before(deadline) {
			return nil, fmt.Errorf("lock file %s is held: %w after %s", path, ErrTimeout, timeout)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
