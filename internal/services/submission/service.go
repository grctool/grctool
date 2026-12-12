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

	files, err := s.storage.ListWorkingEvidenceFiles(req.TaskRef, req.Window)
	if err != nil {
		return nil, err
	}
	resp := &SubmitResponse{}
	if s.submitter == nil && s.tugboatClient == nil {
		return s.saveDraft(req, task, resp)
	}
	if collisionErr := checkUploadBasenames(files); collisionErr != nil {
		return resp, collisionErr
	}

	previous, err := s.previousUploads(req)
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
		if collisionErr := checkUploadBasenames(files); collisionErr != nil {
			return resp, collisionErr
		}
	}
	if len(files) == 0 && len(submission.EvidenceFiles) == 0 {
		return resp, fmt.Errorf("no evidence files to submit")
	}
	originalPaths := make(map[string]string, len(files))
	working := files
	snapshotFiles := func(sources []models.EvidenceFileRef) ([]models.EvidenceFileRef, error) {
		var snapshots []models.EvidenceFileRef
		for _, file := range sources {
			source := file.RelativePath
			snapshot, snapshotErr := s.storage.SnapshotUpload(req.TaskRef, req.Window, file)
			if snapshotErr != nil {
				return nil, fmt.Errorf("snapshot %s: %w", file.Filename, snapshotErr)
			}
			// The same name and bytes in two folders of the window is one file.
			if findAccepted(snapshots, snapshot) >= 0 {
				continue
			}
			originalPaths[snapshot.Filename+"\x00"+snapshot.ChecksumSHA256] = source
			snapshots = append(snapshots, snapshot)
		}
		return snapshots, nil
	}
	files, err = snapshotFiles(files)
	if err != nil {
		return resp, err
	}

	candidates := s.preferAcceptedPDFs(req, resp, filterPreferPDF(files), files, previous)
	resendAccepted := req.Force && req.ArchiveAccepted
	for _, prior := range previous.outcomes {
		resendAccepted = resendAccepted && prior.Status != "unknown"
	}
	for _, file := range candidates {
		resendAccepted = resendAccepted && findAccepted(previous.files, file) >= 0
	}
	if resendAccepted {
		toResend := archivedUploadsToResend(files, previous.files)
		if collisionErr := checkUploadBasenames(slices.Concat(working, toResend)); collisionErr != nil {
			return resp, collisionErr
		}
		archived, resendErr := snapshotFiles(toResend)
		if resendErr != nil {
			return resp, resendErr
		}
		files = append(files, archived...)
		candidates = filterPreferPDF(append(candidates, archived...))
	} else if req.Force && req.ArchiveAccepted {
		candidates = slices.DeleteFunc(candidates, func(file models.EvidenceFileRef) bool {
			return previous.outcomes[file.Filename].Status != "unknown" && findAccepted(previous.files, file) >= 0
		})
		for _, accepted := range previous.files {
			if !slices.ContainsFunc(candidates, func(file models.EvidenceFileRef) bool {
				return file.Filename == accepted.Filename && file.ChecksumSHA256 == accepted.ChecksumSHA256
			}) {
				addAcceptedSkip(submission, accepted)
			}
		}
	}
	if len(files) > 0 && !req.SkipValidation {
		resp.ValidationResult, err = s.validator.ValidateEvidenceFiles(&validation.EvidenceValidationRequest{
			TaskRef: req.TaskRef, Window: req.Window, ValidationMode: req.ValidationMode,
		}, files)
		if err != nil {
			return resp, err
		}
		if !resp.ValidationResult.ReadyForSubmission {
			resp.Status = "validation_failed"
			resp.Message = fmt.Sprintf("Evidence validation failed with %d errors", resp.ValidationResult.FailedChecks)
			return resp, nil
		}
	}

	if result := resp.ValidationResult; result != nil {
		submission.ValidationStatus = result.Status
		submission.ValidationErrors, submission.ValidationWarnings = result.Errors, result.WarningsList
		submission.CompletenessScore = result.CompletenessScore
		submission.ValidatedAt = &result.ValidationTimestamp
	}
	preflight := s.checkUploadCandidates(candidates, submission)
	if preflight != nil {
		status := "submission_failed"
		if len(submission.EvidenceFiles) > 0 {
			status = "partial"
		}
		return s.finishUpload(resp, status, preflight, errors.Join(archiveErrors...))
	}

	var failures []error
	for _, file := range candidates {
		prior := previous.outcomes[file.Filename]
		if prior.Status == "unknown" && !req.Force {
			reason := "the file may have arrived; another run, possibly on another computer, may be active; use --force only after confirming it is safe to send again"
			submission.Uploads = append(submission.Uploads, uploadResult(file, "unknown", reason))
			failures = append(failures, fmt.Errorf("%s: %s", file.Filename, reason))
			continue
		}
		if accepted := findAccepted(submission.EvidenceFiles, file); req.ArchiveAccepted && !req.Force && accepted >= 0 {
			entry := submission.EvidenceFiles[accepted]
			addAcceptedSkip(submission, entry)
			if !entry.ArchivePending {
				if err := s.archiveAccepted(req, submission, accepted, resp); err != nil {
					archiveErrors = append(archiveErrors, err)
				}
			}
			continue
		}

		// Persist the unknown outcome before the collector can receive any bytes.
		submission.Status = "submitting"
		index := len(submission.Uploads)
		submission.Uploads = append(submission.Uploads, uploadResult(file, "unknown", "upload started; the file may have arrived"))
		recountAccepted(submission)
		if err := s.storage.SaveSubmission(submission); err != nil {
			return resp, fmt.Errorf("record upload before sending %s: %w", file.Filename, err)
		}
		err := s.uploadFile(ctx, submission, task.ID, file)
		switch {
		case err == nil:
			submission.Uploads[index] = uploadResult(file, "accepted", "collector accepted the file")
			resp.AcceptedCount++
			now := time.Now().UTC()
			file.AcceptedAt, submission.SubmittedAt = &now, &now
			file.ArchivePending = req.ArchiveAccepted
			if !req.ArchiveAccepted {
				file.RelativePath = originalPaths[file.Filename+"\x00"+file.ChecksumSHA256]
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
		case errors.Is(err, interfaces.ErrUploadOutcomeUnknown) || prior.Status == "unknown":
			reason := err.Error() + "; the file may have arrived; another run, possibly on another computer, may be active; verify before using --force"
			submission.Uploads[index] = uploadResult(file, "unknown", reason)
			failures = append(failures, fmt.Errorf("%s: %s", file.Filename, reason))
		default:
			submission.Uploads[index] = uploadResult(file, "failed", err.Error())
			failures = append(failures, fmt.Errorf("%s: %w", file.Filename, err))
		}
		if err := s.storage.SaveSubmission(submission); err != nil {
			return resp, fmt.Errorf("record upload result for %s: %w", file.Filename, err)
		}
	}
	if resp.AcceptedCount == 0 && len(failures) == 0 {
		for _, accepted := range submission.EvidenceFiles {
			if !slices.ContainsFunc(submission.Uploads, func(upload models.EvidenceUpload) bool {
				return upload.Status == "skipped" && upload.Filename == accepted.Filename && upload.SHA256 == accepted.ChecksumSHA256
			}) {
				addAcceptedSkip(submission, accepted)
			}
		}
	}
	status := "submitted"
	if len(failures) > 0 {
		switch {
		case len(submission.EvidenceFiles) > 0:
			status = "partial"
		case slices.ContainsFunc(submission.Uploads, func(file models.EvidenceUpload) bool { return file.Status == "unknown" }):
			status = "unknown"
		default:
			status = "submission_failed"
		}
	}
	return s.finishUpload(resp, status, errors.Join(failures...), errors.Join(archiveErrors...))
}

func checkUploadBasenames(files []models.EvidenceFileRef) error {
	seen := make(map[string]string, len(files))
	for _, file := range files {
		name := filepath.Base(file.Filename)
		if previous, ok := seen[name]; ok {
			return fmt.Errorf("cannot submit %q and %q: both would be uploaded as %q", previous, file.RelativePath, name)
		}
		seen[name] = file.RelativePath
	}
	return nil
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

func (s *SubmissionService) checkUploadCandidates(candidates []models.EvidenceFileRef, submission *models.EvidenceSubmission) error {
	var failures []error
	for _, file := range candidates {
		if err := s.validateUploadFilename(filepath.Base(file.Filename)); err != nil {
			reason := err.Error() + "; move it out of the window or convert it to a supported format, then retry"
			failures = append(failures, fmt.Errorf("%s: %s", file.Filename, reason))
			submission.Uploads = append(submission.Uploads, uploadResult(file, "not_sent", reason))
		}
	}
	if len(failures) > 0 {
		for _, file := range candidates {
			if !slices.ContainsFunc(submission.Uploads, func(upload models.EvidenceUpload) bool {
				return upload.Filename == file.Filename && upload.SHA256 == file.ChecksumSHA256
			}) {
				submission.Uploads = append(submission.Uploads, uploadResult(file, "not_sent", "submission preflight failed"))
			}
		}
	}
	return errors.Join(failures...)
}

func archivedUploadsToResend(working, accepted []models.EvidenceFileRef) []models.EvidenceFileRef {
	var archived []models.EvidenceFileRef
	for i := len(accepted) - 1; i >= 0; i-- {
		entry := accepted[i]
		sameName := func(file models.EvidenceFileRef) bool { return file.Filename == entry.Filename }
		if !entry.ArchivePending && !slices.ContainsFunc(working, sameName) && !slices.ContainsFunc(archived, sameName) {
			archived = append(archived, entry)
		}
	}
	return archived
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

func addAcceptedSkip(submission *models.EvidenceSubmission, file models.EvidenceFileRef) {
	when := "date unavailable in the saved record"
	if file.AcceptedAt != nil {
		when = file.AcceptedAt.Format(time.RFC3339)
	}
	submission.Uploads = append(submission.Uploads, uploadResult(file, "skipped", "already accepted "+when))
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

type previousSubmission struct {
	files       []models.EvidenceFileRef
	outcomes    map[string]models.EvidenceUpload
	pdfSources  map[string]models.EvidenceUpload
	submittedAt *time.Time
}

func (s *SubmissionService) previousUploads(req *SubmitRequest) (previousSubmission, error) {
	result := previousSubmission{outcomes: map[string]models.EvidenceUpload{}, pdfSources: map[string]models.EvidenceUpload{}}
	previous, err := s.storage.LoadSubmission(req.TaskRef, req.Window)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return result, err
	}
	if previous != nil {
		if previous.Status == "submitting" {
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
		result.addOutcomes(previous.Uploads)
	}
	history, err := s.storage.LoadSubmissionHistory(req.TaskRef, req.Window)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return result, err
	}
	if history == nil {
		return result, nil
	}
	for _, entry := range history.Entries {
		result.addOutcomes(entry.Uploads)
	}
	if req.ArchiveAccepted {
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
	}
	return result, nil
}

func (s *previousSubmission) addOutcomes(uploads []models.EvidenceUpload) {
	for _, upload := range uploads {
		if _, seen := s.outcomes[upload.Filename]; !seen && (upload.Status == "unknown" || upload.Status == "accepted") {
			s.outcomes[upload.Filename] = upload
		}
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

func (s *SubmissionService) preferAcceptedPDFs(req *SubmitRequest, resp *SubmitResponse, candidates, files []models.EvidenceFileRef, previous previousSubmission) []models.EvidenceFileRef {
	candidates = slices.DeleteFunc(candidates, func(file models.EvidenceFileRef) bool {
		return req.ArchiveAccepted && strings.EqualFold(filepath.Ext(file.Filename), ".md") &&
			slices.ContainsFunc(previous.files, func(pdf models.EvidenceFileRef) bool { return matchingPDF(file, pdf) })
	})
	for _, file := range files {
		if slices.ContainsFunc(candidates, func(candidate models.EvidenceFileRef) bool { return candidate.Filename == file.Filename }) {
			continue
		}
		reason := "PDF version preferred"
		pdfOnDisk := slices.ContainsFunc(files, func(pdf models.EvidenceFileRef) bool {
			return matchingPDF(file, pdf) && findAccepted(previous.files, pdf) < 0
		})
		if prior := previous.pdfSources[file.Filename]; prior.SHA256 != "" && prior.SHA256 != file.ChecksumSHA256 &&
			!pdfOnDisk && slices.ContainsFunc(previous.files, func(pdf models.EvidenceFileRef) bool { return matchingPDF(file, pdf) }) {
			reason += "; the source changed and the accepted PDF did not"
		}
		resp.Submission.Uploads = append(resp.Submission.Uploads, uploadResult(file, "not_sent", reason))
	}
	return candidates
}

func matchingPDF(source, pdf models.EvidenceFileRef) bool {
	return strings.EqualFold(filepath.Ext(pdf.Filename), ".pdf") &&
		strings.TrimSuffix(source.Filename, filepath.Ext(source.Filename)) == strings.TrimSuffix(pdf.Filename, filepath.Ext(pdf.Filename))
}

func uploadResult(file models.EvidenceFileRef, status, reason string) models.EvidenceUpload {
	return models.EvidenceUpload{Filename: file.Filename, SHA256: file.ChecksumSHA256, Status: status, Reason: reason}
}

func (s *SubmissionService) finishUpload(resp *SubmitResponse, status string, failure, archiveFailure error) (*SubmitResponse, error) {
	submission := resp.Submission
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
		SubmissionID: submission.SubmissionID, Status: outcome, Message: historyMessage, ReceivedAt: now,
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

func (s *SubmissionService) validateUploadFilename(filename string) error {
	if validator, ok := s.submitter.(interfaces.EvidenceUploadValidator); ok {
		return validator.ValidateUploadFilename(filename)
	}
	if s.tugboatClient != nil {
		return tugboat.ValidateFileType(filename)
	}
	return nil
}

func (s *SubmissionService) uploadFile(ctx context.Context, submission *models.EvidenceSubmission, taskID string, file models.EvidenceFileRef) error {
	path := filepath.Join(s.storage.GetBaseDir(), file.RelativePath)
	collectorURL := s.collectorURLs[submission.TaskRef]
	contentType := s.getContentType(file.Filename)
	collected := time.Now()
	if s.submitter != nil {
		root, relative, _, err := naming.OpenDataPath(s.storage.GetBaseDir(), file.RelativePath)
		if err != nil {
			return err
		}
		defer func() {
			_ = root.Close() // #nosec G104 -- Closing the read root cannot change the collector outcome.
		}()
		reader, err := root.Open(relative)
		if err != nil {
			return err
		}
		defer func() {
			_ = reader.Close() // #nosec G104 -- Closing the read-only file must not turn accepted evidence into a retry.
		}()
		return s.submitter.SubmitEvidence(ctx, taskID, reader, interfaces.SubmissionMetadata{
			CollectedDate: collected.Format(time.DateOnly), Filename: filepath.Base(file.Filename), ContentType: contentType,
			Window: submission.Window, CollectorURL: collectorURL, Notes: submission.Notes,
		})
	}
	if collectorURL == "" {
		return fmt.Errorf("collector URL not configured for task %s; run grctool evidence setup", submission.TaskRef)
	}
	_, err := s.tugboatClient.SubmitEvidence(ctx, &tugboat.SubmitEvidenceRequest{
		CollectorURL: collectorURL, FilePath: path, CollectedDate: collected, ContentType: contentType,
	})
	return err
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
