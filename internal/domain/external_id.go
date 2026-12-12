// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"errors"
	"strings"
)

// ErrNotFound says that a record is not stored. Any other error of a lookup
// says that it is not known whether it is.
var ErrNotFound = errors.New("not found")

// ExternalID is the ID a provider has for a record, or empty when the record is
// not linked to it. Spaces around an ID, as an edit by hand can leave, are not
// part of it.
func ExternalID(ids map[string]string, provider string) string {
	return strings.TrimSpace(ids[provider])
}

// SameExternalID reports whether two IDs of one provider name the same record.
// A blank ID names none. Every comparison of provider IDs is this one.
func SameExternalID(a, b string) bool {
	a = strings.TrimSpace(a)
	return a != "" && a == strings.TrimSpace(b)
}
