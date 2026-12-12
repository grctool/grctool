// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package scheduler

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/domain"
)

const (
	// DefaultReviewInterval is the policy review interval when none is configured.
	DefaultReviewInterval = "12m"
	// DefaultReviewReminder is how far before a review due date a policy is flagged.
	DefaultReviewReminder = "30d"
	// DefaultTestingCadence is the control testing cadence when none is configured.
	DefaultTestingCadence = "quarterly"
)

// Cadence is a calendar interval. Months and years use time.AddDate.
type Cadence struct {
	Years  int
	Months int
	Days   int
}

// After returns t plus the cadence.
func (c Cadence) After(t time.Time) time.Time {
	return t.AddDate(c.Years, c.Months, c.Days)
}

// Before returns t minus the cadence.
func (c Cadence) Before(t time.Time) time.Time {
	return t.AddDate(-c.Years, -c.Months, -c.Days)
}

var cadencePattern = regexp.MustCompile(`^(\d+)[\s-]*(d|day|days|w|week|weeks|m|mo|month|months|y|yr|year|years)$`)

// ParseCadence parses a review interval or testing cadence.
// Named values are quarterly, semi-annual, annual, and monthly.
// Counted values look like 30d, 12m, 1y, or 2w.
func ParseCadence(raw string) (Cadence, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.Join(strings.Fields(s), "-")
	s = strings.ReplaceAll(s, "_", "-")
	switch s {
	case "quarterly", "quarter":
		return Cadence{Months: 3}, nil
	case "semi-annual", "semiannual", "biannual":
		return Cadence{Months: 6}, nil
	case "annual", "annually", "yearly":
		return Cadence{Years: 1}, nil
	case "monthly":
		return Cadence{Months: 1}, nil
	}
	match := cadencePattern.FindStringSubmatch(s)
	if match == nil {
		return Cadence{}, fmt.Errorf("invalid cadence %q", raw)
	}
	n, err := strconv.Atoi(match[1])
	if err != nil || n <= 0 {
		return Cadence{}, fmt.Errorf("invalid cadence %q", raw)
	}
	switch match[2] {
	case "d", "day", "days":
		return Cadence{Days: n}, nil
	case "w", "week", "weeks":
		return Cadence{Days: n * 7}, nil
	case "m", "mo", "month", "months":
		return Cadence{Months: n}, nil
	default:
		return Cadence{Years: n}, nil
	}
}

// PolicyReview is one policy inside the review reminder window, or past due.
type PolicyReview struct {
	Ref      string    `json:"ref"`
	Name     string    `json:"name"`
	Interval string    `json:"interval"`
	Status   string    `json:"status"`
	Due      time.Time `json:"due,omitzero"`
}

// PolicyReviewsDue returns policies that have never been approved, have an
// unreadable interval, or fall inside the reminder window (including overdue).
// defaultInterval and reminder fall back to 12 months and 30 days.
func PolicyReviewsDue(policies []domain.Policy, defaultInterval, reminder string, now time.Time) []PolicyReview {
	if strings.TrimSpace(defaultInterval) == "" {
		defaultInterval = DefaultReviewInterval
	}
	if strings.TrimSpace(reminder) == "" {
		reminder = DefaultReviewReminder
	}
	reminderCadence, reminderErr := ParseCadence(reminder)
	now = now.UTC()

	var out []PolicyReview
	for _, policy := range policies {
		ref := policy.ReferenceID
		if ref == "" {
			ref = policy.ID
		}
		interval := strings.TrimSpace(policy.ReviewInterval)
		if interval == "" {
			interval = defaultInterval
		}
		item := PolicyReview{Ref: ref, Name: policy.Name, Interval: interval}
		if policy.LastApprovedAt == nil {
			item.Status = "never_approved"
			out = append(out, item)
			continue
		}
		cadence, err := ParseCadence(interval)
		if err != nil {
			item.Status = "invalid_interval"
			out = append(out, item)
			continue
		}
		if reminderErr != nil {
			item.Status = "invalid_reminder"
			out = append(out, item)
			continue
		}
		due := cadence.After(policy.LastApprovedAt.UTC())
		item.Due = due
		if !now.Before(due) {
			item.Status = "overdue"
			out = append(out, item)
			continue
		}
		if !now.Before(reminderCadence.Before(due)) {
			item.Status = "due_soon"
			out = append(out, item)
		}
	}
	return out
}

// ControlTestFlag is a control whose last test is missing or older than its cadence.
type ControlTestFlag struct {
	Ref        string    `json:"ref"`
	Name       string    `json:"name"`
	Cadence    string    `json:"cadence"`
	Status     string    `json:"status"`
	LastTested time.Time `json:"last_tested,omitzero"`
	Due        time.Time `json:"due,omitzero"`
}

// ControlsOverdueForTesting returns controls that have never been tested, have
// an unreadable cadence, or whose last test is older than the cadence.
// defaultCadence falls back to quarterly.
func ControlsOverdueForTesting(controls []domain.Control, defaultCadence string, now time.Time) []ControlTestFlag {
	if strings.TrimSpace(defaultCadence) == "" {
		defaultCadence = DefaultTestingCadence
	}
	now = now.UTC()

	var out []ControlTestFlag
	for _, control := range controls {
		ref := control.ReferenceID
		if ref == "" {
			ref = control.ID
		}
		cadenceName := strings.TrimSpace(control.TestingCadence)
		if cadenceName == "" {
			cadenceName = defaultCadence
		}
		item := ControlTestFlag{Ref: ref, Name: control.Name, Cadence: cadenceName}
		parsed, err := ParseCadence(cadenceName)
		if err != nil {
			item.Status = "invalid_cadence"
			out = append(out, item)
			continue
		}
		if control.TestedDate == nil {
			item.Status = "never_tested"
			out = append(out, item)
			continue
		}
		item.LastTested = control.TestedDate.UTC()
		item.Due = parsed.After(item.LastTested)
		if !now.Before(item.Due) {
			item.Status = "overdue"
			out = append(out, item)
		}
	}
	return out
}

// EvidenceTasksForControl returns tasks whose control links include ref.
// A link matches a control ID or reference ID.
func EvidenceTasksForControl(tasks []domain.EvidenceTask, ref string) []domain.EvidenceTask {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil
	}
	var out []domain.EvidenceTask
	for _, task := range tasks {
		if taskLinksControl(task, ref) {
			out = append(out, task)
		}
	}
	return out
}

func taskLinksControl(task domain.EvidenceTask, ref string) bool {
	for _, id := range task.Controls {
		if strings.TrimSpace(id) == ref {
			return true
		}
	}
	for _, control := range task.RelatedControls {
		if control.ID == ref || control.ReferenceID == ref {
			return true
		}
	}
	return false
}
