// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package naming

import "strings"

// IsFilesystemMetadata reports files that Finder may create alongside evidence.
func IsFilesystemMetadata(name string) bool {
	return strings.EqualFold(name, ".DS_Store") || strings.HasPrefix(name, "._")
}
