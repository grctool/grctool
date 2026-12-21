// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package requests

import (
	"regexp"
	"time"

	"github.com/grctool/grctool/internal/domain"
)

var (
	windowQuarter = regexp.MustCompile(`^\d{4}-Q[1-4]$`)
	windowYear    = regexp.MustCompile(`^\d{4}$`)
	windowMonth   = regexp.MustCompile(`^\d{4}-(0[1-9]|1[0-2])$`)
	windowHalf    = regexp.MustCompile(`^\d{4}-H[12]$`)
)

// WindowFor returns the collection-window label for an evidence task's
// interval at now. Weekly and unknown intervals have no shipped label.
func WindowFor(interval string, now time.Time) (string, error) {
	return domain.EvidenceWindowFor(interval, now)
}

// WindowStart is the beginning of a shipped collection-window label.
// Labels that are not shipped windows return false.
func WindowStart(label string) (time.Time, bool) {
	first, _, ok := domain.EvidenceWindowDates(label)
	return first, ok
}

// ValidWindow reports whether label is a shipped evidence-window directory name.
func ValidWindow(label string) bool {
	return windowQuarter.MatchString(label) ||
		windowYear.MatchString(label) ||
		windowMonth.MatchString(label) ||
		windowHalf.MatchString(label)
}

// WindowDates returns the first and last day of a window label. The last day
// is at midnight, like the first.
func WindowDates(label string) (first, last time.Time, ok bool) {
	return domain.EvidenceWindowDates(label)
}
