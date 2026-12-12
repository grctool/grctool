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

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/markdown"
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
	filePath, duplicate := ds.placeDocument(docType, filename)
	if err := os.MkdirAll(filepath.Dir(filePath), 0755); err != nil {
		return fmt.Errorf("failed to create %s directory: %w", docType, err)
	}

	// Format markdown content if it's a markdown file
	if strings.HasSuffix(filename, ".md") {
		content = ds.mdFormatter.FormatDocument(content)
	}

	var previous []byte
	if existing, err := os.ReadFile(filePath); err == nil {
		previous = existing
	}

	// Write the document to file
	if err := os.WriteFile(filePath, []byte(content), 0644); err != nil {
		return fmt.Errorf("failed to write document to %s: %w", filePath, err)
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
	body, err := os.ReadFile(duplicate)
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
	if err := os.MkdirAll(documentsDir, 0755); err != nil {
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
