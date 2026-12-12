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

package cmd

import (
	"strings"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/lifecycle"
	"github.com/grctool/grctool/internal/scheduler"
	"github.com/grctool/grctool/internal/storage"
)

// resolveTaskMappings turns task_mappings config into one mapping per task and
// schedule, in configuration order.
//
// An entry with task_ref maps that task, as written, under each schedule it
// names. An entry with family, framework, or tag maps every stored task that
// matches all the selectors it sets: family is the family of a linked control,
// framework matches the task or its framework codes, and tag a task tag. When an
// explicit entry and a group entry both cover a task under the same schedule,
// the explicit entry wins. An entry that names no schedule maps under "".
func resolveTaskMappings(entries []config.TaskMappingConfig, tasks []domain.EvidenceTask, controls []domain.Control) []scheduler.TaskToolMapping {
	type key struct{ task, schedule string }
	scheduleKeys := func(m config.TaskMappingConfig) []string {
		if names := m.ScheduleNames(); len(names) > 0 {
			return names
		}
		return []string{""}
	}

	explicit := map[key]bool{}
	for _, e := range entries {
		if strings.TrimSpace(e.TaskRef) == "" {
			continue
		}
		for _, sc := range scheduleKeys(e) {
			explicit[key{lifecycle.CanonicalTaskKey(e.TaskRef), sc}] = true
		}
	}

	var infos []lifecycle.Entity
	if len(tasks) > 0 {
		all := assembleStatusEntities(nil, nil, controls, tasks)
		infos = all[len(all)-len(tasks):]
	}

	var out []scheduler.TaskToolMapping
	emitted := map[key]bool{}
	emit := func(ref string, tools []string, schedule string) {
		k := key{lifecycle.CanonicalTaskKey(ref), schedule}
		if emitted[k] {
			return
		}
		emitted[k] = true
		out = append(out, scheduler.TaskToolMapping{TaskRef: ref, Tools: tools, Schedule: schedule})
	}
	for _, e := range entries {
		if strings.TrimSpace(e.TaskRef) != "" {
			for _, sc := range scheduleKeys(e) {
				emit(e.TaskRef, e.Tools, sc)
			}
			continue
		}
		if !e.IsGroup() {
			continue
		}
		for i, t := range tasks {
			if !groupMatches(e, t, infos[i]) {
				continue
			}
			ref := firstNonEmpty(t.ReferenceID, t.ID)
			for _, sc := range scheduleKeys(e) {
				if explicit[key{lifecycle.CanonicalTaskKey(ref), sc}] {
					continue
				}
				emit(ref, e.Tools, sc)
			}
		}
	}
	return out
}

// groupMatches reports whether a task satisfies every selector the entry sets.
func groupMatches(e config.TaskMappingConfig, t domain.EvidenceTask, info lifecycle.Entity) bool {
	if f := strings.TrimSpace(e.Framework); f != "" && !containsFold(info.Frameworks, f) {
		return false
	}
	if f := strings.TrimSpace(e.Family); f != "" && !containsFold(info.Families, f) {
		return false
	}
	if tag := strings.TrimSpace(e.Tag); tag != "" {
		found := false
		for _, tg := range t.Tags {
			if strings.EqualFold(strings.TrimSpace(tg.Name), tag) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// loadTaskMappings resolves the configured mappings against stored tasks. Group
// entries need storage; when storage cannot be read they match nothing.
func loadTaskMappings(cfg *config.Config) []scheduler.TaskToolMapping {
	var tasks []domain.EvidenceTask
	var controls []domain.Control
	for _, e := range cfg.Schedules.TaskMappings {
		if e.IsGroup() {
			if store, err := storage.NewStorage(cfg.Storage); err == nil {
				tasks, _ = store.GetAllEvidenceTasks()
				controls, _ = store.GetAllControls()
			}
			break
		}
	}
	return resolveTaskMappings(cfg.Schedules.TaskMappings, tasks, controls)
}

// scheduleNamesFor lists, comma separated, the schedules a task is mapped under.
func scheduleNamesFor(mappings []scheduler.TaskToolMapping, ref string) string {
	var names []string
	for _, m := range mappings {
		if m.Schedule != "" && lifecycle.CanonicalTaskKey(m.TaskRef) == lifecycle.CanonicalTaskKey(ref) {
			names = appendUnique(names, m.Schedule)
		}
	}
	return strings.Join(names, ", ")
}
