// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package submission

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/filelock"
	"github.com/grctool/grctool/internal/interfaces"
	"github.com/grctool/grctool/internal/models"
	"github.com/grctool/grctool/internal/naming"
	"github.com/grctool/grctool/internal/services/validation"
	"github.com/grctool/grctool/internal/storage"
	"github.com/grctool/grctool/internal/tugboat"
)

// SubmissionService handles evidence submission to Tugboat
type SubmissionService struct {
	storage       *storage.Storage
	tugboatClient *tugboat.Client              // legacy direct client (used if submitter is nil)
	submitter     interfaces.EvidenceSubmitter // preferred: resolved from provider registry
	validator     *validation.EvidenceValidationService
	orgID         string
	collectorURLs map[string]string // TaskRef -> Collector URL mapping
}

// NewSubmissionService creates a new submission service using a direct Tugboat client.
// Prefer NewSubmissionServiceWithRegistry for new code.
func NewSubmissionService(
	storage *storage.Storage,
	tugboatClient *tugboat.Client,
	orgID string,
	collectorURLs map[string]string,
) *SubmissionService {
	return &SubmissionService{
		storage:       storage,
		tugboatClient: tugboatClient,
		validator:     validation.NewEvidenceValidationService(storage, narrativeQualityRule{}),
		orgID:         orgID,
		collectorURLs: collectorURLs,
	}
}

// NewSubmissionServiceWithRegistry creates a submission service that resolves
// its EvidenceSubmitter from a ProviderRegistry. Falls back to legacy behavior
// if the named provider doesn't implement EvidenceSubmitter.
func NewSubmissionServiceWithRegistry(
	st *storage.Storage,
	registry interfaces.ProviderRegistry,
	providerName string,
	collectorURLs map[string]string,
) (*SubmissionService, error) {
	provider, err := registry.Get(providerName)
	if err != nil {
		return nil, fmt.Errorf("provider %q not registered: %w", providerName, err)
	}
	submitter, ok := provider.(interfaces.EvidenceSubmitter)
	if !ok {
		return nil, fmt.Errorf("provider %q does not support evidence submission", providerName)
	}
	return &SubmissionService{
		storage:       st,
		submitter:     submitter,
		validator:     validation.NewEvidenceValidationService(st, narrativeQualityRule{}),
		collectorURLs: collectorURLs,
	}, nil
}

// SubmitRequest defines a submission request
type SubmitRequest struct {
	TaskRef         string
	Window          string
	Notes           string
	SkipValidation  bool
	ArchiveAccepted bool
	Force           bool
	ValidationMode  validation.EvidenceValidationMode
	SubmittedBy     string
	// CollectedDate (YYYY-MM-DD) is sent with every file of the run in place
	// of the recorded one. It must lie in the window.
	CollectedDate string
}

// SubmitResponse defines the submission response
type SubmitResponse struct {
	AcceptedCount    int
	Notices          []string
	Success          bool
	SubmissionID     string
	Status           string
	Message          string
	ValidationResult *models.ValidationResult
	Submission       *models.EvidenceSubmission
}

// Submit validates a stable snapshot, records collector outcomes, and archives accepted files.
func (s *SubmissionService) Submit(ctx context.Context, req *SubmitRequest) (response *SubmitResponse, runErr error) {
	task, err := s.getEvidenceTask(req.TaskRef)
	if err != nil {
		return nil, fmt.Errorf("failed to get evidence task: %w", err)
	}
	input := *req
	if task.ReferenceID != "" {
		input.TaskRef = task.ReferenceID
	}
	req = &input
	// Nothing is locked, written or sent for a task whose folders are unclear.
	if checkErr := s.storage.CheckTaskFolders(req.TaskRef, req.Window); checkErr != nil {
		return nil, checkErr
	}
	lease, err := s.storage.LockSubmissionRun(req.TaskRef, req.Window)
	if errors.Is(err, filelock.ErrTimeout) {
		return nil, fmt.Errorf("a submission is already in progress for %s/%s; another run, possibly on another computer, may be active", req.TaskRef, req.Window)
	}
	if err != nil {
		return nil, fmt.Errorf("lock submission run: %w", err)
	}
	defer lease.ReleaseInto(&runErr)
	defer func() {
		if cleanupErr := s.storage.CleanUploadCache(req.TaskRef, req.Window); cleanupErr != nil {
			runErr = errors.Join(runErr, fmt.Errorf("clean upload cache: %w", cleanupErr))
		}
	}()

	resp := &SubmitResponse{}
	if s.submitter == nil && s.tugboatClient == nil {
		return s.saveDraft(req, task, resp)
	}
	files, err := s.storage.ListWorkingEvidenceFiles(req.TaskRef, req.Window)
	if err != nil {
		return nil, err
	}
	previous, err := s.previousUploads(req, false)
	if err != nil {
		return resp, err
	}
	dates, err := s.uploadDates(req, previous.receipts.dates, time.Now())
	if err != nil {
		return resp, err
	}
	submission := s.prepareSubmission(req, task, nil, nil)
	resp.Submission, resp.SubmissionID = submission, submission.SubmissionID
	var archiveErrors []error
	if req.ArchiveAccepted {
		submission.EvidenceFiles = previous.files
		submission.SubmittedAt = previous.submittedAt
		for i, accepted := range submission.EvidenceFiles {
			if accepted.ArchivePending {
				if archiveErr := s.archiveAccepted(req, submission, i, resp); archiveErr != nil {
					archiveErrors = append(archiveErrors, archiveErr)
				}
			}
		}
		files, err = s.storage.ListWorkingEvidenceFiles(req.TaskRef, req.Window)
		if err != nil {
			return resp, err
		}
	}
	// The bytes that are checked, sent and recorded are those of a private copy.
	snapshots := make(map[naming.FileSum]models.EvidenceFileRef, len(files))
	takeSnapshot := func(file models.EvidenceFileRef) (models.EvidenceFileRef, error) {
		snapshot, snapshotErr := s.storage.SnapshotUpload(req.TaskRef, req.Window, file)
		if snapshotErr != nil {
			return snapshot, fmt.Errorf("snapshot %s: %w", file.Filename, snapshotErr)
		}
		snapshots[sumOf(snapshot)] = snapshot
		return snapshot, nil
	}
	for i := range files {
		snapshot, snapshotErr := takeSnapshot(files[i])
		if snapshotErr != nil {
			return resp, snapshotErr
		}
		files[i].ChecksumSHA256, files[i].SizeBytes = snapshot.ChecksumSHA256, snapshot.SizeBytes
	}
	plan, err := s.planUpload(req, files, previous, dates, func(file models.EvidenceFileRef) models.EvidenceFileRef {
		if snapshot, ok := snapshots[sumOf(file)]; ok {
			return snapshot
		}
		return file
	})
	if err != nil {
		return resp, err
	}
	if plan.refused != nil {
		return resp, plan.refused
	}
	if result := plan.validation; result != nil {
		s.validator.Save(result)
		resp.ValidationResult = result
		if !result.ReadyForSubmission {
			resp.Status, resp.Message = "validation_failed", validationFailure(result).Error()
			return resp, nil
		}
		submission.ValidationStatus = result.Status
		submission.ValidationErrors, submission.ValidationWarnings = result.Errors, result.WarningsList
		submission.CompletenessScore = result.CompletenessScore
		submission.ValidatedAt = &result.ValidationTimestamp
	}
	submission.Uploads = plan.uploads()
	arrived := slices.ContainsFunc(plan.files, func(file plannedFile) bool { return file.state == acceptedHere })
	if plan.blocked != nil {
		return s.finishUpload(resp, arrived, plan.blocked, errors.Join(archiveErrors...))
	}

	var failures []error
	var receipts []*models.UploadReceipt
	for _, planned := range plan.files {
		file := planned.EvidenceFileRef
		if !planned.send {
			switch {
			case planned.state != acceptedHere:
				failures = append(failures, fmt.Errorf("%s: %s", file.Filename, plan.unsent(planned).Reason))
			case !planned.archived && req.ArchiveAccepted:
				if archiveErr := s.archiveKnown(req, submission, planned, resp); archiveErr != nil {
					archiveErrors = append(archiveErrors, archiveErr)
				}
			}
			continue
		}
		snapshot, ok := snapshots[sumOf(file)]
		if !ok {
			if snapshot, err = takeSnapshot(file); err != nil {
				return resp, err
			}
			if file.ChecksumSHA256 == "" {
				file.ChecksumSHA256, file.SizeBytes = snapshot.ChecksumSHA256, snapshot.SizeBytes
			}
			if snapshot.ChecksumSHA256 != file.ChecksumSHA256 {
				return resp, fmt.Errorf("%s changed while it was being sent; run the command again", file.RelativePath)
			}
		}
		source := file.RelativePath
		file.RelativePath = snapshot.RelativePath
		sentResult := func(status, reason string) models.EvidenceUpload {
			result := uploadResult(file, status, reason)
			result.Destination, result.CollectedDate = plan.destination, planned.collected
			return result
		}
		if planned.notice != "" {
			resp.Notices = append(resp.Notices, planned.notice)
		}
		// Persist the unknown outcome before the collector can receive any bytes.
		submission.Status = "submitting"
		index := len(submission.Uploads)
		submission.Uploads = append(submission.Uploads, sentResult("unknown", "upload started; the file may have arrived"))
		recountAccepted(submission)
		if err := s.storage.SaveSubmission(submission); err != nil {
			return resp, fmt.Errorf("record upload before sending %s: %w", file.Filename, err)
		}
		receipt, err := s.uploadFile(ctx, submission, task.ID, file, planned.collected)
		switch {
		case err == nil:
			submission.Uploads[index] = sentResult("accepted", "collector accepted the file")
			submission.Uploads[index].Receipt = receipt
			receipts = append(receipts, receipt)
			resp.AcceptedCount++
			now := time.Now().UTC()
			file.AcceptedAt, submission.SubmittedAt = &now, &now
			file.ArchivePending = req.ArchiveAccepted
			if !req.ArchiveAccepted {
				file.RelativePath = source
			}
			accepted := findAccepted(submission.EvidenceFiles, file)
			if accepted >= 0 {
				submission.EvidenceFiles[accepted] = file
			} else {
				submission.EvidenceFiles = append(submission.EvidenceFiles, file)
				accepted = len(submission.EvidenceFiles) - 1
			}
			recountAccepted(submission)
			if saveErr := s.storage.SaveSubmission(submission); saveErr != nil {
				return resp, fmt.Errorf("record collector acceptance for %s: %w", file.Filename, saveErr)
			}
			if req.ArchiveAccepted {
				if archiveErr := s.archiveAccepted(req, submission, accepted, resp); archiveErr != nil {
					archiveErrors = append(archiveErrors, archiveErr)
				}
			}
		case errors.Is(err, interfaces.ErrUploadOutcomeUnknown) || planned.state == unknownHere:
			reason := err.Error() + "; the file may have arrived; another run, possibly on another computer, may be active; verify before using --force"
			submission.Uploads[index] = sentResult("unknown", reason)
			failures = append(failures, fmt.Errorf("%s: %s", file.Filename, reason))
		default:
			submission.Uploads[index] = sentResult("failed", err.Error())
			failures = append(failures, fmt.Errorf("%s: %w", file.Filename, err))
		}
		if err := s.storage.SaveSubmission(submission); err != nil {
			return resp, fmt.Errorf("record upload result for %s: %w", file.Filename, err)
		}
	}
	return s.finishUpload(resp, arrived, errors.Join(failures...), errors.Join(archiveErrors...), receipts...)
}

func (s *SubmissionService) saveDraft(req *SubmitRequest, task *domain.EvidenceTask, resp *SubmitResponse) (*SubmitResponse, error) {
	files, err := s.storage.GetEvidenceFiles(req.TaskRef, req.Window)
	if err != nil {
		return nil, err
	}
	if !req.SkipValidation {
		resp.ValidationResult, err = s.validator.ValidateEvidenceFiles(&validation.EvidenceValidationRequest{
			TaskRef: req.TaskRef, Window: req.Window, ValidationMode: req.ValidationMode,
		}, files)
		if err != nil {
			return resp, err
		}
		if !resp.ValidationResult.ReadyForSubmission {
			resp.Status, resp.Message = "validation_failed", "Evidence validation failed"
			return resp, nil
		}
	}
	submission := s.prepareSubmission(req, task, filterPreferPDF(files), resp.ValidationResult)
	submission.SubmissionID = fmt.Sprintf("local-%d", time.Now().UnixNano())
	resp.Submission, resp.SubmissionID = submission, submission.SubmissionID
	resp.Success, resp.Status, resp.Message = true, "draft", "Evidence saved as a draft"
	resp.AcceptedCount = submission.TotalFileCount
	return resp, s.recordSubmission(submission, resp.AcceptedCount)
}

func findAccepted(files []models.EvidenceFileRef, candidate models.EvidenceFileRef) int {
	return slices.IndexFunc(files, func(file models.EvidenceFileRef) bool {
		return file.Filename == candidate.Filename && file.ChecksumSHA256 != "" && file.ChecksumSHA256 == candidate.ChecksumSHA256
	})
}

func recountAccepted(submission *models.EvidenceSubmission) {
	submission.TotalFileCount, submission.TotalSizeBytes = len(submission.EvidenceFiles), 0
	for _, file := range submission.EvidenceFiles {
		submission.TotalSizeBytes += file.SizeBytes
	}
}

// archiveKnown archives a file of the window that was accepted before.
func (s *SubmissionService) archiveKnown(req *SubmitRequest, submission *models.EvidenceSubmission, file plannedFile, resp *SubmitResponse) error {
	index := findAccepted(submission.EvidenceFiles, file.EvidenceFileRef)
	if index < 0 {
		entry := file.EvidenceFileRef
		entry.AcceptedAt, entry.ArchivePending = &file.at, true
		submission.EvidenceFiles = append(submission.EvidenceFiles, entry)
		index = len(submission.EvidenceFiles) - 1
	} else if submission.EvidenceFiles[index].ArchivePending {
		return nil // tried at the start of the run
	}
	return s.archiveAccepted(req, submission, index, resp)
}

func (s *SubmissionService) archiveAccepted(req *SubmitRequest, submission *models.EvidenceSubmission, index int, resp *SubmitResponse) error {
	file := submission.EvidenceFiles[index]
	result, changed, err := s.storage.ArchiveAcceptedUpload(req.TaskRef, req.Window, file)
	if err != nil {
		return fmt.Errorf("collector accepted %s; archive pending: %w", file.Filename, err)
	}
	submission.EvidenceFiles[index] = result
	if changed {
		resp.Notices = append(resp.Notices, file.Filename+" changed locally; kept the new version in the window and archived the accepted version")
	}
	return nil
}

// previousSubmission is what earlier runs recorded for a window.
type previousSubmission struct {
	files       []models.EvidenceFileRef // accepted by any address
	receipts    receipts
	pdfSources  map[string]models.EvidenceUpload
	submittedAt *time.Time
}

// previousUploads reads the records of earlier runs. A preview takes no lock and
// leaves an interrupted run as it is.
func (s *SubmissionService) previousUploads(req *SubmitRequest, preview bool) (previousSubmission, error) {
	result := previousSubmission{receipts: newReceipts(), pdfSources: map[string]models.EvidenceUpload{}}
	load := s.storage.LoadSubmission
	if preview {
		load = s.storage.PeekSubmission
	}
	previous, err := load(req.TaskRef, req.Window)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return result, err
	}
	if previous != nil {
		if previous.Status == "submitting" && !preview {
			previous.Status = "unknown"
			if previous.TotalFileCount > 0 {
				previous.Status = "partial"
			}
			if recordErr := s.recordSubmission(previous, countAcceptedUploads(previous.Uploads)); recordErr != nil {
				return result, fmt.Errorf("recover interrupted submission: %w", recordErr)
			}
		}
		result.submittedAt = previous.SubmittedAt
		for _, file := range previous.EvidenceFiles {
			if file.AcceptedAt == nil {
				if previous.Status == "draft" || previous.Status == "submission_failed" {
					continue
				}
				file.AcceptedAt = previous.SubmittedAt
			}
			result.files = append(result.files, file)
		}
	}
	history, err := s.storage.LoadSubmissionHistory(req.TaskRef, req.Window)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return result, err
	}
	if history == nil {
		history = &models.SubmissionHistory{}
	}
	// The history is in order of time. The current record is in it, unless its
	// run was interrupted; then it is the newest. What the records of other
	// folders of the window add comes last.
	if previous != nil && !slices.ContainsFunc(history.Entries, func(entry models.SubmissionHistoryEntry) bool {
		return entry.SubmissionID == previous.SubmissionID
	}) {
		result.addUploads(previous.Uploads, previous.CreatedAt)
	}
	for _, entry := range history.Entries {
		result.addUploads(entry.Uploads, entry.SubmittedAt)
	}
	if previous != nil {
		result.addUploads(previous.Uploads, previous.CreatedAt)
	}
	for _, file := range result.files {
		result.receipts.addLegacy(file)
	}
	if !req.ArchiveAccepted {
		return result, nil
	}
	// Rebuild legacy snapshots that omitted accepted files on subsequent runs.
	archived, err := s.storage.GetEvidenceFilesFromSubfolder(req.TaskRef, req.Window, naming.SubfolderSubmitted)
	if err != nil {
		return result, err
	}
	for i, accepted := range result.files {
		if accepted.ArchivePending {
			continue
		}
		if match := findAccepted(archived, accepted); match >= 0 {
			result.files[i].RelativePath = archived[match].RelativePath
		}
	}
	for _, entry := range history.Entries {
		for _, upload := range entry.Uploads {
			if upload.Status != "accepted" {
				continue
			}
			index := slices.IndexFunc(archived, func(file models.EvidenceFileRef) bool {
				return file.Filename == upload.Filename && file.ChecksumSHA256 == upload.SHA256
			})
			if index >= 0 && findAccepted(result.files, archived[index]) < 0 {
				file := archived[index]
				file.AcceptedAt = &entry.SubmittedAt
				result.files = append(result.files, file)
			}
		}
	}
	return result, nil
}

func (s *previousSubmission) addUploads(uploads []models.EvidenceUpload, at time.Time) {
	s.receipts.add(uploads, at)
	for _, upload := range uploads {
		if _, seen := s.pdfSources[upload.Filename]; !seen && upload.Status == "not_sent" && strings.HasPrefix(upload.Reason, "PDF version preferred") {
			s.pdfSources[upload.Filename] = upload
		}
	}
}

func countAcceptedUploads(uploads []models.EvidenceUpload) int {
	count := 0
	for _, upload := range uploads {
		if upload.Status == "accepted" {
			count++
		}
	}
	return count
}

func matchingPDF(source, pdf models.EvidenceFileRef) bool {
	return strings.EqualFold(filepath.Ext(pdf.Filename), ".pdf") &&
		strings.TrimSuffix(source.Filename, filepath.Ext(source.Filename)) == strings.TrimSuffix(pdf.Filename, filepath.Ext(pdf.Filename))
}

func uploadResult(file models.EvidenceFileRef, status, reason string) models.EvidenceUpload {
	return models.EvidenceUpload{Filename: file.Filename, SHA256: file.ChecksumSHA256, Status: status, Reason: reason}
}

// finishUpload records the run. arrived says whether the configured address had
// accepted a file before it.
func (s *SubmissionService) finishUpload(resp *SubmitResponse, arrived bool, failure, archiveFailure error, receipts ...*models.UploadReceipt) (*SubmitResponse, error) {
	submission := resp.Submission
	status := "submitted"
	if failure != nil {
		switch {
		case arrived || resp.AcceptedCount > 0:
			status = "partial"
		case slices.ContainsFunc(submission.Uploads, func(file models.EvidenceUpload) bool { return file.Status == "unknown" }):
			status = "unknown"
		default:
			status = "submission_failed"
		}
	}
	resp.Status, submission.Status = status, status
	resp.Success = status == "submitted"
	resp.Message = "Evidence submitted successfully"
	historyMessage := fmt.Sprintf("Successfully submitted %d file(s)", resp.AcceptedCount)
	if resp.AcceptedCount == 0 {
		resp.Message, historyMessage = "No files sent", "No files sent"
	}
	recountAccepted(submission)
	outcome := "submitted"
	now := time.Now().UTC()
	if failure != nil {
		resp.Message = failure.Error()
		historyMessage = resp.Message
		outcome = status
		if status == "submission_failed" {
			outcome = "failed"
		}
	}
	submission.TugboatResponse = &models.TugboatSubmissionResponse{
		Status: outcome, Message: historyMessage, ReceivedAt: now,
	}
	// Each upload keeps its own receipt. With one, it is the response.
	if len(receipts) == 1 && receipts[0] != nil {
		submission.TugboatResponse.SubmissionID = receipts[0].ID
		if failure == nil && receipts[0].Message != "" {
			submission.TugboatResponse.Message = receipts[0].Message
		}
	}
	if err := s.recordSubmission(submission, resp.AcceptedCount); err != nil {
		failure = errors.Join(failure, err)
	}
	if failure != nil {
		return resp, fmt.Errorf("evidence submission failed: %w", errors.Join(failure, archiveFailure))
	}
	return resp, archiveFailure
}

func (s *SubmissionService) recordSubmission(submission *models.EvidenceSubmission, acceptedCount int) error {
	if err := s.storage.SaveSubmission(submission); err != nil {
		return fmt.Errorf("save submission: %w", err)
	}
	entry := models.SubmissionHistoryEntry{
		SubmissionID: submission.SubmissionID, SubmittedAt: time.Now().UTC(),
		SubmittedBy: submission.SubmittedBy, Status: submission.Status, FileCount: acceptedCount,
		Notes: submission.Notes, Response: submission.TugboatResponse, Uploads: submission.Uploads,
	}
	if err := s.storage.AddSubmissionHistory(submission.TaskRef, submission.Window, entry); err != nil {
		return fmt.Errorf("record submission in history: %w", err)
	}
	return nil
}

// prepareSubmission creates a submission record
func (s *SubmissionService) prepareSubmission(req *SubmitRequest, task *domain.EvidenceTask, files []models.EvidenceFileRef, validationResult *models.ValidationResult) *models.EvidenceSubmission {
	// Calculate total size
	var totalSize int64
	for _, file := range files {
		totalSize += file.SizeBytes
	}

	submission := &models.EvidenceSubmission{
		TaskID:         task.ID, // string ID
		TaskRef:        req.TaskRef,
		Window:         req.Window,
		Status:         "draft",
		SubmissionID:   fmt.Sprintf("upload-%d", time.Now().UnixNano()),
		CreatedAt:      time.Now(),
		EvidenceFiles:  files,
		TotalFileCount: len(files),
		TotalSizeBytes: totalSize,
		SubmittedBy:    req.SubmittedBy,
		Notes:          req.Notes,
	}

	if validationResult != nil {
		submission.ValidationStatus = validationResult.Status
		submission.ValidationErrors = validationResult.Errors
		submission.ValidationWarnings = validationResult.WarningsList
		submission.CompletenessScore = validationResult.CompletenessScore
		validatedAt := time.Now()
		submission.ValidatedAt = &validatedAt
	}

	return submission
}

// filterPreferPDF filters evidence files to prefer PDF over markdown when both exist
func filterPreferPDF(files []models.EvidenceFileRef) []models.EvidenceFileRef {
	// Build map of basenames (without extension) that have PDF versions
	pdfExists := make(map[string]bool)
	for _, f := range files {
		if strings.EqualFold(filepath.Ext(f.Filename), ".pdf") {
			basename := f.Filename[:len(f.Filename)-4] // Remove .pdf extension
			pdfExists[basename] = true
		}
	}

	// Filter: exclude .md if .pdf exists with same basename
	result := []models.EvidenceFileRef{}
	for _, f := range files {
		if strings.EqualFold(filepath.Ext(f.Filename), ".md") {
			basename := f.Filename[:len(f.Filename)-3] // Remove .md extension
			if pdfExists[basename] {
				continue // Skip .md, prefer .pdf
			}
		}
		result = append(result, f)
	}

	return result
}

func (s *SubmissionService) uploadFile(ctx context.Context, submission *models.EvidenceSubmission, taskID string, file models.EvidenceFileRef, collected string) (*models.UploadReceipt, error) {
	path := filepath.Join(s.storage.GetBaseDir(), file.RelativePath)
	collectorURL := s.collectorURLs[submission.TaskRef]
	contentType := s.getContentType(file.Filename)
	if s.submitter != nil {
		root, relative, _, err := naming.OpenDataPath(s.storage.GetBaseDir(), file.RelativePath)
		if err != nil {
			return nil, err
		}
		defer func() {
			_ = root.Close() // #nosec G104 -- Closing the read root cannot change the collector outcome.
		}()
		reader, err := root.Open(relative)
		if err != nil {
			return nil, err
		}
		defer func() {
			_ = reader.Close() // #nosec G104 -- Closing the read-only file must not turn accepted evidence into a retry.
		}()
		meta := interfaces.SubmissionMetadata{
			CollectedDate: collected, Filename: filepath.Base(file.Filename), ContentType: contentType,
			Window: submission.Window, CollectorURL: collectorURL, Notes: submission.Notes,
		}
		withReceipt, ok := s.submitter.(interfaces.EvidenceReceiptSubmitter)
		if !ok {
			return nil, s.submitter.SubmitEvidence(ctx, taskID, reader, meta)
		}
		receipt, err := withReceipt.SubmitEvidenceWithReceipt(ctx, taskID, reader, meta)
		if err != nil || receipt == nil {
			return nil, err
		}
		return &models.UploadReceipt{ID: receipt.ID, Status: receipt.Status, Message: receipt.Message, ReceivedAt: receipt.ReceivedAt.UTC()}, nil
	}
	if collectorURL == "" {
		return nil, fmt.Errorf("collector URL not configured for task %s; run grctool evidence setup", submission.TaskRef)
	}
	date, err := time.Parse(time.DateOnly, collected)
	if err != nil {
		return nil, err
	}
	answer, err := s.tugboatClient.SubmitEvidence(ctx, &tugboat.SubmitEvidenceRequest{
		CollectorURL: collectorURL, FilePath: path, CollectedDate: date, ContentType: contentType,
	})
	if err != nil {
		return nil, err
	}
	return &models.UploadReceipt{ID: answer.ID, Status: answer.Status, Message: answer.Message, ReceivedAt: answer.ReceivedAt.UTC()}, nil
}

// getContentType determines the MIME type based on file extension
func (s *SubmissionService) getContentType(filename string) string {
	ext := strings.ToLower(filepath.Ext(filename))
	if ext == "" {
		return "application/octet-stream"
	}
	ext = ext[1:] // Remove leading dot

	contentTypes := map[string]string{
		"txt":  "text/plain",
		"csv":  "text/csv",
		"json": "application/json",
		"pdf":  "application/pdf",
		"png":  "image/png",
		"gif":  "image/gif",
		"jpg":  "image/jpeg",
		"jpeg": "image/jpeg",
		"md":   "text/markdown",
		"doc":  "application/msword",
		"docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		"xls":  "application/vnd.ms-excel",
		"xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
		"odt":  "application/vnd.oasis.opendocument.text",
		"ods":  "application/vnd.oasis.opendocument.spreadsheet",
	}

	if ct, ok := contentTypes[ext]; ok {
		return ct
	}
	return "application/octet-stream"
}

// buildEvidenceContent builds the evidence content from files
func (s *SubmissionService) buildEvidenceContent(submission *models.EvidenceSubmission) string {
	// For now, just list the files
	// In the future, this could concatenate file contents or create a summary
	content := fmt.Sprintf("# Evidence Submission: %s\n\n", submission.TaskRef)
	content += fmt.Sprintf("**Collection Window**: %s\n\n", submission.Window)
	content += fmt.Sprintf("**Files Submitted**: %d\n\n", len(submission.EvidenceFiles))

	for _, file := range submission.EvidenceFiles {
		content += fmt.Sprintf("- %s (%d bytes)\n", file.Filename, file.SizeBytes)
	}

	if submission.Notes != "" {
		content += fmt.Sprintf("\n## Notes\n\n%s\n", submission.Notes)
	}

	return content
}

// buildEvidenceSources builds the evidence sources list
func (s *SubmissionService) buildEvidenceSources(submission *models.EvidenceSubmission) []models.EvidenceSourceRef {
	sources := []models.EvidenceSourceRef{}

	for _, file := range submission.EvidenceFiles {
		if file.Source != "" {
			sources = append(sources, models.EvidenceSourceRef{
				Type:      "tool",
				Tool:      file.Source,
				Timestamp: time.Now().Format(time.RFC3339),
			})
		}
	}

	return sources
}

// extractControlsCovered extracts controls from evidence files
func (s *SubmissionService) extractControlsCovered(submission *models.EvidenceSubmission) []string {
	controlsMap := make(map[string]bool)

	for _, file := range submission.EvidenceFiles {
		for _, control := range file.ControlsSatisfied {
			controlsMap[control] = true
		}
	}

	controls := []string{}
	for control := range controlsMap {
		controls = append(controls, control)
	}

	return controls
}

// getEvidenceTask gets an evidence task by reference
func (s *SubmissionService) getEvidenceTask(taskRef string) (*domain.EvidenceTask, error) {
	task, err := s.storage.GetEvidenceTask(taskRef)
	if err != nil {
		return nil, fmt.Errorf("task %s not found: %w", taskRef, err)
	}
	return task, nil
}

// GetSubmissionStatus gets the status of a submission
func (s *SubmissionService) GetSubmissionStatus(ctx context.Context, taskRef, window string) (*models.EvidenceSubmission, error) {
	submission, err := s.storage.LoadSubmission(taskRef, window)
	if err != nil {
		return nil, fmt.Errorf("submission not found: %w", err)
	}

	// Note: Custom Evidence Integration API does not support status queries
	// Status is tracked locally only
	// The API is fire-and-forget for file uploads

	return submission, nil
}

// GetSubmissionHistory gets submission history for a task/window
func (s *SubmissionService) GetSubmissionHistory(taskRef, window string) (*models.SubmissionHistory, error) {
	history, err := s.storage.LoadSubmissionHistory(taskRef, window)
	if err != nil {
		return nil, fmt.Errorf("history not found: %w", err)
	}
	return history, nil
}
