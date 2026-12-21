// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/interfaces"
	"github.com/grctool/grctool/internal/naming"
	providerregistry "github.com/grctool/grctool/internal/providers"
	tugboatprovider "github.com/grctool/grctool/internal/providers/tugboat"
	"github.com/grctool/grctool/internal/storage"
	"github.com/grctool/grctool/internal/testhelpers"
	"github.com/grctool/grctool/internal/tugboat"
	"github.com/grctool/grctool/internal/tugboat/models"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestValidateEvidenceWindow(t *testing.T) {
	tests := map[string]struct {
		input   string
		wantErr bool
	}{
		"empty means all time": {input: ""},
		"valid quarter":        {input: "2025-Q3"},
		"valid half":           {input: "2025-H2"},
		"valid month":          {input: "2025-11"},
		"valid year":           {input: "2025"},
		"bad quarter":          {input: "2025-Q5", wantErr: true},
		"typo":                 {input: "2025-q3", wantErr: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := validateEvidenceWindow(tt.input)
			if (err != nil) != tt.wantErr {
				t.Fatalf("validateEvidenceWindow(%q) error = %v", tt.input, err)
			}
			if err != nil && !strings.Contains(err.Error(), "YYYY-Hn") {
				t.Fatalf("error lacks valid forms: %v", err)
			}
		})
	}
}

type urlDownloadStub struct {
	*testhelpers.StubFullProvider
	calls int
	err   error
}

func (s *urlDownloadStub) DownloadEvidenceURL(_ context.Context, sourceURL, dir, fallback string) (string, int64, error) {
	s.calls++
	if s.err != nil {
		return "", 0, s.err
	}
	name := fallback + ".txt"
	content := []byte("retrieved: " + sourceURL)
	if err := os.WriteFile(filepath.Join(dir, name), content, 0o600); err != nil {
		return "", 0, err
	}
	return name, int64(len(content)), nil
}

func TestDownloadAttachmentsWithSubmitter_SavesChecksumsAndRetrievalMetadata(t *testing.T) {
	dataDir := t.TempDir()
	cfg := &config.Config{Storage: config.StorageConfig{DataDir: dataDir}}
	store, err := storage.NewStorage(cfg.Storage)
	require.NoError(t, err)
	provider := testhelpers.NewStubFullProvider("example")
	provider.Files["att-1"] = "provider content"
	task := &domain.EvidenceTask{ID: "local-123", Name: "Evidence Task", ReferenceID: "ET-123"}
	attachment := interfaces.Attachment{ID: "att-1", Type: "file", Filename: "../../outside.txt", CollectedDate: "2025-01-02", SubmittedAt: "2025-01-03T12:00:00Z"}
	cmd := &cobra.Command{}
	var output strings.Builder
	cmd.SetOut(&output)
	stats := downloadAttachmentsWithSubmitter(context.Background(), cmd, cfg, store, provider, "example", task, task.ReferenceID, []interfaces.Attachment{attachment}, "", false, "quiet")
	require.Zero(t, stats.Errors)
	require.Equal(t, 1, stats.Downloaded)
	taskDir := task.ReferenceID
	archive := filepath.Join(dataDir, "evidence", taskDir, "2025-Q1", "archive")
	files, err := os.ReadDir(archive)
	require.NoError(t, err)
	require.Contains(t, namesOf(files), "att-1.dat")
	assert.NoFileExists(t, filepath.Join(dataDir, "outside.txt"))
	provenanceBytes, err := os.ReadFile(filepath.Join(archive, "att-1.dat"+provenanceSidecarSuffix))
	require.NoError(t, err)
	var provenance attachmentProvenance
	require.NoError(t, json.Unmarshal(provenanceBytes, &provenance))
	assert.Equal(t, "2025-01-03T12:00:00Z", provenance.SubmittedOn)
	metadata, err := store.LoadSubmissionFromSubfolder(task.ReferenceID, "2025-Q1", naming.SubfolderArchive)
	require.NoError(t, err)
	require.Len(t, metadata.RetrievedArtifacts, 1)
	gotHash := metadata.RetrievedArtifacts[0].SHA256
	want := sha256.Sum256([]byte("provider content"))
	assert.Equal(t, hex.EncodeToString(want[:]), gotHash)
	assert.Empty(t, verifyRetrievedSubmission(dataDir, metadata))
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, metadata.RetrievedArtifacts[0].RelativePath), []byte("tampered"), 0o600))
	assert.Equal(t, []string{"changed: att-1.dat"}, verifyRetrievedSubmission(dataDir, metadata))
}

func TestDownloadAttachmentsWithSubmitter_URLSkipsOnlyMatchingVerifiedArtifact(t *testing.T) {
	dataDir := t.TempDir()
	cfg := &config.Config{Storage: config.StorageConfig{DataDir: dataDir}}
	store, err := storage.NewStorage(cfg.Storage)
	require.NoError(t, err)
	provider := &urlDownloadStub{StubFullProvider: testhelpers.NewStubFullProvider("example")}
	task := &domain.EvidenceTask{ID: "local-123", Name: "Evidence Task", ReferenceID: "ET-123"}
	cmd := &cobra.Command{}
	att := interfaces.Attachment{ID: "url-1", Type: "url", URL: "https://example.invalid/a", CollectedDate: "2025-01-02"}
	for i := 0; i < 2; i++ {
		stats := downloadAttachmentsWithSubmitter(context.Background(), cmd, cfg, store, provider, "example", task, task.ReferenceID, []interfaces.Attachment{att}, "", false, "quiet")
		require.Zero(t, stats.Errors)
	}
	assert.Equal(t, 1, provider.calls, "unchanged URL and checksum should be skipped")
	att.URL = "https://example.invalid/b"
	_ = downloadAttachmentsWithSubmitter(context.Background(), cmd, cfg, store, provider, "example", task, task.ReferenceID, []interfaces.Attachment{att}, "", false, "quiet")
	assert.Equal(t, 2, provider.calls, "changed URL must be fetched")
	metadata, err := store.LoadSubmissionFromSubfolder(task.ReferenceID, "2025-Q1", naming.SubfolderArchive)
	require.NoError(t, err)
	require.Len(t, metadata.RetrievedArtifacts, 2)
	assert.Equal(t, "https://example.invalid/a", metadata.RetrievedArtifacts[0].URL)
	assert.Equal(t, att.URL, metadata.RetrievedArtifacts[1].URL)
	require.NoError(t, os.Remove(filepath.Join(dataDir, metadata.RetrievedArtifacts[1].RelativePath)))
	_ = downloadAttachmentsWithSubmitter(context.Background(), cmd, cfg, store, provider, "example", task, task.ReferenceID, []interfaces.Attachment{att}, "", false, "quiet")
	assert.Equal(t, 3, provider.calls, "missing local URL file must be fetched again")
	_ = downloadAttachmentsWithSubmitter(context.Background(), cmd, cfg, store, provider, "example", task, task.ReferenceID, []interfaces.Attachment{att}, "", true, "quiet")
	assert.Equal(t, 4, provider.calls, "--force fetches again")
	provider.err = errors.New("temporary fetch error")
	failed := interfaces.Attachment{ID: "url-failed", Type: "url", URL: "https://example.invalid/temporary", CollectedDate: "2025-01-02"}
	_ = downloadAttachmentsWithSubmitter(context.Background(), cmd, cfg, store, provider, "example", task, task.ReferenceID, []interfaces.Attachment{failed}, "", false, "quiet")
	_ = downloadAttachmentsWithSubmitter(context.Background(), cmd, cfg, store, provider, "example", task, task.ReferenceID, []interfaces.Attachment{failed}, "", false, "quiet")
	assert.Equal(t, 6, provider.calls, "failed URL must be retried; a reference file is not a successful retrieval record")
	taskDir := task.ReferenceID
	refPath := filepath.Join(dataDir, "evidence", taskDir, "2025-Q1", "archive", "url_reference_url-failed.txt")
	refContents, err := os.ReadFile(refPath)
	require.NoError(t, err)
	assert.Contains(t, string(refContents), "temporary fetch error")
	updated, err := store.LoadSubmissionFromSubfolder(task.ReferenceID, "2025-Q1", naming.SubfolderArchive)
	require.NoError(t, err)
	for _, artifact := range updated.RetrievedArtifacts {
		assert.NotEqual(t, "url-failed", artifact.AttachmentID)
	}
}

func namesOf(entries []os.DirEntry) []string {
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func TestResolveEvidenceDownloadSubmitter(t *testing.T) {
	t.Run("single capable provider is default", func(t *testing.T) {
		reg := providerregistry.NewProviderRegistry()
		require.NoError(t, reg.Register(testhelpers.NewStubFullProvider("mock")))
		_, name, err := resolveEvidenceDownloadSubmitter(reg, "")
		require.NoError(t, err)
		assert.Equal(t, "mock", name)
	})
	t.Run("no capable provider gives configuration guidance", func(t *testing.T) {
		reg := providerregistry.NewProviderRegistry()
		_, _, err := resolveEvidenceDownloadSubmitter(reg, "")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "configure one")
	})
	t.Run("selected unsupported provider is explicit", func(t *testing.T) {
		reg := providerregistry.NewProviderRegistry()
		require.NoError(t, reg.Register(testhelpers.NewStubDataProvider("basic")))
		_, _, err := resolveEvidenceDownloadSubmitter(reg, "basic")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cannot retrieve evidence")
	})
	t.Run("multiple capable providers require selection", func(t *testing.T) {
		reg := providerregistry.NewProviderRegistry()
		require.NoError(t, reg.Register(testhelpers.NewStubFullProvider("one")))
		require.NoError(t, reg.Register(testhelpers.NewStubFullProvider("two")))
		_, _, err := resolveEvidenceDownloadSubmitter(reg, "")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--provider")
	})
}

func TestEvidenceDownloadFlagAndLocalTaskAddressing(t *testing.T) {
	require.NotNil(t, evidenceDownloadCmd.Flags().Lookup("provider"))
	local := domain.EvidenceTask{ID: "local-123", ReferenceID: "ET-123"}
	assert.Empty(t, providerEvidenceTaskID(local, "example"))
	assert.True(t, allTasksLackProviderID([]domain.EvidenceTask{local}))
	linked := domain.EvidenceTask{ID: "local-123", ReferenceID: "ET-123", ExternalIDs: map[string]string{"example": "remote-789"}}
	assert.Equal(t, "remote-789", providerEvidenceTaskID(linked, "example"))
	assert.False(t, allTasksLackProviderID([]domain.EvidenceTask{linked}))
	numeric := domain.EvidenceTask{ID: "327992"}
	assert.Equal(t, "327992", providerEvidenceTaskID(numeric, "tugboat"))
}

func TestSafeEvidenceFilenameCannotEscapeTarget(t *testing.T) {
	for _, input := range []string{"../../outside.txt", `..\\outside.txt`, "/tmp/absolute.txt"} {
		name := safeEvidenceFilename(input)
		assert.NotEqual(t, "..", name)
		assert.NotContains(t, name, "/")
		assert.NotContains(t, name, `\\`)
	}
}

func TestEvidenceDownloadListingCountsAndQuietOutput(t *testing.T) {
	attachments := []models.EvidenceAttachment{
		{ID: 1, Attachment: &models.AttachmentFile{OriginalFilename: "evidence.pdf"}},
		{ID: 2, Type: "url", URL: "https://example.invalid"},
		{ID: 3, Notes: "attestation"},
	}
	rows, totals := buildSubmissionRows(attachments)
	require.Len(t, rows, 3)
	assert.Equal(t, submissionTotals{Submissions: 3, Files: 1, URLs: 1, Text: 1}, totals)
	cmd := &cobra.Command{}
	var output strings.Builder
	cmd.SetOut(&output)
	displaySubmissions(cmd, "ET-1", "task", attachments, "quiet")
	assert.Empty(t, output.String(), "quiet output must suppress listings")
}

func TestEvidenceDownloadSummarySeparatesDownloadedAndSkipped(t *testing.T) {
	cmd := &cobra.Command{}
	var output strings.Builder
	cmd.SetOut(&output)
	displayDownloadSummary(cmd, &downloadStats{TasksProcessed: 1, Downloaded: 2, Skipped: 3, TotalBytes: 1024}, false, "table")
	assert.Contains(t, output.String(), "Files downloaded: 2")
	assert.Contains(t, output.String(), "Files skipped (existing): 3")
	output.Reset()
	displayDownloadSummary(cmd, &downloadStats{TasksProcessed: 1, Downloaded: 2, Skipped: 3}, false, "quiet")
	assert.Empty(t, output.String())
}

func TestEvidenceDownloadDateFilters(t *testing.T) {
	attachments := []interfaces.Attachment{
		{ID: "1", CollectedDate: "2024-12-31"},
		{ID: "2", CollectedDate: "2025-01-01"},
		{ID: "3", CollectedDate: "2025-06-30"},
		{ID: "4", CollectedDate: "2025-07-01"},
	}
	assert.Equal(t, []string{"3"}, attachmentIDs(filterAttachmentsByDateRange(attachments, "2025-Q2", "", "")))
	assert.Equal(t, []string{"2", "3"}, attachmentIDs(filterAttachmentsByDateRange(attachments, "", "2025-01-01", "2025-06-30")))
	assert.Equal(t, []string{"1", "2", "3"}, attachmentIDs(filterAttachmentsByDateRange(attachments, "", "", "2025-06-30")))
	assert.Equal(t, []string{"3", "4"}, attachmentIDs(filterAttachmentsByDateRange(attachments, "", "2025-06-30", "")))
}

func attachmentIDs(attachments []interfaces.Attachment) []string {
	ids := make([]string, 0, len(attachments))
	for _, att := range attachments {
		ids = append(ids, att.ID)
	}
	return ids
}

func TestEvidenceDownloadSelectorsAndErrors(t *testing.T) {
	tasks := []domain.EvidenceTask{
		{ID: "1", ReferenceID: "ET-0050", Name: "Quarterly Access Review"},
		{ID: "2", ReferenceID: "ET-0020", Name: "Security Training"},
		{ID: "3", ReferenceID: "ET-0030", Name: "Termination Review"},
	}
	assert.Equal(t, []string{"ET-0050"}, taskRefs(filterTasksUsingCategories(tasks, "access-review", "", false, evidenceCategories)))
	assert.Equal(t, []string{"ET-0020"}, taskRefs(filterTasksUsingCategories(tasks, "", "training", false, evidenceCategories)))
	assert.Len(t, filterTasksUsingCategories(tasks, "", "", true, evidenceCategories), 3)
	assert.ErrorContains(t, validateEvidenceDownloadCategory("custom", evidenceCategories), "Valid categories")
	assert.EqualError(t, taskSelectionError("custom", ""), "no tasks found matching category: custom")
	assert.EqualError(t, taskSelectionError("", "absent"), "no tasks found matching search: absent")
	assert.ErrorContains(t, validateEvidenceDownloadSelector(nil, "", "", false), "specify a task reference")
}

func taskRefs(tasks []domain.EvidenceTask) []string {
	refs := make([]string, 0, len(tasks))
	for _, task := range tasks {
		refs = append(refs, task.ReferenceID)
	}
	return refs
}

func TestDownloadAttachmentsWithSubmitter_SkipsAndForceOverwritesFilesAndText(t *testing.T) {
	dataDir := t.TempDir()
	cfg := &config.Config{Storage: config.StorageConfig{DataDir: dataDir}}
	store, err := storage.NewStorage(cfg.Storage)
	require.NoError(t, err)
	provider := testhelpers.NewStubFullProvider("example")
	provider.Files["file-1"] = "original"
	task := &domain.EvidenceTask{ID: "local-1", Name: "Test Task", ReferenceID: "ET-1"}
	attachments := []interfaces.Attachment{
		{ID: "file-1", Type: "file", CollectedDate: "2025-02-01"},
		{ID: "text-1", Type: "text", Notes: "attestation", CollectedDate: "2025-02-01"},
	}
	cmd := &cobra.Command{}
	first := downloadAttachmentsWithSubmitter(context.Background(), cmd, cfg, store, provider, "example", task, task.ReferenceID, attachments, "", false, "quiet")
	assert.Equal(t, 1, first.Downloaded)
	assert.Equal(t, 1, first.TextSubmissions)
	second := downloadAttachmentsWithSubmitter(context.Background(), cmd, cfg, store, provider, "example", task, task.ReferenceID, attachments, "", false, "quiet")
	assert.Equal(t, 2, second.Skipped)
	provider.Files["file-1"] = "replacement"
	forced := downloadAttachmentsWithSubmitter(context.Background(), cmd, cfg, store, provider, "example", task, task.ReferenceID, attachments, "", true, "quiet")
	assert.Equal(t, 1, forced.Downloaded)
	assert.Equal(t, 1, forced.TextSubmissions)
	path := filepath.Join(dataDir, "evidence", task.ReferenceID, "2025-Q1", "archive", "file-1.dat")
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "replacement", string(content))
}

func TestDownloadAttachmentsWithSubmitter_FilesEachAttachmentByItsOwnDate(t *testing.T) {
	dataDir := t.TempDir()
	cfg := &config.Config{Storage: config.StorageConfig{DataDir: dataDir}}
	store, err := storage.NewStorage(cfg.Storage)
	require.NoError(t, err)
	provider := testhelpers.NewStubFullProvider("example")
	provider.Files["q4"] = "prior quarter"
	provider.Files["q1"] = "new quarter"
	task := &domain.EvidenceTask{ID: "local-1", Name: "Test Task", ReferenceID: "ET-1"}
	attachments := []interfaces.Attachment{
		{ID: "q4", Type: "file", CollectedDate: "2024-12-31"},
		{ID: "q1", Type: "file", CollectedDate: "2025-01-01"},
	}
	cmd := &cobra.Command{}
	stats := downloadAttachmentsWithSubmitter(context.Background(), cmd, cfg, store, provider, "example", task, task.ReferenceID, attachments, "", false, "quiet")
	require.Zero(t, stats.Errors)
	taskDir := task.ReferenceID
	for _, window := range []string{"2024-Q4", "2025-Q1"} {
		path := filepath.Join(dataDir, "evidence", taskDir, window, "archive", ".submission", "submission.yaml")
		assert.FileExists(t, path, "window %s should have retrieval metadata", window)
	}
}

func TestWindowToDateRangeRejectsInvalidAndSupportsSharedForms(t *testing.T) {
	for _, tt := range []struct{ window, start, end string }{
		{"2025-Q3", "2025-07-01", "2025-09-30"},
		{"2025-H2", "2025-07-01", "2025-12-31"},
		{"2025-02", "2025-02-01", "2025-02-28"},
		{"2024", "2024-01-01", "2024-12-31"},
	} {
		start, end, err := windowToDateRange(tt.window)
		if err != nil || start != tt.start || end != tt.end {
			t.Errorf("windowToDateRange(%q) = %q %q %v", tt.window, start, end, err)
		}
	}
	if _, _, err := windowToDateRange("garbage"); err == nil {
		t.Fatal("invalid window unexpectedly accepted")
	}
}

func TestConfiguredEvidenceCategories(t *testing.T) {
	categories := configuredEvidenceCategories(map[string][]string{"custom": {"special review"}})
	if got := filterTasksUsingCategories([]domain.EvidenceTask{{Name: "Special Review Evidence"}}, "custom", "", false, categories); len(got) != 1 {
		t.Fatalf("custom category matched %d tasks, want 1", len(got))
	}
	if _, ok := categories["risk"]; !ok {
		t.Fatal("default categories were not preserved")
	}
	var evidenceConfig config.EvidenceConfig
	require.NoError(t, yaml.Unmarshal([]byte(`download_categories:
  custom: [custom keyword]
`), &evidenceConfig))
	assert.Equal(t, []string{"custom keyword"}, evidenceConfig.DownloadCategories["custom"])
}

func TestBuildSubmissionMarkdown(t *testing.T) {
	tests := []struct {
		name        string
		att         *models.EvidenceAttachment
		contains    []string
		notContains []string
	}{
		{
			name: "Full submission with all fields",
			att: &models.EvidenceAttachment{
				ID:        12345,
				Notes:     "This is the evidence note content.",
				Created:   "2025-01-15T10:30:00Z",
				Collected: "2025-01-01",
				Owner: &models.OrganizationMember{
					DisplayName: "John Smith",
				},
				IntegrationType:    "hubspot",
				IntegrationSubtype: "training",
			},
			contains: []string{
				"# Evidence Submission",
				"**Submitted by:** John Smith",
				"**Submitted on:** 2025-01-15",
				"**Collected:** 2025-01-01",
				"**Source:** hubspot (training)",
				"## Notes",
				"This is the evidence note content.",
				"*Submission ID: 12345*",
			},
			notContains: []string{
				"*No notes provided*",
			},
		},
		{
			name: "Submission with URL",
			att: &models.EvidenceAttachment{
				ID:    67890,
				Notes: "Check the linked document.",
				URL:   "https://example.com/document.pdf",
			},
			contains: []string{
				"# Evidence Submission",
				"## Notes",
				"Check the linked document.",
				"**URL:** https://example.com/document.pdf",
				"*Submission ID: 67890*",
			},
		},
		{
			name: "Submission with no notes",
			att: &models.EvidenceAttachment{
				ID:      11111,
				Notes:   "",
				Created: "2025-01-20T08:00:00Z",
			},
			contains: []string{
				"# Evidence Submission",
				"*No notes provided*",
				"*Submission ID: 11111*",
			},
		},
		{
			name: "Submission with integration type only",
			att: &models.EvidenceAttachment{
				ID:              22222,
				Notes:           "Automated evidence collection.",
				IntegrationType: "github",
			},
			contains: []string{
				"**Source:** github",
				"Automated evidence collection.",
			},
			notContains: []string{
				"(", // No subtype parentheses
			},
		},
		{
			name: "Minimal submission",
			att: &models.EvidenceAttachment{
				ID:    33333,
				Notes: "Minimal note.",
			},
			contains: []string{
				"# Evidence Submission",
				"## Notes",
				"Minimal note.",
				"*Submission ID: 33333*",
			},
			notContains: []string{
				"**Submitted by:**",
				"**Submitted on:**",
				"**Collected:**",
				"**Source:**",
				"**URL:**",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := buildSubmissionMarkdown(tt.att)

			for _, expected := range tt.contains {
				if !strings.Contains(result, expected) {
					t.Errorf("buildSubmissionMarkdown() missing expected content: %q\nGot:\n%s", expected, result)
				}
			}

			for _, notExpected := range tt.notContains {
				if strings.Contains(result, notExpected) {
					t.Errorf("buildSubmissionMarkdown() contains unexpected content: %q\nGot:\n%s", notExpected, result)
				}
			}
		})
	}
}

func TestIsTextOnlySubmission(t *testing.T) {
	tests := []struct {
		name     string
		att      models.EvidenceAttachment
		expected bool
	}{
		{
			name: "File submission with attachment",
			att: models.EvidenceAttachment{
				Type: "file",
				Attachment: &models.AttachmentFile{
					OriginalFilename: "report.pdf",
				},
				Notes: "Some notes",
			},
			expected: false,
		},
		{
			name: "URL submission with valid URL",
			att: models.EvidenceAttachment{
				Type:  "url",
				URL:   "https://example.com/doc",
				Notes: "Some notes",
			},
			expected: false,
		},
		{
			name: "Text-only with notes",
			att: models.EvidenceAttachment{
				Type:  "automated",
				Notes: "This is text-only evidence.",
			},
			expected: true,
		},
		{
			name: "File type but no attachment with notes",
			att: models.EvidenceAttachment{
				Type:       "file",
				Attachment: nil,
				Notes:      "Manual entry without file.",
			},
			expected: true,
		},
		{
			name: "URL type but empty URL with notes",
			att: models.EvidenceAttachment{
				Type:  "url",
				URL:   "",
				Notes: "Link was removed but notes remain.",
			},
			expected: true,
		},
		{
			name: "No type with notes",
			att: models.EvidenceAttachment{
				Type:  "",
				Notes: "Plain text submission.",
			},
			expected: true,
		},
		{
			name: "No file no URL no notes",
			att: models.EvidenceAttachment{
				Type:  "automated",
				Notes: "",
			},
			expected: false, // No content to save
		},
		{
			name:     "Empty submission",
			att:      models.EvidenceAttachment{},
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := isTextOnlySubmission(&tt.att)
			if result != tt.expected {
				t.Errorf("isTextOnlySubmission() = %v, want %v", result, tt.expected)
			}
		})
	}
}

func TestBuildAttachmentProvenance(t *testing.T) {
	tests := []struct {
		name     string
		att      *models.EvidenceAttachment
		expected attachmentProvenance
	}{
		{
			name: "Full attachment with owner",
			att: &models.EvidenceAttachment{
				ID:        805,
				Collected: "2025-01-01",
				Created:   "2025-01-15T10:30:00Z",
				Owner: &models.OrganizationMember{
					DisplayName: "Jane Doe",
				},
				Attachment: &models.AttachmentFile{
					OriginalFilename: "report.pdf",
				},
			},
			expected: attachmentProvenance{
				SubmissionID:     805,
				Submitter:        "Jane Doe",
				Collected:        "2025-01-01",
				SubmittedOn:      "2025-01-15T10:30:00Z",
				OriginalFilename: "report.pdf",
			},
		},
		{
			name: "Nil owner leaves submitter empty",
			att: &models.EvidenceAttachment{
				ID:        806,
				Collected: "2025-02-01",
				Created:   "2025-02-05T00:00:00Z",
				Owner:     nil,
				Attachment: &models.AttachmentFile{
					OriginalFilename: "scan.png",
				},
			},
			expected: attachmentProvenance{
				SubmissionID:     806,
				Submitter:        "",
				Collected:        "2025-02-01",
				SubmittedOn:      "2025-02-05T00:00:00Z",
				OriginalFilename: "scan.png",
			},
		},
		{
			name: "Nil attachment leaves filename empty",
			att: &models.EvidenceAttachment{
				ID:        807,
				Collected: "2025-03-01",
				Owner: &models.OrganizationMember{
					DisplayName: "Sam Lee",
				},
				Attachment: nil,
			},
			expected: attachmentProvenance{
				SubmissionID:     807,
				Submitter:        "Sam Lee",
				Collected:        "2025-03-01",
				OriginalFilename: "",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data, err := buildAttachmentProvenance(tt.att)
			if err != nil {
				t.Fatalf("buildAttachmentProvenance() error = %v", err)
			}

			var got attachmentProvenance
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatalf("failed to unmarshal provenance JSON: %v", err)
			}

			if got != tt.expected {
				t.Errorf("buildAttachmentProvenance() = %+v, want %+v", got, tt.expected)
			}
		})
	}
}

// mixedSubmissionsFixture returns one attachment of each kind (file, url, text)
// so table and JSON renderers can be compared against the same input.
func mixedSubmissionsFixture() []models.EvidenceAttachment {
	return []models.EvidenceAttachment{
		{
			ID:        1,
			Type:      "file",
			Collected: "2025-01-01",
			Attachment: &models.AttachmentFile{
				OriginalFilename: "report.pdf",
			},
		},
		{
			ID:        2,
			Type:      "url",
			Collected: "2025-01-02",
			URL:       "https://example.com/doc",
		},
		{
			ID:        3,
			Type:      "automated",
			Collected: "2025-01-03",
			Notes:     "Some text notes\nwith a newline",
		},
	}
}

func TestDisplaySubmissionsJSONIsParseable(t *testing.T) {
	attachments := mixedSubmissionsFixture()

	cmd := &cobra.Command{}
	out := new(strings.Builder)
	cmd.SetOut(out)

	displaySubmissions(cmd, "ET-0050", "Access Registration", attachments, "json")

	if strings.TrimSpace(out.String()) == "" {
		t.Fatal("displaySubmissions() wrote no output for json format")
	}

	var doc submissionsListDocument
	if err := json.Unmarshal([]byte(out.String()), &doc); err != nil {
		t.Fatalf("json.Unmarshal() error = %v\noutput:\n%s", err, out.String())
	}

	if doc.TaskRef != "ET-0050" {
		t.Errorf("doc.TaskRef = %q, want %q", doc.TaskRef, "ET-0050")
	}
	if doc.TaskName != "Access Registration" {
		t.Errorf("doc.TaskName = %q, want %q", doc.TaskName, "Access Registration")
	}
	if len(doc.Submissions) != 3 {
		t.Fatalf("len(doc.Submissions) = %d, want 3", len(doc.Submissions))
	}
	if doc.Totals != (submissionTotals{Submissions: 3, Files: 1, URLs: 1, Text: 1}) {
		t.Errorf("doc.Totals = %+v, want {Submissions:3 Files:1 URLs:1 Text:1}", doc.Totals)
	}
}

func TestDisplaySubmissionsJSONMatchesTableRows(t *testing.T) {
	attachments := mixedSubmissionsFixture()

	jsonCmd := &cobra.Command{}
	jsonOut := new(strings.Builder)
	jsonCmd.SetOut(jsonOut)
	displaySubmissions(jsonCmd, "ET-0050", "Access Registration", attachments, "json")

	var doc submissionsListDocument
	if err := json.Unmarshal([]byte(jsonOut.String()), &doc); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}

	tableRows, tableTotals := buildSubmissionRows(attachments)

	if len(doc.Submissions) != len(tableRows) {
		t.Fatalf("len(doc.Submissions) = %d, len(tableRows) = %d", len(doc.Submissions), len(tableRows))
	}
	for i, want := range tableRows {
		got := doc.Submissions[i]
		if got.ID != want.ID || got.Type != want.Type || got.Collected != want.Collected || got.Description != want.Description {
			t.Errorf("row %d: JSON = %+v, table row = %+v", i, got, want)
		}
	}
	if doc.Totals != tableTotals {
		t.Errorf("doc.Totals = %+v, table totals = %+v", doc.Totals, tableTotals)
	}
}

func TestDisplaySubmissionsTableUnchanged(t *testing.T) {
	attachments := mixedSubmissionsFixture()

	cmd := &cobra.Command{}
	out := new(strings.Builder)
	cmd.SetOut(out)

	displaySubmissions(cmd, "ET-0050", "Access Registration", attachments, "table")

	var want strings.Builder
	fmt.Fprintf(&want, "\n  %-8s %-6s %-12s %-40s %s\n", "ID", "Type", "Collected", "Filename/Description", "Size")
	fmt.Fprintf(&want, "  %-8s %-6s %-12s %-40s %s\n", "--------", "------", "------------", "----------------------------------------", "--------")
	fmt.Fprintf(&want, "  %-8d %-6s %-12s %-40s %s\n", 1, "file", "2025-01-01", "report.pdf", "-")
	fmt.Fprintf(&want, "  %-8d %-6s %-12s %-40s %s\n", 2, "url", "2025-01-02", "https://example.com/doc", "-")
	fmt.Fprintf(&want, "  %-8d %-6s %-12s %-40s %s\n", 3, "text", "2025-01-03", "Some text notes with a newline", "-")
	fmt.Fprintf(&want, "\n  Total: %d submissions (%d files, %d URLs, %d text)\n", 3, 1, 1, 1)

	if out.String() != want.String() {
		t.Errorf("table output changed:\ngot:\n%s\nwant:\n%s", out.String(), want.String())
	}
}

// newProvenanceTestClient starts a fake Tugboat server that serves the download-URL
// redirect endpoint and the underlying file bytes, and returns a client pointed at it.
func newProvenanceTestClient(t *testing.T, fileContent []byte) (*tugboat.Client, *int32) {
	t.Helper()

	var downloadCalls int32
	mux := http.NewServeMux()

	mux.HandleFunc("/s3/report.pdf", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&downloadCalls, 1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(fileContent)
	})

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	// The "download URL" endpoint returns a signed S3 URL that points back at this
	// same test server, mirroring the real Tugboat -> S3 redirect flow.
	mux.HandleFunc("/api/org_evidence_attachment/805/download/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(models.AttachmentDownloadResponse{
			URL:              server.URL + "/s3/report.pdf",
			OriginalFilename: "report.pdf",
		})
	})

	cfg := &config.TugboatConfig{
		BaseURL: server.URL,
		Timeout: 5 * time.Second,
	}
	client := tugboat.NewClient(cfg, nil)
	t.Cleanup(client.Close)

	return client, &downloadCalls
}

func testDownloadContext(t *testing.T) (*config.Config, *domain.EvidenceTask, string, string) {
	t.Helper()

	dataDir := t.TempDir()
	cfg := &config.Config{
		Storage: config.StorageConfig{DataDir: dataDir},
	}
	task := &domain.EvidenceTask{
		ID:          "327992",
		ReferenceID: "ET-0050",
		Name:        "Access Registration",
	}
	ref := "ET-0050"

	evidenceDir := filepath.Join(dataDir, "evidence", ref, "2025-Q1", naming.SubfolderArchive)

	return cfg, task, ref, evidenceDir
}

func TestDownloadAttachmentsWritesProvenanceSidecar(t *testing.T) {
	fileContent := []byte("%PDF-1.4 fake pdf content")
	client, downloadCalls := newProvenanceTestClient(t, fileContent)

	cfg, task, ref, evidenceDir := testDownloadContext(t)

	att := interfaces.Attachment{
		ID: "805", Type: "file", CollectedDate: "2025-01-01",
		SubmittedAt: "2025-01-15T10:30:00Z", Owner: "Jane Doe", Filename: "report.pdf",
	}
	store, err := storage.NewStorage(cfg.Storage)
	require.NoError(t, err)
	provider := tugboatprovider.NewTugboatDataProvider(client, nil, "", nil)

	cmd := &cobra.Command{}
	cmd.SetOut(new(strings.Builder))

	stats := downloadAttachmentsWithSubmitter(context.Background(), cmd, cfg, store, provider, "tugboat", task, ref, []interfaces.Attachment{att}, "", false, "quiet")

	if stats.Downloaded != 1 {
		t.Fatalf("stats.Downloaded = %d, want 1", stats.Downloaded)
	}
	if stats.Errors != 0 {
		t.Fatalf("stats.Errors = %d, want 0", stats.Errors)
	}
	if atomic.LoadInt32(downloadCalls) != 1 {
		t.Fatalf("expected exactly 1 download call, got %d", atomic.LoadInt32(downloadCalls))
	}

	destPath := filepath.Join(evidenceDir, "report.pdf")
	got, err := os.ReadFile(destPath)
	if err != nil {
		t.Fatalf("downloaded file not found: %v", err)
	}
	if string(got) != string(fileContent) {
		t.Errorf("downloaded file content mismatch: got %q, want %q", got, fileContent)
	}

	provPath := destPath + provenanceSidecarSuffix
	provData, err := os.ReadFile(provPath)
	if err != nil {
		t.Fatalf("provenance sidecar not found: %v", err)
	}

	var prov attachmentProvenance
	if err := json.Unmarshal(provData, &prov); err != nil {
		t.Fatalf("failed to parse provenance sidecar: %v", err)
	}

	want := attachmentProvenance{
		SubmissionID:     805,
		Submitter:        "Jane Doe",
		Collected:        "2025-01-01",
		SubmittedOn:      "2025-01-15T10:30:00Z",
		OriginalFilename: "report.pdf",
	}
	if prov != want {
		t.Errorf("provenance sidecar = %+v, want %+v", prov, want)
	}
}

func TestDownloadAttachmentsBackfillsMissingProvenance(t *testing.T) {
	fileContent := []byte("%PDF-1.4 fake pdf content")
	client, downloadCalls := newProvenanceTestClient(t, fileContent)

	cfg, task, ref, evidenceDir := testDownloadContext(t)

	att := interfaces.Attachment{
		ID: "805", Type: "file", CollectedDate: "2025-01-01",
		SubmittedAt: "2025-01-15T10:30:00Z", Owner: "Jane Doe", Filename: "report.pdf",
	}
	store, err := storage.NewStorage(cfg.Storage)
	require.NoError(t, err)
	provider := tugboatprovider.NewTugboatDataProvider(client, nil, "", nil)

	// Simulate a file downloaded by a prior version of the tool: the file exists,
	// but no provenance sidecar was ever written for it.
	if err := os.MkdirAll(evidenceDir, 0755); err != nil {
		t.Fatalf("failed to create evidence dir: %v", err)
	}
	destPath := filepath.Join(evidenceDir, "report.pdf")
	preExisting := fileContent
	if err := os.WriteFile(destPath, preExisting, 0644); err != nil {
		t.Fatalf("failed to seed existing file: %v", err)
	}

	cmd := &cobra.Command{}
	cmd.SetOut(new(strings.Builder))

	stats := downloadAttachmentsWithSubmitter(context.Background(), cmd, cfg, store, provider, "tugboat", task, ref, []interfaces.Attachment{att}, "", false, "quiet")

	if stats.Skipped != 1 {
		t.Fatalf("stats.Skipped = %d, want 1", stats.Skipped)
	}
	if stats.Downloaded != 0 {
		t.Fatalf("stats.Downloaded = %d, want 0", stats.Downloaded)
	}
	if atomic.LoadInt32(downloadCalls) != 1 {
		t.Fatalf("expected one download to validate the unrecorded file, got %d", atomic.LoadInt32(downloadCalls))
	}

	got, err := os.ReadFile(destPath)
	if err != nil {
		t.Fatalf("existing file disappeared: %v", err)
	}
	if string(got) != string(preExisting) {
		t.Errorf("existing file was overwritten: got %q, want %q", got, preExisting)
	}

	provPath := destPath + provenanceSidecarSuffix
	provData, err := os.ReadFile(provPath)
	if err != nil {
		t.Fatalf("provenance sidecar was not backfilled: %v", err)
	}

	var prov attachmentProvenance
	if err := json.Unmarshal(provData, &prov); err != nil {
		t.Fatalf("failed to parse provenance sidecar: %v", err)
	}

	want := attachmentProvenance{
		SubmissionID:     805,
		Submitter:        "Jane Doe",
		Collected:        "2025-01-01",
		SubmittedOn:      "2025-01-15T10:30:00Z",
		OriginalFilename: "report.pdf",
	}
	if prov != want {
		t.Errorf("backfilled provenance = %+v, want %+v", prov, want)
	}
}

// oversizeStream yields limit bytes from a repeated byte, standing in for a
// provider stream that never ends on its own.
type oversizeStream struct {
	limit int64
	pos   int64
}

func (s *oversizeStream) Read(p []byte) (int, error) {
	if s.pos >= s.limit {
		return 0, io.EOF
	}
	for i := range p {
		if s.pos >= s.limit {
			return i, nil
		}
		p[i] = 'x'
		s.pos++
	}
	return len(p), nil
}

func TestStageEvidenceFileEnforcesSizeCap(t *testing.T) {
	dir := t.TempDir()
	stream := &oversizeStream{limit: tugboat.MaxFileSize + 4*1024*1024}
	_, _, _, err := stageEvidenceFile(dir, io.NopCloser(stream), -1)
	require.ErrorIs(t, err, tugboat.ErrDownloadTooLarge)
	entries, readErr := os.ReadDir(dir)
	require.NoError(t, readErr)
	require.Empty(t, entries, "staging directory must be cleaned up when the cap trips")
}
