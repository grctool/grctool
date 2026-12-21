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

package utils

import (
	"fmt"
	"net/url"
	"strings"
	"unicode"
)

// reservedSegmentChars are characters that must never appear in a request
// path segment built from record data. A segment carrying any of them would
// change the structure of the URL instead of naming a resource.
const reservedSegmentChars = "/\\?#"

// EscapePathSegment validates id as a single URL path segment and returns it
// percent-encoded via url.PathEscape. Record identifiers are rejected rather
// than escaped when they are empty, equal to "." or "..", or contain a
// reserved character (slash, backslash, question mark, hash), or any control
// character: such values cannot name one resource and escaping them would
// silently turn malformed input into a different request path.
func EscapePathSegment(id string) (string, error) {
	if id == "" {
		return "", fmt.Errorf("invalid path segment: value is empty")
	}
	if id == "." || id == ".." {
		return "", fmt.Errorf("invalid path segment: %q is a relative path element", id)
	}
	for _, r := range id {
		switch {
		case strings.ContainsRune(reservedSegmentChars, r):
			return "", fmt.Errorf("invalid path segment: contains reserved character %q", r)
		case unicode.IsControl(r):
			return "", fmt.Errorf("invalid path segment: contains control character %q", r)
		}
	}
	return url.PathEscape(id), nil
}
