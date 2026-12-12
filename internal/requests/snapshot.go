// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package requests

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/grctool/grctool/internal/naming"
)

// snapshot reads each evidence file of a package build once. The digest a score
// is compared with is that of the bytes read then, and those bytes are what goes
// into the ZIP.
type snapshot struct {
	dir          string // holds the copies; "" keeps none
	evidenceRoot string
	files        map[string]snapshotFile
}

type snapshotFile struct {
	copy string
	sum  string
}

// read hashes a file, keeping a copy of the bytes when the package needs them.
func (s *snapshot) read(path string, keep bool) (_ snapshotFile, err error) {
	keep = keep && s.dir != ""
	if file, ok := s.files[path]; ok && (file.copy != "" || !keep) {
		return file, nil
	}
	relative, err := filepath.Rel(s.evidenceRoot, path)
	if err != nil || !filepath.IsLocal(relative) {
		return snapshotFile{}, fmt.Errorf("evidence file %s is outside the evidence directory", path)
	}
	root, err := os.OpenRoot(s.evidenceRoot)
	if err != nil {
		return snapshotFile{}, fmt.Errorf("cannot read evidence file %s: %w", path, err)
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	if linkErr := naming.RejectEvidenceLinks(root, relative); linkErr != nil {
		return snapshotFile{}, linkErr
	}
	in, err := root.Open(relative)
	if err != nil {
		return snapshotFile{}, fmt.Errorf("cannot read evidence file %s: %w", path, err)
	}
	defer func() { err = errors.Join(err, in.Close()) }()
	hash := sha256.New()
	var out io.Writer = hash
	var file snapshotFile
	var copyFile *os.File
	if keep {
		copyFile, err = os.CreateTemp(s.dir, "file-*")
		if err != nil {
			return snapshotFile{}, fmt.Errorf("copy evidence file %s: %w", path, err)
		}
		file.copy = copyFile.Name()
		out = io.MultiWriter(copyFile, hash)
	}
	_, copyErr := io.Copy(out, in)
	if copyFile != nil {
		copyErr = errors.Join(copyErr, copyFile.Close())
	}
	if copyErr != nil {
		return snapshotFile{}, fmt.Errorf("cannot read evidence file %s: %w", path, copyErr)
	}
	file.sum = hex.EncodeToString(hash.Sum(nil))
	s.files[path] = file
	return file, nil
}

// window reads a window's files. A file that cannot be read gets its Err set.
// The sums are those of the readable files.
func (s *snapshot) window(found []naming.WindowFile) []naming.FileSum {
	var sums []naming.FileSum
	for i, file := range found {
		if file.Err != nil {
			continue
		}
		read, err := s.read(file.Path, file.State != naming.StateArchive)
		if err != nil {
			found[i].Err = err
			continue
		}
		sums = append(sums, naming.FileSum{Name: naming.OriginalName(file, read.sum), SHA256: read.sum})
	}
	return naming.SortSums(sums)
}
