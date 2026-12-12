// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/models"
)

// Tool is one GitHub evidence tool.
type Tool struct {
	client      *Client
	name        string
	description string
	properties  map[string]any
	required    []string
	cached      bool // the command has a use_cache parameter
	run         func(*session, params) (*report, error)
}

// Tools returns every GitHub tool.
func Tools(client *Client) []*Tool {
	tools := []*Tool{
		permissionsTool(), deploymentTool(), securityTool(), workflowTool(), reviewTool(),
		searchTool("github-searcher"),
		// Schedules and configurations from v0.0.5 may name this one.
		searchTool("github-enhanced"),
	}
	for _, tool := range tools {
		tool.client = client
		tool.properties["repository"] = property("string", "Repository in the form owner/repo. Default: evidence.tools.github.repository")
		if tool.cached {
			tool.properties["use_cache"] = withDefault(property("boolean", "Use GitHub answers kept for up to 30 minutes"), true)
		}
	}
	return tools
}

// Name returns the tool name.
func (t *Tool) Name() string { return t.name }

// Description returns what the tool does.
func (t *Tool) Description() string { return t.description }

// Category groups the tool in listings.
func (t *Tool) Category() string { return "github" }

// Version returns the tool version.
func (t *Tool) Version() string { return "2.0.0" }

// GetClaudeToolDefinition returns the tool definition for an agent.
func (t *Tool) GetClaudeToolDefinition() models.ClaudeTool {
	required := t.required
	if required == nil {
		required = []string{}
	}
	return models.ClaudeTool{Name: t.name, Description: t.description, InputSchema: map[string]any{
		"type": "object", "properties": t.properties, "required": required,
	}}
}

// Execute reads GitHub and returns the report. A failed read is an error, so
// it never ends as evidence.
func (t *Tool) Execute(ctx context.Context, raw map[string]any) (string, *models.EvidenceSource, error) {
	given := params(raw)
	useCache := false
	if t.cached {
		var err error
		if useCache, err = given.boolean("use_cache", true); err != nil {
			return "", nil, err
		}
	}
	repository, err := given.text("repository", "")
	if err != nil {
		return "", nil, err
	}
	s, err := t.client.open(ctx, repository, useCache)
	if err != nil {
		return "", nil, fmt.Errorf("%s: %w", t.name, err)
	}
	result, err := t.run(s, given)
	if err != nil {
		return "", nil, fmt.Errorf("%s: %s: %w", t.name, s.repository(), err)
	}
	content := result.render(s)
	metadata := map[string]any{
		"repository":        s.repository(),
		"read_at":           s.oldest.UTC().Format(time.RFC3339),
		"cache_used":        s.cached,
		"sections_readable": result.sections - len(result.unread),
		"sections_total":    result.sections,
		"not_readable":      slices.Clone(result.unread),
		"duration_ms":       time.Since(s.started).Milliseconds(),
	}
	for key, value := range result.facts {
		metadata[key] = value
	}
	// Relevance is the share of what the tool asked for that GitHub let it read.
	relevance := 1.0
	if result.sections > 0 {
		relevance = float64(result.sections-len(result.unread)) / float64(result.sections)
	}
	return content, &models.EvidenceSource{
		Type: t.name, Resource: result.title + ": " + s.repository(), Content: content,
		Relevance: relevance, ExtractedAt: s.oldest, Metadata: metadata,
	}, nil
}

// params are the parameters of one run.
type params map[string]any

func (p params) text(key, fallback string) (string, error) {
	value, ok := p[key]
	if !ok || value == nil || value == "" {
		return fallback, nil
	}
	text, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("%s must be text", key)
	}
	return text, nil
}

func (p params) choice(key, fallback string, allowed ...string) (string, error) {
	text, err := p.text(key, fallback)
	if err == nil && !slices.Contains(allowed, text) {
		err = fmt.Errorf("%s must be one of %s", key, strings.Join(allowed, ", "))
	}
	return text, err
}

func (p params) boolean(key string, fallback bool) (bool, error) {
	switch value := p[key].(type) {
	case nil:
		return fallback, nil
	case bool:
		return value, nil
	case string:
		if parsed, err := strconv.ParseBool(value); err == nil {
			return parsed, nil
		}
	}
	return false, fmt.Errorf("%s must be true or false", key)
}

func (p params) number(key string, fallback, smallest, largest int) (int, error) {
	number := fallback
	switch value := p[key].(type) {
	case nil:
	case int:
		number = value
	case float64:
		if value != float64(int(value)) {
			return 0, fmt.Errorf("%s must be a whole number", key)
		}
		number = int(value)
	default:
		return 0, fmt.Errorf("%s must be a whole number", key)
	}
	if number < smallest || number > largest {
		return 0, fmt.Errorf("%s must be between %d and %d", key, smallest, largest)
	}
	return number, nil
}

func (p params) list(key string) ([]string, error) {
	var list []string
	switch value := p[key].(type) {
	case nil:
	case []string:
		list = value
	case []any:
		for _, item := range value {
			text, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("%s must be a list of texts", key)
			}
			list = append(list, text)
		}
	default:
		return nil, fmt.Errorf("%s must be a list", key)
	}
	return list, nil
}

func property(kind, description string) map[string]any {
	return map[string]any{"type": kind, "description": description}
}

func withDefault(p map[string]any, value any) map[string]any {
	p["default"] = value
	return p
}

func choiceProperty(description, fallback string, allowed ...string) map[string]any {
	p := withDefault(property("string", description), fallback)
	p["enum"] = allowed
	return p
}

func listProperty(description string) map[string]any {
	p := property("array", description)
	p["items"] = map[string]any{"type": "string"}
	return p
}

func formatProperty() map[string]any {
	return choiceProperty("detailed: everything that was read; matrix: tables only; summary: counts only", "detailed", "detailed", "matrix", "summary")
}

// report is the evidence a tool returns.
type report struct {
	title    string
	body     strings.Builder
	sections int      // what the tool asked GitHub for
	unread   []string // what GitHub refused
	facts    map[string]any
}

func newReport(title string) *report { return &report{title: title, facts: map[string]any{}} }

// readable tells whether a read succeeded. A refusal is kept for the report. Any
// other failure is returned, and must end the tool.
func (r *report) readable(what string, err error) (bool, error) {
	r.sections++
	if err == nil {
		return true, nil
	}
	refused, ok := refusal(err)
	if !ok {
		return false, fmt.Errorf("%s: %w", what, err)
	}
	r.unread = append(r.unread, fmt.Sprintf("%s: %v", what, refused))
	return false, nil
}

// count is a number for the metadata. It is null unless everything that it
// counts was read.
func count(number int, complete bool) any {
	if !complete {
		return nil
	}
	return number
}

func (r *report) line(format string, args ...any) { fmt.Fprintf(&r.body, format+"\n", args...) }

func (r *report) heading(text string) { fmt.Fprintf(&r.body, "\n## %s\n\n", text) }

// table writes a table, or the text for none when there are no rows.
func (r *report) table(none string, header []string, rows [][]string) {
	if len(rows) == 0 {
		r.line("%s", none)
		return
	}
	writeRow := func(cells []string) {
		for i := range cells {
			cells[i] = cell(cells[i])
		}
		r.line("| %s |", strings.Join(cells, " | "))
	}
	writeRow(slices.Clone(header))
	r.line("|%s", strings.Repeat("---|", len(header)))
	for _, row := range rows {
		writeRow(slices.Clone(row))
	}
}

const notReadable = "NOT READABLE with this token. This is not a finding that there are none; see \"Not readable\"."

func (r *report) render(s *session) string {
	var out strings.Builder
	fmt.Fprintf(&out, "# %s\n\nRepository: %s\nRead from GitHub: %s\n", r.title, s.repository(), s.oldest.UTC().Format(time.RFC3339))
	if s.cached {
		out.WriteString("Some answers came from the 30 minute cache. The time above is that of the oldest one.\n")
	}
	if len(r.unread) > 0 {
		out.WriteString("\n## Not readable\n\nGitHub refused to show the following. This report is incomplete without it.\n")
		if slices.ContainsFunc(r.unread, func(item string) bool { return strings.Contains(item, "GitHub answered 404") }) {
			out.WriteString("GitHub answers 404 both for what does not exist and for what the token may not see.\n")
		}
		out.WriteString("\n")
		for _, item := range r.unread {
			fmt.Fprintf(&out, "- %s\n", oneLine(item))
		}
	}
	out.WriteString(r.body.String())
	return out.String()
}

// cell makes text safe inside a Markdown table.
func cell(text string) string {
	text = strings.ReplaceAll(oneLine(text), "|", `\|`)
	if text == "" {
		return "-"
	}
	return text
}

func yesNo(value bool) string {
	if value {
		return "yes"
	}
	return "no"
}

func joined(list []string, none string) string {
	if len(list) == 0 {
		return none
	}
	return strings.Join(list, ", ")
}

func day(at time.Time) string {
	if at.IsZero() {
		return "unknown"
	}
	return at.UTC().Format(time.DateOnly)
}
