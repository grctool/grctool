// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package filelock

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// A holder that dies without releasing must not block the next run.
func TestLockOfKilledProcessDoesNotBlock(t *testing.T) {
	if os.Getenv("FILELOCK_HOLD") != "" {
		l, err := Acquire(os.Getenv("FILELOCK_HOLD"), time.Second)
		if err != nil {
			os.Exit(3)
		}
		_ = l
		_ = os.WriteFile(os.Getenv("FILELOCK_HOLD")+".ready", []byte("1"), 0o644)
		time.Sleep(time.Minute)
		return
	}
	path := filepath.Join(t.TempDir(), "x.lock")
	cmd := exec.Command(os.Args[0], "-test.run=TestLockOfKilledProcessDoesNotBlock")
	cmd.Env = append(os.Environ(), "FILELOCK_HOLD="+path)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for i := 0; ; i++ {
		if _, err := os.Stat(path + ".ready"); err == nil {
			break
		}
		if i > 200 {
			_ = cmd.Process.Kill()
			t.Fatal("helper never took the lock")
		}
		time.Sleep(25 * time.Millisecond)
	}
	if _, err := Acquire(path, 100*time.Millisecond); !errors.Is(err, ErrTimeout) {
		t.Fatalf("lock should be held by the helper, got %v", err)
	}
	_ = cmd.Process.Kill() // no release, no cleanup
	_ = cmd.Wait()
	l, err := Acquire(path, 2*time.Second)
	if err != nil {
		t.Fatalf("lock of a killed process still blocks: %v", err)
	}
	_ = l.Release()
}
