// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package gdrive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/filelock"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/naming"
)

// SyncScope defines include/exclude filters for selective sync.
// Per FEAT-002 US-5, operators can control which entities are synced to Drive.
type SyncScope struct {
	// Policies scope
	Policies EntityScope `json:"policies" yaml:"policies"`
	// Controls scope
	Controls EntityScope `json:"controls" yaml:"controls"`
	// EvidenceTasks scope
	EvidenceTasks EntityScope `json:"evidence_tasks" yaml:"evidence_tasks"`
}

// EntityScope defines include/exclude patterns for a single entity type.
type EntityScope struct {
	// Enabled controls whether this entity type is synced at all.
	Enabled bool `json:"enabled" yaml:"enabled"`
	// Include patterns (glob-style on reference ID). Empty means include all (when enabled).
	Include []string `json:"include,omitempty" yaml:"include,omitempty"`
	// Exclude patterns (glob-style on reference ID). Applied after include.
	Exclude []string `json:"exclude,omitempty" yaml:"exclude,omitempty"`
	// TagsInclude filters to entities with at least one of these tags. Empty means no tag filter.
	TagsInclude []string `json:"tags_include,omitempty" yaml:"tags_include,omitempty"`
	// TagsExclude excludes entities with any of these tags.
	TagsExclude     []string `json:"tags_exclude,omitempty" yaml:"tags_exclude,omitempty"`
	StatusesExclude []string `json:"statuses_exclude,omitempty" yaml:"statuses_exclude,omitempty"`
	implicitOptOut  bool
	sheetID         string
	tabID           *int64
}

// DefaultSyncScope returns the default scope where all entity types are enabled
// with no filters.
func DefaultSyncScope() SyncScope {
	return SyncScope{
		Policies:      EntityScope{Enabled: true},
		Controls:      EntityScope{Enabled: true},
		EvidenceTasks: EntityScope{Enabled: true},
	}
}

// PolicyInScope returns true if the given policy passes the scope filters.
func (s *SyncScope) PolicyInScope(policy *domain.Policy) bool {
	if !s.Policies.Enabled {
		return false
	}
	tags := tagNames(policy.Tags)
	return s.Policies.matches(policy.ReferenceID, tags) &&
		!hasAnyTag([]string{policy.Status, policy.LifecycleState}, s.Policies.StatusesExclude)
}

// ControlInScope returns true if the given control passes the scope filters.
func (s *SyncScope) ControlInScope(control *domain.Control) bool {
	if !s.Controls.Enabled {
		return false
	}
	tags := tagNames(control.Tags)
	return s.Controls.matches(control.ReferenceID, tags) && !hasAnyTag([]string{control.Status}, s.Controls.StatusesExclude)
}

// EvidenceTaskInScope returns true if the given task passes the scope filters.
func (s *SyncScope) EvidenceTaskInScope(task *domain.EvidenceTask) bool {
	if !s.EvidenceTasks.Enabled {
		return false
	}
	tags := tagNames(task.Tags)
	return s.EvidenceTasks.matches(task.ReferenceID, tags) && !hasAnyTag([]string{task.Status}, s.EvidenceTasks.StatusesExclude)
}

// matches checks if a reference ID and tag set pass the include/exclude filters.
func (es *EntityScope) matches(refID string, tags []string) bool {
	// Include filter: if patterns are specified, refID must match at least one.
	if len(es.Include) > 0 {
		if !matchesAnyPattern(refID, es.Include) {
			return false
		}
	}

	// Exclude filter: if refID matches any exclude pattern, reject.
	if len(es.Exclude) > 0 {
		if matchesAnyPattern(refID, es.Exclude) {
			return false
		}
	}

	// Tag include: entity must have at least one of the specified tags.
	if len(es.TagsInclude) > 0 {
		if !hasAnyTag(tags, es.TagsInclude) {
			return false
		}
	}

	// Tag exclude: entity must not have any of the specified tags.
	if len(es.TagsExclude) > 0 {
		if hasAnyTag(tags, es.TagsExclude) {
			return false
		}
	}

	return true
}

// ValidatePatterns checks that all Include and Exclude glob patterns in the
// EntityScope are valid filepath.Match patterns. Returns an error describing
// the first invalid pattern found, or nil if all patterns are valid.
func (es *EntityScope) ValidatePatterns() error {
	for _, p := range es.Include {
		if _, err := filepath.Match(p, ""); err != nil {
			return fmt.Errorf("invalid include pattern %q: %w", p, err)
		}
	}
	for _, p := range es.Exclude {
		if _, err := filepath.Match(p, ""); err != nil {
			return fmt.Errorf("invalid exclude pattern %q: %w", p, err)
		}
	}
	return nil
}

// ValidatePatterns checks all glob patterns across all entity scopes.
// Returns an error describing the first invalid pattern found.
func (s *SyncScope) ValidatePatterns() error {
	for name, es := range map[string]*EntityScope{
		"policies":       &s.Policies,
		"controls":       &s.Controls,
		"evidence_tasks": &s.EvidenceTasks,
	} {
		if err := es.ValidatePatterns(); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}

// matchesAnyPattern checks if s matches any of the given glob patterns.
// Patterns are assumed to be pre-validated via ValidatePatterns.
func matchesAnyPattern(s string, patterns []string) bool {
	for _, p := range patterns {
		if matched, _ := filepath.Match(p, s); matched {
			return true
		}
	}
	return false
}

// hasAnyTag checks if any tag in entityTags appears in filterTags (case-insensitive).
func hasAnyTag(entityTags, filterTags []string) bool {
	for _, et := range entityTags {
		for _, ft := range filterTags {
			if strings.EqualFold(et, ft) {
				return true
			}
		}
	}
	return false
}

// tagNames extracts tag name strings from domain.Tag slices.
func tagNames(tags []domain.Tag) []string {
	names := make([]string, len(tags))
	for i, t := range tags {
		names[i] = t.Name
	}
	return names
}

// ScopeFromSettings reads the flat provider settings used by the CLI.
func ScopeFromSettings(settings map[string]string) (SyncScope, error) {
	var scope SyncScope
	for _, group := range []struct {
		name  string
		rules *EntityScope
	}{{"policies", &scope.Policies}, {"controls", &scope.Controls}, {"evidence_tasks", &scope.EvidenceTasks}} {
		prefix := "scope_" + group.name + "_"
		group.rules.Include = splitSetting(settings[prefix+"include"])
		group.rules.TagsInclude = splitSetting(settings[prefix+"tags_include"])
		group.rules.Enabled = len(group.rules.Include) > 0 || len(group.rules.TagsInclude) > 0
		if raw := strings.TrimSpace(settings[prefix+"enabled"]); raw != "" {
			enabled, err := strconv.ParseBool(raw)
			if err != nil {
				return scope, fmt.Errorf("%s: expected true or false", prefix+"enabled")
			}
			group.rules.Enabled = enabled
		} else {
			group.rules.implicitOptOut = !group.rules.Enabled
		}
		group.rules.Exclude = splitSetting(settings[prefix+"exclude"])
		group.rules.TagsExclude = splitSetting(settings[prefix+"tags_exclude"])
		group.rules.StatusesExclude = splitSetting(settings[prefix+"statuses_exclude"])
		if group.name != "policies" {
			group.rules.sheetID = strings.TrimSpace(settings[prefix+"sheet_id"])
			if raw := strings.TrimSpace(settings[prefix+"tab_id"]); raw != "" {
				tabID, err := strconv.ParseInt(raw, 10, 64)
				if err != nil || tabID < 0 {
					return scope, fmt.Errorf("%s: expected a nonnegative grid ID", prefix+"tab_id")
				}
				group.rules.tabID = &tabID
			}
		}
	}
	return scope, scope.ValidatePatterns()
}

func (s SyncScope) preservesAuditorCopy(kind string) bool {
	if kind == "auditor_evidence" {
		return s.EvidenceTasks.implicitOptOut
	}
	return s.Policies.implicitOptOut
}

func splitSetting(value string) []string {
	var values []string
	for _, field := range strings.Split(value, ",") {
		if field = strings.TrimSpace(field); field != "" {
			values = append(values, field)
		}
	}
	return values
}

type auditScope struct {
	Sync    SyncScope     `json:"sync"`
	Auditor *auditorScope `json:"auditor,omitempty"`
}

type auditorScope struct {
	Exclude  []string `json:"exclude,omitempty"`
	Statuses []string `json:"exclude_statuses,omitempty"`
	Tags     []string `json:"exclude_tags,omitempty"`
}

func (s *auditorScope) excludes(policy *domain.Policy) bool {
	return s != nil && (matchesAnyPattern(policy.ReferenceID, s.Exclude) ||
		hasAnyTag([]string{policy.Status, policy.LifecycleState}, s.Statuses) ||
		hasAnyTag(tagNames(policy.Tags), s.Tags))
}

// ConfigureScopeAudit records the destination for the scope used on each run.
func (p *GDriveSyncProvider) ConfigureScopeAudit(dataDir string, cfg AuditorConfig) {
	p.scopeAuditPath = filepath.Join(dataDir, ".sync", "state", "gdrive-scope.json")
	p.auditorScope = nil
	if cfg.Enabled {
		p.auditorScope = &auditorScope{Exclude: cfg.Exclude, Statuses: cfg.ExcludeStatuses, Tags: cfg.ExcludeTags}
	}
}

// PrepareSync audits scope changes before any provider I/O.
func (p *GDriveSyncProvider) PrepareSync(ctx context.Context) error {
	if p.scopeAuditPath == "" {
		return nil
	}
	path := p.scopeAuditPath
	dataDir := filepath.Dir(filepath.Dir(filepath.Dir(path)))
	for _, name := range []string{path, path + ".lock"} {
		if err := naming.CheckDataPath(dataDir, name); err != nil {
			return err
		}
	}
	return filelock.With(path+".lock", filelock.DefaultTimeout, func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		var previous *auditScope
		if err := readJSON(path, &previous); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("read Google Drive scope: %w", err)
		}
		current := &auditScope{Sync: p.Scope(), Auditor: p.auditorScope}
		before, _ := json.Marshal(previous)
		after, _ := json.Marshal(current)
		if bytes.Equal(before, after) {
			return nil
		}
		if current.Sync.Policies.implicitOptOut || current.Sync.Controls.implicitOptOut || current.Sync.EvidenceTasks.implicitOptOut {
			p.logger.Warn("Drive sync now requires opt-in; enable each type with scope_<type>_enabled or an include filter. Existing copies are kept for types without an explicit setting.",
				logger.String("component", "gdrive"))
		}
		if err := writeJSON(path, current); err != nil {
			return fmt.Errorf("save Google Drive scope: %w", err)
		}
		p.recordAudit("scope", "gdrive", "", "scope_changed", "", "", "")
		p.auditLog[len(p.auditLog)-1].Details = string(before) + " -> " + string(after)
		return nil
	})
}
