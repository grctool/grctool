// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package requests

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCatalog_AddDoesNotCreateTasks(t *testing.T) {
	var cat Catalog
	cat.Next = 1
	a, err := cat.Add("Q1-2026", "access reviews", "")
	require.NoError(t, err)
	b, err := cat.Add("Q1-2026", "backups", "")
	require.NoError(t, err)
	c, err := cat.Add("Q1-2026", "logging", "")
	require.NoError(t, err)
	assert.Equal(t, []string{"AR-0001", "AR-0002", "AR-0003"}, []string{a.ID, b.ID, c.ID})
	assert.Empty(t, a.TaskRefs)
}

func TestCatalog_MapKeepsIDsAndIsIdempotent(t *testing.T) {
	var cat Catalog
	cat.Next = 1
	req, err := cat.Add("Q1-2026", "access reviews", "")
	require.NoError(t, err)
	mapped, err := cat.Map(req.ID, "ET-0047")
	require.NoError(t, err)
	again, err := cat.Map(req.ID, "ET-0047")
	require.NoError(t, err)
	assert.Equal(t, []string{"ET-0047"}, mapped.TaskRefs)
	assert.Equal(t, mapped.TaskRefs, again.TaskRefs)
}

func TestSuggestDoesNotMap(t *testing.T) {
	var cat Catalog
	cat.Next = 1
	req, err := cat.Add("Q1-2026", "GitHub access reviews", "")
	require.NoError(t, err)
	tasks := []Task{{Reference: "ET-0047", Name: "GitHub access reviews"}}
	got := Suggest("Q1-2026", cat, tasks)
	require.Len(t, got, 1)
	assert.Equal(t, req.ID, got[0].RequestID)
	cov := Cover("Q1-2026", cat, tasks)
	require.Len(t, cov.Uncovered, 1)
}

func TestTaskAddMappingAndRemoveKeepsTask(t *testing.T) {
	var cat Catalog
	cat.Next = 1
	req, err := cat.Add("Q1-2026", "new ask", "")
	require.NoError(t, err)
	_, err = cat.Map(req.ID, "ET-0100")
	require.NoError(t, err)
	_, err = cat.Remove(req.ID)
	require.NoError(t, err)
	assert.Empty(t, cat.Requests)
}

func TestWindowFor(t *testing.T) {
	now := time.Date(2026, time.October, 2, 0, 0, 0, 0, time.UTC)
	got, err := WindowFor("quarterly", now)
	require.NoError(t, err)
	assert.Equal(t, "2026-Q4", got)
	_, err = WindowFor("weekly", now)
	require.Error(t, err)
	assert.True(t, ValidWindow("2026-Q3"))
	assert.False(t, ValidWindow("Q3-2026"))
}

func TestChoosePeriodRequiresFlagWhenAmbiguous(t *testing.T) {
	now := time.Date(2026, time.February, 1, 0, 0, 0, 0, time.UTC)
	q1, err := ParsePeriodLabel("Q1-2026")
	require.NoError(t, err)
	annual, err := ParsePeriodLabel("Annual-2026")
	require.NoError(t, err)
	_, err = ChoosePeriod([]PeriodBounds{q1, annual}, now, "")
	require.Error(t, err)
	got, err := ChoosePeriod([]PeriodBounds{q1}, now, "")
	require.NoError(t, err)
	assert.Equal(t, "Q1-2026", got)
}

func TestRunUpdate_SkipsCurrentCapturesGaps(t *testing.T) {
	dir := t.TempDir()
	var cat Catalog
	cat.Next = 1
	a, _ := cat.Add("Q1-2026", "one", "")
	b, _ := cat.Add("Q1-2026", "two", "")
	c, _ := cat.Add("Q1-2026", "three", "")
	_, _ = cat.Map(a.ID, "ET-0001")
	_, _ = cat.Map(b.ID, "ET-0002")
	_, _ = cat.Map(c.ID, "ET-0003")
	cols := Collections{Records: []Collection{{
		TaskRef: "ET-0001", Window: "2026-Q1", Evaluated: true, Score: 90, Pass: true,
	}}}
	require.NoError(t, SaveCollections(dir, cols))

	var collected []string
	rows, code, err := RunUpdate(context.Background(), UpdateRequest{
		DataDir: dir,
		Now:     time.Date(2026, time.February, 1, 0, 0, 0, 0, time.UTC),
		Period:  "Q1-2026",
		Catalog: cat,
		Tasks: []Task{
			{Reference: "ET-0001", Interval: "quarterly"},
			{Reference: "ET-0002", Interval: "quarterly"},
			{Reference: "ET-0003", Interval: "quarterly"},
			{Reference: "ET-0099", Interval: "quarterly"},
		},
		Mappings: map[string][]string{"ET-0002": {"github-permissions"}, "ET-0003": {"github-permissions"}},
		Collect: collectorFunc(func(taskRef string) error {
			collected = append(collected, taskRef)
			require.NoError(t, os.MkdirAll(filepath.Join(dir, "evidence", taskRef, "2026-Q1"), 0o755))
			return os.WriteFile(filepath.Join(dir, "evidence", taskRef, "2026-Q1", "out.txt"), []byte("raw"), 0o644)
		}),
		Evaluate: evaluatorFunc(func(string) (float64, bool, error) { return 80, true, nil }),
	})
	require.NoError(t, err)
	assert.Equal(t, 0, code)
	assert.Equal(t, []string{"ET-0002", "ET-0003"}, collected)
	require.Len(t, rows, 3)
	assert.Equal(t, ActionSkipped, rows[0].Action)
	assert.Equal(t, ActionCaptured, rows[1].Action)
	assert.Equal(t, ActionCaptured, rows[2].Action)
}

func TestRunUpdate_EvaluatesExistingFilesWithoutCollecting(t *testing.T) {
	dir := t.TempDir()
	var cat Catalog
	cat.Next = 1
	req, _ := cat.Add("Q1-2026", "one", "")
	_, _ = cat.Map(req.ID, "ET-0001")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "evidence", "ET-0001", "2026-Q1"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "evidence", "ET-0001", "2026-Q1", "already.txt"), []byte("x"), 0o644))
	collected := false
	_, _, err := RunUpdate(context.Background(), UpdateRequest{
		DataDir:  dir,
		Now:      time.Date(2026, time.February, 1, 0, 0, 0, 0, time.UTC),
		Period:   "Q1-2026",
		Catalog:  cat,
		Tasks:    []Task{{Reference: "ET-0001", Interval: "quarterly"}},
		Mappings: map[string][]string{"ET-0001": {"github-permissions"}},
		Collect: collectorFunc(func(string) error {
			collected = true
			return nil
		}),
		Evaluate: evaluatorFunc(func(string) (float64, bool, error) { return 70, true, nil }),
	})
	require.NoError(t, err)
	assert.False(t, collected)
}

func TestRunUpdate_BlocksMissingMappingAndWeekly(t *testing.T) {
	dir := t.TempDir()
	var cat Catalog
	cat.Next = 1
	req, _ := cat.Add("Q1-2026", "one", "")
	_, _ = cat.Map(req.ID, "ET-0001")
	_, _ = cat.Map(req.ID, "ET-0002")
	rows, code, err := RunUpdate(context.Background(), UpdateRequest{
		DataDir: dir,
		Now:     time.Date(2026, time.February, 1, 0, 0, 0, 0, time.UTC),
		Period:  "Q1-2026",
		Catalog: cat,
		Tasks: []Task{
			{Reference: "ET-0001", Interval: "quarterly"},
			{Reference: "ET-0002", Interval: "weekly"},
		},
		Mappings: map[string][]string{},
		Collect:  collectorFunc(func(string) error { return nil }),
		Evaluate: evaluatorFunc(func(string) (float64, bool, error) { return 1, true, nil }),
	})
	require.NoError(t, err)
	assert.Equal(t, 1, code)
	assert.Equal(t, ActionBlocked, rows[0].Action)
	assert.Equal(t, ActionBlocked, rows[1].Action)
	_, err = os.Stat(filepath.Join(dir, "evidence", "ET-0002"))
	assert.True(t, os.IsNotExist(err))
}

func TestRunUpdate_SecondRunDoesNotRecapture(t *testing.T) {
	dir := t.TempDir()
	var cat Catalog
	cat.Next = 1
	req, _ := cat.Add("Q1-2026", "one", "")
	_, _ = cat.Map(req.ID, "ET-0001")
	calls := 0
	run := func() {
		_, _, err := RunUpdate(context.Background(), UpdateRequest{
			DataDir:  dir,
			Now:      time.Date(2026, time.February, 1, 0, 0, 0, 0, time.UTC),
			Period:   "Q1-2026",
			Catalog:  cat,
			Tasks:    []Task{{Reference: "ET-0001", Interval: "quarterly"}},
			Mappings: map[string][]string{"ET-0001": {"github-permissions"}},
			Collect: collectorFunc(func(taskRef string) error {
				calls++
				require.NoError(t, os.MkdirAll(filepath.Join(dir, "evidence", taskRef, "2026-Q1"), 0o755))
				return os.WriteFile(filepath.Join(dir, "evidence", taskRef, "2026-Q1", "out.txt"), []byte("raw"), 0o644)
			}),
			Evaluate: evaluatorFunc(func(string) (float64, bool, error) { return 80, true, nil }),
		})
		require.NoError(t, err)
	}
	run()
	run()
	assert.Equal(t, 1, calls)
	cols, err := LoadCollections(dir)
	require.NoError(t, err)
	assert.Len(t, cols.Records, 1)
}

func TestBuildPackage_AnnotatedListAndZip(t *testing.T) {
	dir := t.TempDir()
	var cat Catalog
	cat.Next = 1
	first, _ := cat.Add("Q1-2026", "access reviews", "")
	_, _ = cat.Add("Q1-2026", "unmapped ask", "")
	_, _ = cat.Map(first.ID, "ET-0047")
	_, _ = cat.Map(first.ID, "ET-0048")
	require.NoError(t, SaveCollections(dir, Collections{Records: []Collection{{
		TaskRef: "ET-0047", Window: "2026-Q1", Summary: "permissions exported", CollectedAt: time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC),
	}}}))
	for _, ref := range []string{"ET-0047", "ET-0048"} {
		base := filepath.Join(dir, "evidence", ref, "2026-Q1")
		require.NoError(t, os.MkdirAll(filepath.Join(base, ".submitted"), 0o755))
		require.NoError(t, os.MkdirAll(filepath.Join(base, "archive"), 0o755))
		require.NoError(t, os.MkdirAll(filepath.Join(base, ".validation"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(base, "raw.txt"), []byte(ref), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(base, ".submitted", "hidden.txt"), []byte("no"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(base, "archive", "old.txt"), []byte("no"), 0o644))
	}
	zipPath := filepath.Join(dir, "out", "pkg.zip")
	rows, err := BuildPackage(PackageInput{
		DataDir:   dir,
		Period:    "Q1-2026",
		Now:       time.Date(2026, time.February, 1, 0, 0, 0, 0, time.UTC),
		Catalog:   cat,
		Tasks:     []Task{{Reference: "ET-0047", Name: "GitHub", Interval: "quarterly"}, {Reference: "ET-0048", Name: "Terraform", Interval: "quarterly"}},
		OutputZip: zipPath,
	})
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Contains(t, rows[0].Summary, "permissions exported")
	assert.Contains(t, rows[0].Summary, "ET-0048")
	assert.Contains(t, rows[0].Summary, "no summary stored")
	assert.NotContains(t, stringsOf(rows[0].RawFiles), ".submitted")
	assert.NotContains(t, stringsOf(rows[0].RawFiles), "archive/")

	r, err := zip.OpenReader(zipPath)
	require.NoError(t, err)
	defer r.Close()
	names := map[string]bool{}
	for _, f := range r.File {
		names[f.Name] = true
	}
	assert.True(t, names["request.csv"])
	assert.True(t, names[rows[0].Folder+"/description.md"])
	assert.True(t, names[rows[0].Folder+"/raw/ET-0047/2026-Q1/raw.txt"])
	assert.True(t, names[rows[0].Folder+"/raw/ET-0048/2026-Q1/raw.txt"])
	assert.False(t, names[rows[0].Folder+"/raw/ET-0047/2026-Q1/.submitted/hidden.txt"])
	assert.True(t, names[rows[1].Folder+"/description.md"])

	rows2, err := BuildPackage(PackageInput{
		DataDir: dir, Period: "Q1-2026",
		Now: time.Date(2026, time.February, 1, 0, 0, 0, 0, time.UTC), Catalog: cat,
		Tasks:     []Task{{Reference: "ET-0047", Interval: "quarterly"}, {Reference: "ET-0048", Interval: "quarterly"}},
		OutputZip: zipPath,
	})
	require.NoError(t, err)
	assert.Len(t, rows2, 2)
	nested := false
	r2, err := zip.OpenReader(zipPath)
	require.NoError(t, err)
	defer r2.Close()
	for _, f := range r2.File {
		if filepath.Ext(f.Name) == ".zip" {
			nested = true
		}
	}
	assert.False(t, nested)
}

func TestBuildPackage_FromCSVKeepsColumns(t *testing.T) {
	dir := t.TempDir()
	var cat Catalog
	cat.Next = 1
	req, _ := cat.Add("Q1-2026", "access reviews", "")
	_, _ = cat.Map(req.ID, "ET-0047")
	csvPath := filepath.Join(dir, "requests.csv")
	require.NoError(t, os.WriteFile(csvPath, []byte("ask,owner\naccess reviews,ada\n"), 0o644))
	_, err := BuildPackage(PackageInput{
		DataDir: dir, Period: "Q1-2026",
		Now: time.Date(2026, time.February, 1, 0, 0, 0, 0, time.UTC), Catalog: cat,
		Tasks:     []Task{{Reference: "ET-0047", Interval: "quarterly"}},
		FromCSV:   csvPath,
		OutputZip: filepath.Join(dir, "pkg.zip"),
	})
	require.NoError(t, err)
	body, err := os.ReadFile(filepath.Join(dir, "pkg.csv"))
	require.NoError(t, err)
	assert.Contains(t, string(body), "ask,owner,included_summary")
	assert.Contains(t, string(body), "access reviews,ada,")
}

type collectorFunc func(taskRef string) error

func (f collectorFunc) Collect(_ context.Context, taskRef, _ string, _ []string) (string, error) {
	if err := f(taskRef); err != nil {
		return "", err
	}
	return "collected " + taskRef, nil
}

type evaluatorFunc func(taskRef string) (float64, bool, error)

func (f evaluatorFunc) Evaluate(_ context.Context, taskRef, _ string) (float64, bool, error) {
	return f(taskRef)
}

func stringsOf(files []string) string {
	return filepath.ToSlash(filepath.Join(files...))
}
