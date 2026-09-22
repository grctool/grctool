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

package storage

import (
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/taskref"
)

// TaskNotFoundError is returned by ResolveEvidenceTask when ref does not
// match any task by ID, native reference, or external ID.
type TaskNotFoundError = taskref.NotFoundError

// ResolveEvidenceTask resolves a task-ref string to the matching task in
// tasks. ref may be a numeric Tugboat ID, a raw task.ID string, a native
// reference (ET-NNNN, ETNNNN, or "ET NNNN", case-insensitive, any digit
// count/zero-padding), or a provider external ID. Resolution is attempted
// in that order:
//
//  1. exact match against task.ID
//  2. native reference match against task.ReferenceID
//  3. external ID match against task.ExternalIDs, across all providers
//
// It never derives a task ID from an arithmetic offset. If ref matches
// nothing, ResolveEvidenceTask returns a *TaskNotFoundError.
func ResolveEvidenceTask(tasks []domain.EvidenceTask, ref string) (*domain.EvidenceTask, error) {
	return taskref.Resolve(tasks, ref)
}
