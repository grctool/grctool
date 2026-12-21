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

package tugboat

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/grctool/grctool/internal/interfaces"
	"github.com/grctool/grctool/internal/logger"
)

// SubmitEvidenceRequest represents a request to submit evidence via Custom Evidence Integration API
type SubmitEvidenceRequest struct {
	CollectorURL  string    // Full collector URL (e.g., https://openapi.tugboatlogic.com/api/v0/evidence/collector/805/)
	FilePath      string    // Path to the evidence file to upload
	CollectedDate time.Time // Date the evidence was collected
	ContentType   string    // MIME type of the file (e.g., "text/csv", "application/json")
}

// SubmitEvidenceResponse represents the response from submitting evidence
type SubmitEvidenceResponse struct {
	Success    bool      `json:"success"`
	ID         string    `json:"id,omitempty"`
	Status     string    `json:"status,omitempty"`
	Message    string    `json:"message,omitempty"`
	ReceivedAt time.Time `json:"received_at"`
}

// SubmitEvidence submits evidence using the Tugboat Logic Custom Evidence Integration API
// Uses HTTP Basic Auth + X-API-KEY header with multipart/form-data upload
// API Documentation: https://support.tugboatlogic.com/hc/en-us/articles/360049620392
func (c *Client) SubmitEvidence(ctx context.Context, req *SubmitEvidenceRequest) (*SubmitEvidenceResponse, error) {
	// Validate request
	if req.CollectorURL == "" {
		return nil, fmt.Errorf("collector URL is required")
	}
	if req.FilePath == "" {
		return nil, fmt.Errorf("file path is required")
	}

	// Open the evidence file
	file, err := os.Open(req.FilePath)
	if err != nil {
		return nil, fmt.Errorf("failed to open file %s: %w", req.FilePath, err)
	}
	defer file.Close()

	// Get file info for validation
	fileInfo, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("failed to stat file: %w", err)
	}

	if sizeErr := validateFileSize(fileInfo.Size()); sizeErr != nil {
		return nil, sizeErr
	}

	// Create multipart form-data body
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)

	// Add collected date field (ISO8601 format: yyyy-mm-dd)
	collectedDate := req.CollectedDate.Format("2006-01-02")
	if writeErr := writer.WriteField("collected", collectedDate); writeErr != nil {
		return nil, fmt.Errorf("failed to write collected field: %w", writeErr)
	}

	// Add file field
	filename := filepath.Base(req.FilePath)
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		return nil, fmt.Errorf("failed to create form file: %w", err)
	}

	// Copy file content to multipart form
	if _, copyErr := io.Copy(part, file); copyErr != nil {
		return nil, fmt.Errorf("failed to copy file content: %w", copyErr)
	}

	// Close the multipart writer to finalize the body
	contentType := writer.FormDataContentType()
	if closeErr := writer.Close(); closeErr != nil {
		return nil, fmt.Errorf("failed to close multipart writer: %w", closeErr)
	}

	// Make request using Custom Evidence Integration API authentication
	resp, err := c.makeEvidenceRequest(ctx, "POST", req.CollectorURL, body, contentType)
	if err != nil {
		return nil, fmt.Errorf("failed to submit evidence: %w", err)
	}
	defer resp.Body.Close()

	respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, maxCollectorAnswer+1))
	answer := readCollectorAnswer(resp.StatusCode, string(respBody), readErr == nil && len(respBody) <= maxCollectorAnswer)
	clean := func(text string) string { return c.cleanAnswer(text, req.CollectorURL) }
	answer.ID, answer.Status, answer.Message = clean(answer.ID), clean(answer.Status), clean(answer.Message)
	outcome := answer.outcome()
	if outcome == collectorAccepted {
		return &SubmitEvidenceResponse{Success: true, ID: answer.ID, Status: answer.Status, Message: answer.Message, ReceivedAt: time.Now()}, nil
	}
	detail := fmt.Sprintf("HTTP %d", resp.StatusCode)
	for _, part := range []struct{ name, value string }{{"status", answer.Status}, {"id", answer.ID}, {"message", answer.Message}} {
		if part.value != "" {
			detail += fmt.Sprintf(", %s %q", part.name, part.value)
		}
	}
	if resp.StatusCode >= 300 && answer.Message == "" && len(respBody) > 0 {
		detail += ": " + clean(string(respBody))
	}
	if outcome == collectorRejected && resp.StatusCode >= 400 {
		return nil, fmt.Errorf("evidence submission failed with status %d: %s", resp.StatusCode, clean(string(respBody)))
	}
	if outcome == collectorRejected {
		return nil, fmt.Errorf("collector rejected evidence (%s)", detail)
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		detail += ", collector redirect refused"
	}
	return nil, fmt.Errorf("%w: the collector did not say clearly whether it accepted the file (%s)", interfaces.ErrUploadOutcomeUnknown, detail)
}

// cleanAnswer makes a collector's text safe to print and store: no credential
// it may have echoed, no control characters, and no more than a few lines.
func (c *Client) cleanAnswer(text, collectorURL string) string {
	secrets := []string{collectorURL, c.apiKey, c.password, c.cookieHeader, c.bearerToken}
	if c.username != "" || c.password != "" {
		secrets = append(secrets, base64.StdEncoding.EncodeToString([]byte(c.username+":"+c.password)))
	}
	if token, err := c.extractBearerToken(); err == nil {
		secrets = append(secrets, token)
	}
	if parsed, err := url.Parse(collectorURL); err == nil {
		for _, values := range parsed.Query() {
			secrets = append(secrets, values...)
		}
	}
	for _, secret := range secrets {
		for _, form := range []string{secret, url.QueryEscape(secret), base64.StdEncoding.EncodeToString([]byte(secret))} {
			// A value of a few characters is no secret, and would blank words.
			if len(secret) > 3 {
				text = strings.ReplaceAll(text, form, "[REDACTED]")
			}
		}
	}
	text = logger.SafeText(text)
	text = strings.Join(strings.FieldsFunc(text, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if runes := []rune(text); len(runes) > 500 {
		text = string(runes[:500]) + "..."
	}
	return text
}

// MaxFileSize is the most the Tugboat API takes, by its documentation.
// Uploads, downloads, and evidence validation share this limit so they
// cannot drift apart.
const MaxFileSize = 20 * 1024 * 1024

// ErrDownloadTooLarge reports that a provider response exceeded MaxFileSize.
var ErrDownloadTooLarge = errors.New("response exceeds maximum allowed size")

func validateFileSize(size int64) error {
	if size > MaxFileSize {
		return fmt.Errorf("file size %d bytes exceeds maximum allowed size of %d bytes (20MB)", size, MaxFileSize)
	}
	return nil
}

// ValidateUpload checks the type and the size of a file before it is sent.
func ValidateUpload(filename string, size int64) error {
	if err := ValidateFileType(filename); err != nil {
		return err
	}
	return validateFileSize(size)
}

// ValidateFileType validates that the file extension is supported by Tugboat
// Supported: txt, csv, odt, ods, xls, json, pdf, png, gif, jpg, jpeg
// Not supported: html, htm, js, exe, php5, pht, phtml, shtml, asa, cer, asax, swf, xap
func ValidateFileType(filename string) error {
	ext := strings.ToLower(filepath.Ext(filename))
	if ext == "" {
		return fmt.Errorf("file has no extension")
	}
	ext = ext[1:] // Remove leading dot

	// Check unsupported extensions first
	unsupported := map[string]bool{
		"html": true, "htm": true, "js": true, "exe": true,
		"php5": true, "pht": true, "phtml": true, "shtml": true,
		"asa": true, "cer": true, "asax": true, "swf": true, "xap": true,
	}
	if unsupported[ext] {
		return fmt.Errorf("file extension .%s is not supported by Tugboat", ext)
	}

	// Check supported extensions
	supported := map[string]bool{
		"txt": true, "csv": true, "odt": true, "ods": true,
		"xls": true, "xlsx": true, "doc": true, "docx": true,
		"json": true, "pdf": true, "png": true,
		"gif": true, "jpg": true, "jpeg": true, "md": true,
	}
	if !supported[ext] {
		return fmt.Errorf("file extension .%s is not in the list of supported types", ext)
	}

	return nil
}
