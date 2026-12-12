// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package submission

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/interfaces"
	"github.com/grctool/grctool/internal/models"
	"github.com/grctool/grctool/internal/naming"
	"github.com/grctool/grctool/internal/requests"
	"github.com/grctool/grctool/internal/services/validation"
	"github.com/grctool/grctool/internal/tugboat"
)

// What a run does with a file that it does not send.
const (
	reasonUnknown   = "the file may have arrived; another run, possibly on another computer, may be active; use --force only after confirming it is safe to send again"
	reasonElsewhere = "its last upload went to another collector address; use --force to send it to the one configured now"
)

// plannedFile is one eligible file and what the run does with it.
type plannedFile struct {
	models.EvidenceFileRef
	archived  bool // the copy in .submitted, not one in the window
	state     fileState
	at        time.Time // of its receipt at this address
	send      bool
	collected string // the date to send
	notice    string
}

// uploadPlan is what a run would do. The preview shows it and submit carries it
// out, so both always agree.
type uploadPlan struct {
	destination string
	files       []plannedFile
	// notSent are sources of a PDF that is sent in their place.
	notSent    []models.EvidenceUpload
	validation *models.ValidationResult
	// refused stops the run without a record of it.
	refused error
	// blocked stops the run before the first upload; the run is recorded.
	blocked error
}

// planUpload decides what is sent. It only reads. working holds the files of
// the window with their checksums; content says where to read their bytes.
func (s *SubmissionService) planUpload(req *SubmitRequest, working []models.EvidenceFileRef, previous previousSubmission, dates uploadDates,
	content func(models.EvidenceFileRef) models.EvidenceFileRef) (*uploadPlan, error) {
	plan := &uploadPlan{destination: collectorDigest(s.collectorURLs[req.TaskRef])}
	var files []models.EvidenceFileRef
	for _, file := range working {
		// The same name and bytes in two folders of the window is one file.
		if findAccepted(files, file) < 0 {
			files = append(files, file)
		}
	}
	if len(files) == 0 && len(previous.files) == 0 {
		plan.refused = fmt.Errorf("no evidence files to submit")
		return plan, nil
	}
	if plan.refused = checkUploadBasenames(files); plan.refused != nil {
		return plan, nil
	}
	s.chooseFiles(plan, req, files, previous)
	if plan.refused != nil {
		return plan, nil
	}

	checked := slices.Clone(files)
	for _, file := range plan.files {
		if file.send && file.archived {
			if plan.refused = s.checkArchivedCopy(file.EvidenceFileRef); plan.refused != nil {
				return plan, nil
			}
			checked = append(checked, file.EvidenceFileRef)
		}
	}
	if plan.refused = checkUploadBasenames(checked); plan.refused != nil {
		return plan, nil
	}
	if len(checked) > 0 && !req.SkipValidation {
		for i := range checked {
			checked[i] = content(checked[i])
		}
		result, err := s.validator.CheckEvidenceFiles(&validation.EvidenceValidationRequest{
			TaskRef: req.TaskRef, Window: req.Window, ValidationMode: req.ValidationMode,
		}, checked)
		if err != nil {
			return nil, err
		}
		if plan.validation = result; !result.ReadyForSubmission {
			return plan, nil
		}
	}
	plan.blocked = s.preflight(plan, dates)
	return plan, nil
}

// chooseFiles finds every eligible file, reads its receipts at the configured
// address and chooses what is sent.
func (s *SubmissionService) chooseFiles(plan *uploadPlan, req *SubmitRequest, files []models.EvidenceFileRef, previous previousSubmission) {
	eligible, notSent := preferPDFs(req, files, previous)
	plan.notSent = notSent
	inWindow := len(eligible)
	if req.ArchiveAccepted {
		eligible = append(eligible, archivedUploads(files, previous.files)...)
	}
	kept := filterPreferPDF(eligible)
	waiting, unsent := false, false
	for i, file := range eligible {
		if findAccepted(kept, file) < 0 {
			continue
		}
		entry := plannedFile{EvidenceFileRef: file, archived: i >= inWindow}
		entry.state, entry.at = previous.receipts.at(plan.destination, file)
		waiting = waiting || entry.state != acceptedHere
		unsent = unsent || entry.state == neverSent || entry.state == sentElsewhere
		plan.files = append(plan.files, entry)
	}
	latest := previous.receipts.latest
	if !req.Force && unsent && plan.destination != "" && latest != "" && latest != plan.destination {
		plan.refused = fmt.Errorf("the collector address configured for %s has changed since files of %s were sent. "+
			"Nothing was sent: the new address has not accepted every file. Check tugboat.collector_urls in .grctool.yaml. "+
			"If the new address is right, use --force to send the window's files there", req.TaskRef, req.Window)
		return
	}
	for i := range plan.files {
		file := &plan.files[i]
		switch {
		case !req.ArchiveAccepted && file.state == acceptedHere:
			file.send = true // a caller that keeps no archive sends each time
		case req.Force:
			// While anything waits, only that is sent. Otherwise all is sent
			// again, but for a file whose copy is not in the archive yet.
			file.send = file.state != acceptedHere || !waiting && (!file.archived || !file.ArchivePending)
		default:
			file.send = file.state == neverSent
		}
	}
	// Accepted files of earlier runs are named when nothing new is sent.
	if !req.Force && slices.ContainsFunc(plan.files, func(file plannedFile) bool { return file.send }) {
		plan.files = slices.DeleteFunc(plan.files, func(file plannedFile) bool { return file.archived && file.state == acceptedHere })
	}
}

// checkArchivedCopy makes sure that what is sent again is what was accepted.
func (s *SubmissionService) checkArchivedCopy(file models.EvidenceFileRef) error {
	sum, err := s.storage.CalculateFileChecksum(filepath.Join(s.storage.GetBaseDir(), file.RelativePath))
	if err != nil {
		return fmt.Errorf("the submitted copy of %s cannot be sent again: %w", file.Filename, err)
	}
	if file.ChecksumSHA256 != "" && sum != file.ChecksumSHA256 {
		return fmt.Errorf("the submitted copy of %s at %s is not the file that was sent. Nothing was sent. "+
			"Restore it, or move it into the window to send it as a new version", file.Filename, file.RelativePath)
	}
	return nil
}

// preflight checks the type and the date of every file before the first one is
// sent.
func (s *SubmissionService) preflight(plan *uploadPlan, dates uploadDates) error {
	var failures []error
	var undated []string
	for i := range plan.files {
		file := &plan.files[i]
		if !file.send {
			continue
		}
		if err := s.validateUpload(file.EvidenceFileRef); err != nil {
			file.notice = err.Error() + "; move it out of the window or convert it to a supported format, then retry"
			failures = append(failures, fmt.Errorf("%s: %s", file.Filename, file.notice))
			continue
		}
		if file.collected, file.notice = dates.forFile(file.EvidenceFileRef); file.collected == "" {
			undated = append(undated, file.Filename)
		}
	}
	if len(undated) > 0 {
		failures = append(failures, dates.missing(undated))
	}
	return errors.Join(failures...)
}

// uploads lists the files that are not sent, as they are recorded. When the run
// is blocked that is every file.
func (p *uploadPlan) uploads() []models.EvidenceUpload {
	uploads := slices.Clone(p.notSent)
	for _, file := range p.files {
		if !file.send || p.blocked != nil {
			uploads = append(uploads, p.unsent(file))
		}
	}
	return uploads
}

func (p *uploadPlan) unsent(file plannedFile) models.EvidenceUpload {
	switch {
	case file.send && file.collected == "" && file.notice != "":
		return uploadResult(file.EvidenceFileRef, "not_sent", file.notice)
	case file.send && file.collected == "":
		return uploadResult(file.EvidenceFileRef, "not_sent", "no collection date in the window is recorded for it")
	case file.send:
		return uploadResult(file.EvidenceFileRef, "not_sent", "another file stopped the run before anything was sent")
	case file.state == acceptedHere:
		when := "date unavailable in the saved record"
		if !file.at.IsZero() {
			when = file.at.Format(time.RFC3339)
		}
		return uploadResult(file.EvidenceFileRef, "skipped", "already accepted "+when)
	case file.state == unknownHere:
		return uploadResult(file.EvidenceFileRef, "unknown", reasonUnknown)
	}
	return uploadResult(file.EvidenceFileRef, "not_sent", reasonElsewhere)
}

// Preview is what evidence submit would do.
type Preview struct {
	TaskRef      string
	CollectorURL string
	Files        []PreviewFile           // would be sent
	Uploads      []models.EvidenceUpload // the other files, and why they are not
	Notices      []string
	Validation   *models.ValidationResult
	// Stopped is why the run would send nothing at all.
	Stopped error
}

// PreviewFile is a file that would be sent, with its date.
type PreviewFile struct {
	Filename  string
	SizeBytes int64
	Collected string
}

// Preview makes the plan that Submit carries out, from the same records, and
// writes nothing.
func (s *SubmissionService) Preview(req *SubmitRequest) (*Preview, error) {
	task, err := s.getEvidenceTask(req.TaskRef)
	if err != nil {
		return nil, fmt.Errorf("failed to get evidence task: %w", err)
	}
	input := *req
	if task.ReferenceID != "" {
		input.TaskRef = task.ReferenceID
	}
	req = &input
	working, err := s.storage.GetEvidenceFiles(req.TaskRef, req.Window)
	if err != nil {
		return nil, err
	}
	result := &Preview{TaskRef: req.TaskRef, CollectorURL: s.collectorURLs[req.TaskRef]}
	previous, err := s.previousUploads(req, true)
	if err != nil {
		return nil, err
	}
	// The run first archives what a run before it could not.
	for i := range previous.files {
		previous.files[i].ArchivePending = false
	}
	dates, err := s.uploadDates(req, previous.receipts.dates, time.Now())
	if err != nil {
		result.Stopped = err
		return result, nil
	}
	plan, err := s.planUpload(req, working, previous, dates, func(file models.EvidenceFileRef) models.EvidenceFileRef { return file })
	if err != nil {
		return nil, err
	}
	result.Validation = plan.validation
	switch {
	case plan.refused != nil:
		result.Stopped = plan.refused
		return result, nil
	case plan.validation != nil && !plan.validation.ReadyForSubmission:
		result.Stopped = validationFailure(plan.validation)
		return result, nil
	}
	result.Stopped, result.Uploads = plan.blocked, plan.uploads()
	if plan.blocked == nil {
		for _, file := range plan.files {
			if file.send {
				result.Files = append(result.Files, PreviewFile{Filename: file.Filename, SizeBytes: file.SizeBytes, Collected: file.collected})
				if file.notice != "" {
					result.Notices = append(result.Notices, file.notice)
				}
			}
		}
	}
	return result, nil
}

func validationFailure(result *models.ValidationResult) error {
	return fmt.Errorf("evidence validation failed with %d errors", result.FailedChecks)
}

// uploadDates chooses the collected date sent with each file. The platform
// files evidence by it, so a past window never gets today's date.
type uploadDates struct {
	window      string
	first, last string // the days of the window, as YYYY-MM-DD
	today       string
	given       string
	sent        map[naming.FileSum]string
	recorded    requests.CollectedTimes
}

func (s *SubmissionService) uploadDates(req *SubmitRequest, sent map[naming.FileSum]string, now time.Time) (uploadDates, error) {
	first, last, ok := requests.WindowDates(req.Window)
	if !ok {
		return uploadDates{}, fmt.Errorf("invalid window %q (valid forms: YYYY-Qn, YYYY-MM, YYYY-Hn, or YYYY)", req.Window)
	}
	dates := uploadDates{window: req.Window, first: first.Format(time.DateOnly), last: last.Format(time.DateOnly),
		today: now.Format(time.DateOnly), given: req.CollectedDate, sent: sent}
	if dates.given != "" {
		if _, err := time.Parse(time.DateOnly, dates.given); err != nil {
			return dates, fmt.Errorf("invalid --collected-date %q: expected YYYY-MM-DD", dates.given)
		}
		if !dates.inWindow(dates.given) {
			return dates, fmt.Errorf("--collected-date %s is not in the window %s (%s to %s)", dates.given, dates.window, dates.first, dates.last)
		}
		if dates.given > dates.today {
			return dates, fmt.Errorf("--collected-date %s is in the future", dates.given)
		}
	}
	var err error
	dates.recorded, err = requests.ReadCollectedTimes(s.storage.GetBaseDir(), req.TaskRef, req.Window)
	if dates.given != "" {
		// A given date needs no record. One that is readable is compared.
		err = nil
	}
	return dates, err
}

func (d uploadDates) inWindow(date string) bool { return date >= d.first && date <= d.last }

// known is the date on record for these bytes: the one they were last sent
// with, else the one from when they were collected.
func (d uploadDates) known(file models.EvidenceFileRef) string {
	if date := d.sent[sumOf(file)]; date != "" && d.inWindow(date) {
		return date
	}
	if at, ok := d.recorded.File(file.Filename, file.ChecksumSHA256); ok && d.inWindow(at.Format(time.DateOnly)) {
		return at.Format(time.DateOnly)
	}
	return ""
}

// forFile is the date to send with a file, or "" when none is known, and what
// to tell the user about it.
func (d uploadDates) forFile(file models.EvidenceFileRef) (date, notice string) {
	known := d.known(file)
	switch {
	case d.given != "" && known != "" && known != d.given:
		return d.given, fmt.Sprintf("%s: sent with collected date %s instead of %s, the date recorded for it", file.Filename, d.given, known)
	case d.given != "":
		return d.given, ""
	case known != "":
		return known, ""
	case d.inWindow(d.today):
		return d.today, ""
	}
	return "", ""
}

func (d uploadDates) missing(names []string) error {
	if d.first > d.today {
		return fmt.Errorf("the window %s starts on %s, so nothing can have been collected in it yet. Nothing was sent", d.window, d.first)
	}
	return fmt.Errorf("no collection date in %s (%s to %s) is recorded for %s. Nothing was sent. "+
		"Give the date the evidence was collected with --collected-date YYYY-MM-DD", d.window, d.first, d.last, strings.Join(names, ", "))
}

// validateUpload checks a file against what the provider takes.
func (s *SubmissionService) validateUpload(file models.EvidenceFileRef) error {
	name := filepath.Base(file.Filename)
	if validator, ok := s.submitter.(interfaces.EvidenceUploadValidator); ok {
		return validator.ValidateUpload(name, file.SizeBytes)
	}
	if s.submitter != nil {
		return nil
	}
	return tugboat.ValidateUpload(name, file.SizeBytes)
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

// archivedUploads lists the newest submitted copy of every name that is not in
// the window now. The record keeps its order when an earlier version is accepted
// again, so the time decides. A copy without one is from an earlier release.
func archivedUploads(working, accepted []models.EvidenceFileRef) []models.EvidenceFileRef {
	accepted = slices.Clone(accepted)
	slices.SortStableFunc(accepted, func(a, b models.EvidenceFileRef) int {
		return acceptedTime(a).Compare(acceptedTime(b))
	})
	var archived []models.EvidenceFileRef
	for i := len(accepted) - 1; i >= 0; i-- {
		entry := accepted[i]
		sameName := func(file models.EvidenceFileRef) bool { return file.Filename == entry.Filename }
		if !slices.ContainsFunc(working, sameName) && !slices.ContainsFunc(archived, sameName) {
			archived = append(archived, entry)
		}
	}
	slices.Reverse(archived)
	return archived
}

func acceptedTime(file models.EvidenceFileRef) time.Time {
	if file.AcceptedAt == nil {
		return time.Time{}
	}
	return *file.AcceptedAt
}

// preferPDFs leaves out the Markdown source of a PDF that is in the window or
// was accepted, and says so.
func preferPDFs(req *SubmitRequest, files []models.EvidenceFileRef, previous previousSubmission) ([]models.EvidenceFileRef, []models.EvidenceUpload) {
	chosen := slices.DeleteFunc(filterPreferPDF(files), func(file models.EvidenceFileRef) bool {
		return req.ArchiveAccepted && strings.EqualFold(filepath.Ext(file.Filename), ".md") &&
			slices.ContainsFunc(previous.files, func(pdf models.EvidenceFileRef) bool { return matchingPDF(file, pdf) })
	})
	var notSent []models.EvidenceUpload
	for _, file := range files {
		if slices.ContainsFunc(chosen, func(candidate models.EvidenceFileRef) bool { return candidate.Filename == file.Filename }) {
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
		notSent = append(notSent, uploadResult(file, "not_sent", reason))
	}
	return chosen, notSent
}
