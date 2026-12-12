// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/grctool/grctool/internal/models"
	"github.com/grctool/grctool/internal/naming"
)

func (us *Storage) uploadCache(taskRef, window string) string {
	return filepath.Join(us.getEvidenceWindowDir(taskRef, window), submissionMetadataDir, "upload-cache")
}

// SnapshotUpload takes a private copy whose name, size and digest describe the bytes to send.
func (us *Storage) SnapshotUpload(taskRef, window string, file models.EvidenceFileRef) (_ models.EvidenceFileRef, err error) {
	name := filepath.FromSlash(file.Filename)
	if !filepath.IsLocal(name) || name == "." {
		return file, fmt.Errorf("invalid evidence filename %q", file.Filename)
	}
	if !filepath.IsLocal(file.RelativePath) {
		return file, fmt.Errorf("invalid evidence source %q", file.RelativePath)
	}
	root, _, prefix, err := naming.OpenDataPath(us.dataDir, filepath.Join("evidence", taskRef, window))
	if err != nil {
		return file, err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	evidencePath := filepath.Join(us.dataDir, file.RelativePath)
	rootDir := filepath.Join(us.dataDir, prefix)
	var source *os.File
	for _, dir := range us.windowDirs(taskRef, window) {
		withinWindow, relErr := filepath.Rel(dir, evidencePath)
		if relErr != nil || !filepath.IsLocal(withinWindow) {
			continue
		}
		relativeDir, relErr := filepath.Rel(rootDir, dir)
		if relErr != nil {
			return file, relErr
		}
		sourceName := filepath.Join(relativeDir, withinWindow)
		if linkErr := naming.RejectEvidenceLinks(root, sourceName); linkErr != nil {
			return file, linkErr
		}
		source, err = root.Open(sourceName)
		if err != nil {
			return file, err
		}
		break
	}
	if source == nil {
		return file, fmt.Errorf("evidence source %q is outside its task window", file.RelativePath)
	}
	defer func() { err = errors.Join(err, source.Close()) }()
	info, err := source.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return file, fmt.Errorf("%s is not a readable regular file", file.Filename)
	}
	cache, err := filepath.Rel(rootDir, us.uploadCache(taskRef, window))
	if err != nil {
		return file, err
	}
	if linkErr := naming.RejectEvidenceLinks(root, cache); linkErr != nil {
		return file, linkErr
	}
	if mkdirErr := root.MkdirAll(cache, 0700); mkdirErr != nil {
		return file, mkdirErr
	}
	var random [8]byte
	if _, randomErr := rand.Read(random[:]); randomErr != nil {
		return file, randomErr
	}
	tmpName := filepath.Join(cache, ".snapshot-"+strconv.FormatUint(binary.BigEndian.Uint64(random[:]), 10))
	tmp, err := root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return file, err
	}
	defer func() {
		if removeErr := root.Remove(tmpName); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			err = errors.Join(err, fmt.Errorf("remove staged upload: %w", removeErr))
		}
	}()
	hash := sha256.New()
	size, copyErr := io.Copy(io.MultiWriter(tmp, hash), source)
	if joinErr := errors.Join(copyErr, tmp.Sync(), tmp.Close()); joinErr != nil {
		return file, joinErr
	}
	file.SizeBytes, file.ChecksumSHA256 = size, hex.EncodeToString(hash.Sum(nil))
	dest := filepath.Join(cache, file.ChecksumSHA256, name)
	if err := naming.RejectEvidenceLinks(root, dest); err != nil {
		return file, err
	}
	if mkdirErr := root.MkdirAll(filepath.Dir(dest), 0700); mkdirErr != nil {
		return file, mkdirErr
	}
	if renameErr := root.Rename(tmpName, dest); renameErr != nil {
		return file, renameErr
	}
	file.RelativePath = filepath.Join(prefix, dest)
	return file, nil
}

// ArchiveAcceptedUpload saves the accepted snapshot even if the working copy changed.
// A pending record can be recovered without making another network request.
// The copy goes where new evidence goes; every working copy of those bytes, in
// whichever folder of the window, is removed.
func (us *Storage) ArchiveAcceptedUpload(taskRef, window string, file models.EvidenceFileRef) (_ models.EvidenceFileRef, _ bool, err error) {
	name := filepath.FromSlash(file.Filename)
	if !filepath.IsLocal(name) {
		return file, false, fmt.Errorf("refused evidence file name %q", file.Filename)
	}
	digest, err := hex.DecodeString(file.ChecksumSHA256)
	if err != nil || len(digest) != sha256.Size {
		return file, false, fmt.Errorf("invalid accepted evidence checksum for %q", file.Filename)
	}
	root, _, prefix, err := naming.OpenDataPath(us.dataDir, filepath.Join("evidence", taskRef, window))
	if err != nil {
		return file, false, err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	dirs := us.windowDirs(taskRef, window)
	for i, dir := range dirs {
		dirs[i], err = filepath.Rel(filepath.Join(us.dataDir, prefix), dir)
		if err != nil {
			return file, false, err
		}
	}
	snapshot := filepath.Join(dirs[0], submissionMetadataDir, "upload-cache", file.ChecksumSHA256, name)
	for _, dir := range dirs {
		candidate := filepath.Join(dir, submissionMetadataDir, "upload-cache", file.ChecksumSHA256, name)
		if err := naming.RejectEvidenceLinks(root, candidate); err != nil {
			return file, false, err
		}
		if _, statErr := root.Stat(candidate); statErr == nil {
			snapshot = candidate
			break
		}
	}
	base := filepath.Base(name)
	submittedDir := filepath.Join(dirs[0], naming.SubfolderSubmitted, filepath.Dir(name))
	if err := naming.RejectEvidenceLinks(root, submittedDir); err != nil {
		return file, false, err
	}
	if mkdirErr := root.MkdirAll(submittedDir, 0700); mkdirErr != nil {
		return file, false, mkdirErr
	}
	dest := filepath.Join(submittedDir, base)
	for i := 0; ; i++ {
		if err := naming.RejectEvidenceLinks(root, dest); err != nil {
			return file, false, err
		}
		copyErr := copyAcceptedSnapshot(root, snapshot, dest, file.ChecksumSHA256)
		if copyErr == nil {
			break
		}
		if !errors.Is(copyErr, os.ErrExist) {
			return file, false, copyErr
		}
		ext := filepath.Ext(base)
		suffix := "_" + file.ChecksumSHA256[:min(12, len(file.ChecksumSHA256))]
		if i > 0 {
			suffix += fmt.Sprintf("_%d", i+1)
		}
		stem := strings.TrimSuffix(base, ext)
		if len(ext) > 32 {
			stem, ext = base, ""
		}
		for len(stem)+len(suffix)+len(ext) > 255 {
			_, size := utf8.DecodeLastRuneInString(stem)
			stem = stem[:len(stem)-size]
		}
		dest = filepath.Join(submittedDir, stem+suffix+ext)
	}
	var sent, different bool
	for _, dir := range dirs {
		working := filepath.Join(dir, name)
		if err := naming.RejectEvidenceLinks(root, working); err != nil {
			return file, false, err
		}
		digest, checksumErr := rootFileChecksum(root, working)
		switch {
		case errors.Is(checksumErr, os.ErrNotExist):
		case checksumErr != nil:
			return file, false, checksumErr
		case digest == file.ChecksumSHA256:
			if err := root.Remove(working); err != nil {
				return file, false, err
			}
			sent = true
		default:
			different = true
		}
	}
	file.RelativePath, file.ArchivePending = filepath.Join(prefix, dest), false
	// Another folder's file of the same name is its own file, not a new version.
	return file, different && !sent, nil
}

// copyAcceptedSnapshot publishes without hard links. The receipt identifies an
// interrupted exclusive copy so a retry can repair it without selecting a new name.
func copyAcceptedSnapshot(root *os.Root, snapshot, dest, digest string) error {
	receipt := naming.UploadReceipt(filepath.Dir(dest), filepath.Base(dest))
	if got, err := rootFileChecksum(root, dest); err == nil {
		if got == digest {
			if removeErr := root.Remove(receipt); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
				return removeErr
			}
			return nil
		}
		owner, ownerErr := root.ReadFile(receipt)
		if ownerErr != nil || string(owner) != digest {
			return os.ErrExist
		}
		// Protect an unrelated replacement, even if an old receipt is present.
		if compareErr := compareArchivePrefix(root, snapshot, dest); compareErr != nil {
			return compareErr
		}
		if removeErr := root.Remove(dest); removeErr != nil {
			return removeErr
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	source, err := root.Open(snapshot)
	if err != nil {
		return err
	}
	defer source.Close()
	if publishErr := publishSubmissionMetadataAt(root, receipt, []byte(digest)); publishErr != nil {
		return publishErr
	}
	target, err := root.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return errors.Join(err, root.Remove(receipt))
	}
	_, copyErr := io.Copy(target, source)
	if joinErr := errors.Join(copyErr, target.Sync(), target.Close()); joinErr != nil {
		return joinErr
	}
	actual, err := rootFileChecksum(root, dest)
	if err != nil {
		return err
	}
	if actual != digest {
		return fmt.Errorf("archived upload %s does not match its accepted checksum", filepath.Base(dest))
	}
	return root.Remove(receipt)
}

func rootFileChecksum(root *os.Root, path string) (string, error) {
	file, err := root.Open(path)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	_, readErr := io.Copy(hash, file)
	if err := errors.Join(readErr, file.Close()); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func uploadCopyReceipt(dir, name string) string { return naming.UploadReceipt(dir, name) }

// IsIncompleteAcceptedUpload excludes an interrupted exclusive copy from listings.
func IsIncompleteAcceptedUpload(dir, name string) bool {
	// Only the local submitted folder has upload copy receipts.
	if filepath.Base(dir) != naming.SubfolderSubmitted {
		return false
	}
	_, err := os.Stat(naming.UploadReceipt(dir, name))
	return err == nil
}

func compareArchivePrefix(root *os.Root, snapshot, dest string) error {
	source, err := root.Open(snapshot)
	if err != nil {
		return err
	}
	defer source.Close()
	target, err := root.Open(dest)
	if err != nil {
		return err
	}
	defer target.Close()
	buf, want := make([]byte, 32768), make([]byte, 32768)
	for {
		n, err := target.Read(buf)
		if n > 0 {
			if _, readErr := io.ReadFull(source, want[:n]); readErr != nil || !bytes.Equal(buf[:n], want[:n]) {
				return os.ErrExist
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// CleanUploadCache releases snapshots that are no longer needed. The caller must
// hold the submission run lease so neither the cache nor its records can change
// during the sweep.
func (us *Storage) CleanUploadCache(taskRef, window string) error {
	var caches []string
	for _, dir := range us.windowDirs(taskRef, window) {
		cache := filepath.Join(dir, submissionMetadataDir, "upload-cache")
		if _, err := os.Stat(cache); err == nil {
			caches = append(caches, cache)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if len(caches) == 0 {
		return nil
	}

	type snapshotKey struct{ digest, filename string }
	protected := make(map[snapshotKey]bool)
	rememberUploads := func(uploads []models.EvidenceUpload) {
		for _, upload := range uploads {
			if upload.Status == "unknown" || upload.Status == "accepted" {
				protected[snapshotKey{upload.SHA256, upload.Filename}] = true
			}
		}
	}
	accepted := make(map[snapshotKey]models.EvidenceFileRef)
	current, err := us.LoadSubmission(taskRef, window)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if current != nil {
		rememberUploads(current.Uploads)
		if current.Status != "draft" {
			for _, file := range current.EvidenceFiles {
				accepted[snapshotKey{file.ChecksumSHA256, file.Filename}] = file
			}
		}
	}
	history, err := us.LoadSubmissionHistory(taskRef, window)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if history != nil {
		for _, entry := range history.Entries {
			rememberUploads(entry.Uploads)
		}
	}

	drop := func(path, digest, filename string) (bool, error) {
		key := snapshotKey{digest, filename}
		if record, ok := accepted[key]; ok {
			if record.ArchivePending {
				return false, nil
			}
			durablePath, found := us.AcceptedCopy(taskRef, window, record)
			if !found {
				return false, nil
			}
			saved, err := os.Stat(durablePath)
			if err != nil {
				return false, nil
			}
			cached, err := os.Lstat(path)
			if err != nil {
				return false, err
			}
			if os.SameFile(saved, cached) {
				return false, nil
			}
		} else if protected[key] {
			return false, nil
		}
		return true, os.Remove(path)
	}
	for _, cache := range caches {
		if err := cleanCache(cache, drop); err != nil {
			return err
		}
	}
	return nil
}

func cleanCache(cache string, drop func(path, digest, filename string) (bool, error)) error {
	digests, err := os.ReadDir(cache)
	if err != nil {
		return err
	}
	for _, digest := range digests {
		dir := filepath.Join(cache, digest.Name())
		if !digest.IsDir() {
			if suffix, ok := strings.CutPrefix(digest.Name(), ".snapshot-"); ok && digest.Type().IsRegular() {
				if _, parseErr := strconv.ParseUint(suffix, 10, 64); parseErr == nil {
					if removeErr := os.Remove(dir); removeErr != nil {
						return removeErr
					}
				}
			}
			continue
		}
		if raw, decodeErr := hex.DecodeString(digest.Name()); decodeErr != nil || len(raw) != sha256.Size {
			continue
		}
		if _, cleanupErr := cleanSnapshots(dir, "", digest.Name(), drop); cleanupErr != nil {
			return cleanupErr
		}
	}
	entries, err := os.ReadDir(cache)
	if err == nil && len(entries) == 0 {
		return os.Remove(cache)
	}
	return err
}

// cleanSnapshots drops the snapshots under one digest, and the directory when
// nothing is left in it. Links and special files are kept.
func cleanSnapshots(dir, prefix, digest string, drop func(path, digest, filename string) (bool, error)) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	remaining := len(entries)
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		var removed bool
		switch {
		case entry.IsDir():
			removed, err = cleanSnapshots(path, prefix+entry.Name()+"/", digest, drop)
		case entry.Type().IsRegular():
			removed, err = drop(path, digest, prefix+entry.Name())
		}
		if err != nil {
			return false, err
		}
		if removed {
			remaining--
		}
	}
	if remaining > 0 {
		return false, nil
	}
	return true, os.Remove(dir)
}
