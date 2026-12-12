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
		if first == "evidence" {
			if linkErr := RejectEvidenceLinks(root, name); linkErr != nil {
				return nil, "", "", errors.Join(linkErr, root.Close())
			}
		}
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
	if first == "evidence" {
		if err := RejectEvidenceLinks(child, rest); err != nil {
			return nil, "", "", errors.Join(err, child.Close())
		}
	}
	return child, rest, first, nil
}

// EvidenceLinkError identifies a refused link below the selected evidence root.
func EvidenceLinkError(path string) error {
	return fmt.Errorf("%s: grctool does not follow links inside the evidence folder; move the files in or link the whole evidence folder", path)
}

// RejectEvidenceLinks checks every existing component below an open root.
// Missing components are allowed so callers can prepare a new path.
func RejectEvidenceLinks(root *os.Root, relative string) error {
	return rejectLinks(root, relative, EvidenceLinkError)
}

// CheckDataPath verifies that a managed path only uses links at the data
// directory or its immediate folder boundary. Missing paths are allowed.
func CheckDataPath(dataDir, path string) (err error) {
	relative, err := filepath.Rel(dataDir, path)
	if err != nil {
		return err
	}
	root, name, _, err := OpenDataPath(dataDir, relative)
	if errors.Is(err, os.ErrNotExist) {
		if _, statErr := os.Stat(dataDir); errors.Is(statErr, os.ErrNotExist) {
			return nil
		}
	}
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	return rejectLinks(root, name, func(link string) error {
		return fmt.Errorf("%s: grctool does not follow links inside storage folders; move the files in or link the whole top-level folder", link)
	})
}

func rejectLinks(root *os.Root, relative string, linkError func(string) error) error {
	if !filepath.IsLocal(relative) {
		return fmt.Errorf("path outside storage folder: %s", relative)
	}
	var prefix string
	for _, part := range strings.Split(relative, string(filepath.Separator)) {
		prefix = filepath.Join(prefix, part)
		info, err := root.Lstat(prefix)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		path := filepath.Join(root.Name(), prefix)
		if err != nil {
			return fmt.Errorf("inspect %s: %w", path, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return linkError(path)
		}
	}
	return nil
}

// CheckEvidenceLinks checks an evidence path before its directory is created or read.
func CheckEvidenceLinks(evidenceRoot, path string) (err error) {
	relative, err := filepath.Rel(evidenceRoot, path)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(evidenceRoot)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	return RejectEvidenceLinks(root, relative)
}
