// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package requests

import (
	"archive/zip"
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/naming"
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
	rows, header, err := packageRows(in, cols)
	if err != nil {
		return nil, err
	}
	if in.Strict {
		for _, row := range rows {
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

func packageRows(in PackageInput, cols Collections) ([]PackageRow, []string, error) {
	if in.FromCSV == "" {
		header := []string{"request_id", "statement", "notes", "tasks", "windows", "included_summary"}
		var rows []PackageRow
		for _, req := range in.Catalog.InPeriod(in.Period) {
			rows = append(rows, rowFor(in, cols, req.ID, req.Statement, req.TaskRefs, true, header[:len(header)-1], []string{
				req.ID, req.Statement, req.Notes, strings.Join(req.TaskRefs, " "), windowsOf(in, req.TaskRefs),
			}))
		}
		return rows, header, nil
	}
	return rowsFromCSV(in, cols)
}

func rowFor(in PackageInput, cols Collections, id, statement string, refs []string, matched bool, colsNames, vals []string) PackageRow {
	slug := naming.SanitizeTaskName(statement)
	folder := id
	if slug != "" {
		folder = id + "_" + slug
	}
	summary, files, description := describe(in, cols, id, statement, refs, matched)
	return PackageRow{
		Folder:       folder,
		Summary:      summary,
		RawFiles:     files,
		Description:  description,
		OriginalCols: colsNames,
		OriginalVals: vals,
	}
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

func describe(in PackageInput, cols Collections, id, statement string, refs []string, matched bool) (string, []string, string) {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n%s\n\n", id, statement)
	if !matched {
		b.WriteString("This row was not matched to a recorded auditor request. No raw data was copied.\n")
		return "not matched", nil, b.String()
	}
	if len(refs) == 0 {
		b.WriteString("No task is mapped to this request.\n")
		return "no task mapped", nil, b.String()
	}
	var summaries []string
	var files []string
	for _, ref := range refs {
		task, _ := findTask(in.Tasks, ref)
		window, err := windowForRef(in, ref)
		fmt.Fprintf(&b, "## %s", ref)
		if task.Name != "" {
			fmt.Fprintf(&b, " %s", task.Name)
		}
		b.WriteString("\n\n")
		if err != nil {
			fmt.Fprintf(&b, "%s\n\n", err.Error())
			summaries = append(summaries, ref+": "+err.Error())
			continue
		}
		fmt.Fprintf(&b, "Window: %s\n", window)
		rec, ok := cols.Find(ref, window)
		state, err := CheckWindow(in.DataDir, ref, window, rec)
		if err != nil {
			fmt.Fprintf(&b, "%s\n\n", err.Error())
			summaries = append(summaries, ref+": "+err.Error())
			continue
		}
		warning := ""
		if ok {
			if !rec.CollectedAt.IsZero() {
				fmt.Fprintf(&b, "Collected: %s\n", rec.CollectedAt.Format(time.RFC3339))
			}
			switch {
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
		raw := rawFiles(in.DataDir, ref, window)
		if len(raw) == 0 && !state.HasEvidence && !ok {
			fmt.Fprintf(&b, "No evidence in %s.\n\n", window)
			summaries = append(summaries, fmt.Sprintf("%s: no evidence in %s", ref, window))
			continue
		}
		provenance := ""
		if ok {
			toolNames, sources := recordProvenance(rec)
			fmt.Fprintf(&b, "Tool: %s\nSource: %s\n", toolNames, sources)
			collected := "not recorded"
			if !rec.CollectedAt.IsZero() {
				collected = rec.CollectedAt.UTC().Format("2006-01-02")
			}
			provenance = fmt.Sprintf("collected %s; tool: %s; source: %s. ", collected, toolNames, sources)
		}
		if warning != "" {
			provenance = warning + " " + provenance
		}
		if ok && rec.Summary != "" {
			digest := readableSummary(in.DataDir, rec)
			fmt.Fprintf(&b, "\n%s\n\n", digest)
			summaries = append(summaries, ref+": "+provenance+digest)
		} else {
			fmt.Fprintf(&b, "\nNo summary stored for %s in %s.\n\n", ref, window)
			summaries = append(summaries, fmt.Sprintf("%s: %sno summary stored for %s", ref, provenance, window))
		}
		switch {
		case len(raw) == 0 && state.HasEvidence:
			b.WriteString("Raw data is not copied: the evidence is in .submitted or archive.\n\n")
		case len(raw) == 0:
			b.WriteString("Raw data is missing.\n\n")
		}
		for _, file := range raw {
			fmt.Fprintf(&b, "- %s\n", file)
			files = append(files, ref+"/"+window+"/"+file)
		}
		b.WriteString("\n")
	}
	return strings.Join(summaries, "\n\n"), files, b.String()
}

// recordProvenance names the tools of a collection and where they read from.
func recordProvenance(rec Collection) (string, string) {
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
		toolNames = []string{"not recorded"}
	}
	if len(sources) == 0 {
		sources = []string{"not recorded"}
	}
	return strings.Join(toolNames, ", "), strings.Join(sources, ", ")
}

// readableSummary is the stored summary. Summaries stored by earlier versions
// quote the first 240 bytes of each tool's raw output; those quotes are replaced
// by a digest of the captured file. Anything else in the summary is kept.
func readableSummary(dataDir string, rec Collection) string {
	summary := rec.Summary
	dir, err := EvidenceWindowDir(dataDir, rec.TaskRef, rec.Window)
	if err != nil {
		return summary
	}
	toolNames := append([]string(nil), rec.Tools...)
	for _, run := range rec.ToolRuns {
		toolNames = append(toolNames, run.Name)
	}
	for _, tool := range toolNames {
		data, err := os.ReadFile(filepath.Join(dir, ToolFileName(tool)))
		if err != nil {
			continue
		}
		quote := strings.TrimSpace(string(data))
		if !strings.HasPrefix(quote, "{") && !strings.HasPrefix(quote, "[") {
			continue
		}
		if len(quote) > 240 {
			quote = quote[:240]
		}
		summary = strings.Replace(summary, ": "+quote, ": "+Digest(string(data)), 1)
	}
	return summary
}

func rawFiles(dataDir, taskRef, window string) []string {
	dirs, err := matchingEvidenceDirs(dataDir, taskRef)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var files []string
	for _, dir := range dirs {
		root := filepath.Join(dir, window)
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if path != root && skippedEvidenceDir(d.Name()) {
					return filepath.SkipDir
				}
				return nil
			}
			if skippedEvidenceDir(d.Name()) {
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return nil
			}
			rel = filepath.ToSlash(rel)
			if seen[rel] {
				return nil
			}
			seen[rel] = true
			files = append(files, rel)
			return nil
		})
	}
	return files
}

func rowsFromCSV(in PackageInput, cols Collections) ([]PackageRow, []string, error) {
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
		rows = append(rows, rowFor(in, cols, id, statement, refs, ok, header, rec))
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
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	w := csv.NewWriter(f)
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
}

func writeZip(in PackageInput, csvPath string, rows []PackageRow) error {
	if err := os.MkdirAll(filepath.Dir(in.OutputZip), 0o755); err != nil && filepath.Dir(in.OutputZip) != "." {
		return err
	}
	f, err := os.Create(in.OutputZip)
	if err != nil {
		return err
	}
	defer f.Close()
	zw := zip.NewWriter(f)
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
			parts := strings.SplitN(rel, "/", 3)
			if len(parts) != 3 {
				continue
			}
			src := resolveRawSource(in.DataDir, parts[0], parts[1], parts[2])
			dst := row.Folder + "/raw/" + rel
			if err := addFile(zw, dst, src); err != nil {
				return err
			}
		}
	}
	return zw.Close()
}

func addFile(zw *zip.Writer, name, src string) error {
	in, err := os.Open(src)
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

// skippedEvidenceDir names what is not copied into a package as raw data.
func skippedEvidenceDir(name string) bool {
	return name == ".submitted" || name == "archive" || name == ".validation" || strings.HasPrefix(name, ".")
}
