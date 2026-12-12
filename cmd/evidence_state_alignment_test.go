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

	"github.com/grctool/grctool/internal/lifecycle"
	"github.com/grctool/grctool/internal/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// FEAT-003 criterion 7: the lifecycle evidence-task states and
// LocalEvidenceState describe the same phases.
func TestLocalEvidenceState_CoversEveryLifecycleTaskState(t *testing.T) {
	for _, s := range lifecycle.NewEvidenceTaskStateMachine().States {
		got, err := models.ParseLocalEvidenceState(string(s))
		require.NoError(t, err, "lifecycle state %q has no LocalEvidenceState", s)
		assert.Equal(t, string(s), got.LifecycleName(), "round trip for %q", s)
	}
}

func TestStatusDisplay_ScheduledAndCollecting(t *testing.T) {
	assert.Equal(t, "Scheduled", formatStateLabel(models.StateScheduled))
	assert.Equal(t, "Collecting", formatStateLabel(models.StateCollecting))
	assert.Equal(t, 2, countWithEvidence(map[models.LocalEvidenceState]int{
		models.StateNoEvidence: 4, models.StateScheduled: 3, models.StateCollecting: 1,
		models.StateGenerated: 1, models.StateAccepted: 1,
	}), "scheduled and collecting tasks are not evidence found")
}
