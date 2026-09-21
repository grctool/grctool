// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package gdrive

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/interfaces"
	"github.com/grctool/grctool/internal/testhelpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ---------------------------------------------------------------------------
// Provider-level coverage of the non-policy (Sheets-backed) sync paths.
//
// Fixtures are produced by ControlMatrixBuilder — the same code the provider
// uses in production — so these tests stay honest about the real sheet format
// instead of hand-writing header/row literals.
// ---------------------------------------------------------------------------

const spreadsheetMIME = "application/vnd.google-apps.spreadsheet"

// seedControlSheet builds a real Control Matrix sheet from the given controls
// and registers it on the stub as a discoverable spreadsheet file.
func seedControlSheet(client *stubDriveClient, fileID string, controls ...domain.Control) *SheetData {
	b := &ControlMatrixBuilder{}
	sheet := b.BuildControlMatrix(controls)
	client.sheets[fileID] = sheet
	client.files = append(client.files, DriveFile{
		ID:       fileID,
		Name:     sheet.Title,
		MimeType: spreadsheetMIME,
		Modified: time.Now(),
	})
	return sheet
}

// seedEvidenceTaskSheet builds a real Evidence Tasks sheet from the given tasks
// and registers it on the stub as a discoverable spreadsheet file.
func seedEvidenceTaskSheet(client *stubDriveClient, fileID string, tasks ...domain.EvidenceTask) *SheetData {
	b := &ControlMatrixBuilder{}
	sheet := b.BuildEvidenceTaskSheet(tasks)
	client.sheets[fileID] = sheet
	client.files = append(client.files, DriveFile{
		ID:       fileID,
		Name:     sheet.Title,
		MimeType: spreadsheetMIME,
		Modified: time.Now(),
	})
	return sheet
}

// registerSheet registers an arbitrary sheet (possibly malformed) as a file.
func registerSheet(client *stubDriveClient, fileID string, sheet *SheetData) {
	client.sheets[fileID] = sheet
	client.files = append(client.files, DriveFile{
		ID:       fileID,
		Name:     fileID,
		MimeType: spreadsheetMIME,
		Modified: time.Now(),
	})
}

func fixtureControls() []domain.Control {
	impl := time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC)
	tested := time.Date(2026, 3, 20, 0, 0, 0, 0, time.UTC)
	return []domain.Control{
		{
			ID:              "CC-06.1",
			ReferenceID:     "CC-06.1",
			Name:            "Logical Access Controls",
			Status:          "implemented",
			RiskLevel:       "High",
			Category:        "Access Control",
			FrameworkCodes:  []domain.FrameworkCode{{Code: "CC6.1"}, {Code: "CC6.2"}},
			ImplementedDate: &impl,
			TestedDate:      &tested,
		},
		{
			ID:          "CC-07.2",
			ReferenceID: "CC-07.2",
			Name:        "Change Management",
			Status:      "in_progress",
			RiskLevel:   "Medium",
			Category:    "Operations",
		},
	}
}

func fixtureEvidenceTasks() []domain.EvidenceTask {
	last := time.Date(2025, 12, 1, 0, 0, 0, 0, time.UTC)
	next := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	return []domain.EvidenceTask{
		{
			ID:                 "ET-0047",
			ReferenceID:        "ET-0047",
			Name:               "GitHub Repository Access Controls",
			Status:             "active",
			Priority:           "High",
			CollectionInterval: "quarterly",
			Framework:          "SOC2",
			Category:           "Infrastructure",
			LastCollected:      &last,
			NextDue:            &next,
		},
		{
			ID:                 "ET-0104",
			ReferenceID:        "ET-0104",
			Name:               "Terraform Encryption Settings",
			Status:             "pending",
			Priority:           "Medium",
			CollectionInterval: "annual",
			Framework:          "SOC2",
			Category:           "Infrastructure",
		},
	}
}

// ---------------------------------------------------------------------------
// ListControls
// ---------------------------------------------------------------------------

func TestGDrive_ListControls_MultipleRowsFromBuilderSheet(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	seedControlSheet(client, "sheet-controls", fixtureControls()...)

	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())
	controls, count, err := p.ListControls(context.Background(), interfaces.ListOptions{})
	require.NoError(t, err)
	assert.Equal(t, 2, count)
	require.Len(t, controls, 2)

	assert.Equal(t, "CC-06.1", controls[0].ReferenceID)
	assert.Equal(t, "Logical Access Controls", controls[0].Name)
	assert.Equal(t, "implemented", controls[0].Status)
	assert.Equal(t, "High", controls[0].RiskLevel)
	require.Len(t, controls[0].FrameworkCodes, 2)
	assert.Equal(t, "CC6.2", controls[0].FrameworkCodes[1].Code)
	require.NotNil(t, controls[0].ImplementedDate)
	assert.Equal(t, "2026-01-15", controls[0].ImplementedDate.Format("2006-01-02"))

	assert.Equal(t, "CC-07.2", controls[1].ReferenceID)
	assert.Nil(t, controls[1].ImplementedDate, "empty date cell must parse to nil")

	for _, c := range controls {
		assert.Equal(t, "sheet-controls", c.ExternalIDs["gdrive"])
		require.NotNil(t, c.SyncMetadata)
		assert.Len(t, c.SyncMetadata.ContentHash["gdrive"], 64)
		assert.False(t, c.SyncMetadata.LastSyncTime["gdrive"].IsZero())
	}
}

func TestGDrive_ListControls_AggregatesAcrossSheets(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	all := fixtureControls()
	seedControlSheet(client, "sheet-a", all[0])
	seedControlSheet(client, "sheet-b", all[1])

	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())
	controls, count, err := p.ListControls(context.Background(), interfaces.ListOptions{})
	require.NoError(t, err)
	assert.Equal(t, 2, count)
	require.Len(t, controls, 2)
	assert.Equal(t, "sheet-a", controls[0].ExternalIDs["gdrive"])
	assert.Equal(t, "sheet-b", controls[1].ExternalIDs["gdrive"])
}

func TestGDrive_ListControls_SkipsNonControlMatrixSheets(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	seedControlSheet(client, "sheet-controls", fixtureControls()[0])
	// An Evidence Tasks sheet lives in the same folder and must be ignored.
	seedEvidenceTaskSheet(client, "sheet-tasks", fixtureEvidenceTasks()[0])

	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())
	controls, count, err := p.ListControls(context.Background(), interfaces.ListOptions{})
	require.NoError(t, err)
	assert.Equal(t, 1, count)
	require.Len(t, controls, 1)
	assert.Equal(t, "sheet-controls", controls[0].ExternalIDs["gdrive"])
}

func TestGDrive_ListControls_SkipsUnreadableSheet(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	seedControlSheet(client, "sheet-ok", fixtureControls()[0])
	// A file that is listed but whose sheet data cannot be fetched.
	client.files = append(client.files, DriveFile{
		ID: "sheet-broken", Name: "Control Matrix", MimeType: spreadsheetMIME,
	})

	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())
	controls, count, err := p.ListControls(context.Background(), interfaces.ListOptions{})
	require.NoError(t, err, "an unreadable sheet must be skipped, not fail the whole listing")
	assert.Equal(t, 1, count)
	require.Len(t, controls, 1)
	assert.Equal(t, "sheet-ok", controls[0].ExternalIDs["gdrive"])
}

func TestGDrive_ListControls_SkipsMalformedControlMatrix(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	seedControlSheet(client, "sheet-ok", fixtureControls()[0])
	// Correct title, wrong headers → ParseControlMatrix fails.
	registerSheet(client, "sheet-bad", &SheetData{
		Title:   "Control Matrix",
		Headers: []string{"Reference ID", "Name"},
		Rows:    [][]string{{"CC-01", "Something"}},
	})

	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())
	controls, count, err := p.ListControls(context.Background(), interfaces.ListOptions{})
	require.NoError(t, err)
	assert.Equal(t, 1, count)
	require.Len(t, controls, 1)
	assert.Equal(t, "sheet-ok", controls[0].ExternalIDs["gdrive"])
}

func TestGDrive_ListControls_ListFilesError(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	client.listErr = errors.New("drive api unavailable")
	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())

	controls, count, err := p.ListControls(context.Background(), interfaces.ListOptions{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "list control sheets")
	assert.Zero(t, count)
	assert.Nil(t, controls)
}

// ---------------------------------------------------------------------------
// GetControl
// ---------------------------------------------------------------------------

func TestGDrive_GetControl_Success(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	seedControlSheet(client, "sheet-controls", fixtureControls()...)

	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())
	control, err := p.GetControl(context.Background(), "sheet-controls")
	require.NoError(t, err)
	require.NotNil(t, control)

	assert.Equal(t, "CC-06.1", control.ReferenceID, "GetControl returns the first row of the matrix")
	assert.Equal(t, "Logical Access Controls", control.Name)
	assert.Equal(t, "Access Control", control.Category)
	assert.Equal(t, "sheet-controls", control.ExternalIDs["gdrive"])
	require.NotNil(t, control.SyncMetadata)
	assert.Len(t, control.SyncMetadata.ContentHash["gdrive"], 64)
	require.NotNil(t, control.TestedDate)
	assert.Equal(t, "2026-03-20", control.TestedDate.Format("2006-01-02"))
}

func TestGDrive_GetControl_EmptySheet(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	seedControlSheet(client, "sheet-empty") // headers only, no rows

	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())
	_, err := p.GetControl(context.Background(), "sheet-empty")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no controls found")
}

func TestGDrive_GetControl_ParseError(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	registerSheet(client, "sheet-bad", &SheetData{
		Title:   "Control Matrix",
		Headers: []string{"Reference ID"},
		Rows:    [][]string{{"CC-01"}},
	})

	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())
	_, err := p.GetControl(context.Background(), "sheet-bad")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "parse control sheet")
}

func TestGDrive_GetControl_FetchError(t *testing.T) {
	t.Parallel()
	p := NewGDriveSyncProvider(newStubDriveClient(), "root", testhelpers.NewStubLogger())
	_, err := p.GetControl(context.Background(), "missing-sheet")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "get control sheet")
}

// ---------------------------------------------------------------------------
// ListEvidenceTasks
// ---------------------------------------------------------------------------

func TestGDrive_ListEvidenceTasks_MultipleRowsFromBuilderSheet(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	seedEvidenceTaskSheet(client, "sheet-tasks", fixtureEvidenceTasks()...)

	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())
	tasks, count, err := p.ListEvidenceTasks(context.Background(), interfaces.ListOptions{})
	require.NoError(t, err)
	assert.Equal(t, 2, count)
	require.Len(t, tasks, 2)

	assert.Equal(t, "ET-0047", tasks[0].ReferenceID)
	assert.Equal(t, "GitHub Repository Access Controls", tasks[0].Name)
	assert.Equal(t, "quarterly", tasks[0].CollectionInterval)
	assert.Equal(t, "SOC2", tasks[0].Framework)
	require.NotNil(t, tasks[0].NextDue)
	assert.Equal(t, "2026-03-01", tasks[0].NextDue.Format("2006-01-02"))

	assert.Equal(t, "ET-0104", tasks[1].ReferenceID)
	assert.Nil(t, tasks[1].LastCollected, "empty date cell must parse to nil")

	for _, task := range tasks {
		assert.Equal(t, "sheet-tasks", task.ExternalIDs["gdrive"])
		require.NotNil(t, task.SyncMetadata)
		assert.Len(t, task.SyncMetadata.ContentHash["gdrive"], 64)
		assert.False(t, task.SyncMetadata.LastSyncTime["gdrive"].IsZero())
	}
}

func TestGDrive_ListEvidenceTasks_SkipsControlMatrixSheets(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	seedEvidenceTaskSheet(client, "sheet-tasks", fixtureEvidenceTasks()[0])
	seedControlSheet(client, "sheet-controls", fixtureControls()[0])

	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())
	tasks, count, err := p.ListEvidenceTasks(context.Background(), interfaces.ListOptions{})
	require.NoError(t, err)
	assert.Equal(t, 1, count)
	require.Len(t, tasks, 1)
	assert.Equal(t, "sheet-tasks", tasks[0].ExternalIDs["gdrive"])
}

func TestGDrive_ListEvidenceTasks_SkipsUnreadableSheet(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	seedEvidenceTaskSheet(client, "sheet-ok", fixtureEvidenceTasks()[0])
	client.files = append(client.files, DriveFile{
		ID: "sheet-broken", Name: "Evidence Tasks", MimeType: spreadsheetMIME,
	})

	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())
	tasks, count, err := p.ListEvidenceTasks(context.Background(), interfaces.ListOptions{})
	require.NoError(t, err, "an unreadable sheet must be skipped, not fail the whole listing")
	assert.Equal(t, 1, count)
	require.Len(t, tasks, 1)
	assert.Equal(t, "sheet-ok", tasks[0].ExternalIDs["gdrive"])
}

func TestGDrive_ListEvidenceTasks_SkipsMalformedSheet(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	seedEvidenceTaskSheet(client, "sheet-ok", fixtureEvidenceTasks()[0])
	registerSheet(client, "sheet-bad", &SheetData{
		Title:   "Evidence Tasks",
		Headers: []string{"Reference ID", "Name"},
		Rows:    [][]string{{"ET-0001", "Something"}},
	})

	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())
	tasks, count, err := p.ListEvidenceTasks(context.Background(), interfaces.ListOptions{})
	require.NoError(t, err)
	assert.Equal(t, 1, count)
	require.Len(t, tasks, 1)
	assert.Equal(t, "sheet-ok", tasks[0].ExternalIDs["gdrive"])
}

func TestGDrive_ListEvidenceTasks_ListFilesError(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	client.listErr = errors.New("drive api unavailable")
	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())

	tasks, count, err := p.ListEvidenceTasks(context.Background(), interfaces.ListOptions{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "list evidence task sheets")
	assert.Zero(t, count)
	assert.Nil(t, tasks)
}

// ---------------------------------------------------------------------------
// GetEvidenceTask
// ---------------------------------------------------------------------------

func TestGDrive_GetEvidenceTask_Success(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	seedEvidenceTaskSheet(client, "sheet-tasks", fixtureEvidenceTasks()...)

	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())
	task, err := p.GetEvidenceTask(context.Background(), "sheet-tasks")
	require.NoError(t, err)
	require.NotNil(t, task)

	assert.Equal(t, "ET-0047", task.ReferenceID, "GetEvidenceTask returns the first row of the sheet")
	assert.Equal(t, "GitHub Repository Access Controls", task.Name)
	assert.Equal(t, "High", task.Priority)
	assert.Equal(t, "sheet-tasks", task.ExternalIDs["gdrive"])
	require.NotNil(t, task.SyncMetadata)
	assert.Len(t, task.SyncMetadata.ContentHash["gdrive"], 64)
	require.NotNil(t, task.LastCollected)
	assert.Equal(t, "2025-12-01", task.LastCollected.Format("2006-01-02"))
}

func TestGDrive_GetEvidenceTask_EmptySheet(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	seedEvidenceTaskSheet(client, "sheet-empty")

	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())
	_, err := p.GetEvidenceTask(context.Background(), "sheet-empty")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no evidence tasks found")
}

func TestGDrive_GetEvidenceTask_ParseError(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	registerSheet(client, "sheet-bad", &SheetData{
		Title:   "Evidence Tasks",
		Headers: []string{"Reference ID"},
		Rows:    [][]string{{"ET-0001"}},
	})

	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())
	_, err := p.GetEvidenceTask(context.Background(), "sheet-bad")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "parse evidence task sheet")
}

func TestGDrive_GetEvidenceTask_FetchError(t *testing.T) {
	t.Parallel()
	p := NewGDriveSyncProvider(newStubDriveClient(), "root", testhelpers.NewStubLogger())
	_, err := p.GetEvidenceTask(context.Background(), "missing-sheet")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "get evidence task sheet")
}

// ---------------------------------------------------------------------------
// Non-policy round trips through Push → Get (the single-entity read path).
// The Push → List round trips live in gdrive_comprehensive_test.go.
// ---------------------------------------------------------------------------

func TestGDrive_ControlRoundTrip_PushThenGet(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())

	original := fixtureControls()[0]
	require.NoError(t, p.PushControl(context.Background(), &original))
	sheetID := original.ExternalIDs["gdrive"]
	require.NotEmpty(t, sheetID)

	got, err := p.GetControl(context.Background(), sheetID)
	require.NoError(t, err)
	assert.Equal(t, original.ReferenceID, got.ReferenceID)
	assert.Equal(t, original.Name, got.Name)
	assert.Equal(t, original.Status, got.Status)
	assert.Equal(t, original.RiskLevel, got.RiskLevel)
	assert.Equal(t, original.Category, got.Category)
	require.Len(t, got.FrameworkCodes, len(original.FrameworkCodes))
	assert.Equal(t, original.FrameworkCodes[0].Code, got.FrameworkCodes[0].Code)
	require.NotNil(t, got.ImplementedDate)
	assert.Equal(t, original.ImplementedDate.Format("2006-01-02"), got.ImplementedDate.Format("2006-01-02"))
	assert.Equal(t, sheetID, got.ExternalIDs["gdrive"])
}

func TestGDrive_ControlRoundTrip_UpdateThenGet(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())

	original := fixtureControls()[0]
	require.NoError(t, p.PushControl(context.Background(), &original))
	sheetID := original.ExternalIDs["gdrive"]

	// Edit and push again — must update the same sheet, not create a new one.
	original.Name = "Logical Access Controls (revised)"
	original.Status = "tested"
	require.NoError(t, p.PushControl(context.Background(), &original))
	assert.Len(t, client.created, 1, "second push must update in place")
	assert.Equal(t, sheetID, original.ExternalIDs["gdrive"])

	got, err := p.GetControl(context.Background(), sheetID)
	require.NoError(t, err)
	assert.Equal(t, "Logical Access Controls (revised)", got.Name)
	assert.Equal(t, "tested", got.Status)
}

func TestGDrive_EvidenceTaskRoundTrip_PushThenGet(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())

	original := fixtureEvidenceTasks()[0]
	require.NoError(t, p.PushEvidenceTask(context.Background(), &original))
	sheetID := original.ExternalIDs["gdrive"]
	require.NotEmpty(t, sheetID)

	got, err := p.GetEvidenceTask(context.Background(), sheetID)
	require.NoError(t, err)
	assert.Equal(t, original.ReferenceID, got.ReferenceID)
	assert.Equal(t, original.Name, got.Name)
	assert.Equal(t, original.Status, got.Status)
	assert.Equal(t, original.Priority, got.Priority)
	assert.Equal(t, original.CollectionInterval, got.CollectionInterval)
	assert.Equal(t, original.Framework, got.Framework)
	assert.Equal(t, original.Category, got.Category)
	require.NotNil(t, got.NextDue)
	assert.Equal(t, original.NextDue.Format("2006-01-02"), got.NextDue.Format("2006-01-02"))
	assert.Equal(t, sheetID, got.ExternalIDs["gdrive"])
}

func TestGDrive_EvidenceTaskRoundTrip_UpdateThenGet(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())

	original := fixtureEvidenceTasks()[0]
	require.NoError(t, p.PushEvidenceTask(context.Background(), &original))
	sheetID := original.ExternalIDs["gdrive"]

	original.Status = "collected"
	original.Priority = "Low"
	require.NoError(t, p.PushEvidenceTask(context.Background(), &original))
	assert.Len(t, client.created, 1, "second push must update in place")

	got, err := p.GetEvidenceTask(context.Background(), sheetID)
	require.NoError(t, err)
	assert.Equal(t, "collected", got.Status)
	assert.Equal(t, "Low", got.Priority)
}

// ---------------------------------------------------------------------------
// Selective sync scope applied to the Sheets-backed paths.
// ---------------------------------------------------------------------------

func TestGDrive_Scope_RoundTripsThroughSetScope(t *testing.T) {
	t.Parallel()
	p := NewGDriveSyncProvider(newStubDriveClient(), "root", testhelpers.NewStubLogger())

	// Default scope enables every entity type.
	assert.True(t, p.Scope().Controls.Enabled)
	assert.True(t, p.Scope().EvidenceTasks.Enabled)

	scope := DefaultSyncScope()
	scope.Controls.Include = []string{"CC-*"}
	require.NoError(t, p.SetScope(scope))
	assert.Equal(t, []string{"CC-*"}, p.Scope().Controls.Include)

	bad := DefaultSyncScope()
	bad.Controls.Include = []string{"[unclosed"}
	require.Error(t, p.SetScope(bad))
	assert.Equal(t, []string{"CC-*"}, p.Scope().Controls.Include, "invalid scope must not be applied")
}

func TestGDrive_PushControl_OutOfScope_DoesNotWriteSheet(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())

	scope := DefaultSyncScope()
	scope.Controls.Include = []string{"AC-*"}
	require.NoError(t, p.SetScope(scope))

	control := fixtureControls()[0] // CC-06.1 — not matched by AC-*
	require.NoError(t, p.PushControl(context.Background(), &control))
	assert.Empty(t, client.created, "out-of-scope control must not create a sheet")
	assert.Empty(t, control.ExternalIDs["gdrive"])
}

func TestGDrive_PushEvidenceTask_OutOfScope_DoesNotWriteSheet(t *testing.T) {
	t.Parallel()
	client := newStubDriveClient()
	p := NewGDriveSyncProvider(client, "root", testhelpers.NewStubLogger())

	scope := DefaultSyncScope()
	scope.EvidenceTasks.Exclude = []string{"ET-00*"}
	require.NoError(t, p.SetScope(scope))

	task := fixtureEvidenceTasks()[0] // ET-0047 — excluded
	require.NoError(t, p.PushEvidenceTask(context.Background(), &task))
	assert.Empty(t, client.created, "out-of-scope evidence task must not create a sheet")
	assert.Empty(t, task.ExternalIDs["gdrive"])
}
