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
	"testing"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/lifecycle"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Review finding 1: synced data links entities one way, and operators write
// task references in any padding or case.
func syncedShapeEntities() []lifecycle.Entity {
	policies := []domain.Policy{{
		ID: "p1", ReferenceID: "POL-1", Name: "Access", Framework: "SOC2", LifecycleState: "published",
		Controls: []domain.Control{{ID: "328100", ReferenceID: "CC6.1"}},
	}, {
		ID: "p2", ReferenceID: "POL-2", Name: "Other", Framework: "SOC2",
	}}
	controls := []domain.Control{{
		ID: "328100", ReferenceID: "CC6.1", Name: "Logical access", Framework: "SOC2", LifecycleState: "effective",
		// Tugboat embeds the task by numeric ID with no reference.
		RelatedEvidenceTasks: []domain.EvidenceTask{{ID: "328001", Name: "Access review"}},
	}}
	tasks := []domain.EvidenceTask{{
		ID: "328001", ReferenceID: "ET-0001", Name: "Access review", Framework: "SOC2", LifecycleState: "accepted",
		RelatedPolicies: []domain.Policy{{ID: "p1", ReferenceID: "POL-1"}},
	}}
	return assembleStatusEntities(nil, policies, controls, tasks)
}

func TestPeriodScope_FollowsOneWayLinksAndNormalizesRefs(t *testing.T) {
	for _, ref := range []string{"ET-0001", "ET-1", "ET1", "et-0001", "328001"} {
		t.Run(ref, func(t *testing.T) {
			period := &lifecycle.AuditPeriod{Name: "p", Tasks: []string{ref}}
			got := lifecycle.Filter{Period: period}.Apply(syncedShapeEntities())
			var refs []string
			for _, e := range got {
				refs = append(refs, e.Ref)
			}
			assert.ElementsMatch(t, []string{"ET-0001", "CC6.1", "POL-1"}, refs,
				"the task, its control (linked only from the control side), and its policy (linked through RelatedPolicies)")
		})
	}
}

func TestStatusEntities_TaskFamilyFromControlsRelatedTasks(t *testing.T) {
	for _, e := range syncedShapeEntities() {
		if e.Type == lifecycle.EntityEvidenceTask {
			assert.Equal(t, []string{"CC"}, e.Families, "a task linked only from its control still belongs to that control's family")
		}
	}
}

func TestStatusEntities_RelatedControlsFallBackToID(t *testing.T) {
	controls := []domain.Control{{ID: "9", ReferenceID: "CC1.1", LifecycleState: "effective"}}
	tasks := []domain.EvidenceTask{{ID: "t", ReferenceID: "ET-2",
		RelatedControls: []domain.Control{{ID: "9", ReferenceID: "cc1.1-renamed"}}}}
	ents := assembleStatusEntities(nil, nil, controls, tasks)
	var task lifecycle.Entity
	for _, e := range ents {
		if e.Type == lifecycle.EntityEvidenceTask {
			task = e
		}
	}
	require.Equal(t, []string{"CC"}, task.Families)
}

func TestTaskScheduleName_NormalizesRefs(t *testing.T) {
	cfg := configWithMappings("ET-1", "weekly")
	assert.Equal(t, "weekly", taskScheduleName(cfg, "ET-0001"))
	assert.Equal(t, "weekly", taskScheduleName(cfg, "et1"))
	assert.Equal(t, "", taskScheduleName(cfg, "ET-0002"))
}

func configWithMappings(ref, schedule string) *config.Config {
	return &config.Config{Schedules: config.SchedulesConfig{
		TaskMappings: []config.TaskMappingConfig{{TaskRef: ref, Schedule: schedule}},
	}}
}
