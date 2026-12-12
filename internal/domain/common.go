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

package domain

import (
	"encoding/json"
	"time"
)

// Person represents a user in the system
type Person struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Email      string     `json:"email"`
	Role       string     `json:"role,omitempty"`
	AssignedAt *time.Time `json:"assigned_at,omitempty"`
}

// Tag represents a tag that can be applied to various entities
type Tag struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color,omitempty"`
}

// UnmarshalJSON implements custom unmarshaling for Tag to support both string and object formats
func (t *Tag) UnmarshalJSON(data []byte) error {
	// Try to unmarshal as a string first (for local JSON files)
	var str string
	if err := json.Unmarshal(data, &str); err == nil {
		t.Name = str
		t.ID = ""
		t.Color = ""
		return nil
	}

	// If string unmarshaling fails, try as structured object (for API data)
	type tagAlias Tag // Prevent infinite recursion
	var alias tagAlias
	if err := json.Unmarshal(data, &alias); err != nil {
		return err
	}

	*t = Tag(alias)
	return nil
}

// FrameworkCode represents a compliance framework code
type FrameworkCode struct {
	ID        string `json:"id"`
	Code      string `json:"code"`
	Framework string `json:"framework"`
	Name      string `json:"name"`
}

// OrgScope represents the organizational scope for compliance items
type OrgScope struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Type        string `json:"type"`
}

// AuditProject represents an audit project
type AuditProject struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Status      string    `json:"status"`
	StartDate   time.Time `json:"start_date"`
	EndDate     time.Time `json:"end_date"`
	Description string    `json:"description"`
}

// JiraIssue represents a Jira issue
type JiraIssue struct {
	ID        string    `json:"id"`
	Key       string    `json:"key"`
	Summary   string    `json:"summary"`
	Status    string    `json:"status"`
	Priority  string    `json:"priority"`
	IssueType string    `json:"issue_type"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Assignee  string    `json:"assignee"`
	Reporter  string    `json:"reporter"`
}

// legacyConflictProvider is the sentinel provider key a bare legacy
// ConflictState value migrates under, since it predates per-provider
// conflict tracking and cannot be attributed to a specific provider.
const legacyConflictProvider = "unknown"

// SyncMetadata tracks multi-provider synchronization state for an entity.
type SyncMetadata struct {
	RemotePresence map[string]string `json:"remote_presence,omitempty"`
	// LastSyncTime records when each provider last synced this entity.
	// Key: provider name (e.g., "tugboat", "accountablehq", "gdrive")
	LastSyncTime map[string]time.Time `json:"last_sync_time,omitempty"`

	// ContentHash stores a content hash per provider for change detection.
	ContentHash map[string]string `json:"content_hash,omitempty"`

	// ConflictState is a legacy, single-value conflict field retained for
	// backward-compatible reads of documents written before per-provider
	// conflict tracking (FEAT-012 G7). New code should read ConflictStates
	// and HasConflict instead.
	// Values: "" (none), "local_modified", "remote_modified", "both_modified", "resolved"
	ConflictState string `json:"conflict_state,omitempty"`

	// ConflictStates tracks whether this entity has unresolved conflicts,
	// keyed by provider name so a conflict can be traced to the provider it
	// came from. Values: "" (none), "local_modified", "remote_modified",
	// "both_modified", "resolved".
	ConflictStates map[string]string `json:"conflict_states,omitempty"`

	// RemoteVersion and RemoteModified are what each provider reported for its
	// copy at the last import or export.
	RemoteVersion  map[string]string    `json:"remote_version,omitempty"`
	RemoteModified map[string]time.Time `json:"remote_modified,omitempty"`

	// Derived marks, by JSON name, the fields whose value grctool worked out
	// itself, with a hash of that value. A value without a mark that fits it was
	// given. See Derive.
	Derived map[string]string `json:"derived,omitempty"`
}

// UnmarshalJSON decodes SyncMetadata, migrating a bare legacy ConflictState
// value into ConflictStates under a sentinel provider key when the document
// predates per-provider conflict tracking (FEAT-012 G7).
func (s *SyncMetadata) UnmarshalJSON(data []byte) error {
	type syncMetadataAlias SyncMetadata // avoid infinite recursion
	var alias syncMetadataAlias
	if err := json.Unmarshal(data, &alias); err != nil {
		return err
	}
	*s = SyncMetadata(alias)
	if len(s.ConflictStates) == 0 && s.ConflictState != "" {
		s.ConflictStates = map[string]string{legacyConflictProvider: s.ConflictState}
	}
	return nil
}

// HasConflict reports whether any provider has an unresolved conflict.
func (s *SyncMetadata) HasConflict() bool {
	if s == nil {
		return false
	}
	for _, state := range s.ConflictStates {
		if state != "" && state != "resolved" {
			return true
		}
	}
	return false
}

// Relationship represents relationships between domain entities
type Relationship struct {
	SourceType string `json:"source_type"` // policy, control, evidence_task
	SourceID   string `json:"source_id"`
	TargetType string `json:"target_type"` // policy, control, evidence_task
	TargetID   string `json:"target_id"`
	Type       string `json:"type"` // implements, verifies, requires, etc.
}
