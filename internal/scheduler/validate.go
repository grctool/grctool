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

package scheduler

import (
	"fmt"
	"slices"
	"strings"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/events"
)

func init() {
	// Validate the schedules and audit period sections whenever configuration
	// is loaded, so a bad cron expression fails at startup rather than at run.
	config.RegisterValidator(func(c *config.Config) error {
		if err := ValidateConfig(c.Schedules); err != nil {
			return err
		}
		if _, err := AuditPeriodsFromConfig(c.Lifecycle.AuditPeriods); err != nil {
			return fmt.Errorf("invalid lifecycle.audit_periods: %w", err)
		}
		return nil
	})
}

// ValidateConfig checks the schedules section of the configuration and returns
// every problem it finds, so an operator fixes them in one pass. It checks that
// names are present and unique, the trigger is known, periodic schedules have a
// valid cron expression or named interval, event schedules name an event, and
// task mappings point at a configured schedule.
func ValidateConfig(cfg config.SchedulesConfig) error {
	var problems []string
	names := map[string]bool{}
	for i, sc := range cfg.Schedules {
		label := fmt.Sprintf("schedules.schedules[%d]", i)
		if strings.TrimSpace(sc.Name) == "" {
			problems = append(problems, label+": name is required")
		} else {
			label = fmt.Sprintf("schedule %q", sc.Name)
			if names[sc.Name] {
				problems = append(problems, label+": duplicate name")
			}
			names[sc.Name] = true
		}

		switch NormalizeTrigger(sc.Trigger) {
		case TriggerPeriodic:
			if strings.TrimSpace(sc.Cron) == "" {
				problems = append(problems, label+": cron is required for a periodic schedule")
			} else if _, err := parseCron(sc.Cron); err != nil {
				problems = append(problems, fmt.Sprintf("%s: %v", label, err))
			}
		case TriggerEvent:
			switch {
			case strings.TrimSpace(sc.Event) == "":
				problems = append(problems, label+": event is required when trigger is event")
			case !slices.ContainsFunc(events.Names, func(name string) bool {
				return strings.EqualFold(name, strings.TrimSpace(sc.Event))
			}):
				problems = append(problems, fmt.Sprintf("%s: unknown event %q (valid events: %s)",
					label, sc.Event, strings.Join(events.Names, ", ")))
			}
		case TriggerManual:
		default:
			problems = append(problems, fmt.Sprintf("%s: unknown trigger %q (want periodic, event, or manual)", label, sc.Trigger))
		}
	}
	for i, m := range cfg.TaskMappings {
		label := fmt.Sprintf("task mapping %q", m.TaskRef)
		switch {
		case strings.TrimSpace(m.TaskRef) == "" && !m.IsGroup():
			label = fmt.Sprintf("task_mappings[%d]", i)
			problems = append(problems, label+": needs task_ref, or family, framework, or tag")
		case strings.TrimSpace(m.TaskRef) != "" && m.IsGroup():
			problems = append(problems, label+": task_ref cannot be combined with family, framework, or tag")
		case strings.TrimSpace(m.TaskRef) == "":
			label = fmt.Sprintf("task mapping %d (group)", i)
		}
		for _, n := range m.ScheduleNames() {
			if !names[n] {
				problems = append(problems, fmt.Sprintf("%s: unknown schedule %q", label, n))
			}
		}
	}
	if cfg.Parallel < 0 {
		problems = append(problems, fmt.Sprintf("schedules.parallel must be 0 or more, got %d", cfg.Parallel))
	}
	if len(problems) == 0 {
		return nil
	}
	return fmt.Errorf("invalid schedule configuration:\n  - %s", strings.Join(problems, "\n  - "))
}
