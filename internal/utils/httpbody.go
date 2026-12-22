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
	"errors"
	"fmt"
	"io"
)

// ErrBodyTooLarge reports that a reader delivered more bytes than the caller
// allows. Wrap it with %w so callers can detect it with errors.Is.
var ErrBodyTooLarge = errors.New("response body too large")

// ReadLimited reads from r up to max bytes inclusive. It returns
// ErrBodyTooLarge when the stream holds more than max bytes, without pulling
// the remainder into memory. A zero max rejects any non-empty body.
func ReadLimited(r io.Reader, max int64) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > max {
		return nil, fmt.Errorf("%w: read %d bytes, limit %d", ErrBodyTooLarge, len(body), max)
	}
	return body, nil
}
