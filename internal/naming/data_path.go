// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package naming

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// OpenDataPath roots a data-relative path at the data directory or at a
// directly linked child directory. The returned name is relative to that
// root, and prefix converts names in that root back to data-relative names.
func OpenDataPath(dataDir, name string) (*os.Root, string, string, error) {
	if !filepath.IsLocal(name) {
		return nil, "", "", fmt.Errorf("path outside data directory: %s", filepath.Join(dataDir, name))
	}
	name = filepath.Clean(name)
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return nil, "", "", err
	}
	first, rest, nested := strings.Cut(name, string(filepath.Separator))
	if !nested {
		return root, name, "", nil
	}
	info, err := root.Lstat(first)
	if errors.Is(err, os.ErrNotExist) || err == nil && info.Mode()&os.ModeSymlink == 0 {
		return root, name, "", nil
	}
	if err != nil {
		return nil, "", "", errors.Join(fmt.Errorf("inspect %s: %w", filepath.Join(dataDir, first), err), root.Close())
	}
	// Open the chosen directory once. Descendants are opened through its handle.
	child, err := os.OpenRoot(filepath.Join(dataDir, first))
	if closeErr := root.Close(); closeErr != nil {
		err = errors.Join(err, closeErr)
	}
	if err != nil {
		if child != nil {
			err = errors.Join(err, child.Close())
		}
		return nil, "", "", err
	}
	return child, rest, first, nil
}
