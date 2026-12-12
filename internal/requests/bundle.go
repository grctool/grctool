// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package requests

import (
	"archive/zip"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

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
	if strings.TrimSpace(in.OutputZip) == "" {
		return nil, fmt.Errorf("--output is required")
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
	csvPath := strings.TrimSuffix(in.OutputZip, filepath.Ext(in.OutputZip)) + ".csv"
	if err := writeAnnotatedCSV(csvPath, header, rows); err != nil {
		return nil, err
	}
	if err := writeZip(in, csvPath, rows); err != nil {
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
		state := windowState(found, in.read.window(found), rec)
		warning := ""
		if state.Unreadable != nil {
			*problems = append(*problems, state.Unreadable.Error())
			warning = "Not verified: " + state.Unreadable.Error() + "."
			fmt.Fprintf(&b, "Evaluation: not verified. %s\n", state.Unreadable)
		}
		if ok {
			if !rec.CollectedAt.IsZero() {
				fmt.Fprintf(&b, "Collected: %s\n", rec.CollectedAt.Format(time.RFC3339))
			}
			switch {
			case state.Unreadable != nil:
				// Said above; a saved score is not shown as passing.
			case !state.HasEvidence:
				warning = "No evidence files remain."
				if rec.Evaluated {
					b.WriteString("Evaluation: none. No evidence files remain in this window.\n")
				}
			case state.OutOfDate:
				warning = "The evaluation is out of date."
				fmt.Fprintf(&b, "Evaluation: out of date. The evidence changed after it was scored %.1f.\n", rec.Score)
			case rec.Evaluated:
				fmt.Fprintf(&b, "Evaluation: score %.1f pass=%t\n", rec.Score, rec.Pass)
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
			if !rec.CollectedAt.IsZero() {
				collected = rec.CollectedAt.UTC().Format("2006-01-02")
			}
			provenance = fmt.Sprintf("collected %s; tool: %s; source: %s. ", collected, toolNames, sources)
		} else if len(generated) > 0 {
			toolNames, sources := recordProvenance(Collection{}, generated)
			fmt.Fprintf(&b, "Tool: %s\nSource: %s\n", toolNames, sources)
			provenance = fmt.Sprintf("tool: %s; source: %s. ", toolNames, sources)
		}
		provenance = notice + provenance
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
	tools := append([]string(nil), rec.Tools...)
	for _, run := range rec.ToolRuns {
		tools = append(tools, run.Name)
	}
	captured := map[string]bool{}
	for _, file := range files {
		if file.Err == nil {
			captured[file.Name] = true
		}
	}
	for _, tool := range tools {
		if !captured[ToolFileName(tool)] {
			return false
		}
	}
	return len(tools) > 0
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
	records, err := reader.ReadAll()
	if err != nil {
		return nil, nil, fmt.Errorf("read --from: %w", err)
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
		for i, col := range header {
			if col == in.MatchColumn {
				matchIdx = i
				break
			}
		}
		if matchIdx < 0 {
			return nil, nil, fmt.Errorf("match column %q not found", in.MatchColumn)
		}
	}
	var rows []PackageRow
	for n, rec := range records[1:] {
		req, ok := matchRequest(in.Catalog, in.Period, header, rec, matchIdx)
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

func matchRequest(cat Catalog, period string, header, rec []string, matchIdx int) (Request, bool) {
	candidates := cat.InPeriod(period)
	if matchIdx >= 0 && matchIdx < len(rec) {
		value := strings.TrimSpace(rec[matchIdx])
		for _, req := range candidates {
			if req.ID == value || req.Statement == value {
				return req, true
			}
		}
		return Request{}, false
	}
	for _, cell := range rec {
		cell = strings.TrimSpace(cell)
		for _, req := range candidates {
			if cell == req.Statement {
				return req, true
			}
		}
	}
	return Request{}, false
}

func writeAnnotatedCSV(path string, header []string, rows []PackageRow) error {
	return writePrivatePackageOutput(path, func(dst io.Writer) error {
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

func writeZip(in PackageInput, csvPath string, rows []PackageRow) error {
	return writePrivatePackageOutput(in.OutputZip, func(dst io.Writer) (err error) {
		zw := zip.NewWriter(dst)
		defer func() { err = errors.Join(err, zw.Close()) }()
		// One request can appear on two rows of --from; its entries are written once.
		written := map[string]bool{}
		if err := addFile(zw, "request.csv", csvPath); err != nil {
			return err
		}
		for _, row := range rows {
			if written[row.Folder] {
				continue
			}
			written[row.Folder] = true
			desc, err := zw.Create(row.Folder + "/description.md")
			if err != nil {
				return err
			}
			if _, err := io.WriteString(desc, row.Description); err != nil {
				return err
			}
			for _, rel := range row.RawFiles {
				if written[row.Folder+"/raw/"+rel] {
					continue
				}
				written[row.Folder+"/raw/"+rel] = true
				if err := addFile(zw, row.Folder+"/raw/"+rel, row.sources[rel]); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func writePrivatePackageOutput(path string, write func(io.Writer) error) (err error) {
	dir := filepath.Dir(path)
	if mkdirErr := os.MkdirAll(dir, 0700); mkdirErr != nil {
		return mkdirErr
	}
	file, err := os.CreateTemp(dir, ".grctool-package-*")
	if err != nil {
		return err
	}
	defer func() {
		if removeErr := os.Remove(file.Name()); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			err = errors.Join(err, fmt.Errorf("remove staged package output: %w", removeErr))
		}
	}()
	writeErr := write(file)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func addFile(zw *zip.Writer, name, src string) error {
	in, err := os.Open(src) // #nosec G304 -- Sources are the staged evidence copies or the CSV just written to the selected output path.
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
