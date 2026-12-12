// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/registry"
	"github.com/grctool/grctool/internal/taskref"
)

// Finding a record, and finding the other files of a record being saved, reads
// its whole collection. A command that saves many records under one lock calls
// Hold: each collection is then read once, for an index of which file answers
// to which name, and a lookup or a save reads only the files that can match.
//
// The index says where to look and never what a record contains. Every lookup
// reads the file itself, so an edit made in an editor, which takes no lock, is
// seen until the moment the record is saved, as without the index. If a file
// is no longer where the index has it, the collection is read again.

// Hold starts using such an index and returns the function that ends it. The
// caller holds the data lock until then, and uses the storage from one
// goroutine.
func (us *Storage) Hold() (release func()) {
	us.held = map[string]*fileIndex{}
	return func() { us.held = nil }
}

// CollectionReads counts how often a collection was listed, which every read
// of a whole collection starts with.
func (us *Storage) CollectionReads() int64 { return us.fileStorage.lists.Load() }

// fileIndex knows the files of one collection by everything their records can
// be asked for.
type fileIndex struct {
	files map[string][]string   // by name
	names map[string][]string   // by file
	links map[string]recordLink // by file
	// unreadable are the files that did not load, which can hold any record.
	unreadable []FileProblem
}

func (x *fileIndex) put(file string, record any) {
	x.drop(file)
	x.links[file] = linkOf(record)
	for _, name := range recordNames(record) {
		if !slices.Contains(x.files[name], file) {
			x.files[name] = append(x.files[name], file)
			x.names[file] = append(x.names[file], name)
		}
	}
}

func (x *fileIndex) drop(file string) {
	for _, name := range x.names[file] {
		x.files[name] = slices.DeleteFunc(x.files[name], func(f string) bool { return f == file })
	}
	delete(x.names, file)
	delete(x.links, file)
}

// find returns the files that can match one of the values, in the order in
// which a collection is read. A file it returns need not match.
func (x *fileIndex) find(values ...string) []string {
	var found []string
	for _, value := range values {
		for _, name := range append(referenceNames(value), value, strings.TrimSpace(value),
			strings.ReplaceAll(value, "_", "-"), strings.ReplaceAll(value, "_", ".")) {
			found = append(found, x.files[name]...)
		}
	}
	// As os.ReadDir sorts them.
	slices.SortFunc(found, func(a, b string) int { return strings.Compare(a+".json", b+".json") })
	return slices.Compact(found)
}

// recordNames is everything a lookup or a link can name this record by.
func recordNames(record any) []string {
	var id, reference string
	var external map[string]string
	switch r := record.(type) {
	case *domain.Policy:
		id, reference, external = r.ID, r.ReferenceID, r.ExternalIDs
	case *domain.Control:
		id, reference, external = r.ID, r.ReferenceID, r.ExternalIDs
	case *domain.EvidenceTask:
		id, reference, external = r.ID, r.ReferenceID, r.ExternalIDs
	}
	names := append(referenceNames(reference), id, reference)
	for _, value := range external {
		names = append(names, strings.TrimSpace(value))
	}
	return names
}

// referenceNames is what all spellings of a reference have in common.
func referenceNames(reference string) []string {
	names := []string{"reference " + registry.ReferenceKey(reference)}
	if n, ok := taskref.NativeNumber(reference); ok {
		names = append(names, "task "+strconv.Itoa(n))
	}
	return names
}

func heldIndex[T any](us *Storage, collection string) (*fileIndex, error) {
	if index := us.held[collection]; index != nil {
		return index, nil
	}
	items, files, unreadable, err := loadNamed[T](us.fileStorage, collection)
	if err != nil {
		return nil, err
	}
	index := &fileIndex{files: map[string][]string{}, names: map[string][]string{}, links: map[string]recordLink{}, unreadable: unreadable}
	for i := range items {
		index.put(files[i], &items[i])
	}
	us.held[collection] = index
	return index, nil
}

// recordsFor returns the records of a collection among which those matching
// one of the values are to be looked for, in the collection's order: all of
// them, unless an index is held. It also returns the files that did not load.
func recordsFor[T any](us *Storage, collection string, values ...string) ([]T, []FileProblem, error) {
	if us.held == nil {
		return loadCollection[T](us.fileStorage, collection)
	}
	for again := false; ; again = true {
		index, err := heldIndex[T](us, collection)
		if err != nil {
			return nil, nil, err
		}
		var items []T
		problems := slices.Clone(index.unreadable)
		moved := false
		for _, file := range index.find(values...) {
			var item T
			if err := us.fileStorage.Load(collection, file, &item); errors.Is(err, os.ErrNotExist) {
				moved = true
			} else if err != nil {
				problem := FileProblem{Path: us.fileStorage.GetFullPath(collection, file), Err: err}
				problems = append(problems, problem)
				warnUnreadable(problem)
			} else {
				items = append(items, item)
			}
		}
		if !moved || again {
			return items, problems, nil
		}
		delete(us.held, collection)
	}
}

// saveRecord is saveEntity with the held index, which it keeps up to date.
func saveRecord[T any](us *Storage, collection, name string, entity *T, idOf func(*T) string, isNew bool) error {
	us.removeAbandoned(collection)
	if us.held == nil {
		return saveEntity(us.fileStorage, collection, name, entity, idOf, isNew, us.fileStorage.List)
	}
	index, err := heldIndex[T](us, collection)
	if err != nil {
		return err
	}
	holders := index.find(idOf(entity))
	err = saveEntity(us.fileStorage, collection, name, entity, idOf, isNew, func(string) ([]string, error) { return holders, nil })
	for _, file := range holders {
		if !us.fileStorage.Exists(collection, file) {
			index.drop(file)
		}
	}
	if us.fileStorage.Exists(collection, name) {
		index.put(name, entity)
	}
	return err
}
