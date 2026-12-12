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

package filelock

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAcquireExcludesAndReleases(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "x.lock")
	l, err := Acquire(p, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{p, filepath.Dir(p)} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got&0077 != 0 {
			t.Errorf("lock path %s has non-owner permissions: %o", path, got)
		}
	}
	_, err = Acquire(p, 50*time.Millisecond)
	if !errors.Is(err, ErrTimeout) || !strings.Contains(err.Error(), p) {
		t.Fatalf("want timeout naming %s, got %v", p, err)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
	if err := l.Release(); err != nil {
		t.Fatal("second Release must be a no-op:", err)
	}
	l2, err := Acquire(p, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := l2.Release(); err != nil {
		t.Fatal(err)
	}
}

func TestWithSerializesCriticalSections(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.lock")
	var wg sync.WaitGroup
	inside, max, total := 0, 0, 0
	var mu sync.Mutex
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := With(p, 10*time.Second, func() error {
				mu.Lock()
				inside++
				if inside > max {
					max = inside
				}
				mu.Unlock()
				time.Sleep(2 * time.Millisecond)
				mu.Lock()
				inside--
				total++
				mu.Unlock()
				return nil
			})
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if max != 1 || total != 10 {
		t.Fatalf("max concurrent %d, total %d", max, total)
	}
}

// A holder that dies without releasing must not block anyone.
func TestCrashedHolderReleasesLock(t *testing.T) {
	if os.Getenv("FILELOCK_HOLD") != "" {
		if _, err := Acquire(os.Getenv("FILELOCK_HOLD"), time.Second); err != nil {
			os.Exit(3)
		}
		os.Stdout.WriteString("held\n")
		time.Sleep(time.Minute)
		return
	}
	p := filepath.Join(t.TempDir(), "x.lock")
	cmd := exec.Command(os.Args[0], "-test.run=TestCrashedHolderReleasesLock")
	cmd.Env = append(os.Environ(), "FILELOCK_HOLD="+p)
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 5)
	if _, err := out.Read(buf); err != nil || string(buf) != "held\n" {
		t.Fatalf("child did not take the lock: %q %v", buf, err)
	}
	if _, err := Acquire(p, 50*time.Millisecond); !errors.Is(err, ErrTimeout) {
		t.Fatalf("lock must be held by child, got %v", err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	var exited *exec.ExitError
	if err := cmd.Wait(); !errors.As(err, &exited) {
		t.Fatalf("expected the killed child to exit with an error, got %v", err)
	}
	l, err := Acquire(p, 2*time.Second)
	if err != nil {
		t.Fatalf("lock not released by killed holder: %v", err)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
}

type failingUnlock struct{ err error }

func (h failingUnlock) unlock() error      { return h.err }
func (h failingUnlock) isFile(string) bool { return true }

// The file goes when the lock does, and a waiter on the removed file still
// shares one lock with a run that comes later.
func TestTemporaryLockRemovesItsFileAndStillExcludes(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.lock")
	var holders, worst atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 50 {
				l, err := AcquireTemporary(p, 30*time.Second)
				if err != nil {
					t.Error(err)
					return
				}
				if n := holders.Add(1); n > 1 {
					worst.Store(n)
				}
				holders.Add(-1)
				if err := l.Release(); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	if worst.Load() > 1 {
		t.Fatalf("%d holders at once", worst.Load())
	}
	if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the lock file is still there: %v", err)
	}
}

func TestReleaseIntoPreservesBothErrors(t *testing.T) {
	operationErr := errors.New("operation failed")
	releaseErr := errors.New("release failed")
	result := operationErr
	lock := &Lock{h: failingUnlock{err: releaseErr}}
	lock.ReleaseInto(&result)
	if !errors.Is(result, operationErr) || !errors.Is(result, releaseErr) {
		t.Fatalf("want both operation and release errors, got %v", result)
	}
}
