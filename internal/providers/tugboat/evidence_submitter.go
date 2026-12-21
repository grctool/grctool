// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package tugboat

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/grctool/grctool/internal/interfaces"
	"github.com/grctool/grctool/internal/logger"
	tugboatclient "github.com/grctool/grctool/internal/tugboat"
)

// Compile-time assertion.
var _ interfaces.EvidenceSubmitter = (*TugboatDataProvider)(nil)
var _ interfaces.EvidenceReceiptSubmitter = (*TugboatDataProvider)(nil)
var _ interfaces.EvidenceURLDownloader = (*TugboatDataProvider)(nil)

func (p *TugboatDataProvider) DownloadEvidenceURL(ctx context.Context, sourceURL, destDir, fallbackName string) (string, int64, error) {
	result, err := p.client.DownloadFromURL(ctx, sourceURL, destDir, fallbackName)
	if err != nil {
		return "", 0, err
	}
	return result.Filename, result.BytesWritten, nil
}

// SubmitEvidence is SubmitEvidenceWithReceipt without the collector's answer.
func (p *TugboatDataProvider) SubmitEvidence(ctx context.Context, taskID string, file io.Reader, meta interfaces.SubmissionMetadata) error {
	_, err := p.SubmitEvidenceWithReceipt(ctx, taskID, file, meta)
	return err
}

// SubmitEvidenceWithReceipt uploads evidence to Tugboat via the Custom Evidence Integration API.
// Requires a collector URL configured per task in .grctool.yaml.
// The file is written to a temp file since Tugboat's client expects a file path.
func (p *TugboatDataProvider) SubmitEvidenceWithReceipt(ctx context.Context, taskID string, file io.Reader, meta interfaces.SubmissionMetadata) (*interfaces.SubmissionReceipt, error) {
	if meta.CollectorURL == "" {
		return nil, fmt.Errorf("collector URL not configured for task %s; run grctool evidence setup", taskID)
	}

	filename := filepath.Base(meta.Filename)
	if err := tugboatclient.ValidateFileType(filename); err != nil {
		return nil, fmt.Errorf("invalid evidence filename %q: %w", filename, err)
	}
	tmpDir, err := os.MkdirTemp("", "grctool-upload-*")
	if err != nil {
		return nil, fmt.Errorf("create evidence staging directory: %w", err)
	}
	defer os.RemoveAll(tmpDir)
	tmpPath := filepath.Join(tmpDir, filename)
	tmpFile, err := os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600) // #nosec G304 -- The file is exclusively created from a validated basename in a new private temporary directory.
	if err != nil {
		return nil, fmt.Errorf("stage evidence file: %w", err)
	}
	_, copyErr := io.Copy(tmpFile, file)
	if joinErr := errors.Join(copyErr, tmpFile.Close()); joinErr != nil {
		return nil, fmt.Errorf("write staged evidence file: %w", joinErr)
	}

	// The date files the evidence under a period, so none is made up.
	collectedDate, err := time.Parse(time.DateOnly, meta.CollectedDate)
	if err != nil {
		return nil, fmt.Errorf("evidence for task %s needs a collected date as YYYY-MM-DD, not %q", taskID, meta.CollectedDate)
	}

	// Build request — collector URL must be configured externally
	// (stored in .grctool.yaml tugboat.collector_urls)
	req := &tugboatclient.SubmitEvidenceRequest{
		CollectorURL:  meta.CollectorURL,
		FilePath:      tmpPath,
		CollectedDate: collectedDate,
		ContentType:   meta.ContentType,
	}

	p.logger.Info("submitting evidence to Tugboat",
		logger.Field{Key: "task_id", Value: taskID},
		logger.Field{Key: "filename", Value: filename})

	answer, err := p.client.SubmitEvidence(ctx, req)
	if err != nil {
		return nil, err
	}
	return &interfaces.SubmissionReceipt{ID: answer.ID, Status: answer.Status, Message: answer.Message, ReceivedAt: answer.ReceivedAt}, nil
}

func (p *TugboatDataProvider) ValidateUpload(filename string, size int64) error {
	return tugboatclient.ValidateUpload(filename, size)
}

// ListAttachments returns evidence attachments for a task from Tugboat.
func (p *TugboatDataProvider) ListAttachments(ctx context.Context, taskID string, opts interfaces.ListOptions) ([]interfaces.Attachment, int, error) {
	taskIDInt, err := strconv.Atoi(taskID)
	if err != nil {
		// Try ExternalIDs — taskID might be a GRCTool reference
		taskIDInt = 0
	}

	if taskIDInt == 0 {
		return nil, 0, fmt.Errorf("invalid task ID for Tugboat attachment listing: %s", taskID)
	}

	apiAtts, err := p.client.GetEvidenceAttachmentsByTaskAndWindow(ctx, taskIDInt, opts.CollectedFrom, opts.CollectedThrough)
	if err != nil {
		err = fmt.Errorf("list attachments for task %s: %w", taskID, err) // what did arrive is returned too
	}

	atts := make([]interfaces.Attachment, 0, len(apiAtts))
	for _, a := range apiAtts {
		att := interfaces.Attachment{
			ID:                 strconv.Itoa(a.ID),
			TaskID:             taskID,
			Type:               a.Type,
			CollectedDate:      a.Collected,
			SubmittedAt:        a.Created,
			Notes:              a.Notes,
			URL:                a.URL,
			IntegrationType:    a.IntegrationType,
			IntegrationSubtype: a.IntegrationSubtype,
			Deleted:            a.Deleted,
		}
		if a.Attachment != nil {
			att.HasFile = true
			att.Filename = a.Attachment.OriginalFilename
			att.MimeType = a.Attachment.MimeType
		}
		if a.Owner != nil {
			att.HasOwner = true
			att.Owner = a.Owner.DisplayName
		}
		atts = append(atts, att)
	}

	return atts, len(atts), err
}

// DownloadAttachment gets a signed URL for an attachment and returns a reader.
func (p *TugboatDataProvider) DownloadAttachment(ctx context.Context, attachmentID string) (io.ReadCloser, string, error) {
	attIDInt, err := strconv.Atoi(attachmentID)
	if err != nil {
		return nil, "", fmt.Errorf("invalid attachment ID: %s", attachmentID)
	}

	resp, err := p.client.GetAttachmentDownloadURL(ctx, attIDInt)
	if err != nil {
		return nil, "", fmt.Errorf("get download URL for attachment %s: %w", attachmentID, err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, resp.URL, nil)
	if err != nil {
		return nil, "", fmt.Errorf("invalid signed download URL for attachment %s", attachmentID)
	}
	// The signed URL comes from the API response, so fetch it through the guarded
	// client: HTTPS to a public host (or the configured origin), bounded duration,
	// and host re-checked on every redirect hop.
	client := p.client.ProtectedDownloadClient(2 * time.Minute)
	response, err := client.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return nil, "", fmt.Errorf("download attachment %s: %w", attachmentID, err)
	}
	if response.StatusCode != http.StatusOK {
		_ = response.Body.Close() // #nosec G104 -- The rejected download body is discarded and the HTTP status is returned.
		return nil, "", fmt.Errorf("download attachment %s: unexpected status %d", attachmentID, response.StatusCode)
	}
	return attachmentBody{response.Body, response.ContentLength}, resp.OriginalFilename, nil
}

type attachmentBody struct {
	io.ReadCloser
	size int64
}

func (b attachmentBody) ContentLength() int64 { return b.size }
