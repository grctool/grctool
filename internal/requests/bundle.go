// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package requests

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/filelock"
	"github.com/grctool/grctool/internal/models"
	"github.com/grctool/grctool/internal/naming"
	"gopkg.in/yaml.v3"
)

// ToolFileName is the window file that holds one tool's captured output.
func ToolFileName(tool string) string {
	return strings.NewReplacer("/", "-", " ", "-").Replace(tool) + ".txt"
}

// PackageInput is one evidence-package build. It does not collect or evaluate.
type PackageInput struct {
	DataDir     string
	Period      string
	Window      string
	Now         time.Time
	Catalog     Catalog
	Tasks       []Task
	FromCSV     string
	MatchColumn string
	OutputZip   string
	Strict      bool
	DryRun      bool
}

// PackageRow is one requested item in the annotated list and the zip.
type PackageRow struct {
	Folder       string
	Summary      string
	RawFiles     []string
	Description  string
	sources      map[string]string // raw file in the zip -> file on disk
	problems     []string          // what --strict fails on, besides no raw data
	OriginalCols []string
	OriginalVals []string
}

// BuildPackage writes the annotated request list beside the zip and inside it.
// The master index is not modified.
func BuildPackage(in PackageInput) ([]PackageRow, error) {
	if !in.DryRun || in.OutputZip != "" {
		csvPath, err := checkOutputs(in)
		if err != nil {
			return nil, err
		}
		if !in.DryRun {
			if err := mendOutputs(csvPath); err != nil {
				return nil, err
			}
		}
	}
	cols, err := LoadCollections(in.DataDir)
	if err != nil {
		return nil, err
	}
	// Evidence is read once, into copies that the ZIP is then written from.
	staging := ""
	if !in.DryRun {
		if staging, err = os.MkdirTemp("", "grctool-package-"); err != nil {
			return nil, err
		}
		defer os.RemoveAll(staging)
	}
	// One package is one reading of the evidence folders.
	folders, err := naming.ReadFolders(filepath.Join(in.DataDir, "evidence"))
	if err != nil {
		return nil, err
	}
	build := packageBuild{PackageInput: in, folders: folders,
		read: &snapshot{dir: staging, evidenceRoot: filepath.Join(in.DataDir, "evidence"), files: map[string]snapshotFile{}}}
	rows, header, err := packageRows(build, cols)
	if err != nil {
		return nil, err
	}
	nameRepeatedFolders(rows)
	if in.Strict {
		for _, row := range rows {
			if len(row.problems) > 0 {
				return nil, fmt.Errorf("strict: %s: %s", row.Folder, strings.Join(row.problems, "; "))
			}
			if len(row.RawFiles) == 0 {
				return nil, fmt.Errorf("strict: %s has no raw data", row.Folder)
			}
		}
	}
	if in.DryRun {
		return rows, nil
	}
	if err := writeOutputs(in, header, rows); err != nil {
		return nil, err
	}
	return rows, nil
}

// packageBuild is one package being built.
type packageBuild struct {
	PackageInput
	folders naming.Folders
	read    *snapshot
}

func packageRows(in packageBuild, cols Collections) ([]PackageRow, []string, error) {
	if in.FromCSV == "" {
		header := []string{"request_id", "statement", "notes", "tasks", "windows", "included_summary"}
		var rows []PackageRow
		for _, req := range in.Catalog.InPeriod(in.Period) {
			row, err := rowFor(in, cols, req.ID, req.Statement, req.TaskRefs, true, header[:len(header)-1], []string{
				req.ID, req.Statement, req.Notes, strings.Join(req.TaskRefs, " "), windowsOf(in.PackageInput, req.TaskRefs),
			})
			if err != nil {
				return nil, nil, err
			}
			rows = append(rows, row)
		}
		return rows, header, nil
	}
	return rowsFromCSV(in, cols)
}

func rowFor(in packageBuild, cols Collections, id, statement string, refs []string, matched bool, colsNames, vals []string) (PackageRow, error) {
	slug := naming.SanitizeTaskName(statement)
	folder := id
	if slug != "" {
		folder = id + "_" + slug
	}
	sources := map[string]string{}
	var problems []string
	summary, files, description, err := describe(in, cols, id, statement, refs, matched, sources, &problems)
	if err != nil {
		return PackageRow{}, err
	}
	return PackageRow{
		sources:      sources,
		problems:     problems,
		Folder:       folder,
		Summary:      summary,
		RawFiles:     files,
		Description:  description,
		OriginalCols: colsNames,
		OriginalVals: vals,
	}, nil
}

func windowsOf(in PackageInput, refs []string) string {
	var parts []string
	for _, ref := range refs {
		window, err := windowForRef(in, ref)
		if err != nil || window == "" {
			continue
		}
		parts = append(parts, ref+"="+window)
	}
	return strings.Join(parts, " ")
}

func windowForRef(in PackageInput, ref string) (string, error) {
	if in.Window != "" {
		return in.Window, nil
	}
	task, ok := findTask(in.Tasks, ref)
	if !ok {
		return "", fmt.Errorf("task %s not found", ref)
	}
	return WindowFor(task.Interval, in.Now)
}

func describe(in packageBuild, cols Collections, id, statement string, refs []string, matched bool, sources map[string]string, problems *[]string) (string, []string, string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n%s\n\n", id, statement)
	if !matched {
		b.WriteString("This row was not matched to a recorded auditor request. No raw data was copied.\n")
		return "not matched", nil, b.String(), nil
	}
	if len(refs) == 0 {
		b.WriteString("No task is mapped to this request.\n")
		return "no task mapped", nil, b.String(), nil
	}
	var summaries []string
	var files []string
	for _, ref := range refs {
		task, _ := findTask(in.Tasks, ref)
		window, windowErr := windowForRef(in.PackageInput, ref)
		fmt.Fprintf(&b, "## %s", ref)
		if task.Name != "" {
			fmt.Fprintf(&b, " %s", task.Name)
		}
		b.WriteString("\n\n")
		// Evidence that no task can be given is named, never passed over,
		// whatever else is wrong with the task.
		notice := ""
		for _, folder := range in.folders.Unclear(ref) {
			fmt.Fprintf(&b, "Not included: %s\n", folder)
			*problems = append(*problems, folder.String())
			notice += "Not included: " + folder.String() + " "
		}
		if windowErr == nil {
			for _, misplaced := range in.folders.Misplaced(ref, window) {
				fmt.Fprintf(&b, "Not included: %s\n", misplaced)
				*problems = append(*problems, misplaced.Error())
				notice += "Not included: " + misplaced.Error() + ". "
			}
		}
		if windowErr != nil {
			fmt.Fprintf(&b, "%s\n\n", windowErr)
			summaries = append(summaries, ref+": "+notice+windowErr.Error())
			continue
		}
		fmt.Fprintf(&b, "Window: %s\n", window)
		rec, ok := cols.Find(ref, window)
		// A package must not leave out a file it could not read.
		found, err := in.folders.WindowFiles(ref, window)
		if err != nil {
			return "", nil, "", fmt.Errorf("%s %s: %w", ref, window, err)
		}
		current := in.read.window(found)
		state := windowState(found, current, rec)
		warning, notPassed := "", ""
		if state.Unreadable != nil {
			*problems = append(*problems, state.Unreadable.Error())
			warning = "Not verified: " + state.Unreadable.Error() + "."
			fmt.Fprintf(&b, "Evaluation: not verified. %s\n", state.Unreadable)
		}
		times := collectedTimes(cols, in.folders, ref, window)
		if ok || state.HasEvidence {
			fmt.Fprintf(&b, "Collected: %s\n", times.WindowText(current))
		}
		if ok {
			switch {
			case state.Unreadable != nil:
				// Said above; a saved score is not shown as passing.
			case !state.HasEvidence:
				warning = "No evidence files remain."
				if rec.Evaluated {
					b.WriteString("Evaluation: none. No evidence files remain in this window.\n")
				}
			case state.Rejected != "":
				warning = "Not complete evidence: " + state.Rejected + "."
				fmt.Fprintf(&b, "Evaluation: not accepted. %s\n", state.Rejected)
			case state.OutOfDate:
				warning = "The evaluation is out of date."
				fmt.Fprintf(&b, "Evaluation: out of date. The evidence changed after it was scored %.1f.\n", rec.Score)
			case rec.Evaluated:
				fmt.Fprintf(&b, "Evaluation: score %.1f pass=%t\n", rec.Score, rec.Pass)
				if verdict := rec.notPassed(); verdict != "" {
					fmt.Fprintf(&b, "%s\n", verdict)
					notPassed = verdict + " "
				}
			}
		}
		accepted, err := acceptedFiles(in.folders, ref, window)
		if err != nil {
			return "", nil, "", fmt.Errorf("%s %s: %w", ref, window, err)
		}
		included := packaged(in.read, found, accepted)
		raw, err := rawFiles(in.read, included, ref, window, sources)
		if err != nil {
			return "", nil, "", fmt.Errorf("%s %s: %w", ref, window, err)
		}
		if len(raw) == 0 && !state.HasEvidence && !ok {
			fmt.Fprintf(&b, "No evidence in %s.\n\n", window)
			summaries = append(summaries, fmt.Sprintf("%s: %sno evidence in %s", ref, notice, window))
			continue
		}
		provenance := ""
		generated := generatedWith(in.DataDir, ref, window)
		if ok {
			toolNames, sources := recordProvenance(rec, generated)
			fmt.Fprintf(&b, "Tool: %s\nSource: %s\n", toolNames, sources)
			collected := "not recorded"
			if at, recorded := times.Window(current); recorded {
				collected = at.UTC().Format(time.DateOnly)
			}
			provenance = fmt.Sprintf("collected %s; tool: %s; source: %s. ", collected, toolNames, sources)
		} else if len(generated) > 0 {
			toolNames, sources := recordProvenance(Collection{}, generated)
			fmt.Fprintf(&b, "Tool: %s\nSource: %s\n", toolNames, sources)
			provenance = fmt.Sprintf("tool: %s; source: %s. ", toolNames, sources)
		}
		provenance = notice + provenance + notPassed
		if warning != "" {
			provenance = warning + " " + provenance
		}
		if ok && rec.Summary != "" {
			text := rec.Summary
			if rec.SummaryVersion < digestSummaryVersion {
				text += "\n" + shortenedNote(holdsToolOutput(rec, included))
			}
			fmt.Fprintf(&b, "\n%s\n\n", text)
			summaries = append(summaries, ref+": "+provenance+text)
		} else {
			fmt.Fprintf(&b, "\nNo summary stored for %s in %s.\n\n", ref, window)
			summaries = append(summaries, fmt.Sprintf("%s: %sno summary stored for %s", ref, provenance, window))
		}
		switch {
		case len(raw) == 0 && state.HasEvidence:
			b.WriteString("Raw data is not copied: the evidence is in archive, or in .submitted with no record that the collector accepted it.\n\n")
		case len(raw) == 0:
			b.WriteString("Raw data is missing.\n\n")
		}
		for _, file := range raw {
			fmt.Fprintf(&b, "- %s\n", file)
			files = append(files, ref+"/"+window+"/"+file)
		}
		b.WriteString("\n")
	}
	return strings.Join(summaries, "\n\n"), files, b.String(), nil
}

// generatedWith is what was recorded when the window's files were written, as
// evidence review shows it. A record that cannot be read names nothing.
func generatedWith(dataDir, ref, window string) []string {
	dir, err := EvidenceWindowDir(dataDir, ref, window)
	if err != nil {
		return nil
	}
	data, err := naming.ReadRegularFile(filepath.Join(dir, ".generation", "metadata.yaml"))
	if err != nil {
		return nil
	}
	var metadata models.GenerationMetadata
	if yaml.Unmarshal(data, &metadata) != nil {
		return nil
	}
	return metadata.ToolsUsed
}

// recordProvenance names the tools of a collection and where they read from.
// What was recorded at generation stands in for either one the collection does
// not have.
func recordProvenance(rec Collection, generated []string) (string, string) {
	toolNames := append([]string(nil), rec.Tools...)
	var sources []string
	for _, run := range rec.ToolRuns {
		if len(rec.Tools) == 0 {
			toolNames = append(toolNames, run.Name)
		}
		source := strings.TrimSpace(run.Source["type"] + " " + run.Source["resource"])
		if source != "" {
			sources = append(sources, source)
		}
	}
	if len(toolNames) == 0 {
		toolNames = generated
	}
	if len(sources) == 0 {
		sources = generated
	}
	if len(toolNames) == 0 {
		toolNames = []string{"not recorded"}
	}
	if len(sources) == 0 {
		sources = []string{"not recorded"}
	}
	return strings.Join(toolNames, ", "), strings.Join(sources, ", ")
}

// shortenedNote follows a summary stored by an earlier version. The stored text
// is shown as it is: the files may have changed since it was written. It says
// where the full output is only when that is known.
func shortenedNote(rawInPackage bool) string {
	note := "An earlier version of GRCTool shortened this summary."
	if rawInPackage {
		note += " The full output is in the raw files."
	}
	return note
}

// holdsToolOutput reports whether the package has the captured output of every
// tool the record ran. A tool's output is the file of its name that grctool
// wrote directly in the window; one of that name elsewhere is not known to be.
func holdsToolOutput(rec Collection, files []naming.WindowFile) bool {
	var wanted []string
	for _, run := range rec.ToolRuns {
		wanted = append(wanted, run.FileName())
	}
	for _, tool := range rec.Tools {
		if !slices.ContainsFunc(rec.ToolRuns, func(run ToolRun) bool { return run.Name == tool }) {
			wanted = append(wanted, ToolFileName(tool))
		}
	}
	captured := map[string]bool{}
	for _, file := range files {
		if file.Err == nil {
			captured[file.Name] = true
		}
	}
	for _, name := range wanted {
		if !captured[name] {
			return false
		}
	}
	return len(wanted) > 0
}

// rawFiles lists the files chosen by packaged and records the copy each is
// written from. Every distinct file gets a name of its own in the package.
func rawFiles(read *snapshot, found []naming.WindowFile, taskRef, window string, sources map[string]string) ([]string, error) {
	var files []string
	names := newZipNames()
	for _, file := range found {
		// A file that belongs in the package must be readable.
		if file.Err != nil {
			return nil, file.Err
		}
		copied := read.files[file.Path]
		name, added := names.add(file.Folder, file.Name, copied.sum)
		if !added {
			continue
		}
		files = append(files, name)
		sources[taskRef+"/"+window+"/"+name] = copied.copy
	}
	return files, nil
}

// zipNames hands out entry names that never collide, ignoring case so that the
// package also extracts on a case-insensitive disk.
type zipNames struct {
	files   map[string]string // name -> SHA-256
	folders map[string]bool
}

func newZipNames() zipNames {
	return zipNames{files: map[string]string{}, folders: map[string]bool{}}
}

func (z zipNames) free(name string) bool {
	key := strings.ToLower(name)
	if _, taken := z.files[key]; taken || z.folders[key] {
		return false
	}
	for dir := path.Dir(key); dir != "."; dir = path.Dir(dir) {
		if _, taken := z.files[dir]; taken {
			return false
		}
	}
	return true
}

// add returns the name for a file. It reports false when the same file is
// already listed under the name it would have.
func (z zipNames) add(folder, name, sum string) (string, bool) {
	candidate := name
	for n := 1; !z.free(candidate); n++ {
		if z.files[strings.ToLower(candidate)] == sum {
			return "", false
		}
		if n == 1 {
			candidate = folder + "/" + name
		} else {
			candidate = fmt.Sprintf("duplicate-%d/%s", n, name)
		}
	}
	z.files[strings.ToLower(candidate)] = sum
	for dir := path.Dir(strings.ToLower(candidate)); dir != "."; dir = path.Dir(dir) {
		z.folders[dir] = true
	}
	return candidate, true
}

func rowsFromCSV(in packageBuild, cols Collections) ([]PackageRow, []string, error) {
	f, err := os.Open(in.FromCSV)
	if err != nil {
		return nil, nil, fmt.Errorf("open --from: %w", err)
	}
	defer f.Close()
	reader := csv.NewReader(f)
	reader.FieldsPerRecord = -1
	var records [][]string
	for {
		record, readErr := reader.Read()
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return nil, nil, fmt.Errorf("read --from: %w", readErr)
		}
		// A cell under the wrong column could match the wrong request.
		if len(records) > 0 && len(record) != len(records[0]) {
			line, _ := reader.FieldPos(0)
			return nil, nil, fmt.Errorf("--from %s: row %d (line %d) has %d cells but the header has %d; correct the file and run again",
				in.FromCSV, len(records)+1, line, len(record), len(records[0]))
		}
		records = append(records, record)
	}
	if len(records) == 0 {
		return nil, nil, fmt.Errorf("--from file is empty")
	}
	header := records[0]
	for _, col := range header {
		if col == "included_summary" {
			return nil, nil, fmt.Errorf("included_summary column already exists")
		}
	}
	matchIdx := -1
	if in.MatchColumn != "" {
		count := 0
		for i, col := range header {
			if col == in.MatchColumn {
				matchIdx = i
				count++
			}
		}
		switch {
		case count == 0:
			return nil, nil, fmt.Errorf("match column %q not found", in.MatchColumn)
		case count > 1:
			return nil, nil, fmt.Errorf("--from %s: match column %q is in the header %d times, so it is not clear which one to use; give the columns different names and run again",
				in.FromCSV, in.MatchColumn, count)
		}
	}
	var rows []PackageRow
	for n, rec := range records[1:] {
		matches := matchRequests(in.Catalog, in.Period, rec, matchIdx)
		if len(matches) > 1 {
			return nil, nil, fmt.Errorf("--from %s: row %d matches the requests %s and %s; add a column with the request ID and name it with --match-column",
				in.FromCSV, n+2, matches[0].ID, matches[1].ID)
		}
		var req Request
		ok := len(matches) == 1
		if ok {
			req = matches[0]
		}
		id := fmt.Sprintf("%d", n+1)
		statement := ""
		var refs []string
		if ok {
			id = req.ID
			statement = req.Statement
			refs = req.TaskRefs
		} else if len(rec) > 0 {
			statement = rec[0]
		}
		row, err := rowFor(in, cols, id, statement, refs, ok, header, rec)
		if err != nil {
			return nil, nil, err
		}
		rows = append(rows, row)
	}
	return rows, append(header, "included_summary"), nil
}

// matchRequests lists the requests a row can be for. More than one means that
// the row does not say which. Spaces around a cell do not count.
func matchRequests(cat Catalog, period string, rec []string, matchIdx int) []Request {
	candidates := cat.InPeriod(period)
	cells := rec
	if matchIdx >= 0 {
		cells = rec[matchIdx : matchIdx+1]
		for _, req := range candidates {
			if req.ID == strings.TrimSpace(cells[0]) {
				return []Request{req}
			}
		}
	}
	var matches []Request
	for _, req := range candidates {
		if slices.ContainsFunc(cells, func(cell string) bool { return strings.TrimSpace(cell) == req.Statement }) {
			matches = append(matches, req)
		}
	}
	return matches
}

// nameRepeatedFolders gives each row a folder of its own. The first row of a
// request keeps the plain name; its repeats end in _2, _3 and so on, in the
// order of the list.
func nameRepeatedFolders(rows []PackageRow) {
	taken, used := map[string]bool{}, map[string]bool{}
	for _, row := range rows {
		taken[strings.ToLower(row.Folder)] = true
	}
	for i := range rows {
		name := rows[i].Folder
		for n := 2; used[strings.ToLower(name)] || n > 2 && taken[strings.ToLower(name)]; n++ {
			name = fmt.Sprintf("%s_%d", rows[i].Folder, n)
		}
		used[strings.ToLower(name)] = true
		rows[i].Folder = name
	}
}

// checkOutputs refuses a package path that would replace the request list, the
// other output, or anything in the data folder. It returns the path of the
// annotated list.
func checkOutputs(in PackageInput) (string, error) {
	zipPath := in.OutputZip
	if strings.TrimSpace(zipPath) == "" {
		return "", fmt.Errorf("--output is required")
	}
	ext := filepath.Ext(zipPath)
	if strings.EqualFold(ext, ".csv") {
		return "", fmt.Errorf("--output %s names the zip, and the annotated list is written beside it as .csv; give a name that ends in .zip", zipPath)
	}
	csvPath := strings.TrimSuffix(zipPath, ext) + ".csv"
	dataRoots, err := dataFolders(in.DataDir)
	if err != nil {
		return "", err
	}
	for _, path := range []string{zipPath, csvPath} {
		refuse := func(format string, args ...any) (string, error) {
			return "", fmt.Errorf("--output %s would write %s, %s; choose another path", zipPath, path, fmt.Sprintf(format, args...))
		}
		info, statErr := os.Stat(path)
		if statErr == nil && !info.Mode().IsRegular() {
			return refuse("which exists and is not a file")
		}
		if from, err := os.Stat(in.FromCSV); in.FromCSV != "" && statErr == nil && err == nil && os.SameFile(info, from) {
			return refuse("which is the request list given with --from")
		}
		inside, err := insideAny(path, dataRoots)
		if err != nil {
			return "", err
		}
		if inside {
			return refuse("which is inside the data folder %s", in.DataDir)
		}
	}
	return csvPath, nil
}

// dataFolders is the data folder and the folders directly in it, which may be
// links to elsewhere.
func dataFolders(dataDir string) ([]os.FileInfo, error) {
	root, err := os.Stat(dataDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		return nil, err
	}
	folders := []os.FileInfo{root}
	for _, entry := range entries {
		if info, err := os.Stat(filepath.Join(dataDir, entry.Name())); err == nil && info.IsDir() {
			folders = append(folders, info)
		}
	}
	return folders, nil
}

// InDataFolder reports whether a folder is the data folder or lies in it, also
// through a link.
func InDataFolder(dataDir, folder string) (bool, error) {
	roots, err := dataFolders(dataDir)
	if err != nil {
		return false, err
	}
	return insideAny(filepath.Join(folder, "file"), roots)
}

// insideAny reports whether path, or where it leads, lies in one of the folders.
func insideAny(path string, folders []os.FileInfo) (bool, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return false, err
	}
	starts := []string{filepath.Dir(abs)}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		starts = append(starts, filepath.Dir(real))
	}
	for _, dir := range starts {
		// The folder need not exist yet. Its nearest parent that does tells.
		for {
			if real, err := filepath.EvalSymlinks(dir); err == nil {
				dir = real
				break
			}
			if parent := filepath.Dir(dir); parent != dir {
				dir = parent
				continue
			}
			break
		}
		for {
			if info, err := os.Stat(dir); err == nil {
				for _, folder := range folders {
					if os.SameFile(info, folder) {
						return true, nil
					}
				}
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	return false, nil
}

// outputLockWait is how long a run waits for another one that writes the same
// pair of files.
const outputLockWait = time.Minute

// renameOutput puts a staged output in place. A test ends the process there.
var renameOutput = os.Rename

// outputWork is the hidden name, beside the outputs, of the lock and the staged
// files of a pair. The list names the pair: packages that differ only in the
// ending of the zip share it. So do names that are one on some disks.
func outputWork(csvPath string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Base(csvPath))))
	return filepath.Join(filepath.Dir(csvPath), fmt.Sprintf(".grctool-package-%x", sum[:8]))
}

// noOldList is a staged file that says that there was no list to set aside.
const noOldList = "no-old-list"

func lockOutputs(csvPath string) (*filelock.Lock, error) {
	lock, err := filelock.AcquireTemporary(outputWork(csvPath)+".lock", outputLockWait)
	if errors.Is(err, filelock.ErrTimeout) {
		return nil, fmt.Errorf("another evidence package run is writing %s; run again when it has finished: %w", csvPath, err)
	}
	if err != nil {
		return nil, fmt.Errorf("lock the package output: %w", err)
	}
	return lock, nil
}

// mendOutputs undoes what an ended run left behind, before anything else can
// stop this one.
func mendOutputs(csvPath string) (err error) {
	if _, statErr := os.Lstat(outputWork(csvPath)); errors.Is(statErr, os.ErrNotExist) {
		return nil
	}
	lock, err := lockOutputs(csvPath)
	if err != nil {
		return err
	}
	defer lock.ReleaseInto(&err)
	return undoEndedRun(csvPath)
}

// undoEndedRun gives a pair its old list back when a run ended after it had
// replaced the list and before it replaced the zip. The caller holds the lock,
// so the staged files are nobody's.
func undoEndedRun(csvPath string) error {
	staging := outputWork(csvPath)
	oldCSV := filepath.Join(staging, "old.csv")
	has := func(path string) bool { _, err := os.Lstat(path); return err == nil }
	var err error
	switch {
	case !has(staging):
		return nil
	case has(filepath.Join(staging, "package.zip")) && !has(filepath.Join(staging, "list.csv")):
		// Only the list of that run goes, not one somebody put there since.
		if !isListOf(csvPath, filepath.Join(staging, "package.zip")) {
			break
		}
		if has(oldCSV) {
			err = os.Rename(oldCSV, csvPath)
		} else if has(filepath.Join(staging, noOldList)) {
			err = os.Remove(csvPath)
		}
	case has(oldCSV) && !has(csvPath):
		err = os.Rename(oldCSV, csvPath)
	}
	if err != nil {
		return fmt.Errorf("restore the list of an earlier package: %w", err)
	}
	if err := os.RemoveAll(staging); err != nil {
		return fmt.Errorf("remove the files of a package run that ended early: %w", err)
	}
	return nil
}

// isListOf reports whether the file is the list inside the zip.
func isListOf(csvPath, zipPath string) bool {
	list, err := naming.ReadRegularFile(csvPath)
	if err != nil {
		return false
	}
	archive, err := zip.OpenReader(zipPath)
	if err != nil {
		return false
	}
	defer archive.Close()
	inside, err := archive.Open("request.csv")
	if err != nil {
		return false
	}
	defer inside.Close()
	data, err := io.ReadAll(inside)
	return err == nil && bytes.Equal(data, list)
}

// writeOutputs writes the zip and the annotated list privately, then puts both
// in place. After a failure the files that were there before are still there.
// One run at a time does this for a pair, from the check of the paths to the
// end, so that the zip and the list are always of the same run.
func writeOutputs(in PackageInput, header []string, rows []PackageRow) (err error) {
	csvPath, err := checkOutputs(in)
	if err != nil {
		return err
	}
	zipPath := in.OutputZip
	if mkdirErr := os.MkdirAll(filepath.Dir(zipPath), 0o700); mkdirErr != nil {
		return mkdirErr
	}
	lock, err := lockOutputs(csvPath)
	if err != nil {
		return err
	}
	defer lock.ReleaseInto(&err)
	// Another run may have changed what is there.
	if _, checkErr := checkOutputs(in); checkErr != nil {
		return checkErr
	}
	if mendErr := undoEndedRun(csvPath); mendErr != nil {
		return mendErr
	}
	staging := outputWork(csvPath)
	if mkdirErr := os.Mkdir(staging, 0o700); mkdirErr != nil {
		return mkdirErr
	}
	defer func() {
		if removeErr := os.RemoveAll(staging); removeErr != nil {
			err = errors.Join(err, fmt.Errorf("remove staged package output: %w", removeErr))
		}
	}()
	newCSV, newZip, oldCSV := filepath.Join(staging, "list.csv"), filepath.Join(staging, "package.zip"), filepath.Join(staging, "old.csv")
	if writeErr := writeAnnotatedCSV(newCSV, header, rows); writeErr != nil {
		return writeErr
	}
	if writeErr := writeZip(newZip, newCSV, rows); writeErr != nil {
		return writeErr
	}
	had, err := setAside(csvPath, oldCSV)
	if err != nil {
		return err
	}
	if !had {
		if writeErr := writePrivateFile(filepath.Join(staging, noOldList), func(io.Writer) error { return nil }); writeErr != nil {
			return writeErr
		}
	}
	renameErr := renameOutput(newCSV, csvPath)
	if renameErr == nil {
		renameErr = renameOutput(newZip, zipPath)
	}
	if renameErr == nil {
		return nil
	}
	if had {
		return errors.Join(renameErr, os.Rename(oldCSV, csvPath))
	}
	if removeErr := os.Remove(csvPath); !errors.Is(removeErr, os.ErrNotExist) {
		return errors.Join(renameErr, removeErr)
	}
	return renameErr
}

// setAside keeps what is at path, if anything, as dest on the same disk. On a
// disk without hard links the file is moved there, and is back after a failure.
func setAside(path, dest string) (bool, error) {
	err := os.Link(path, dest)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		err = os.Rename(path, dest)
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func writeAnnotatedCSV(path string, header []string, rows []PackageRow) error {
	return writePrivateFile(path, func(dst io.Writer) error {
		w := csv.NewWriter(dst)
		if err := w.Write(header); err != nil {
			return err
		}
		for _, row := range rows {
			record := append([]string{}, row.OriginalVals...)
			record = append(record, row.Summary)
			if err := w.Write(record); err != nil {
				return err
			}
		}
		w.Flush()
		return w.Error()
	})
}

func writeZip(path, csvPath string, rows []PackageRow) error {
	return writePrivateFile(path, func(dst io.Writer) (err error) {
		zw := zip.NewWriter(dst)
		defer func() { err = errors.Join(err, zw.Close()) }()
		if err := addFile(zw, "request.csv", csvPath); err != nil {
			return err
		}
		for _, row := range rows {
			desc, err := zw.Create(row.Folder + "/description.md")
			if err != nil {
				return err
			}
			if _, err := io.WriteString(desc, row.Description); err != nil {
				return err
			}
			for _, rel := range row.RawFiles {
				if err := addFile(zw, row.Folder+"/raw/"+rel, row.sources[rel]); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func writePrivateFile(path string, write func(io.Writer) error) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- A fixed name in a new private staging directory.
	if err != nil {
		return err
	}
	return errors.Join(write(file), file.Sync(), file.Close())
}

func addFile(zw *zip.Writer, name, src string) error {
	in, err := os.Open(src) // #nosec G304 -- Sources are the staged evidence copies or the staged CSV.
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := zw.Create(name)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return err
}
