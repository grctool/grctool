// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"

	"github.com/grctool/grctool/internal/events"
	"github.com/grctool/grctool/internal/interfaces"
	"github.com/grctool/grctool/internal/registry"
)

// WarningWriter receives the warning printed for each entity file that cannot
// be read. It is a variable so tests and embedding programs can redirect it.
var WarningWriter io.Writer = os.Stderr

// FileProblem is an entity file that exists in a collection but cannot be
// parsed. Such a file is reported, never skipped silently.
type FileProblem struct {
	Path string
	Err  error
}

// ReferenceHint returns the native reference the file name claims, which is the
// part of the name before the first underscore ("ET-0007" for
// "ET-0007_99_name.json"). It is empty when the name has no underscore.
func (p FileProblem) ReferenceHint() string {
	base := strings.TrimSuffix(filepath.Base(p.Path), ".json")
	if i := strings.Index(base, "_"); i > 0 {
		return base[:i]
	}
	return ""
}

var warnedFiles sync.Map // path -> struct{}; one warning per file per process

func warnUnreadable(p FileProblem) {
	if _, seen := warnedFiles.LoadOrStore(p.Path, struct{}{}); seen {
		return
	}
	fmt.Fprintf(WarningWriter, "warning: cannot read entity file %s: %v\n", p.Path, p.Err)
}

// loadCollection loads every JSON file of a collection into T. A file that
// cannot be parsed is reported through WarningWriter and returned in the
// problem list; the remaining files still load.
func loadCollection[T any](fs interfaces.FileService, collection string) ([]T, []FileProblem, error) {
	ids, err := fs.List(collection)
	if err != nil {
		return nil, nil, err
	}
	var items []T
	var problems []FileProblem
	for _, id := range ids {
		var item T
		if err := fs.Load(collection, id, &item); err != nil {
			problem := FileProblem{Path: fs.GetFullPath(collection, id), Err: err}
			problems = append(problems, problem)
			warnUnreadable(problem)
			continue
		}
		items = append(items, item)
	}
	return items, problems, nil
}

// saveEntity writes entity as collection/name.json and then removes any other
// file in the collection that holds the same entity (same non-empty ID), so a
// rename leaves exactly one file. The new file is written first and atomically:
// if anything fails afterwards the record is still on disk, at worst twice.
func saveEntity[T any](fs interfaces.FileService, collection, name string, entity *T, idOf func(*T) string) error {
	path := fs.GetFullPath(collection, name)
	before, _ := os.ReadFile(path)
	if err := fs.Save(collection, name, entity); err != nil {
		return err
	}
	if after, err := os.ReadFile(path); err != nil || !sameRecord(before, after) {
		events.Raise(events.PostChange)
	}
	id := idOf(entity)
	if id == "" {
		return nil
	}
	newInfo, newErr := os.Stat(fs.GetFullPath(collection, name))
	ids, err := fs.List(collection)
	if err != nil {
		return err
	}
	for _, other := range ids {
		if other == name {
			continue
		}
		var existing T
		if err := fs.Load(collection, other, &existing); err != nil {
			continue // not this entity; reported when the collection is read
		}
		if idOf(&existing) != id {
			continue
		}
		// On a case-insensitive file system a rename that only changes case
		// names the file just written. Deleting "the old file" would delete the
		// record.
		if oldInfo, err := os.Stat(fs.GetFullPath(collection, other)); err == nil && newErr == nil && os.SameFile(oldInfo, newInfo) {
			continue
		}
		if err := fs.Delete(collection, other); err != nil {
			return fmt.Errorf("saved %s but could not remove its previous file: %w", name, err)
		}
	}
	return nil
}

// sameRecord reports whether two entity files hold the same record. Sync
// bookkeeping changes on every sync and is not a change to the record.
func sameRecord(a, b []byte) bool {
	var x, y map[string]any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	delete(x, "sync_metadata")
	delete(y, "sync_metadata")
	return reflect.DeepEqual(x, y)
}

// ScanFileClaims reports what every entity file of a kind says about its own
// identity, without requiring the file to parse as a full entity. A file that is
// not valid JSON is still reported, with the reference its name carries, so an
// allocator can keep that reference out of circulation.
func (us *Storage) ScanFileClaims(kind registry.Kind) ([]registry.FileClaim, error) {
	var collection string
	switch kind {
	case registry.KindPolicy:
		collection = us.policiesPath()
	case registry.KindControl:
		collection = us.controlsPath()
	case registry.KindEvidenceTask:
		collection = us.evidenceTasksPath()
	default:
		return nil, fmt.Errorf("unknown entity kind %q", kind)
	}
	ids, err := us.fileStorage.List(collection)
	if err != nil {
		return nil, err
	}
	var claims []registry.FileClaim
	for _, id := range ids {
		path := us.fileStorage.GetFullPath(collection, id)
		claim := registry.FileClaim{Path: path, NameReference: nameReference(id)}
		data, readErr := os.ReadFile(path)
		var body struct {
			ID          json.RawMessage `json:"id"`
			ReferenceID string          `json:"reference_id"`
			Name        string          `json:"name"`
			Framework   string          `json:"framework"`
			Status      string          `json:"status"`
		}
		if readErr != nil || json.Unmarshal(data, &body) != nil {
			claim.Unreadable = true
			claims = append(claims, claim)
			continue
		}
		claim.EntityID = rawID(body.ID)
		claim.Reference = strings.TrimSpace(body.ReferenceID)
		claim.Name, claim.Framework, claim.Status = body.Name, body.Framework, body.Status
		claims = append(claims, claim)
	}
	return claims, nil
}

// nameReference is the reference a file stem carries: the part before the first
// underscore, or the whole stem.
func nameReference(stem string) string {
	if i := strings.Index(stem, "_"); i > 0 {
		return stem[:i]
	}
	return stem
}

func rawID(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var n json.Number
	if json.Unmarshal(raw, &n) == nil {
		return n.String()
	}
	return ""
}
