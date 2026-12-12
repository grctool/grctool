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

// Package filelock provides a cross-process advisory lock on a lock file.
//
// On unix systems (linux, darwin and the BSDs) it uses flock(2). The kernel
// drops the lock when the process exits or crashes, so a crashed holder never
// leaves a stale lock behind. flock locks belong to the open file description,
// so two Acquire calls on one path also exclude each other inside a single
// process. On other platforms only the in-process exclusion is provided.
//
// Lock a dedicated lock file, not the data file: data files are replaced by
// rename, which would leave waiters holding a lock on the old inode.
package filelock

import (
	"errors"
	"fmt"
	"os"
	"time"
)

// DefaultTimeout is how long Acquire callers usually wait.
const DefaultTimeout = 10 * time.Second

// ErrTimeout is wrapped by the error Acquire returns when the wait runs out.
var ErrTimeout = errors.New("timed out waiting for lock")

// Lock is a held lock. Release it exactly once.
type Lock struct {
	path      string
	h         handle
	temporary bool
}

// Path returns the lock file path.
func (l *Lock) Path() string { return l.path }

// Acquire takes the lock on path, creating the file (and its directory) if
// needed. It retries until timeout and then fails with an error that names the
// lock file and wraps ErrTimeout. A timeout of zero or less tries once.
func Acquire(path string, timeout time.Duration) (*Lock, error) {
	h, err := lockFile(path, timeout)
	if err != nil {
		return nil, err
	}
	return &Lock{path: path, h: h}, nil
}

// AcquireTemporary is Acquire for a lock file that stands in a folder of the
// user's: Release removes the file. A waiter that then holds a lock on the
// removed file takes the lock again on the one that others now use.
func AcquireTemporary(path string, timeout time.Duration) (*Lock, error) {
	deadline := time.Now().Add(timeout)
	for {
		l, err := Acquire(path, time.Until(deadline))
		if err != nil {
			return nil, err
		}
		if l.h.isFile(path) {
			l.temporary = true
			return l, nil
		}
		if err := l.Release(); err != nil {
			return nil, err
		}
	}
}

// Release drops the lock. It is safe to call on a nil Lock.
func (l *Lock) Release() error {
	if l == nil || l.h == nil {
		return nil
	}
	h := l.h
	l.h = nil
	var removeErr error
	if l.temporary {
		// Removed while still held, so that nobody else's lock file goes.
		if removeErr = os.Remove(l.path); errors.Is(removeErr, os.ErrNotExist) {
			removeErr = nil
		}
	}
	if err := errors.Join(h.unlock(), removeErr); err != nil {
		return fmt.Errorf("releasing lock %s: %w", l.path, err)
	}
	return nil
}

// ReleaseInto releases the lock and preserves any error already recorded by the caller.
func (l *Lock) ReleaseInto(result *error) {
	if err := l.Release(); err != nil {
		*result = errors.Join(*result, err)
	}
}

// With runs fn while holding the lock on path.
func With(path string, timeout time.Duration, fn func() error) (result error) {
	l, err := Acquire(path, timeout)
	if err != nil {
		return err
	}
	defer l.ReleaseInto(&result)
	return fn()
}

type handle interface {
	unlock() error
	// isFile reports whether path still names the locked file.
	isFile(path string) bool
}
