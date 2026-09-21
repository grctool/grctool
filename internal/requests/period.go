// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package requests

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// PeriodBounds is one configured audit period. Name is the label stored on
// auditor requests (Q1-2026, Annual-2026, or a name from configuration).
type PeriodBounds struct {
	Name  string
	Start time.Time
	End   time.Time
}

// ChoosePeriod selects the audit period for a command. An explicit label is
// used as given. Otherwise exactly one configured period may contain now.
func ChoosePeriod(periods []PeriodBounds, now time.Time, explicit string) (string, error) {
	explicit = strings.TrimSpace(explicit)
	if explicit != "" {
		return explicit, nil
	}
	var match []string
	for _, p := range periods {
		if p.Name == "" {
			continue
		}
		if !now.Before(p.Start) && !now.After(p.End) {
			match = append(match, p.Name)
		}
	}
	switch len(match) {
	case 1:
		return match[0], nil
	case 0:
		return "", fmt.Errorf("no audit period contains %s; pass --period", now.Format("2006-01-02"))
	default:
		return "", fmt.Errorf("more than one audit period contains %s (%s); pass --period", now.Format("2006-01-02"), strings.Join(match, ", "))
	}
}

// ParsePeriodLabel interprets Q1-2026 and Annual-2026. Other labels are not
// calendar periods; callers that have configuration dates should use those.
func ParsePeriodLabel(label string) (PeriodBounds, error) {
	label = strings.TrimSpace(label)
	if strings.HasPrefix(label, "Annual-") {
		year, err := strconv.Atoi(strings.TrimPrefix(label, "Annual-"))
		if err != nil || year < 1 {
			return PeriodBounds{}, fmt.Errorf("invalid audit period %q", label)
		}
		start := time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC)
		end := time.Date(year, time.December, 31, 23, 59, 59, 0, time.UTC)
		return PeriodBounds{Name: label, Start: start, End: end}, nil
	}
	var quarter, year int
	if _, err := fmt.Sscanf(label, "Q%d-%d", &quarter, &year); err != nil || quarter < 1 || quarter > 4 || year < 1 {
		return PeriodBounds{}, fmt.Errorf("invalid audit period %q", label)
	}
	startMonth := time.Month((quarter-1)*3 + 1)
	start := time.Date(year, startMonth, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 3, 0).Add(-time.Second)
	return PeriodBounds{Name: label, Start: start, End: end}, nil
}
