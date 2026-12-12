// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

// Package events records what a command did that event schedules listen for.
// The command line runs the schedules after the command finishes, so one
// command raises an event once however many records it changed.
package events

import (
	"os"
	"sync"
)

const (
	// PostSync follows a successful sync. The sync command runs it itself.
	PostSync = "post_sync"
	// PostGenerate follows new evidence being written.
	PostGenerate = "post_generate"
	// PostChange follows a change to a policy, control, evidence task or request.
	PostChange = "post_change"
)

// Names are the events a schedule may listen for.
var Names = []string{PostSync, PostGenerate, PostChange}

// scheduleRunEnv marks a schedule run, and any grctool process it starts, so
// that a run cannot trigger itself.
const scheduleRunEnv = "GRCTOOL_IN_SCHEDULE_RUN"

var (
	mu      sync.Mutex
	pending = map[string]bool{}
)

// Raise records that event happened. Inside a schedule run it does nothing.
func Raise(event string) {
	if os.Getenv(scheduleRunEnv) != "" {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	pending[event] = true
}

// Drop forgets a raised event, for a change that was rolled back.
func Drop(event string) {
	mu.Lock()
	defer mu.Unlock()
	delete(pending, event)
}

// Take returns the raised events in the order of Names and clears them.
func Take() []string {
	mu.Lock()
	defer mu.Unlock()
	var out []string
	for _, name := range Names {
		if pending[name] {
			out = append(out, name)
		}
	}
	pending = map[string]bool{}
	return out
}

// BeginScheduleRun suppresses events until the returned function is called.
func BeginScheduleRun() func() {
	previous, had := os.LookupEnv(scheduleRunEnv)
	_ = os.Setenv(scheduleRunEnv, "1")
	return func() {
		if had {
			_ = os.Setenv(scheduleRunEnv, previous)
		} else {
			_ = os.Unsetenv(scheduleRunEnv)
		}
	}
}
