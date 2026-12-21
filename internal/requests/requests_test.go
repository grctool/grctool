// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package requests

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"fmt"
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

func TestRequestStoresWritePrivateFiles(t *testing.T) {
	for name, test := range map[string]struct {
		path func(string) string
		save func(string) error
	}{
		"catalog":     {catalogPath, func(dir string) error { return SaveCatalog(dir, Catalog{}) }},
		"collections": {collectionsPath, func(dir string) error { return SaveCollections(dir, Collections{}) }},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			file := test.path(dir)
			require.NoError(t, test.save(dir))
			info, err := os.Stat(filepath.Dir(file))
			require.NoError(t, err)
			require.Zero(t, info.Mode().Perm()&0077)
			info, err = os.Stat(file)
			require.NoError(t, err)
			require.Zero(t, info.Mode().Perm()&0077)
			require.NoError(t, os.Chmod(file, 0o660))
			require.NoError(t, test.save(dir))
			info, err = os.Stat(file)
			require.NoError(t, err)
			require.Equal(t, os.FileMode(0o660), info.Mode().Perm())
		})
	}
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
	cov := Cover(CoverageInput{DataDir: t.TempDir(), Period: "Q1-2026", Catalog: cat, Tasks: tasks})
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

func TestSelectTasksResolvesShortReferenceAndExternalID(t *testing.T) {
	tasks := []Task{{Reference: "ET-0001", ID: "327992", ExternalIDs: map[string]string{"tugboat": "327992"}, Name: "task"}}
	for _, ref := range []string{"ET-1", "327992"} {
		got, err := selectTasks(UpdateRequest{TaskRef: ref, Tasks: tasks})
		require.NoError(t, err, ref)
		require.Len(t, got, 1, ref)
		assert.Equal(t, "ET-0001", got[0].Reference)
	}
}

func TestMarkCollectedComputesQuarterlyDueDate(t *testing.T) {
	at := time.Date(2026, 4, 2, 12, 0, 0, 0, time.UTC)
	task := Task{Reference: "ET-1", Interval: "quarterly"}
	MarkCollected(&task, at)
	require.NotNil(t, task.LastCollected)
	require.NotNil(t, task.NextDue)
	assert.Equal(t, at, *task.LastCollected)
	assert.Equal(t, at.AddDate(0, 3, 0), *task.NextDue)
}

func TestWindowFor(t *testing.T) {
	now := time.Date(2026, time.October, 2, 0, 0, 0, 0, time.UTC)
	got, err := WindowFor("quarterly", now)
	require.NoError(t, err)
	assert.Equal(t, "2026-Q4", got)
	_, err = WindowFor("weekly", now)
	require.Error(t, err)
	for interval, want := range map[string]string{"annually": "2026", "six_month": "2026-H2"} {
		got, err := WindowFor(interval, now)
		require.NoError(t, err, interval)
		assert.Equal(t, want, got, interval)
	}
	boundary := time.Date(2026, time.April, 1, 2, 0, 0, 0, time.UTC).In(time.FixedZone("PDT", -7*60*60))
	got, err = WindowFor("quarterly", boundary)
	require.NoError(t, err)
	assert.Equal(t, "2026-Q2", got)
	assert.True(t, ValidWindow("2026-Q3"))
	assert.False(t, ValidWindow("Q3-2026"))
	start, ok := WindowStart("2026-Q3")
	require.True(t, ok)
	assert.Equal(t, time.July, start.Month())
	start, ok = WindowStart("2026-H2")
	require.True(t, ok)
	assert.Equal(t, time.July, start.Month())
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
	// A stored record alone is not evidence; the window needs its file.
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "evidence", "ET-0001", "2026-Q1"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "evidence", "ET-0001", "2026-Q1", "out.txt"), []byte("raw"), 0o644))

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
	zipPath := filepath.Join(t.TempDir(), "out", "pkg.zip")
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
	for _, path := range []string{filepath.Dir(zipPath), zipPath, filepath.Join(filepath.Dir(zipPath), "pkg.csv")} {
		info, err := os.Stat(path)
		require.NoError(t, err)
		require.Zero(t, info.Mode().Perm()&0077)
	}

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
	out := t.TempDir()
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
		OutputZip: filepath.Join(out, "pkg.zip"),
	})
	require.NoError(t, err)
	body, err := os.ReadFile(filepath.Join(out, "pkg.csv"))
	require.NoError(t, err)
	assert.Contains(t, string(body), "ask,owner,included_summary")
	assert.Contains(t, string(body), "access reviews,ada,")
}

func TestCatalogPersistsInAuditorRequestsFile(t *testing.T) {
	dir := t.TempDir()
	cat := Catalog{Next: 1}
	req, err := cat.Add("Q1-2026", "access reviews", "note")
	require.NoError(t, err)
	require.NoError(t, SaveCatalog(dir, cat))
	body, err := os.ReadFile(filepath.Join(dir, "docs", "auditor_requests.json"))
	require.NoError(t, err)
	assert.Contains(t, string(body), `"AR-0001"`)
	loaded, err := LoadCatalog(dir)
	require.NoError(t, err)
	assert.Equal(t, 2, loaded.Next)
	assert.Equal(t, req.ID, loaded.Requests[0].ID)
	assert.Empty(t, loaded.Requests[0].TaskRefs)
}

func TestRunUpdate_ExistingGenerationDirIsNotRecaptured(t *testing.T) {
	dir := t.TempDir()
	var cat Catalog
	cat.Next = 1
	req, _ := cat.Add("Q1-2026", "one", "")
	_, _ = cat.Map(req.ID, "ET-0001")
	base := filepath.Join(dir, "evidence", "Access_Reviews_ET-0001_328031", "2026-Q1")
	require.NoError(t, os.MkdirAll(base, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(base, "raw.txt"), []byte("already"), 0o644))
	collected := false
	rows, _, err := RunUpdate(context.Background(), UpdateRequest{
		DataDir:  dir,
		Now:      time.Date(2026, time.February, 1, 0, 0, 0, 0, time.UTC),
		Period:   "Q1-2026",
		Catalog:  cat,
		Tasks:    []Task{{Reference: "ET-0001", Name: "Access Reviews", Interval: "quarterly"}},
		Mappings: map[string][]string{"ET-0001": {"github-permissions"}},
		Collect: collectorFunc(func(string) error {
			collected = true
			return nil
		}),
		Evaluate: evaluatorFunc(func(string) (float64, bool, error) { return 70, true, nil }),
	})
	require.NoError(t, err)
	assert.False(t, collected)
	require.Len(t, rows, 1)
	assert.Equal(t, ActionEvaluated, rows[0].Action)
}

func TestRunUpdate_LaterWindowAppends(t *testing.T) {
	dir := t.TempDir()
	var cat Catalog
	cat.Next = 1
	req, _ := cat.Add("Annual-2026", "one", "")
	_, _ = cat.Map(req.ID, "ET-0001")
	collect := &scriptedCollector{summaries: []string{"first summary", "second summary"}}
	run := func(now time.Time) {
		_, _, err := RunUpdate(context.Background(), UpdateRequest{
			DataDir:  dir,
			Now:      now,
			Period:   "Annual-2026",
			Catalog:  cat,
			Tasks:    []Task{{Reference: "ET-0001", Interval: "quarterly"}},
			Mappings: map[string][]string{"ET-0001": {"github-permissions"}},
			Collect:  collect,
			Evaluate: evaluatorFunc(func(string) (float64, bool, error) { return 80, true, nil }),
		})
		require.NoError(t, err)
	}
	run(time.Date(2026, time.February, 1, 0, 0, 0, 0, time.UTC))
	run(time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC))
	cols, err := LoadCollections(dir)
	require.NoError(t, err)
	ordered := cols.ForTasks([]string{"ET-0001"})
	require.Len(t, ordered, 2)
	assert.Equal(t, "2026-Q1", ordered[0].Window)
	assert.Equal(t, "first summary", ordered[0].Summary)
	assert.Equal(t, "2026-Q2", ordered[1].Window)
	assert.Equal(t, "second summary", ordered[1].Summary)
	require.Len(t, ordered[0].ToolRuns, 1)
	assert.Equal(t, "ET-0001", ordered[0].ToolRuns[0].Params["task-ref"])
	assert.Equal(t, "github", ordered[0].ToolRuns[0].Source["type"])
}

func TestRunUpdateRetainsCollectionTimestampWhenEvaluationFails(t *testing.T) {
	dir := t.TempDir()
	var cat Catalog
	cat.Next = 1
	req, err := cat.Add("Annual-2026", "evidence", "")
	require.NoError(t, err)
	_, err = cat.Map(req.ID, "ET-0001")
	require.NoError(t, err)
	at := time.Date(2026, 4, 2, 12, 0, 0, 0, time.UTC)
	rows, _, err := RunUpdate(context.Background(), UpdateRequest{
		DataDir: dir, Now: at, Period: "Annual-2026", Catalog: cat,
		Tasks:    []Task{{Reference: "ET-0001", Interval: "quarterly"}},
		Mappings: map[string][]string{"ET-0001": {"github-permissions"}},
		Collect:  &scriptedCollector{}, Evaluate: evaluatorFunc(func(string) (float64, bool, error) { return 0, false, fmt.Errorf("evaluation failed") }),
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, ActionFailed, rows[0].Action)
	require.NotNil(t, rows[0].CollectedAt)
	assert.Equal(t, at, *rows[0].CollectedAt)
}

// A file's date changes when it is copied, so only a recorded collection time
// may move the schedule.
func TestRunUpdateRecoversOnlyRecordedCollectionTimes(t *testing.T) {
	collected := time.Date(2026, 4, 2, 12, 0, 0, 0, time.UTC)
	copied := time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC)
	for name, recorded := range map[string]bool{"writer record": true, "no record": false} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := writeWindowFile(t, dir, "ET-0001", "2026-Q2", "capture.md", "captured")
			require.NoError(t, os.Chtimes(path, copied, copied))
			if recorded {
				writePlanRecord(t, dir, "ET-0001", "2026-Q2", "capture.md", "captured", collected)
			}
			rows, _, err := RunUpdate(context.Background(), UpdateRequest{
				DataDir: dir, Now: copied, TaskRef: "ET-0001", Tasks: []Task{{Reference: "ET-0001", Interval: "quarterly"}},
				Evaluate: evaluatorFunc(func(string) (float64, bool, error) { return 80, true, nil }),
			})
			require.NoError(t, err)
			require.Len(t, rows, 1)
			if !recorded {
				assert.Nil(t, rows[0].CollectedAt)
				return
			}
			require.NotNil(t, rows[0].CollectedAt)
			assert.Equal(t, collected, *rows[0].CollectedAt)
		})
	}
}

func TestRunUpdateMissingEvidenceGivesNoCollectionTime(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 4, 2, 12, 0, 0, 0, time.UTC)
	require.NoError(t, SaveCollections(dir, Collections{Records: []Collection{
		{TaskRef: "ET-0001", Window: "2026-Q2", CollectedAt: at, Tools: []string{"tool"}},
	}}))
	rows, _, err := RunUpdate(context.Background(), UpdateRequest{
		DataDir: dir, Now: at, TaskRef: "ET-0001", Tasks: []Task{{Reference: "ET-0001", Interval: "quarterly"}},
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, ActionBlocked, rows[0].Action)
	assert.Nil(t, rows[0].CollectedAt)
}

// A file belongs to the window its recorded collection time falls in, whatever
// folder it is in. A file with no record belongs to its folder.
func TestWindowFilesSelectsByRecordedCollectionTime(t *testing.T) {
	jan31 := time.Date(2026, 1, 31, 20, 0, 0, 0, time.UTC)
	jan1 := time.Date(2026, 1, 1, 2, 0, 0, 0, time.UTC)
	for name, test := range map[string]struct {
		folder, window string
		at             time.Time
		want           bool
	}{
		"ahead of UTC, its month":         {"2026-02", "2026-01", jan31, true},
		"ahead of UTC, not the next":      {"2026-02", "2026-02", jan31, false},
		"previous local quarter":          {"2025-Q4", "2026-01", jan1, true},
		"previous local quarter, not it":  {"2025-Q4", "2025-Q4", jan1, false},
		"half year under the year":        {"2026", "2026-H1", jan31, true},
		"other half under the year":       {"2026", "2026-H2", jan31, false},
		"no record stays in its folder":   {"2026-02", "2026-02", time.Time{}, true},
		"no record is not in another one": {"2026-02", "2026-01", time.Time{}, false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeWindowFile(t, dir, "ET-0001", test.folder, "capture.md", "captured")
			if !test.at.IsZero() {
				writePlanRecord(t, dir, "ET-0001", test.folder, "capture.md", "captured", test.at)
			}
			files, err := WindowFiles(dir, "ET-0001", test.window)
			require.NoError(t, err)
			assert.Equal(t, test.want, len(files) == 1, "%v", files)
		})
	}
}

func TestRunUpdateTreatsEarlierMonthsCaptureAsGap(t *testing.T) {
	dir := t.TempDir()
	writeWindowFile(t, dir, "ET-0001", "2026-02", "capture.md", "captured")
	writePlanRecord(t, dir, "ET-0001", "2026-02", "capture.md", "captured", time.Date(2026, 1, 31, 20, 0, 0, 0, time.UTC))
	rows, _, err := RunUpdate(context.Background(), UpdateRequest{
		DataDir: dir, Now: time.Date(2026, 2, 1, 6, 0, 0, 0, time.UTC), TaskRef: "ET-0001",
		Tasks: []Task{{Reference: "ET-0001", Interval: "monthly"}},
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, ActionBlocked, rows[0].Action)
	assert.Nil(t, rows[0].CollectedAt)
}

// What is collected now is not evidence of a window that is over.
func TestRunUpdateDoesNotCaptureForAnEndedWindow(t *testing.T) {
	rows, code, err := RunUpdate(context.Background(), UpdateRequest{
		DataDir: t.TempDir(), Now: time.Date(2026, 4, 2, 0, 0, 0, 0, time.UTC), Window: "2026-Q1", TaskRef: "ET-0001",
		Tasks: []Task{{Reference: "ET-0001", Interval: "quarterly"}}, Mappings: map[string][]string{"ET-0001": {"tool"}},
		Collect: collectorFunc(func(string) error { t.Fatal("collected"); return nil }),
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, 1, code)
	assert.Equal(t, ActionBlocked, rows[0].Action)
	assert.Contains(t, rows[0].Error, "2026-Q1")
}

// A catalog saved by an earlier version can hold a short form of a reference.
func TestCatalogCanonicalizeRepairsSavedAliases(t *testing.T) {
	cat := Catalog{Requests: []Request{{ID: "AR-0001", Period: "Q1", TaskRefs: []string{"ET-1", "ET-0001", "ET-9999"}}}}
	cat.Canonicalize([]Task{{Reference: "ET-0001"}})
	assert.Equal(t, []string{"ET-0001", "ET-9999"}, cat.Requests[0].TaskRefs)
	_, err := cat.Unmap("AR-0001", "ET-0001")
	require.NoError(t, err)
}

func writeWindowFile(t *testing.T, dir, ref, window, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, "evidence", ref, window, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
	return path
}

// writePlanRecord writes what the evidence writer records about one file.
func writePlanRecord(t *testing.T, dir, ref, window, name, body string, at time.Time) {
	t.Helper()
	writeWindowFile(t, dir, ref, window, "collection_plan_metadata.yaml",
		fmt.Sprintf("entries:\n  - filename: %s\n    checksum: %x\n    collected_at: %s\n",
			name, sha256.Sum256([]byte(body)), at.Format(time.RFC3339)))
}

func TestRunUpdate_CaptureFailureWritesNoRecord(t *testing.T) {
	dir := t.TempDir()
	var cat Catalog
	cat.Next = 1
	req, _ := cat.Add("Q1-2026", "one", "")
	_, _ = cat.Map(req.ID, "ET-0001")
	rows, code, err := RunUpdate(context.Background(), UpdateRequest{
		DataDir:  dir,
		Now:      time.Date(2026, time.February, 1, 0, 0, 0, 0, time.UTC),
		Period:   "Q1-2026",
		Catalog:  cat,
		Tasks:    []Task{{Reference: "ET-0001", Interval: "quarterly"}},
		Mappings: map[string][]string{"ET-0001": {"github-permissions"}},
		Collect:  &scriptedCollector{err: fmt.Errorf("tool down")},
		Evaluate: evaluatorFunc(func(string) (float64, bool, error) { return 1, true, nil }),
	})
	require.NoError(t, err)
	assert.Equal(t, 1, code)
	assert.Equal(t, ActionFailed, rows[0].Action)
	cols, err := LoadCollections(dir)
	require.NoError(t, err)
	assert.Empty(t, cols.Records)
}

func TestRunUpdate_DryRunBlockedDoesNotWrite(t *testing.T) {
	dir := t.TempDir()
	var cat Catalog
	cat.Next = 1
	req, _ := cat.Add("Q1-2026", "one", "")
	_, _ = cat.Map(req.ID, "ET-0001")
	rows, code, err := RunUpdate(context.Background(), UpdateRequest{
		DataDir:  dir,
		Now:      time.Date(2026, time.February, 1, 0, 0, 0, 0, time.UTC),
		Period:   "Q1-2026",
		Catalog:  cat,
		Tasks:    []Task{{Reference: "ET-0001", Interval: "quarterly"}},
		DryRun:   true,
		Collect:  collectorFunc(func(string) error { return fmt.Errorf("should not collect") }),
		Evaluate: evaluatorFunc(func(string) (float64, bool, error) { return 1, true, nil }),
	})
	require.NoError(t, err)
	assert.Equal(t, 1, code)
	assert.Equal(t, ActionBlocked, rows[0].Action)
	_, err = os.Stat(filepath.Join(dir, "docs", "evidence_collections.json"))
	assert.True(t, os.IsNotExist(err))
}

func TestBuildPackage_CopiesGenerationDirectory(t *testing.T) {
	dir := t.TempDir()
	var cat Catalog
	cat.Next = 1
	req, _ := cat.Add("Q1-2026", "access reviews", "")
	_, _ = cat.Map(req.ID, "ET-0047")
	base := filepath.Join(dir, "evidence", "Access_Reviews_ET-0047_328031", "2026-Q1")
	require.NoError(t, os.MkdirAll(filepath.Join(base, ".submitted"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(base, "raw.txt"), []byte("kept"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(base, ".submitted", "hidden.txt"), []byte("no"), 0o644))
	zipPath := filepath.Join(t.TempDir(), "pkg.zip")
	rows, err := BuildPackage(PackageInput{
		DataDir:   dir,
		Period:    "Q1-2026",
		Now:       time.Date(2026, time.February, 1, 0, 0, 0, 0, time.UTC),
		Catalog:   cat,
		Tasks:     []Task{{Reference: "ET-0047", Name: "Access Reviews", Interval: "quarterly"}},
		OutputZip: zipPath,
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Contains(t, stringsOf(rows[0].RawFiles), "raw.txt")
	assert.NotContains(t, stringsOf(rows[0].RawFiles), ".submitted")
	r, err := zip.OpenReader(zipPath)
	require.NoError(t, err)
	defer r.Close()
	names := map[string]bool{}
	for _, f := range r.File {
		names[f.Name] = true
	}
	assert.True(t, names[rows[0].Folder+"/raw/ET-0047/2026-Q1/raw.txt"])
	assert.False(t, names[rows[0].Folder+"/raw/ET-0047/2026-Q1/.submitted/hidden.txt"])
}

func TestBuildPackage_UnmatchedRowUsesRowNumber(t *testing.T) {
	dir := t.TempDir()
	var cat Catalog
	cat.Next = 1
	_, _ = cat.Add("Q2-2026", "access reviews", "")
	csvPath := filepath.Join(dir, "requests.csv")
	require.NoError(t, os.WriteFile(csvPath, []byte("ask\naccess reviews\n"), 0o644))
	rows, err := BuildPackage(PackageInput{
		DataDir:   dir,
		Period:    "Q1-2026",
		Now:       time.Date(2026, time.February, 1, 0, 0, 0, 0, time.UTC),
		Catalog:   cat,
		FromCSV:   csvPath,
		OutputZip: filepath.Join(t.TempDir(), "pkg.zip"),
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "1_access_reviews", rows[0].Folder)
	assert.Equal(t, "not matched", rows[0].Summary)
}

func TestCollections_ForTasksPeriodOrder(t *testing.T) {
	cols := Collections{Records: []Collection{
		{TaskRef: "ET-0002", Window: "2026-Q3", Summary: "later"},
		{TaskRef: "ET-0001", Window: "2026-Q1", Summary: ""},
		{TaskRef: "ET-0002", Window: "2026-Q1", Summary: "first", Tools: []string{"github-permissions"}},
	}}
	got := cols.ForTasks([]string{"ET-0001", "ET-0002"})
	require.Len(t, got, 3)
	assert.Equal(t, []string{"ET-0001", "ET-0002", "ET-0002"}, []string{got[0].TaskRef, got[1].TaskRef, got[2].TaskRef})
	assert.Equal(t, []string{"2026-Q1", "2026-Q1", "2026-Q3"}, []string{got[0].Window, got[1].Window, got[2].Window})
	assert.Empty(t, cols.ForTasks(nil))
}

type scriptedCollector struct {
	summaries []string
	err       error
	n         int
}

func (s *scriptedCollector) Collect(_ context.Context, taskRef, _ string, _ []string) (string, []ToolRun, error) {
	if s.err != nil {
		return "", nil, s.err
	}
	summary := "collected " + taskRef
	if s.n < len(s.summaries) {
		summary = s.summaries[s.n]
	}
	s.n++
	return summary, []ToolRun{{
		Name:   "github-permissions",
		Params: map[string]string{"task-ref": taskRef},
		Source: map[string]string{"type": "github", "resource": "org/repo"},
	}}, nil
}

type collectorFunc func(taskRef string) error

func (f collectorFunc) Collect(_ context.Context, taskRef, _ string, _ []string) (string, []ToolRun, error) {
	if err := f(taskRef); err != nil {
		return "", nil, err
	}
	return "collected " + taskRef, nil, nil
}

type evaluatorFunc func(taskRef string) (float64, bool, error)

func (f evaluatorFunc) Evaluate(_ context.Context, taskRef, _ string) (float64, bool, error) {
	return f(taskRef)
}

func stringsOf(files []string) string {
	return filepath.ToSlash(filepath.Join(files...))
}

// Review 2: collecting can take a long time and the collection file is not
// locked then. A record that another run saves meanwhile must survive.
func TestRunUpdate_KeepsRecordsSavedByAParallelRun(t *testing.T) {
	dir := t.TempDir()
	var cat Catalog
	cat.Next = 1
	a, _ := cat.Add("Q1-2026", "one", "")
	_, _ = cat.Map(a.ID, "ET-0002")

	_, _, err := RunUpdate(context.Background(), UpdateRequest{
		DataDir:  dir,
		Now:      time.Date(2026, time.February, 1, 0, 0, 0, 0, time.UTC),
		Period:   "Q1-2026",
		Catalog:  cat,
		Tasks:    []Task{{Reference: "ET-0002", Interval: "quarterly"}},
		Mappings: map[string][]string{"ET-0002": {"github-permissions"}},
		Collect: collectorFunc(func(taskRef string) error {
			// Another process finishes its own task while this tool runs.
			require.NoError(t, SaveCollections(dir, Collections{Records: []Collection{
				{TaskRef: "ET-0001", Window: "2026-Q1", Evaluated: true, Score: 90, Pass: true},
			}}))
			require.NoError(t, os.MkdirAll(filepath.Join(dir, "evidence", taskRef, "2026-Q1"), 0o755))
			return os.WriteFile(filepath.Join(dir, "evidence", taskRef, "2026-Q1", "out.txt"), []byte("raw"), 0o644)
		}),
		Evaluate: evaluatorFunc(func(string) (float64, bool, error) { return 80, true, nil }),
	})
	require.NoError(t, err)
	got, err := LoadCollections(dir)
	require.NoError(t, err)
	_, hasOther := got.Find("ET-0001", "2026-Q1")
	_, hasOwn := got.Find("ET-0002", "2026-Q1")
	assert.True(t, hasOther, "the parallel run's record was overwritten")
	assert.True(t, hasOwn)
}

// FEAT-013: a folder's task is decided again after a collection, so settling a
// folder while another task is collected takes effect.
func TestRunUpdate_DecidesOwnershipAgainAfterACollection(t *testing.T) {
	dir := t.TempDir()
	var cat Catalog
	cat.Next = 1
	a, _ := cat.Add("Q1-2026", "one", "")
	_, _ = cat.Map(a.ID, "ET-0001")
	_, _ = cat.Map(a.ID, "ET-0002")
	window := filepath.Join(dir, "evidence", "Backup_review_ET-0002_328002", "2026-Q1")
	record := filepath.Join(window, ".generation", "metadata.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(record), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(window, "notes.md"), []byte("notes"), 0o644))
	require.NoError(t, os.WriteFile(record, []byte("task_ref: ET-0002\n"), 0o644))

	var collected []string
	rows, code, err := RunUpdate(context.Background(), UpdateRequest{
		DataDir:  dir,
		Now:      time.Date(2026, time.February, 1, 0, 0, 0, 0, time.UTC),
		Period:   "Q1-2026",
		Catalog:  cat,
		Tasks:    []Task{{Reference: "ET-0001", Interval: "quarterly"}, {Reference: "ET-0002", Interval: "quarterly"}},
		Mappings: map[string][]string{"ET-0001": {"tool"}, "ET-0002": {"tool"}},
		Collect: collectorFunc(func(taskRef string) error {
			collected = append(collected, taskRef)
			if taskRef == "ET-0001" {
				require.NoError(t, os.WriteFile(record, []byte("task_ref: ET-0003\n"), 0o644))
			}
			out := filepath.Join(dir, "evidence", taskRef, "2026-Q1")
			require.NoError(t, os.MkdirAll(out, 0o755))
			return os.WriteFile(filepath.Join(out, "out.txt"), []byte("raw"), 0o644)
		}),
		Evaluate: evaluatorFunc(func(string) (float64, bool, error) { return 80, true, nil }),
	})
	require.NoError(t, err)
	assert.Equal(t, 0, code)
	assert.Equal(t, []string{"ET-0001", "ET-0002"}, collected)
	require.Len(t, rows, 2)
	assert.Equal(t, ActionCaptured, rows[1].Action)
}
