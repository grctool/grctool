// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package services

import (
	"bytes"
	_ "embed"
	"fmt"
	"path/filepath"
	"text/template"
	"time"

	"github.com/grctool/grctool/internal/config"
)

// Embed all documentation templates
//
//go:embed templates/directory-structure.tmpl
var directoryStructureTemplate string

//go:embed templates/evidence-workflow.tmpl
var evidenceWorkflowTemplate string

//go:embed templates/tool-capabilities.tmpl
var toolCapabilitiesTemplate string

//go:embed templates/status-commands.tmpl
var statusCommandsTemplate string

//go:embed templates/submission-process.tmpl
var submissionProcessTemplate string

//go:embed templates/bulk-operations.tmpl
var bulkOperationsTemplate string

// TemplateData holds data for template rendering
type TemplateData struct {
	Timestamp string
	Version   string
	DataDir   string
	Config    *config.Config
}

// RenderAgentDocs renders the guide templates. It does not write them.
func RenderAgentDocs(cfg *config.Config, version string) (map[string][]byte, error) {
	dataDir := cfg.Storage.DataDir
	if dataDir == "" {
		dataDir = "./data"
	}
	data := TemplateData{
		Timestamp: time.Now().Format("2006-01-02 15:04:05 MST"),
		Version:   version,
		DataDir:   dataDir,
		Config:    cfg,
	}
	generators := []struct {
		filename     string
		templateText string
	}{
		{"directory-structure.md", directoryStructureTemplate},
		{"evidence-workflow.md", evidenceWorkflowTemplate},
		{"tool-capabilities.md", toolCapabilitiesTemplate},
		{"status-commands.md", statusCommandsTemplate},
		{"submission-process.md", submissionProcessTemplate},
		{"bulk-operations.md", bulkOperationsTemplate},
	}
	out := make(map[string][]byte, len(generators))
	for _, gen := range generators {
		tmpl, err := template.New(gen.filename).Parse(gen.templateText)
		if err != nil {
			return nil, fmt.Errorf("failed to parse template %s: %w", gen.filename, err)
		}
		var buf bytes.Buffer
		if err := tmpl.Execute(&buf, data); err != nil {
			return nil, fmt.Errorf("failed to execute template %s: %w", gen.filename, err)
		}
		out[gen.filename] = buf.Bytes()
	}
	return out, nil
}

// GenerateAgentDocs writes the guide templates. An edited file whose digest
// no longer matches is left in place. A symbolic link is not written.
func GenerateAgentDocs(cfg *config.Config, version string) error {
	bodies, err := RenderAgentDocs(cfg, version)
	if err != nil {
		return err
	}
	dir := filepath.Join(".grctool", "docs")
	names := make([]string, 0, len(bodies))
	for _, name := range AgentGuideNames {
		if _, ok := bodies[name]; ok {
			names = append(names, name)
		}
	}
	plans, err := PlanGuides(dir, names, false)
	if err != nil {
		return err
	}
	return ApplyGuides(dir, plans, bodies)
}
