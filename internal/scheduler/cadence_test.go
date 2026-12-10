// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package scheduler

import (
	"testing"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/testhelpers"
)

func TestParseCadence(t *testing.T) {
	tests := []struct {
		raw    string
		want   Cadence
		wantOK bool
	}{
		{raw: "30d", want: Cadence{Days: 30}, wantOK: true},
		{raw: "12m", want: Cadence{Months: 12}, wantOK: true},
		{raw: "12 months", want: Cadence{Months: 12}, wantOK: true},
		{raw: "1y", want: Cadence{Years: 1}, wantOK: true},
		{raw: "2w", want: Cadence{Days: 14}, wantOK: true},
		{raw: "quarterly", want: Cadence{Months: 3}, wantOK: true},
		{raw: "semi-annual", want: Cadence{Months: 6}, wantOK: true},
		{raw: "semi annual", want: Cadence{Months: 6}, wantOK: true},
		{raw: "annual", want: Cadence{Years: 1}, wantOK: true},
		{raw: "monthly", want: Cadence{Months: 1}, wantOK: true},
		{raw: "", wantOK: false},
		{raw: "0d", wantOK: false},
		{raw: "whenever", wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.raw, func(t *testing.T) {
			got, err := ParseCadence(tt.raw)
			if tt.wantOK {
				if err != nil {
					t.Fatalf("ParseCadence(%q) error: %v", tt.raw, err)
				}
				if got != tt.want {
					t.Fatalf("ParseCadence(%q) = %+v, want %+v", tt.raw, got, tt.want)
				}
				return
			}
			if err == nil {
				t.Fatalf("ParseCadence(%q) succeeded, want error", tt.raw)
			}
		})
	}
}

func TestPolicyReviewsDue(t *testing.T) {
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	approvedOverdue := time.Date(2025, 6, 15, 0, 0, 0, 0, time.UTC)
	approvedSoon := time.Date(2025, 7, 1, 0, 0, 0, 0, time.UTC)
	approvedFresh := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)

	got := PolicyReviewsDue([]domain.Policy{
		{ReferenceID: "P1", Name: "Overdue", ReviewInterval: "12m", LastApprovedAt: &approvedOverdue},
		{ReferenceID: "P2", Name: "Soon", ReviewInterval: "12m", LastApprovedAt: &approvedSoon},
		{ReferenceID: "P3", Name: "Fresh", ReviewInterval: "12m", LastApprovedAt: &approvedFresh},
		{ReferenceID: "P4", Name: "Never"},
		{ReferenceID: "P5", Name: "Bad", ReviewInterval: "nope", LastApprovedAt: &approvedFresh},
	}, "", "30d", now)

	want := map[string]string{
		"P1": "overdue",
		"P2": "due_soon",
		"P4": "never_approved",
		"P5": "invalid_interval",
	}
	if len(got) != len(want) {
		t.Fatalf("got %d reviews, want %d: %+v", len(got), len(want), got)
	}
	for _, item := range got {
		status, ok := want[item.Ref]
		if !ok {
			t.Errorf("unexpected review %s", item.Ref)
			continue
		}
		if item.Status != status {
			t.Errorf("%s status %q, want %q", item.Ref, item.Status, status)
		}
	}
}

func TestControlsOverdueForTesting(t *testing.T) {
	now := time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)
	old := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	fresh := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)

	got := ControlsOverdueForTesting([]domain.Control{
		{ReferenceID: "C1", Name: "Old", TestingCadence: "quarterly", TestedDate: &old},
		{ReferenceID: "C2", Name: "Fresh", TestingCadence: "quarterly", TestedDate: &fresh},
		{ReferenceID: "C3", Name: "Never"},
		{ReferenceID: "C4", Name: "Bad", TestingCadence: "weekly-ish"},
	}, "", now)

	want := map[string]string{"C1": "overdue", "C3": "never_tested", "C4": "invalid_cadence"}
	if len(got) != len(want) {
		t.Fatalf("got %d flags, want %d: %+v", len(got), len(want), got)
	}
	for _, item := range got {
		if want[item.Ref] != item.Status {
			t.Errorf("%s status %q, want %q", item.Ref, item.Status, want[item.Ref])
		}
	}
}

func TestEvidenceTasksForControl(t *testing.T) {
	tasks := []domain.EvidenceTask{
		{ReferenceID: "ET1", Controls: []string{"C1"}},
		{ReferenceID: "ET2", RelatedControls: []domain.Control{{ReferenceID: "C1"}}},
		{ReferenceID: "ET3", Controls: []string{"C9"}},
	}
	got := EvidenceTasksForControl(tasks, "C1")
	if len(got) != 2 || got[0].ReferenceID != "ET1" || got[1].ReferenceID != "ET2" {
		t.Fatalf("got %+v", got)
	}
	if EvidenceTasksForControl(tasks, " ") != nil {
		t.Fatal("blank ref should match nothing")
	}
}

func TestGetDueSchedules_SkipsEventAndManual(t *testing.T) {
	s := newTestScheduler(t, []config.ScheduleConfig{
		{Name: "cron", Cron: "0 * * * *", Enabled: true},
		{Name: "after", Enabled: true, Trigger: "event", Event: "post_sync"},
		{Name: "by-hand", Enabled: true, Trigger: "manual", Cron: "0 * * * *"},
		{Name: "off", Enabled: false, Trigger: "event", Event: "post_sync"},
	})
	due, err := s.GetDueSchedules(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 1 || due[0].Name != "cron" {
		t.Fatalf("due = %+v, want only cron", due)
	}
	matched := s.SchedulesForEvent("Post_Sync")
	if len(matched) != 1 || matched[0].Name != "after" {
		t.Fatalf("event matches = %+v", matched)
	}
	if s.schedules[0].Trigger != TriggerPeriodic {
		t.Fatalf("empty trigger stored as %q", s.schedules[0].Trigger)
	}
}

func TestSchedulesForEvent_Empty(t *testing.T) {
	s := NewScheduler(nil, t.TempDir(), testhelpers.NewStubLogger())
	if got := s.SchedulesForEvent(EventPostSync); len(got) != 0 {
		t.Fatalf("got %+v", got)
	}
}
