// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package requests

import (
	"fmt"
	"regexp"
	"strings"
	"time"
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
	now = now.UTC()
	switch strings.ToLower(strings.TrimSpace(interval)) {
	case "quarter", "quarterly":
		q := (int(now.Month())-1)/3 + 1
		return fmt.Sprintf("%04d-Q%d", now.Year(), q), nil
	case "year", "annual":
		return fmt.Sprintf("%04d", now.Year()), nil
	case "month", "monthly":
		return fmt.Sprintf("%04d-%02d", now.Year(), now.Month()), nil
	case "half", "semi-annual", "semiannual":
		half := 1
		if now.Month() >= time.July {
			half = 2
		}
		return fmt.Sprintf("%04d-H%d", now.Year(), half), nil
	case "week", "weekly":
		return "", fmt.Errorf("weekly collection has no window label")
	default:
		return "", fmt.Errorf("unrecognized collection interval %q", interval)
	}
}

// ValidWindow reports whether label is a shipped evidence-window directory name.
func ValidWindow(label string) bool {
	return windowQuarter.MatchString(label) ||
		windowYear.MatchString(label) ||
		windowMonth.MatchString(label) ||
		windowHalf.MatchString(label)
}
