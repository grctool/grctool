// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package requests

import (
	"fmt"
	"regexp"
	"strconv"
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
	case "year", "annual", "annually":
		return fmt.Sprintf("%04d", now.Year()), nil
	case "month", "monthly":
		return fmt.Sprintf("%04d-%02d", now.Year(), now.Month()), nil
	case "half", "six_month", "semi-annual", "semiannual":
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

// WindowStart is the beginning of a shipped collection-window label.
// Labels that are not shipped windows return false.
func WindowStart(label string) (time.Time, bool) {
	switch {
	case windowQuarter.MatchString(label):
		var year, quarter int
		if _, err := fmt.Sscanf(label, "%d-Q%d", &year, &quarter); err != nil {
			return time.Time{}, false
		}
		return time.Date(year, time.Month((quarter-1)*3+1), 1, 0, 0, 0, 0, time.UTC), true
	case windowHalf.MatchString(label):
		var year, half int
		if _, err := fmt.Sscanf(label, "%d-H%d", &year, &half); err != nil {
			return time.Time{}, false
		}
		month := time.January
		if half == 2 {
			month = time.July
		}
		return time.Date(year, month, 1, 0, 0, 0, 0, time.UTC), true
	case windowMonth.MatchString(label):
		t, err := time.Parse("2006-01", label)
		if err != nil {
			return time.Time{}, false
		}
		return t.UTC(), true
	case windowYear.MatchString(label):
		year, err := strconv.Atoi(label)
		if err != nil {
			return time.Time{}, false
		}
		return time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC), true
	default:
		return time.Time{}, false
	}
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
	first, ok = WindowStart(label)
	if !ok {
		return time.Time{}, time.Time{}, false
	}
	months := 1
	switch {
	case windowYear.MatchString(label):
		months = 12
	case windowHalf.MatchString(label):
		months = 6
	case windowQuarter.MatchString(label):
		months = 3
	}
	return first, first.AddDate(0, months, -1), true
}
