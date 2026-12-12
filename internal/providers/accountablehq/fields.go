// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package accountablehq

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"time"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/httpretry"
	grcsync "github.com/grctool/grctool/internal/sync"
)

// The provider exports single fields, so the sync engine can detect local
// edits and send only what changed (FEAT-001 US-002).
var _ grcsync.FieldProvider = (*AccountableHQSyncProvider)(nil)

// SyncFields returns the fields AccountableHQ holds for an entity, under the
// names its API uses.
func (p *AccountableHQSyncProvider) SyncFields(entity any) map[string]string {
	switch e := entity.(type) {
	case *domain.Policy:
		return map[string]string{"title": e.Name, "content": e.Content, "status": e.Status,
			"category": e.Category, "owner": e.Owner}
	case *domain.Control:
		return map[string]string{"name": e.Name, "description": e.Description, "status": e.Status,
			"category": e.Category, "framework": e.Framework}
	case *domain.EvidenceTask:
		return map[string]string{"title": e.Name, "description": e.Description, "status": e.Status,
			"category": e.Category}
	}
	return nil
}

// PulledHash hashes an entity as a pulled record was hashed before the last
// synced copy was kept: only the fields that release imported.
func (p *AccountableHQSyncProvider) PulledHash(entity any, externalID string, created time.Time) string {
	pick := func(own time.Time) time.Time {
		if created.IsZero() {
			return own
		}
		return created
	}
	var pulled any
	switch e := entity.(type) {
	case *domain.Policy:
		pulled = &domain.Policy{ID: externalID, Name: e.Name, Content: e.Content, Status: e.Status,
			Category: e.Category, CreatedAt: pick(e.CreatedAt), UpdatedAt: e.UpdatedAt}
	case *domain.Control:
		pulled = &domain.Control{ID: externalID, Name: e.Name, Description: e.Description, Status: e.Status,
			Category: e.Category, Framework: e.Framework}
	case *domain.EvidenceTask:
		pulled = &domain.EvidenceTask{ID: externalID, Name: e.Name, Description: e.Description, Status: e.Status,
			Category: e.Category, CreatedAt: pick(e.CreatedAt), UpdatedAt: e.UpdatedAt}
	}
	hash, err := domain.ComputeContentHash(pulled)
	if err != nil {
		return ""
	}
	return hash
}

// RemoteRecord reads AccountableHQ's current copy of a record, once: every
// value returned is from the same answer.
func (p *AccountableHQSyncProvider) RemoteRecord(ctx context.Context, entityType, externalID string) (*grcsync.RemoteRecord, error) {
	switch entityType {
	case "policy":
		ap, err := p.client.GetPolicy(ctx, externalID)
		if err != nil {
			return nil, fmt.Errorf("get AccountableHQ policy %s: %w", externalID, err)
		}
		pol := convertToDomain(*ap)
		setContentHash(&pol, ap.absent, p.logger)
		return &grcsync.RemoteRecord{Fields: p.SyncFields(&pol), Hash: pol.SyncMetadata.ContentHash["accountablehq"],
			Version: pol.Version, Modified: ap.UpdatedAt, Entity: &pol, Absent: ap.absent,
			// The approval date belongs to the approval, and is not reported alone.
			Unreported: slices.DeleteFunc(slices.Clone(ap.absent), func(name string) bool { return name == "approved_at" }),
			Created:    ap.CreatedAt, PulledHash: p.PulledHash(&pol, externalID, time.Time{})}, nil
	case "control":
		ac, err := p.client.GetControl(ctx, externalID)
		if err != nil {
			return nil, fmt.Errorf("get AccountableHQ control %s: %w", externalID, err)
		}
		ctrl := convertControlToDomain(*ac)
		setControlContentHash(&ctrl, ac.absent, p.logger)
		return &grcsync.RemoteRecord{Fields: p.SyncFields(&ctrl), Hash: ctrl.SyncMetadata.ContentHash["accountablehq"],
			Modified: ac.UpdatedAt, Entity: &ctrl, Absent: ac.absent, Unreported: ac.absent, PulledHash: p.PulledHash(&ctrl, externalID, time.Time{})}, nil
	case "evidence_task":
		at, err := p.client.GetEvidenceTask(ctx, externalID)
		if err != nil {
			return nil, fmt.Errorf("get AccountableHQ evidence task %s: %w", externalID, err)
		}
		task := convertTaskToDomain(*at)
		setTaskContentHash(&task, at.absent, p.logger)
		return &grcsync.RemoteRecord{Fields: p.SyncFields(&task), Hash: task.SyncMetadata.ContentHash["accountablehq"],
			Modified: at.UpdatedAt, Entity: &task, Absent: at.absent, Unreported: at.absent, Created: at.CreatedAt, PulledHash: p.PulledHash(&task, externalID, time.Time{})}, nil
	}
	return nil, fmt.Errorf("accountablehq: unknown entity type %q", entityType)
}

// UpdateFields patches the named fields of a record and nothing else. A server
// without partial updates is sent the record as it now holds it, with only
// those fields changed.
func (p *AccountableHQSyncProvider) UpdateFields(ctx context.Context, entity any, externalID string, fields []string) (string, error) {
	var collection, id string
	switch e := entity.(type) {
	case *domain.Policy:
		collection, id = collectionPolicies, e.ID
	case *domain.Control:
		collection, id = collectionControls, e.ID
	case *domain.EvidenceTask:
		collection, id = collectionEvidenceTasks, e.ID
	default:
		return "", fmt.Errorf("accountablehq: unknown entity %T", entity)
	}
	current := p.SyncFields(entity)
	patch := make(map[string]any, len(fields))
	for _, name := range fields {
		value, ok := current[name]
		if !ok {
			return "", fmt.Errorf("accountablehq: %s has no field %q", noun(collection), name)
		}
		patch[name] = value
	}

	note := ""
	err := p.client.Patch(ctx, collection, externalID, patch)
	var status interface{ HTTPStatus() int }
	if errors.As(err, &status) && (status.HTTPStatus() == http.StatusMethodNotAllowed ||
		status.HTTPStatus() == http.StatusNotImplemented) {
		note = "partial update refused: full record sent"
		err = p.replace(ctx, collection, externalID, patch)
	}
	if err != nil {
		p.recordAudit(id, externalID, "exported", "error", "", err.Error())
		return "", err
	}
	p.recordAudit(id, externalID, "exported", "", "", "")
	return note, nil
}

// replace sends the server's own copy of a record with the patch laid over it,
// so fields grctool does not know survive a server that replaces on PUT. Every
// attempt follows a read of the whole record: the first must still hold what
// was compared, and a later one must be exactly the record the payload was
// built from.
func (p *AccountableHQSyncProvider) replace(ctx context.Context, collection, externalID string, patch map[string]any) error {
	// Replacing is a second send of the same write.
	if err := httpretry.CheckRetry(ctx); err != nil {
		return err
	}
	read := func() (map[string]any, error) {
		return p.client.Record(httpretry.WithRetryCheck(ctx, nil), collection, externalID)
	}
	expected, err := read()
	if err != nil {
		return fmt.Errorf("partial update refused and the full record could not be read, so nothing was sent: %w", err)
	}
	for name, compared := range grcsync.ComparedWriteFields(ctx) {
		if value, _ := expected[name].(string); value != compared {
			return grcsync.ErrRecordChanged
		}
	}
	payload := maps.Clone(expected)
	maps.Copy(payload, patch)
	resend := httpretry.WithRetryCheck(ctx, func() error {
		if err := httpretry.CheckRetry(ctx); err != nil {
			return err
		}
		present, err := read()
		if err != nil {
			return fmt.Errorf("read the record before sending it again: %w", err)
		}
		if !reflect.DeepEqual(present, expected) {
			return grcsync.ErrRecordChanged
		}
		return nil
	})
	return p.client.Replace(resend, collection, externalID, payload)
}
