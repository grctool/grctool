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

package services

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/markdown"
	"github.com/grctool/grctool/internal/storage"
)

// DocumentService provides shared document generation utilities
type DocumentService struct {
	baseDir     string
	mdFormatter *markdown.Formatter
	paths       config.StoragePaths // Configured paths for documents
	// legacyEvidenceMarkdown is the directory v0.0.5 and 7f36e12 wrote
	// evidence-task documents into, beside data_dir rather than under it.
	// It stays empty when the configured path is already absolute.
	legacyEvidenceMarkdown string
	cleaned                sync.Map // folders cleared of what ended commands left
}

// NewDocumentService creates a new document service
func NewDocumentService(cfg *config.Config) *DocumentService {
	configured := ""
	if cfg != nil {
		configured = cfg.Storage.Paths.EvidenceTasksMarkdown
	}
	// Apply defaults and resolve paths
	paths := cfg.Storage.Paths.WithDefaults().ResolveRelativeTo(cfg.Storage.DataDir)
	legacy := ""
	if cfg.Storage.DataDir != "" && (configured == "" || !filepath.IsAbs(configured)) {
		legacy = filepath.Join(filepath.Dir(cfg.Storage.DataDir), "docs", "evidence_tasks", "markdown")
	}

	return &DocumentService{
		baseDir:                cfg.Storage.DataDir,
		mdFormatter:            markdown.NewFormatter(markdown.DefaultConfig()),
		paths:                  paths,
		legacyEvidenceMarkdown: legacy,
	}
}

// DocumentType represents the type of document being generated
type DocumentType string

const (
	PolicyDocument         DocumentType = "policy_documents"
	ControlDocument        DocumentType = "control_documents"
	EvidenceTaskDocument   DocumentType = "evidence_task_documents"
	EvidencePromptDocument DocumentType = "evidence_prompts"
)

// getDocumentPath returns the configured path for a document type
func (ds *DocumentService) getDocumentPath(docType DocumentType) string {
	switch docType {
	case PolicyDocument:
		return ds.paths.PoliciesMarkdown
	case ControlDocument:
		return ds.paths.ControlsMarkdown
	case EvidenceTaskDocument:
		return ds.paths.EvidenceTasksMarkdown
	case EvidencePromptDocument:
		return ds.paths.EvidencePrompts
	default:
		// Fallback to old behavior if unknown type
		return filepath.Join(ds.baseDir, string(docType))
	}
}

// GenerateDocument creates a document file with the given content
func (ds *DocumentService) GenerateDocument(docType DocumentType, filename, content string) error {
	if !filepath.IsLocal(string(docType)) || filepath.Base(string(docType)) != string(docType) {
		return fmt.Errorf("invalid document type %q", docType)
	}
	if !filepath.IsLocal(filename) || filepath.Base(filename) != filename {
		return fmt.Errorf("invalid document filename %q", filename)
	}
	filePath, duplicate := ds.placeDocument(docType, filename)
	if err := os.MkdirAll(filepath.Dir(filePath), 0700); err != nil {
		return fmt.Errorf("failed to create %s directory: %w", docType, err)
	}

	if _, done := ds.cleaned.LoadOrStore(filepath.Dir(filePath), true); !done {
		storage.RemoveAbandoned(filepath.Dir(filePath))
	}

	// Format markdown content if it's a markdown file
	if strings.HasSuffix(filename, ".md") {
		content = ds.mdFormatter.FormatDocument(content)
	}

	var previous []byte
	if info, statErr := os.Lstat(filePath); statErr == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("document path %s is not a regular file", filePath)
		}
		var readErr error
		previous, readErr = os.ReadFile(filePath) // #nosec G304 -- The filename is a basename in the selected directory and must be a regular file.
		if readErr != nil {
			return fmt.Errorf("failed to read previous document %s: %w", filePath, readErr)
		}
	} else if !os.IsNotExist(statErr) {
		return fmt.Errorf("inspect document %s: %w", filePath, statErr)
	}

	// A document that already says this stays as it is.
	if previous == nil || !bytes.Equal(previous, []byte(content)) {
		if err := config.WriteNewFile(filePath, []byte(content), 0600); err != nil {
			return fmt.Errorf("failed to write document to %s: %w", filePath, err)
		}
	}
	if duplicate != "" && duplicate != filePath {
		if err := removeMatchingCopy(duplicate, filePath, previous, []byte(content)); err != nil {
			return err
		}
	}

	return nil
}

// removeMatchingCopy deletes the second evidence-task document only when its
// bytes match the previous file or the text just written. A different copy
// stays, and the warning names both paths.
func removeMatchingCopy(duplicate, kept string, previous, generated []byte) error {
	info, err := os.Lstat(duplicate)
	var body []byte
	if err == nil {
		if info.Mode().IsRegular() {
			body, err = os.ReadFile(duplicate) // #nosec G304 -- The candidate is a selected document basename and Lstat verifies a regular file.
		} else {
			err = fmt.Errorf("not a regular file")
		}
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: left %s in place; could not compare it with %s: %v\n", duplicate, kept, err)
		return nil
	}
	matchesOld := previous != nil && bytes.Equal(body, previous)
	matchesNew := bytes.Equal(body, generated)
	if matchesOld || matchesNew {
		if err := os.Remove(duplicate); err != nil {
			return fmt.Errorf("failed to remove duplicate document %s: %w", duplicate, err)
		}
		return nil
	}
	fmt.Fprintf(os.Stderr, "warning: left %s in place because it differs from %s\n", duplicate, kept)
	return nil
}

// EnsureDocumentDirectory creates the document directory if it doesn't exist
func (ds *DocumentService) EnsureDocumentDirectory(docType DocumentType) error {
	documentsDir := ds.getDocumentPath(docType)
	if err := os.MkdirAll(documentsDir, 0700); err != nil {
		return fmt.Errorf("failed to create %s directory: %w", docType, err)
	}
	return nil
}

// GetDocumentPath returns the full path for a document. An evidence-task
// file that already exists in the pre-0.1.0 location is kept there.
func (ds *DocumentService) GetDocumentPath(docType DocumentType, filename string) string {
	path, _ := ds.placeDocument(docType, filename)
	return path
}

// placeDocument chooses the one path for a file. Evidence-task documents
// that were written beside data_dir stay there. A second copy under data_dir
// is removed only when its content matches the old file or the new text.
func (ds *DocumentService) placeDocument(docType DocumentType, filename string) (string, string) {
	current := filepath.Join(ds.getDocumentPath(docType), filename)
	if docType != EvidenceTaskDocument || ds.legacyEvidenceMarkdown == "" {
		return current, ""
	}
	legacy := filepath.Join(ds.legacyEvidenceMarkdown, filename)
	if legacy == current {
		return current, ""
	}
	if _, err := os.Stat(legacy); err == nil {
		if _, err := os.Stat(current); err == nil {
			return legacy, current
		}
		return legacy, ""
	}
	return current, ""
}
