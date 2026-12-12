// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/events"
	"github.com/grctool/grctool/internal/interfaces"
	"github.com/grctool/grctool/internal/naming"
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
	items, _, problems, err := loadNamed[T](fs, collection)
	return items, problems, err
}

// loadNamed is loadCollection with the file name of each record.
func loadNamed[T any](fs interfaces.FileService, collection string) ([]T, []string, []FileProblem, error) {
	ids, err := fs.List(collection)
	if err != nil {
		return nil, nil, nil, err
	}
	var items []T
	var names []string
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
		names = append(names, id)
	}
	return items, names, problems, nil
}

// saveEntity writes entity as collection/name.json and then removes any other
// file in the collection that holds the same entity (same non-empty ID), so a
// rename leaves exactly one file. The new file is written first and atomically:
// if anything fails afterwards the record is still on disk, at worst twice.
//
// isNew says that no file holds the entity, so none is looked for: that reads
// the whole collection. A file already at its place is another record and is
// not replaced; neither is one that cannot be read. list names the files to look for the entity in.
func saveEntity[T any](fs interfaces.FileService, collection, name string, entity *T, idOf func(*T) string, isNew bool, list func(collection string) ([]string, error)) error {
	path := fs.GetFullPath(collection, name)
	if isNew {
		if _, err := os.Lstat(path); err == nil {
			return fmt.Errorf("%s: %w; a new record does not replace it", path, os.ErrExist)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := fs.Save(collection, name, entity); err != nil {
			return err
		}
		events.Raise(events.PostChange)
		return nil
	}
	id := idOf(entity)
	before, readErr := naming.ReadRegularFile(path)
	if err := checkReplaceable(path, before, readErr, id, idOf); err != nil {
		return err
	}
	after, err := json.Marshal(entity)
	if err != nil {
		return fmt.Errorf("failed to marshal JSON: %w", err)
	}
	// A file that already says all this stays as it is.
	if !sameJSON(before, after) {
		if err = fs.Save(collection, name, entity); err != nil {
			return err
		}
		if !sameRecord(before, after) {
			events.Raise(events.PostChange)
		}
	}
	if id == "" {
		return nil
	}
	newInfo, newErr := os.Stat(fs.GetFullPath(collection, name))
	ids, err := list(collection)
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

func sameJSON(a, b []byte) bool {
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
}

// LocalFileReport names entity files that are missing, extra, or corrupt.
// MarkdownUnverified lists markdown that is absent for an entity with a
// provider id when another synced entity of that type has its markdown.
// Those are warnings, not missing files. Paths are absolute. Each slice is sorted.
type LocalFileReport struct {
	Missing            []string
	Extra              []string
	Corrupt            []string
	MarkdownUnverified []string
}

// ClassifyEntityFiles is the integrity view of the same decoder that loads
// entity files. A file that does not decode as that entity, or that decodes
// without an id, is corrupt. A live registry row whose file is absent is
// missing, and so is a dangling symbolic link. Missing markdown is unverified
// only when the entity has a provider id and another synced entity of that
// type has markdown.
func (us *Storage) ClassifyEntityFiles() (LocalFileReport, error) {
	var report LocalFileReport
	type pair struct {
		jsonDir string
		mdDir   string
		decode  func([]byte) (decodedEntity, error)
		entries []registryRow
	}
	pairs := []pair{
		{us.paths.PoliciesJSON, us.paths.PoliciesMarkdown, decodePolicyFile, livePolicyEntries(us.dataDir)},
		{us.paths.ControlsJSON, us.paths.ControlsMarkdown, decodeControlFile, liveControlEntries(us.dataDir)},
		{us.paths.EvidenceTasksJSON, us.paths.EvidenceTasksMarkdown, decodeEvidenceTaskFile, liveEvidenceEntries(us.dataDir)},
	}
	for _, item := range pairs {
		missing, extra, corrupt, unverified, err := classifyCollectionFiles(item.jsonDir, item.mdDir, item.decode)
		if err != nil {
			return LocalFileReport{}, err
		}
		report.Missing = append(report.Missing, missing...)
		report.Extra = append(report.Extra, extra...)
		report.Corrupt = append(report.Corrupt, corrupt...)
		report.MarkdownUnverified = append(report.MarkdownUnverified, unverified...)
		report.Missing = append(report.Missing, absentRegistryFiles(item.jsonDir, item.entries)...)
	}
	sort.Strings(report.Missing)
	sort.Strings(report.Extra)
	sort.Strings(report.Corrupt)
	sort.Strings(report.MarkdownUnverified)
	return report, nil
}

type decodedEntity struct {
	id string
	// linked says that Tugboat knows the record. Only the sync from there
	// writes a markdown document beside a record.
	linked bool
}

func decodePolicyFile(data []byte) (decodedEntity, error) {
	var item domain.Policy
	if err := decodeEntityFile(data, &item); err != nil {
		return decodedEntity{}, err
	}
	return decodedEntity{id: strings.TrimSpace(item.ID), linked: domain.ExternalID(item.ExternalIDs, tugboatProvider) != ""}, nil
}

func decodeControlFile(data []byte) (decodedEntity, error) {
	var item domain.Control
	if err := decodeEntityFile(data, &item); err != nil {
		return decodedEntity{}, err
	}
	return decodedEntity{id: strings.TrimSpace(item.ID), linked: domain.ExternalID(item.ExternalIDs, tugboatProvider) != ""}, nil
}

func decodeEvidenceTaskFile(data []byte) (decodedEntity, error) {
	var item domain.EvidenceTask
	if err := decodeEntityFile(data, &item); err != nil {
		return decodedEntity{}, err
	}
	return decodedEntity{id: strings.TrimSpace(item.ID), linked: domain.ExternalID(item.ExternalIDs, tugboatProvider) != ""}, nil
}

type registryRow struct {
	id        string
	reference string
}

func livePolicyEntries(dataDir string) []registryRow {
	reg := registry.NewPolicyRegistry(dataDir)
	if err := reg.LoadRegistry(); err != nil {
		return nil
	}
	var rows []registryRow
	for _, entry := range reg.GetAllEntries() {
		if entry == nil {
			continue
		}
		rows = append(rows, registryRow{id: entry.EntityID, reference: entry.Reference})
	}
	return rows
}

func liveControlEntries(dataDir string) []registryRow {
	reg := registry.NewControlRegistry(dataDir)
	if err := reg.LoadRegistry(); err != nil {
		return nil
	}
	var rows []registryRow
	for _, entry := range reg.GetAllEntries() {
		if entry == nil {
			continue
		}
		rows = append(rows, registryRow{id: entry.EntityID, reference: entry.Reference})
	}
	return rows
}

func liveEvidenceEntries(dataDir string) []registryRow {
	reg := registry.NewEvidenceTaskRegistry(dataDir)
	if err := reg.LoadRegistry(); err != nil {
		return nil
	}
	var rows []registryRow
	for _, entry := range reg.GetAllEntries() {
		if entry == nil {
			continue
		}
		rows = append(rows, registryRow{id: entry.TaskID, reference: entry.Reference})
	}
	return rows
}

func absentRegistryFiles(jsonDir string, entries []registryRow) []string {
	var missing []string
	for _, entry := range entries {
		if directoryHasEntity(jsonDir, entry.id, entry.reference) {
			continue
		}
		missing = append(missing, fmt.Sprintf("%s: registry entry %s has no file", jsonDir, entry.reference))
	}
	return missing
}

func directoryHasEntity(dir, entityID, reference string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") || skipListedFile(ent.Name()) {
			continue
		}
		path := filepath.Join(dir, ent.Name())
		if !fileIsPresent(path) {
			continue
		}
		name := ent.Name()
		if entityID != "" && strings.Contains(name, entityID) {
			return true
		}
		if reference != "" && strings.HasPrefix(name, reference+"_") {
			return true
		}
	}
	return false
}

// fileIsPresent is false for a missing path and for a symbolic link whose
// target does not exist. A dangling link counts as missing.
func fileIsPresent(path string) bool {
	info, err := os.Lstat(path)
	if err != nil {
		return false
	}
	if info.Mode()&os.ModeSymlink != 0 {
		_, err = os.Stat(path)
		return err == nil
	}
	return true
}

func skipListedFile(name string) bool {
	return naming.IsFilesystemMetadata(name) || strings.HasPrefix(name, ".")
}

func classifyCollectionFiles(jsonDir, mdDir string, decode func([]byte) (decodedEntity, error)) (missing, extra, corrupt, unverified []string, err error) {
	entries, err := os.ReadDir(jsonDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, nil, nil, nil
		}
		return nil, nil, nil, nil, err
	}

	byID := map[string][]string{}
	allJSONStems := map[string]struct{}{}
	type stemState struct {
		linked bool
	}
	healthyStems := map[string]stemState{}
	for _, ent := range entries {
		if ent.IsDir() || skipListedFile(ent.Name()) {
			continue
		}
		path := filepath.Join(jsonDir, ent.Name())
		if !fileIsPresent(path) {
			missing = append(missing, path)
			continue
		}
		if !strings.HasSuffix(ent.Name(), ".json") {
			extra = append(extra, path)
			continue
		}
		stem := strings.TrimSuffix(ent.Name(), ".json")
		allJSONStems[stem] = struct{}{}
		// A pipe or device here is damage too, and is never read.
		raw, readErr := naming.ReadRegularFile(path)
		if readErr != nil {
			corrupt = append(corrupt, path)
			continue
		}
		decoded, decErr := decode(raw)
		if decErr != nil || decoded.id == "" {
			corrupt = append(corrupt, path)
			continue
		}
		byID[decoded.id] = append(byID[decoded.id], path)
		healthyStems[stem] = stemState{linked: decoded.linked}
	}
	for _, paths := range byID {
		if len(paths) < 2 {
			continue
		}
		sort.Strings(paths)
		extra = append(extra, paths[1:]...)
	}

	mdStems := map[string]string{}
	mdEntries, mdErr := os.ReadDir(mdDir)
	if mdErr != nil && !os.IsNotExist(mdErr) {
		return nil, nil, nil, nil, mdErr
	}
	for _, ent := range mdEntries {
		if ent.IsDir() || skipListedFile(ent.Name()) {
			continue
		}
		path := filepath.Join(mdDir, ent.Name())
		if !fileIsPresent(path) {
			missing = append(missing, path)
			continue
		}
		if !strings.HasSuffix(ent.Name(), ".md") {
			extra = append(extra, path)
			continue
		}
		mdStems[strings.TrimSuffix(ent.Name(), ".md")] = path
	}
	syncedWithMarkdown := 0
	for stem, state := range healthyStems {
		if _, ok := mdStems[stem]; ok && state.linked {
			syncedWithMarkdown++
		}
	}
	for stem, state := range healthyStems {
		if _, ok := mdStems[stem]; ok || !state.linked || syncedWithMarkdown == 0 {
			continue
		}
		unverified = append(unverified, filepath.Join(mdDir, stem+".md"))
	}
	for stem, path := range mdStems {
		if _, ok := allJSONStems[stem]; !ok {
			extra = append(extra, path)
		}
	}
	return missing, extra, corrupt, unverified, nil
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
		data, readErr := naming.ReadRegularFile(path)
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
