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

package sync

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/logger"
	"github.com/grctool/grctool/internal/naming"
	"gopkg.in/yaml.v3"
)

// AuditEntry records a single sync operation for compliance audit trail.
type AuditEntry struct {
	Timestamp  time.Time `json:"timestamp" yaml:"timestamp"`
	Provider   string    `json:"provider" yaml:"provider"`
	Operation  string    `json:"operation" yaml:"operation"`                     // "pull", "push", "conflict_resolved", "conflict_manual", "skipped", "error"
	Direction  string    `json:"direction,omitempty" yaml:"direction,omitempty"` // "inbound", "outbound", "bidirectional", "none"
	EntityType string    `json:"entity_type" yaml:"entity_type"`                 // "policy", "control", "evidence_task"
	EntityID   string    `json:"entity_id" yaml:"entity_id"`
	ExternalID string    `json:"external_id,omitempty" yaml:"external_id,omitempty"`
	BeforeHash string    `json:"before_hash,omitempty" yaml:"before_hash,omitempty"`
	AfterHash  string    `json:"after_hash,omitempty" yaml:"after_hash,omitempty"`
	Resolution string    `json:"resolution,omitempty" yaml:"resolution,omitempty"` // "local_wins", "remote_wins", etc.
	Actor      string    `json:"actor" yaml:"actor"`
	Details    string    `json:"details,omitempty" yaml:"details,omitempty"`
	// Operator is the person whose environment ran the sync; Actor names the
	// command or schedule.
	Operator string `json:"operator,omitempty" yaml:"operator,omitempty"`
	// Changes lists the fields this operation changed or found in conflict.
	Changes []FieldChange `json:"changes,omitempty" yaml:"changes,omitempty"`
}

// Sync directions recorded on an audit entry. DirectionInbound and
// DirectionOutbound are the values the orchestrator records when a one-way
// run suppresses the other half.
const (
	DirectionInbound       = "inbound"
	DirectionOutbound      = "outbound"
	DirectionBidirectional = "bidirectional"
	DirectionNone          = "none"
)

// DirectionForOperation maps a sync operation onto the direction data flowed.
func DirectionForOperation(operation string) string {
	switch operation {
	case "pull":
		return DirectionInbound
	case "push":
		return DirectionOutbound
	case "conflict_resolved", "conflict_manual":
		return DirectionBidirectional
	default:
		return DirectionNone
	}
}

// AuditLog records all entries from a sync run.
type AuditLog struct {
	RunID     string       `json:"run_id" yaml:"run_id"`
	StartTime time.Time    `json:"start_time" yaml:"start_time"`
	EndTime   time.Time    `json:"end_time" yaml:"end_time"`
	Actor     string       `json:"actor" yaml:"actor"`
	Providers []string     `json:"providers" yaml:"providers"`
	Entries   []AuditEntry `json:"entries" yaml:"entries"`
	Summary   AuditSummary `json:"summary" yaml:"summary"`
	Operator  string       `json:"operator,omitempty" yaml:"operator,omitempty"`

	reserved bool // this run owns its file name
}

// AuditSummary provides counts for the sync run.
type AuditSummary struct {
	TotalOperations   int `json:"total_operations" yaml:"total_operations"`
	Pulls             int `json:"pulls" yaml:"pulls"`
	Pushes            int `json:"pushes" yaml:"pushes"`
	ConflictsResolved int `json:"conflicts_resolved" yaml:"conflicts_resolved"`
	ConflictsManual   int `json:"conflicts_manual" yaml:"conflicts_manual"`
	Errors            int `json:"errors" yaml:"errors"`
}

// AuditTrail manages append-only audit logs for sync operations.
type AuditTrail struct {
	baseDir string
	dataDir string
	logger  logger.Logger
}

// NewAuditTrail creates an audit trail writer.
func NewAuditTrail(baseDir string, log logger.Logger) *AuditTrail {
	return &AuditTrail{
		baseDir: baseDir,
		dataDir: baseDir,
		logger:  log,
	}
}

// NewDataAuditTrail keeps logs below the workspace's selected audit folder.
func NewDataAuditTrail(dataDir, baseDir string, log logger.Logger) *AuditTrail {
	return &AuditTrail{baseDir: baseDir, dataDir: dataDir, logger: log}
}

func (a *AuditTrail) warn(msg string, fields ...logger.Field) {
	if a == nil || a.logger == nil {
		return
	}
	a.logger.Warn(msg, fields...)
}

// NewAuditLog starts a new audit log for a sync run.
func (a *AuditTrail) NewAuditLog(actor string, providers []string) *AuditLog {
	now := time.Now()
	runID := now.Format("20060102-150405")
	return &AuditLog{
		RunID:     runID,
		StartTime: now,
		Actor:     actor,
		Operator:  DefaultActor(),
		Providers: providers,
		Entries:   []AuditEntry{},
	}
}

// RecordPull records a pull operation.
func (l *AuditLog) RecordPull(provider, entityType, entityID, beforeHash, afterHash string) {
	l.Entries = append(l.Entries, AuditEntry{
		Timestamp:  time.Now(),
		Provider:   provider,
		Operation:  "pull",
		EntityType: entityType,
		EntityID:   entityID,
		BeforeHash: beforeHash,
		AfterHash:  afterHash,
		Actor:      l.Actor,
	})
}

// RecordPush records a push operation.
func (l *AuditLog) RecordPush(provider, entityType, entityID, beforeHash, afterHash string) {
	l.Entries = append(l.Entries, AuditEntry{
		Timestamp:  time.Now(),
		Provider:   provider,
		Operation:  "push",
		EntityType: entityType,
		EntityID:   entityID,
		BeforeHash: beforeHash,
		AfterHash:  afterHash,
		Actor:      l.Actor,
	})
}

// RecordConflictResolved records a resolved conflict.
func (l *AuditLog) RecordConflictResolved(provider, entityType, entityID, resolution, beforeHash, afterHash string) {
	l.Entries = append(l.Entries, AuditEntry{
		Timestamp:  time.Now(),
		Provider:   provider,
		Operation:  "conflict_resolved",
		EntityType: entityType,
		EntityID:   entityID,
		BeforeHash: beforeHash,
		AfterHash:  afterHash,
		Resolution: resolution,
		Actor:      l.Actor,
	})
}

// RecordConflictManual records an unresolved conflict requiring manual action.
func (l *AuditLog) RecordConflictManual(provider, entityType, entityID, localHash, remoteHash string) {
	l.Entries = append(l.Entries, AuditEntry{
		Timestamp:  time.Now(),
		Provider:   provider,
		Operation:  "conflict_manual",
		EntityType: entityType,
		EntityID:   entityID,
		BeforeHash: localHash,
		AfterHash:  remoteHash,
		Actor:      l.Actor,
	})
}

// RecordSkipped records an operation a one-directional run deliberately did
// not perform. The direction is the half that was suppressed.
func (l *AuditLog) RecordSkipped(provider, entityType, entityID, direction, details string) {
	l.Entries = append(l.Entries, AuditEntry{
		Timestamp:  time.Now(),
		Provider:   provider,
		Operation:  "skipped",
		Direction:  direction,
		EntityType: entityType,
		EntityID:   entityID,
		Actor:      l.Actor,
		Details:    details,
	})
}

// RecordError records a sync error.
func (l *AuditLog) RecordError(provider, entityType, entityID, errorMsg string) {
	l.Entries = append(l.Entries, AuditEntry{
		Timestamp:  time.Now(),
		Provider:   provider,
		Operation:  "error",
		EntityType: entityType,
		EntityID:   entityID,
		Actor:      l.Actor,
		Details:    errorMsg,
	})
}

// Finalize sets the end time and computes summary.
func (l *AuditLog) Finalize() {
	l.EndTime = time.Now()
	l.Summary = AuditSummary{}
	for i := range l.Entries {
		if l.Entries[i].Operator == "" {
			l.Entries[i].Operator = l.Operator
		}
		if d := DirectionForOperation(l.Entries[i].Operation); l.Entries[i].Direction == "" && d != DirectionNone {
			l.Entries[i].Direction = d
		}
	}
	for _, e := range l.Entries {
		l.Summary.TotalOperations++
		switch e.Operation {
		case "pull":
			l.Summary.Pulls++
		case "push":
			l.Summary.Pushes++
		case "conflict_resolved":
			l.Summary.ConflictsResolved++
		case "conflict_manual":
			l.Summary.ConflictsManual++
		case "error":
			l.Summary.Errors++
		}
	}
}

// logFilename returns the filename for a given run ID.
func logFilename(runID string) string {
	return fmt.Sprintf("sync-%s.yaml", runID)
}

// Save writes the audit log to disk as YAML.
// File: {baseDir}/sync-{run_id}.yaml
func (a *AuditTrail) Save(log *AuditLog) error {
	if err := naming.CheckDataPath(a.dataDir, a.baseDir); err != nil {
		return err
	}
	if err := os.MkdirAll(a.baseDir, 0o700); err != nil {
		return fmt.Errorf("create audit dir: %w", err)
	}

	if err := a.reserve(log); err != nil {
		return err
	}

	data, err := yaml.Marshal(log)
	if err != nil {
		return fmt.Errorf("marshal audit log: %w", err)
	}

	path, err := a.checkedPath(log.RunID)
	if err != nil {
		return err
	}
	if err := config.WriteNewFile(path, data, 0o600); err != nil {
		return fmt.Errorf("write audit log: %w", err)
	}

	if a.logger != nil {
		a.logger.Info("audit log saved",
			logger.Field{Key: "run_id", Value: log.RunID},
			logger.Field{Key: "path", Value: path},
		)
	}

	return nil
}

// reserve gives a new run a file of its own. Run IDs have one-second
// resolution, so a second run in the same second, of this or another provider,
// takes a numbered ID instead of replacing the first run's record.
func (a *AuditTrail) reserve(log *AuditLog) error {
	if log.reserved {
		return nil
	}
	base := log.RunID
	for n := 2; ; n++ {
		path, err := a.checkedPath(log.RunID)
		if err != nil {
			return err
		}
		f, openErr := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // #nosec G304 -- checkedPath confines the run filename to the selected audit folder and creation is exclusive.
		if openErr == nil {
			log.reserved = true
			return f.Close()
		}
		if !os.IsExist(openErr) || n > 1000 {
			return fmt.Errorf("create audit log: %w", openErr)
		}
		log.RunID = fmt.Sprintf("%s-%d", base, n)
	}
}

func (a *AuditTrail) checkedPath(runID string) (string, error) {
	if !filepath.IsLocal(runID) || filepath.Base(runID) != runID || runID == "." || strings.ContainsRune(runID, '\\') {
		return "", fmt.Errorf("invalid audit run ID %q", runID)
	}
	path := filepath.Join(a.baseDir, logFilename(runID))
	return path, naming.CheckDataPath(a.dataDir, path)
}

// annotate adds field changes and details to the entry just recorded.
func (l *AuditLog) annotate(changes []FieldChange, details string) {
	if l == nil || len(l.Entries) == 0 {
		return
	}
	entry := &l.Entries[len(l.Entries)-1]
	entry.Changes = changes
	if details != "" {
		entry.Details = details
	}
}

// List returns all audit log files, newest first.
func (a *AuditTrail) List() ([]string, error) {
	if err := naming.CheckDataPath(a.dataDir, a.baseDir); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(a.baseDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, fmt.Errorf("read audit dir: %w", err)
	}

	var names []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if len(name) > 5 && name[:5] == "sync-" && filepath.Ext(name) == ".yaml" {
			names = append(names, name)
		}
	}

	// Sort descending (newest first) — filenames contain timestamps so
	// lexicographic reverse order gives newest first.
	sort.Sort(sort.Reverse(sort.StringSlice(names)))

	return names, nil
}

// Load reads a specific audit log from disk.
func (a *AuditTrail) Load(runID string) (*AuditLog, error) {
	path, err := a.checkedPath(runID)
	if err != nil {
		return nil, err
	}
	data, err := naming.ReadRegularFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("audit log not found: %s", runID)
		}
		return nil, fmt.Errorf("read audit log: %w", err)
	}

	var log AuditLog
	if err := yaml.Unmarshal(data, &log); err != nil {
		return nil, fmt.Errorf("unmarshal audit log: %w", err)
	}

	return &log, nil
}

// The lowercase record helpers are nil-safe wrappers used by the orchestrator,
// which runs with or without an audit trail attached.

func (l *AuditLog) recordPull(provider, entityType, entityID, beforeHash, afterHash string) {
	if l == nil {
		return
	}
	l.RecordPull(provider, entityType, entityID, beforeHash, afterHash)
}

func (l *AuditLog) recordPush(provider, entityType, entityID, beforeHash, afterHash string) {
	if l == nil {
		return
	}
	l.RecordPush(provider, entityType, entityID, beforeHash, afterHash)
}

func (l *AuditLog) recordConflictManual(provider, entityType, entityID, localHash, remoteHash string) {
	if l == nil {
		return
	}
	l.RecordConflictManual(provider, entityType, entityID, localHash, remoteHash)
}

func (l *AuditLog) recordSkipped(provider, entityType, entityID, direction, details string) {
	if l == nil {
		return
	}
	l.RecordSkipped(provider, entityType, entityID, direction, details)
}

func (l *AuditLog) recordError(provider, entityType, entityID, errorMsg string) {
	if l == nil {
		return
	}
	l.RecordError(provider, entityType, entityID, errorMsg)
}

// recordConflictResolved records a resolution decision, naming the winning
// side and the policy that chose it.
func (l *AuditLog) recordConflictResolved(provider string, res Resolution, policy string) {
	if l == nil {
		return
	}
	resolution := policy
	if res.Winner != "" {
		resolution = fmt.Sprintf("%s:%s_wins", policy, res.Winner)
	}
	l.RecordConflictResolved(provider, res.Conflict.EntityType, res.Conflict.EntityID,
		resolution, res.Conflict.LocalHash, res.Conflict.RemoteHash)
}
