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

// Package taskref holds the evidence task-reference resolution algorithm
// shared by internal/storage and internal/testhelpers. It has no dependency
// on either package, which keeps it importable from both without an import
// cycle. Callers should use storage.ResolveEvidenceTask rather than this
// package directly unless they cannot import internal/storage.
package taskref

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/grctool/grctool/internal/domain"
)

// nativeRefPattern matches a native evidence task reference in any of the
// "ET-N", "ETN", or "ET N" forms, case-insensitively, capturing the numeric
// portion regardless of zero-padding.
var nativeRefPattern = regexp.MustCompile(`^ET[-\s]?(\d+)$`)

// NotFoundError is returned by Resolve when ref does not match any task by
// ID, native reference, or external ID.
type NotFoundError struct {
	Ref string
}

func (e *NotFoundError) Error() string {
	return fmt.Sprintf(
		"evidence task not found: %q (expected a task ID, a native reference such as ET-0001/ET1/ET 1, or a known external ID)",
		e.Ref,
	)
}

// Resolve resolves a task-ref string to the matching task in tasks. ref may
// be a numeric Tugboat ID, a raw task.ID string, a native reference
// (ET-NNNN, ETNNNN, or "ET NNNN", case-insensitive, any digit
// count/zero-padding), or a provider external ID. Resolution is attempted
// in that order:
//
//  1. exact match against task.ID
//  2. native reference match against task.ReferenceID
//  3. external ID match against task.ExternalIDs, across all providers
//
// It never derives a task ID from an arithmetic offset. If ref matches
// nothing, Resolve returns a *NotFoundError.
func Resolve(tasks []domain.EvidenceTask, ref string) (*domain.EvidenceTask, error) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return nil, &NotFoundError{Ref: ref}
	}

	for i := range tasks {
		if tasks[i].ID == trimmed {
			return &tasks[i], nil
		}
	}

	if refNum, ok := parseNativeRefNumber(trimmed); ok {
		for i := range tasks {
			if n, ok := parseNativeRefNumber(tasks[i].ReferenceID); ok && n == refNum {
				return &tasks[i], nil
			}
		}
	}

	for i := range tasks {
		for _, externalID := range tasks[i].ExternalIDs {
			if externalID == trimmed {
				return &tasks[i], nil
			}
		}
	}

	return nil, &NotFoundError{Ref: ref}
}

// parseNativeRefNumber extracts the numeric portion of a native evidence
// task reference such as "ET-0001", "ET1", or "ET 1". It reports false if s
// does not match the native reference shape.
func parseNativeRefNumber(s string) (int, bool) {
	m := nativeRefPattern.FindStringSubmatch(strings.ToUpper(strings.TrimSpace(s)))
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, false
	}
	return n, true
}
