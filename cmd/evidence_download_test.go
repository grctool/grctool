// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"encoding/json"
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
	"github.com/grctool/grctool/internal/naming"
	"github.com/grctool/grctool/internal/tugboat"
	"github.com/grctool/grctool/internal/tugboat/models"
	"github.com/spf13/cobra"
)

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

	taskDirName := naming.GetEvidenceTaskDirName(task.Name, ref, task.ID)
	evidenceDir := filepath.Join(dataDir, "evidence", taskDirName, "2025-Q1", naming.SubfolderArchive)

	return cfg, task, ref, evidenceDir
}

func TestDownloadAttachmentsWritesProvenanceSidecar(t *testing.T) {
	fileContent := []byte("%PDF-1.4 fake pdf content")
	client, downloadCalls := newProvenanceTestClient(t, fileContent)

	cfg, task, ref, evidenceDir := testDownloadContext(t)

	att := models.EvidenceAttachment{
		ID:        805,
		Type:      "file",
		Collected: "2025-01-01",
		Created:   "2025-01-15T10:30:00Z",
		Owner: &models.OrganizationMember{
			DisplayName: "Jane Doe",
		},
		Attachment: &models.AttachmentFile{
			OriginalFilename: "report.pdf",
		},
	}

	cmd := &cobra.Command{}
	cmd.SetOut(new(strings.Builder))

	stats := downloadAttachments(context.Background(), cmd, cfg, client, task, ref, []models.EvidenceAttachment{att}, false, "quiet")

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

	att := models.EvidenceAttachment{
		ID:        805,
		Type:      "file",
		Collected: "2025-01-01",
		Created:   "2025-01-15T10:30:00Z",
		Owner: &models.OrganizationMember{
			DisplayName: "Jane Doe",
		},
		Attachment: &models.AttachmentFile{
			OriginalFilename: "report.pdf",
		},
	}

	// Simulate a file downloaded by a prior version of the tool: the file exists,
	// but no provenance sidecar was ever written for it.
	if err := os.MkdirAll(evidenceDir, 0755); err != nil {
		t.Fatalf("failed to create evidence dir: %v", err)
	}
	destPath := filepath.Join(evidenceDir, "report.pdf")
	preExisting := []byte("previously downloaded content")
	if err := os.WriteFile(destPath, preExisting, 0644); err != nil {
		t.Fatalf("failed to seed existing file: %v", err)
	}

	cmd := &cobra.Command{}
	cmd.SetOut(new(strings.Builder))

	stats := downloadAttachments(context.Background(), cmd, cfg, client, task, ref, []models.EvidenceAttachment{att}, false, "quiet")

	if stats.Skipped != 1 {
		t.Fatalf("stats.Skipped = %d, want 1", stats.Skipped)
	}
	if stats.Downloaded != 0 {
		t.Fatalf("stats.Downloaded = %d, want 0", stats.Downloaded)
	}
	if atomic.LoadInt32(downloadCalls) != 0 {
		t.Fatalf("expected no download calls when file already exists, got %d", atomic.LoadInt32(downloadCalls))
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
