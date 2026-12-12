// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package sync

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/interfaces"
)

// ErrRecordChanged is returned by UpdateFields when the record no longer holds
// what the write was built from, so nothing more was sent.
var ErrRecordChanged = errors.New("the remote record changed while it was being written")

// A create that fails is taken to have been sent with its answer lost, unless
// the provider's error wraps one of these, or carries an HTTP status that
// refused it, or is a failure to connect.
var (
	// ErrNothingSent: the failure came before anything that could create the
	// record was sent.
	ErrNothingSent = errors.New("nothing was sent")
	// ErrCreated: the record was created and a later step failed. The provider
	// sets its ID on the entity, as it does on success.
	ErrCreated = errors.New("the record was created, and a later step failed")
)

// FieldProvider is a SyncProvider that can export single fields. The engine
// keeps a last synced copy only for such providers: it detects edits on both
// sides by content against it and exports just what changed. Other providers
// are exported whole.
//
// DetectChanges of a FieldProvider is called with a zero time and must then
// return every record of the provider, or fail.
type FieldProvider interface {
	interfaces.SyncProvider

	// SyncFields returns the fields the provider carries, by name, for a
	// *domain.Policy, *domain.Control or *domain.EvidenceTask.
	SyncFields(entity any) map[string]string
	// RemoteRecord reads the provider's current copy of a record.
	RemoteRecord(ctx context.Context, entityType, externalID string) (*RemoteRecord, error)
	// UpdateFields sends the named fields of entity to a record and changes
	// nothing else there. It must not send the write a second time without
	// calling httpretry.CheckRetry(ctx) first; requests made with ctx through
	// package httpretry do. The note, if any, tells the operator how the write
	// was done.
	UpdateFields(ctx context.Context, entity any, externalID string, fields []string) (note string, err error)
	// PulledHash is the content hash releases without a last synced copy stored
	// on a pulled record, computed for entity. created, when not zero, replaces
	// the entity's creation time.
	PulledHash(entity any, externalID string, created time.Time) string
}

// RemoteRecord is a provider's copy of one record, as one read returned it.
type RemoteRecord struct {
	// Entity is the record as *domain.Policy, *domain.Control or
	// *domain.EvidenceTask, ready to import.
	Entity any
	Fields map[string]string
	// Unreported names optional values the answer left out. They say nothing:
	// not that the value is empty, and not that it changed.
	Unreported []string
	// Absent names every field the answer did not contain. A write of such a
	// field is not confirmed, whatever value was sent.
	Absent []string
	// Converted names the fields the provider keeps in a form of its own, so
	// that what it returns after a write differs from what was sent. Once a
	// write is accepted, the returned value is the record's copy of it. A
	// provider that stores what it is sent names none.
	Converted []string
	// LocallyDerived values on pull are compared separately from their remote cells.
	LocallyDerived []string
	Hash           string // content hash, comparable with ChangeEntry.Hash
	Version        string // empty when the provider does not report one
	Modified       time.Time
	// Created is when the provider says the record was created, and PulledHash
	// its hash as releases without a last synced copy computed it.
	Created    time.Time
	PulledHash string
}

// fieldsAgainst returns the record's fields, with each value it does not
// report taken from the copy it is compared with.
func (r *RemoteRecord) fieldsAgainst(copied map[string]string) map[string]string {
	fields := maps.Clone(r.Fields)
	for _, name := range r.Unreported {
		if value, ok := copied[name]; ok {
			fields[name] = value
		}
	}
	return fields
}

// differsFrom reports whether the record holds something else than copied.
func (r *RemoteRecord) differsFrom(copied map[string]string) bool {
	return len(ChangedFields(copied, r.fieldsAgainst(copied))) > 0
}

// unconfirmed splits the named fields into those the record was not read with,
// and those it was read with holding another value than in fields.
func (r *RemoteRecord) unconfirmed(fields map[string]string, names []string) (missing, other []string) {
	for _, name := range names {
		switch {
		case slices.Contains(r.Absent, name) || slices.Contains(r.Unreported, name):
			missing = append(missing, name)
		case r.Fields[name] != fields[name]:
			other = append(other, name)
		}
	}
	return missing, other
}

// holds reports whether the record was read with the value of every named field.
func (r *RemoteRecord) holds(fields map[string]string, names []string) bool {
	missing, other := r.unconfirmed(fields, names)
	return len(missing)+len(other) == 0
}

// agreedCopy is the last synced copy after local and the record were compared:
// base with every value both were seen to hold. A value the record was not read
// with keeps what base says.
func (r *RemoteRecord) agreedCopy(base, local map[string]string) map[string]string {
	out := maps.Clone(base)
	if out == nil {
		out = map[string]string{}
	}
	for name, value := range local {
		if !slices.Contains(r.Unreported, name) && r.Fields[name] == value {
			out[name] = value
		}
	}
	return out
}

// documentFields is the comparison used for providers that are not
// FieldProviders.
func documentFields(entity any) map[string]string {
	switch e := entity.(type) {
	case *domain.Policy:
		return map[string]string{"name": e.Name, "description": e.Description, "content": e.Content,
			"status": e.Status, "category": e.Category, "framework": e.Framework}
	case *domain.Control:
		return map[string]string{"name": e.Name, "description": e.Description,
			"status": e.Status, "category": e.Category, "framework": e.Framework}
	case *domain.EvidenceTask:
		return map[string]string{"name": e.Name, "description": e.Description,
			"status": e.Status, "category": e.Category, "framework": e.Framework}
	}
	return nil
}

// ChangedFields names, in order, the fields whose values differ.
func ChangedFields(before, after map[string]string) []string {
	names := map[string]bool{}
	for name := range before {
		names[name] = true
	}
	for name := range after {
		names[name] = true
	}
	var changed []string
	for _, name := range slices.Sorted(maps.Keys(names)) {
		if before[name] != after[name] {
			changed = append(changed, name)
		}
	}
	return changed
}

// FieldDiff shows both versions of one conflicting field.
type FieldDiff struct {
	Field  string `json:"field"`
	Local  string `json:"local"`
	Remote string `json:"remote"`
	// Diff is a line diff: "-" lines are local, "+" lines are remote.
	Diff []string `json:"diff"`
}

// ManualConflict is a conflict left for the operator, with both versions.
type ManualConflict struct {
	EntityType string      `json:"entity_type"`
	EntityID   string      `json:"entity_id"`
	Reference  string      `json:"reference,omitempty"`
	ExternalID string      `json:"external_id"`
	Fields     []FieldDiff `json:"fields"`
	// Accept, when set, is what accepts the remote text of this policy; Fields
	// then shows what accepting would write.
	Accept string `json:"accept,omitempty"`
	// NoCopy says that no last synced copy shows which side changed, so that
	// only an explicit local_wins or remote_wins settles the conflict.
	NoCopy bool `json:"no_synced_copy,omitempty"`
}

func diffFields(local, remote map[string]string) []FieldDiff {
	var diffs []FieldDiff
	for _, name := range ChangedFields(local, remote) {
		diffs = append(diffs, FieldDiff{Field: name, Local: local[name], Remote: remote[name],
			Diff: lineDiff(local[name], remote[name])})
	}
	return diffs
}

const (
	diffContext = 2
	// diffMaxCells bounds the table of the longest-common-subsequence search.
	diffMaxCells = 4_000_000
)

// lineDiff returns the changed lines with a little context around them.
func lineDiff(local, remote string) []string {
	split := func(s string) []string {
		if s == "" {
			return nil
		}
		return strings.Split(s, "\n")
	}
	a, b := split(local), split(remote)

	// Trim what both versions share, so only the middle needs the search.
	head := 0
	for head < len(a) && head < len(b) && a[head] == b[head] {
		head++
	}
	tail := 0
	for tail < len(a)-head && tail < len(b)-head && a[len(a)-1-tail] == b[len(b)-1-tail] {
		tail++
	}
	x, y := a[head:len(a)-tail], b[head:len(b)-tail]

	var out []string
	for _, line := range a[max(head-diffContext, 0):head] {
		out = append(out, " "+line)
	}
	if len(x)*len(y) > diffMaxCells {
		for _, line := range x {
			out = append(out, "-"+line)
		}
		for _, line := range y {
			out = append(out, "+"+line)
		}
	} else {
		out = append(out, lcsDiff(x, y)...)
	}
	for _, line := range a[len(a)-tail : min(len(a)-tail+diffContext, len(a))] {
		out = append(out, " "+line)
	}
	return collapse(out)
}

func lcsDiff(x, y []string) []string {
	length := make([][]int, len(x)+1)
	for i := range length {
		length[i] = make([]int, len(y)+1)
	}
	for i := len(x) - 1; i >= 0; i-- {
		for j := len(y) - 1; j >= 0; j-- {
			if x[i] == y[j] {
				length[i][j] = length[i+1][j+1] + 1
			} else {
				length[i][j] = max(length[i+1][j], length[i][j+1])
			}
		}
	}
	var out []string
	i, j := 0, 0
	for i < len(x) || j < len(y) {
		switch {
		case i < len(x) && j < len(y) && x[i] == y[j]:
			out = append(out, " "+x[i])
			i, j = i+1, j+1
		case i < len(x) && (j == len(y) || length[i+1][j] >= length[i][j+1]):
			out = append(out, "-"+x[i])
			i++
		default:
			out = append(out, "+"+y[j])
			j++
		}
	}
	return out
}

// collapse replaces long runs of unchanged lines with "...".
func collapse(lines []string) []string {
	keep := make([]bool, len(lines))
	for i, line := range lines {
		if strings.HasPrefix(line, " ") {
			continue
		}
		for j := max(i-diffContext, 0); j <= min(i+diffContext, len(lines)-1); j++ {
			keep[j] = true
		}
	}
	var out []string
	for i, line := range lines {
		if keep[i] {
			out = append(out, line)
		} else if len(out) == 0 || out[len(out)-1] != " ..." {
			out = append(out, " ...")
		}
	}
	return out
}

// FieldChange is one field in an audit entry. Values are recorded only for
// short, descriptive fields that do not look like a secret.
type FieldChange struct {
	Field  string `json:"field" yaml:"field"`
	Before string `json:"before,omitempty" yaml:"before,omitempty"`
	After  string `json:"after,omitempty" yaml:"after,omitempty"`
}

// auditValueFields are the fields whose values may appear in the audit trail.
var auditValueFields = map[string]bool{
	"title": true, "name": true, "status": true, "category": true,
	"framework": true, "owner": true,
}

const auditValueLimit = 120

var secretLike = regexp.MustCompile(`(?i)(password|passwd|pwd|secret|token|api[_-]?key|authorization)\s*[:=]\s*((bearer|basic)\s+)?\S*|` +
	`bearer\s+\S{8,}|-----BEGIN[\s\S]*|AKIA[0-9A-Z]{16}|gh[pousr]_[A-Za-z0-9]{20,}|sk-[A-Za-z0-9_-]{16,}|` +
	`xox[abpr]-[A-Za-z0-9-]{10,}|eyJ[A-Za-z0-9_.-]{10,}|://[^/\s]*:[^/\s]*@`)

func auditableValue(value string) bool {
	if len(value) > auditValueLimit || strings.ContainsFunc(value, unicode.IsControl) || secretLike.MatchString(value) {
		return false
	}
	// A long unbroken run of mixed letters and digits reads like a key.
	for _, word := range strings.Fields(value) {
		if len(word) >= 32 && strings.ContainsFunc(word, unicode.IsDigit) && strings.ContainsFunc(word, unicode.IsLetter) {
			return false
		}
	}
	return true
}

// fieldChanges describes the named fields for the audit trail.
func fieldChanges(names []string, before, after map[string]string) []FieldChange {
	changes := make([]FieldChange, 0, len(names))
	for _, name := range names {
		change := FieldChange{Field: name}
		if auditValueFields[name] && auditableValue(before[name]) && auditableValue(after[name]) {
			change.Before, change.After = before[name], after[name]
		}
		changes = append(changes, change)
	}
	return changes
}

// auditMessage is an error as the audit trail records it: a provider's answer
// body is reduced to its status, because a server can echo back what it was
// sent, and anything that looks like a secret is removed.
func auditMessage(err error) string {
	message := err.Error()
	var status interface {
		error
		HTTPStatus() int
	}
	if errors.As(err, &status) {
		message = strings.Replace(message, status.Error(), fmt.Sprintf("HTTP %d", status.HTTPStatus()), 1)
	}
	return secretLike.ReplaceAllString(message, "[redacted]")
}
