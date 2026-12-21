// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package naming

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/domain"
)

// Where a window file is.
const (
	StateCurrent   = "current"
	StateSubmitted = "submitted"
	StateArchive   = "archive"
)

// WindowFile is one file of a task's window.
type WindowFile struct {
	// Name is the path within the window. A submitted file keeps the name it
	// had before it moved to .submitted/.
	Name string
	Path string
	// Folder is the task folder that holds the file.
	Folder string
	// Window is the window folder that holds the file.
	Window string
	State  string
	// Err says why the file cannot be read. Its content is unknown.
	Err     error
	Size    int64
	ModTime time.Time
}

// FileSum identifies one evidence file by name and content.
type FileSum struct {
	Name   string `json:"name" yaml:"name"`
	SHA256 string `json:"sha256" yaml:"sha256"`
}

// TaskWindowFiles returns every evidence file of a task's window, from every
// folder that belongs to the task. Evaluate, the out-of-date check, update,
// review, status and package all read a window through it.
//
// Nested folders count. Hidden files and folders, other than .submitted/, do
// not (submission records, the upload cache and retrieval staging are all
// hidden). Nor do the collection plan files grctool writes, a copy into
// .submitted/ that was interrupted, or what retrieval writes into archive/ about
// its files. A file that cannot be read is returned with its Err set; the caller
// decides what that stops. This is the one rule for what is evidence.
//
// A file with a recorded collection time belongs to the window that time falls
// in, whatever window folder holds it. A file without one belongs to its folder.
func TaskWindowFiles(evidenceRoot, taskRef, window string) ([]WindowFile, error) {
	if err := checkComponents(taskRef, window); err != nil {
		return nil, err
	}
	folders, err := ReadFolders(evidenceRoot)
	if err != nil {
		return nil, err
	}
	return folders.WindowFiles(taskRef, window)
}

// WindowFiles is TaskWindowFiles for folders already read.
func (f Folders) WindowFiles(taskRef, window string) (_ []WindowFile, err error) {
	if checkErr := checkComponents(taskRef, window); checkErr != nil {
		return nil, checkErr
	}
	dirs := f.TaskDirs(taskRef)
	if len(dirs) == 0 {
		return nil, nil
	}
	root, err := os.OpenRoot(f.root)
	if err != nil {
		return nil, fmt.Errorf("cannot read evidence folder %s: %w", f.root, err)
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	records := f.toolRecords(taskRef)
	first, last, dated := domain.EvidenceWindowDates(window)
	var files []WindowFile
	for _, other := range f.windowNames(dirs, records, window, dated) {
		found, listErr := f.listTaskWindow(root, dirs, other)
		if listErr != nil {
			// Another window's folder that cannot be listed adds nothing here.
			if other != window {
				continue
			}
			return nil, listErr
		}
		times := CollectedTimes{files: f.recorded(records, taskRef, other)}
		for _, file := range found {
			at, recorded := fileTime(times, file)
			switch {
			case recorded && dated:
				if at.Before(first) || !at.Before(last.AddDate(0, 0, 1)) {
					continue
				}
			case other != window:
				continue
			}
			files = append(files, file)
		}
	}
	return files, nil
}

// listTaskWindow lists one window folder in every folder of a task.
func (f Folders) listTaskWindow(root *os.Root, dirs []string, window string) ([]WindowFile, error) {
	var files []WindowFile
	for _, dir := range dirs {
		folder := filepath.Base(dir)
		if misplaced, is := f.owners[folder].misplaced[window]; is {
			warnOnce(misplaced.Error())
			continue
		}
		if err := RejectEvidenceLinks(root, filepath.Join(folder, window)); err != nil {
			return nil, err
		}
		if _, statErr := root.Stat(folder); statErr != nil {
			return nil, fmt.Errorf("cannot read evidence folder %s: %w", dir, statErr)
		}
		relativeWindow := filepath.Join(folder, window)
		if _, statErr := root.Stat(relativeWindow); statErr != nil {
			if _, linkErr := root.Lstat(relativeWindow); os.IsNotExist(statErr) && os.IsNotExist(linkErr) {
				continue
			}
			return nil, fmt.Errorf("cannot read evidence folder %s: %w", filepath.Join(dir, window), statErr)
		}
		start := len(files)
		if listErr := listWindow(root, relativeWindow, "", StateCurrent, &files); listErr != nil {
			return nil, listErr
		}
		for i := start; i < len(files); i++ {
			files[i].Folder, files[i].Window = folder, window
		}
	}
	return files, nil
}

// WindowFiles lists one window directory by the rules of TaskWindowFiles. A
// missing directory has no files.
func WindowFiles(windowDir string) (_ []WindowFile, err error) {
	info, err := os.Lstat(windowDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("cannot read evidence folder %s: %w", windowDir, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, EvidenceLinkError(windowDir)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("cannot read evidence folder %s: not a directory", windowDir)
	}
	root, err := os.OpenRoot(windowDir)
	if err != nil {
		return nil, fmt.Errorf("cannot read evidence folder %s: %w", windowDir, err)
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	var files []WindowFile
	err = listWindow(root, ".", "", StateCurrent, &files)
	return files, err
}

// IsPlanFile reports whether a name within a window is one of the two
// collection plan files grctool writes there, which are its own bookkeeping. A
// file of the same name anywhere below is evidence.
func IsPlanFile(name string) bool {
	return name == "collection_plan.md" || name == "collection_plan_metadata.yaml"
}

func listWindow(root *os.Root, relativeDir, prefix, state string, files *[]WindowFile) error {
	dir := filepath.Join(root.Name(), relativeDir)
	entries, err := fs.ReadDir(root.FS(), filepath.ToSlash(relativeDir))
	if err != nil {
		return fmt.Errorf("cannot read evidence folder %s: %w", dir, err)
	}
	for _, entry := range entries {
		name := entry.Name()
		relative := filepath.Join(relativeDir, name)
		path := filepath.Join(dir, name)
		top := prefix == "" && state == StateCurrent
		submitted := top && name == SubfolderSubmitted
		if (strings.HasPrefix(name, ".") && !submitted) || (top && !entry.IsDir() && IsPlanFile(name)) {
			continue
		}
		if entry.Type()&os.ModeSymlink != 0 {
			*files = append(*files, WindowFile{Name: prefix + name, Path: path, State: state, Err: EvidenceLinkError(path)})
			continue
		}
		if !entry.IsDir() && (state == StateSubmitted && isIncompleteUpload(dir, name) ||
			state == StateArchive && prefix == SubfolderArchive+"/" && isArchiveBookkeeping(root, relative, name)) {
			continue
		}
		unreadable := func(state string, err error) {
			*files = append(*files, WindowFile{
				Name: prefix + name, Path: path, State: state,
				Err: fmt.Errorf("cannot read evidence file %s: %w", path, err),
			})
		}

		info, err := root.Stat(relative)
		if err != nil {
			unreadable(state, err)
			continue
		}
		if info.IsDir() {
			sub, subState := prefix+name+"/", state
			switch {
			case submitted:
				sub, subState = "", StateSubmitted
			case top && name == SubfolderArchive:
				subState = StateArchive
			}
			if listErr := listWindow(root, relative, sub, subState, files); listErr != nil {
				unreadable(subState, listErr)
			}
			continue
		}
		// A file where the .submitted folder should be is hidden, not evidence.
		if submitted {
			continue
		}
		if !info.Mode().IsRegular() {
			unreadable(state, errors.New("it is not a regular file"))
			continue
		}
		f, err := root.Open(relative)
		if err != nil {
			unreadable(state, err)
			continue
		}
		if err := f.Close(); err != nil {
			unreadable(state, err)
			continue
		}
		*files = append(*files, WindowFile{
			Name: prefix + name, Path: path, State: state,
			Size: info.Size(), ModTime: info.ModTime(),
		})
	}
	return nil
}

// UploadReceipt is the file that marks name, in a .submitted/ folder, as a copy
// still being made.
func UploadReceipt(dir, name string) string {
	key := sha256.Sum256([]byte(name))
	return filepath.Join(dir, fmt.Sprintf(".upload-copy-%x", key))
}

func isIncompleteUpload(dir, name string) bool {
	_, err := os.Stat(UploadReceipt(dir, name))
	return err == nil
}

// MissingDocumentHeader starts the placeholder retrieval writes for a URL it
// could not fetch.
const MissingDocumentHeader = "Document missing\n"

// ProvenanceSuffix ends the sidecar retrieval writes beside a downloaded file.
const ProvenanceSuffix = ".provenance.json"

// isArchiveBookkeeping reports a file directly in archive/ that retrieval wrote
// about evidence, not as evidence.
func isArchiveBookkeeping(root *os.Root, relative, name string) bool {
	if strings.HasSuffix(name, ProvenanceSuffix) {
		return true
	}
	if !strings.HasPrefix(name, "url_reference_") || !strings.HasSuffix(name, ".txt") {
		return false
	}
	info, err := root.Stat(relative)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	f, err := root.Open(relative)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, len(MissingDocumentHeader))
	_, err = io.ReadFull(f, head)
	return err == nil && string(head) == MissingDocumentHeader
}

var renamedUpload = regexp.MustCompile(`^(.*)_([0-9a-f]{12})(?:_\d+)?(\.[^.]*)?$`)

// OriginalName is the name a file is known by. Submit archives a file whose name
// is taken in .submitted/ as <name>_<start of its checksum>, which is not a new
// file: moving evidence there leaves a saved score current.
func OriginalName(file WindowFile, sha256Sum string) string {
	if file.State != StateSubmitted {
		return file.Name
	}
	dir, base := path.Split(file.Name)
	if m := renamedUpload.FindStringSubmatch(base); m != nil && strings.HasPrefix(sha256Sum, m[2]) {
		return dir + m[1] + m[3]
	}
	return file.Name
}

// HasEvidence reports whether the window has any evidence file, readable or not.
func HasEvidence(files []WindowFile) bool { return len(files) > 0 }

// Unreadable returns the first file that cannot be read, or nil.
func Unreadable(files []WindowFile) error {
	for _, file := range files {
		if file.Err != nil {
			return file.Err
		}
	}
	return nil
}

// SumFiles returns the name and SHA-256 of each distinct file, in a stable
// order. The same bytes under the same name count once, wherever they are.
func SumFiles(files []WindowFile) ([]FileSum, error) {
	if err := Unreadable(files); err != nil {
		return nil, err
	}
	sums := make([]FileSum, 0, len(files))
	for _, file := range files {
		f, err := os.Open(file.Path)
		if err != nil {
			return nil, fmt.Errorf("cannot read evidence file %s: %w", file.Path, err)
		}
		hash := sha256.New()
		_, err = io.Copy(hash, f)
		if joinErr := errors.Join(err, f.Close()); joinErr != nil {
			return nil, fmt.Errorf("cannot read evidence file %s: %w", file.Path, joinErr)
		}
		sum := hex.EncodeToString(hash.Sum(nil))
		sums = append(sums, FileSum{Name: OriginalName(file, sum), SHA256: sum})
	}
	return SortSums(sums), nil
}

// SortSums puts sums in the order SumFiles returns them, each once.
func SortSums(sums []FileSum) []FileSum {
	sort.Slice(sums, func(i, j int) bool {
		if sums[i].Name != sums[j].Name {
			return sums[i].Name < sums[j].Name
		}
		return sums[i].SHA256 < sums[j].SHA256
	})
	return slices.Compact(sums)
}

func checkComponents(parts ...string) error {
	for _, part := range parts {
		if part == "" || part == "." || part == ".." || strings.ContainsAny(part, `/\`) {
			return fmt.Errorf("invalid evidence path component %q", part)
		}
	}
	return nil
}
