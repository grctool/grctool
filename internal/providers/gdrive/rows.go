// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package gdrive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/httpretry"
	"github.com/grctool/grctool/internal/interfaces"
	"github.com/grctool/grctool/internal/storage"
	grcsync "github.com/grctool/grctool/internal/sync"
	"google.golang.org/api/sheets/v4"
)

type missingRow struct{ id string }

func (e missingRow) Error() string   { return "Drive sheet row not found: " + e.id }
func (e missingRow) HTTPStatus() int { return http.StatusNotFound }

func (p *GDriveSyncProvider) SyncExternalID(entity any) string {
	switch item := entity.(type) {
	case *domain.Policy:
		return domain.ExternalID(item.ExternalIDs, "gdrive")
	case *domain.Control:
		return rowID(domain.ExternalID(item.ExternalIDs, "gdrive"), item.ReferenceID)
	case *domain.EvidenceTask:
		return rowID(domain.ExternalID(item.ExternalIDs, "gdrive"), item.ReferenceID)
	}
	return ""
}

func rowID(sheet, ref string) string {
	if sheet == "" || strings.Contains(sheet, "#") {
		return sheet
	}
	return sheet + "#" + ref
}

func rowRef(ids map[string]string, ref string) string {
	if _, externalRef, ok := strings.Cut(domain.ExternalID(ids, "gdrive"), "#"); ok {
		return externalRef
	}
	return ref
}

func sheetFields(entity any) map[string]string {
	switch row := entity.(type) {
	case *domain.Control:
		mappings := map[string][]string{}
		for _, code := range row.FrameworkCodes {
			mappings[code.Framework] = append(mappings[code.Framework], code.Code)
		}
		data, _ := json.Marshal(mappings)
		return map[string]string{"name": row.Name, "status": row.Status, "risk_level": row.RiskLevel,
			"description": row.Description,
			"category":    row.Category, "implemented_date": formatDate(row.ImplementedDate), "tested_date": formatDate(row.TestedDate),
			"framework_codes": string(data), "reference_id": rowRef(row.ExternalIDs, row.ReferenceID)}
	case *domain.EvidenceTask:
		return map[string]string{"name": row.Name, "status": row.Status, "priority": row.Priority,
			"collection_interval": row.CollectionInterval, "framework": row.Framework, "category": row.Category,
			"last_collected": formatDate(row.LastCollected), "next_due": formatDate(row.NextDue),
			"reference_id": rowRef(row.ExternalIDs, row.ReferenceID)}
	}
	return nil
}

func (p *GDriveSyncProvider) MergePull(local, remote any) (any, []string) {
	switch l := local.(type) {
	case *domain.Policy:
		r := remote.(*domain.Policy)
		merged := *l
		title, titleLost := p.mergeTemplate(l.Name, r.Name)
		content, contentLost := p.mergeTemplate(l.Content, withLineEnding(r.Content, lineEnding(l.Content)))
		merged.Name, merged.Content = title, content
		lost := append(titleLost, contentLost...)
		slices.Sort(lost)
		return &merged, slices.Compact(lost)
	case *domain.Control:
		r := remote.(*domain.Control)
		merged := *l
		merged.Name, merged.Status, merged.RiskLevel = r.Name, r.Status, r.RiskLevel
		merged.Category = r.Category
		if r.Description != "" || p.describedRows[r.ID] {
			merged.Description = r.Description
		}
		merged.ImplementedDate = keepTime(l.ImplementedDate, r.ImplementedDate)
		merged.TestedDate = keepTime(l.TestedDate, r.TestedDate)
		merged.FrameworkCodes = slices.Clone(r.FrameworkCodes)
		for i, code := range merged.FrameworkCodes {
			for _, old := range l.FrameworkCodes {
				if old.Framework == code.Framework && old.Code == code.Code {
					merged.FrameworkCodes[i] = old
					break
				}
			}
		}
		return &merged, nil
	case *domain.EvidenceTask:
		r := remote.(*domain.EvidenceTask)
		merged := *l
		merged.Name, merged.Status, merged.Priority = r.Name, r.Status, r.Priority
		merged.CollectionInterval, merged.Framework, merged.Category = r.CollectionInterval, r.Framework, r.Category
		merged.LastCollected = keepTime(l.LastCollected, r.LastCollected)
		merged.NextDue = keepTime(l.NextDue, r.NextDue)
		return &merged, nil
	}
	return remote, nil
}

func keepTime(local, remote *time.Time) *time.Time {
	if formatDate(local) == formatDate(remote) {
		return local
	}
	return remote
}

func (p *GDriveSyncProvider) readSheetRows(ctx context.Context, kind, sheet string) (*SheetData, map[string]*grcsync.RemoteRecord, error) {
	ctx = readContext(ctx)
	var data *SheetData
	var err error
	if client, ok := p.driveClient.(*APIClient); ok {
		data, err = client.getSheetData(ctx, sheet, p.rowScope(kind).tabID)
	} else {
		data, err = p.driveClient.GetSheetData(ctx, sheet)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read Drive sheet %s: %w", sheet, err)
	}
	records := map[string]*grcsync.RemoteRecord{}
	if len(data.Headers) == 0 && len(data.Rows) == 0 {
		return data, records, nil
	}
	headers := evidenceTaskHeaders
	if kind == "control" {
		headers = controlMatrixHeaders
	}
	columns, err := buildColumnIndex(data.Headers, headers)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid Drive sheet %s: %w", sheet, err)
	}
	data.invalidRows = make(map[string]error)
	counts := make(map[string]int)
	for _, row := range data.Rows {
		counts[getCell(row, columns["Reference ID"])]++
	}
	var issues []error
	builder := ControlMatrixBuilder{}
	for index, row := range data.Rows {
		if blankSheetRow(row) {
			continue
		}
		ref := getCell(row, columns["Reference ID"])
		id := rowID(sheet, ref)
		var entity any
		var parseErr error
		switch {
		case strings.TrimSpace(ref) == "":
			parseErr = fmt.Errorf("blank Reference ID")
		case counts[ref] > 1:
			parseErr = fmt.Errorf("duplicate Reference ID %q", ref)
		case kind == "control":
			control, err := builder.ParseControlMatrix(&SheetData{Headers: data.Headers, Rows: [][]string{row}})
			parseErr = err
			if err == nil {
				control[0].ID, control[0].ExternalIDs = id, map[string]string{"gdrive": id}
				entity = &control[0]
			}
		default:
			tasks, err := builder.ParseEvidenceTaskSheet(&SheetData{Headers: data.Headers, Rows: [][]string{row}})
			parseErr = err
			if err == nil {
				tasks[0].ID, tasks[0].ExternalIDs = id, map[string]string{"gdrive": id}
				entity = &tasks[0]
			}
		}
		if parseErr != nil {
			issue := fmt.Errorf("Drive sheet %s row %d (%s): %w", sheet, index+2, ref, parseErr) //nolint:staticcheck // ST1005: Drive is the product name.
			data.invalidRows[ref] = issue
			issues = append(issues, issue)
			continue
		}
		fields := sheetFields(entity)
		records[ref] = &grcsync.RemoteRecord{Entity: entity, Fields: fields, Hash: fieldsHash(fields)}
		if kind == "control" {
			record := records[ref]
			for header, name := range map[string]string{
				"Description": "description", "Mapped Policies": "mapped_policies", "Mapped Evidence Tasks": "mapped_evidence_tasks",
			} {
				column, reported := columns[header]
				if reported {
					record.Fields[name] = getCell(row, column)
				} else {
					record.Unreported = append(record.Unreported, name)
					record.Absent = append(record.Absent, name)
				}
			}
			record.LocallyDerived = []string{"mapped_policies", "mapped_evidence_tasks"}
			_, described := columns["Description"]
			if p.describedRows != nil {
				p.describedRows[id] = described
			}
			record.Hash = fieldsHash(record.Fields)
		}
	}
	data.rowErrors = issues
	return data, records, nil
}

func (p *GDriveSyncProvider) rowScope(kind string) EntityScope {
	if kind == "control" {
		return p.scope.Controls
	}
	return p.scope.EvidenceTasks
}

func blankSheetRow(row []string) bool {
	return !slices.ContainsFunc(row, func(value string) bool { return value != "" })
}

func sheetKey(kind, id string) string {
	return kind + "/" + id
}

type sheetInventory struct {
	data *SheetData
	rows map[string]*grcsync.RemoteRecord
	err  error
}

func (p *GDriveSyncProvider) listSheetRecords(ctx context.Context, kind, sheet string, modified time.Time) ([]interfaces.ChangeEntry, error) {
	data, rows, err := p.readSheetRows(ctx, kind, sheet)
	if p.inventorySheets != nil {
		p.inventorySheets[sheetKey(kind, sheet)] = sheetInventory{data, rows, err}
	}
	if err != nil {
		return nil, err
	}
	var entries []interfaces.ChangeEntry
	for ref := range data.invalidRows {
		if strings.TrimSpace(ref) != "" {
			entries = append(entries, interfaces.ChangeEntry{EntityType: kind, EntityID: rowID(sheet, ref), ChangeType: "updated", ModifiedAt: modified})
		}
	}
	for ref, record := range rows {
		scope := p.rowScope(kind)
		if len(scope.Include) > 0 && !matchesAnyPattern(ref, scope.Include) || matchesAnyPattern(ref, scope.Exclude) {
			continue
		}
		entries = append(entries, interfaces.ChangeEntry{EntityType: kind, EntityID: rowID(sheet, ref),
			ChangeType: "updated", Hash: record.Hash, ModifiedAt: modified})
	}
	slices.SortFunc(entries, func(a, b interfaces.ChangeEntry) int { return strings.Compare(a.EntityID, b.EntityID) })
	return entries, errors.Join(data.rowErrors...)
}

// InventoryRecord reuses the values read when listing. A write or a
// resend still uses RemoteRecord for an independent checked read.
func (p *GDriveSyncProvider) InventoryRecord(ctx context.Context, kind, id string) (*grcsync.RemoteRecord, error) {
	if kind == "policy" {
		if cached, ok := p.inventoryPolicies[id]; ok {
			return cached.record, cached.err
		}
	} else if sheet, ref, ok := strings.Cut(id, "#"); ok {
		if cached, ok := p.inventorySheets[sheetKey(kind, sheet)]; ok {
			return findSheetRow(cached.data, cached.rows, ref, id, cached.err)
		}
	}
	return p.RemoteRecord(ctx, kind, id)
}

type rowReadback struct {
	record *grcsync.RemoteRecord
	err    error
}

func (p *GDriveSyncProvider) remoteRow(ctx context.Context, kind, id string) (*grcsync.RemoteRecord, error) {
	sheet, ref, ok := strings.Cut(id, "#")
	if !ok {
		return nil, missingRow{id}
	}
	if p.batchSheets[sheetKey(kind, sheet)] {
		delete(p.batchSheets, sheetKey(kind, sheet))
		data, rows, readErr := p.readSheetRows(ctx, kind, sheet)
		for key := range p.batchReadbacks {
			linkedKind, linkedID, _ := strings.Cut(key, "/")
			linkedSheet, linkedRef, _ := strings.Cut(linkedID, "#")
			if linkedKind == kind && linkedSheet == sheet {
				record, err := findSheetRow(data, rows, linkedRef, linkedID, readErr)
				p.batchReadbacks[key] = rowReadback{record, err}
			}
		}
	}
	if readback, found := p.batchReadbacks[sheetKey(kind, id)]; found {
		delete(p.batchReadbacks, sheetKey(kind, id))
		return readback.record, readback.err
	}
	data, rows, err := p.readSheetRows(ctx, kind, sheet)
	return findSheetRow(data, rows, ref, id, err)
}

func findSheetRow(data *SheetData, rows map[string]*grcsync.RemoteRecord, ref, id string, err error) (*grcsync.RemoteRecord, error) {
	if err != nil {
		return nil, err
	}
	if err := data.invalidRows[ref]; err != nil {
		return nil, err
	}
	if row := rows[ref]; row != nil {
		// A spreadsheet's modification time says nothing about which row changed.
		return row, nil
	}
	return nil, missingRow{id}
}

func (p *GDriveSyncProvider) mappedPolicies(controlToMap *domain.Control) string {
	var policies []string
	for i := range p.mappingPolicies {
		policy := &p.mappingPolicies[i]
		if !p.IncludesLocal(policy) {
			continue
		}
		for _, control := range policy.Controls {
			if control.ID != "" && control.ID == controlToMap.ID || control.ReferenceID != "" && control.ReferenceID == controlToMap.ReferenceID {
				policies = append(policies, policy.ReferenceID)
				break
			}
		}
	}
	slices.Sort(policies)
	return strings.Join(slices.Compact(policies), ", ")
}

// mappedTasks names the tasks linked to the control from either end.
func (p *GDriveSyncProvider) mappedTasks(control *domain.Control) string {
	tasks := slices.Clone(control.RelatedEvidenceTasks)
	for _, task := range p.mappingTasks {
		linked := slices.ContainsFunc(task.Controls, func(v string) bool { return storage.ControlMatches(*control, v) }) ||
			slices.ContainsFunc(task.RelatedControls, func(c domain.Control) bool { return storage.EmbeddedControlMatches(*control, c) })
		if linked {
			tasks = append(tasks, task)
		}
	}
	return controlEvidenceReferences(tasks)
}

func (p *GDriveSyncProvider) singleRow(entity any) (kind, title string, data *SheetData, ids *map[string]string) {
	builder := ControlMatrixBuilder{}
	switch ent := entity.(type) {
	case *domain.Control:
		item := *ent
		item.ReferenceID = rowRef(ent.ExternalIDs, ent.ReferenceID)
		data := builder.BuildControlMatrix([]domain.Control{item})
		data.Rows[0][slices.Index(data.Headers, "Mapped Policies")] = p.mappedPolicies(ent)
		data.Rows[0][slices.Index(data.Headers, "Mapped Evidence Tasks")] = p.mappedTasks(ent)
		return "control", "Control Matrix", data, &ent.ExternalIDs
	case *domain.EvidenceTask:
		item := *ent
		item.ReferenceID = rowRef(ent.ExternalIDs, ent.ReferenceID)
		return "evidence_task", "Evidence Tasks", builder.BuildEvidenceTaskSheet([]domain.EvidenceTask{item}), &ent.ExternalIDs
	}
	return "", "", nil, nil
}

func (p *GDriveSyncProvider) publishRow(ctx context.Context, entity any) error {
	if !p.IncludesLocal(entity) {
		return nil
	}
	kind, title, data, ids := p.singleRow(entity)
	ref := data.Rows[0][0]
	if ref == "" {
		return nothingSent{fmt.Errorf("a Drive sheet row needs a reference ID")}
	}
	sheet, err := p.sheetForCreate(ctx, title)
	if err != nil {
		return err
	}
	if err := p.writeRow(ctx, kind, sheet, ref, data, nil, true); err != nil {
		return err
	}
	if *ids == nil {
		*ids = map[string]string{}
	}
	(*ids)["gdrive"] = rowID(sheet, ref)
	return nil
}

func (p *GDriveSyncProvider) sheetForCreate(ctx context.Context, title string) (string, error) {
	sheet, err := p.resolveSheetID(readContext(ctx), nil, title)
	if err != nil {
		return "", nothingSent{err}
	}
	if sheet == "" {
		sheet, err = p.driveClient.CreateSheet(ctx, p.rootFolderID, title, nil)
		if err != nil {
			return "", nothingSent{err}
		}
		if sheet == "" {
			return "", nothingSent{fmt.Errorf("spreadsheet created in Drive without a returned ID")}
		}
	}
	return sheet, nil
}

// CreateSyncRecords groups authorized row creates by sheet. The engine must
// persist each create intent before calling this method and consume the
// individual results in input order.
func (p *GDriveSyncProvider) CreateSyncRecords(ctx context.Context, entities []any) []error {
	type create struct {
		index int
		ref   string
		data  *SheetData
		ids   *map[string]string
	}
	result := make([]error, len(entities))
	for i, entity := range entities {
		if policy, ok := entity.(*domain.Policy); ok {
			result[i] = p.PushPolicy(ctx, policy)
		}
	}
	client, canBatch := p.driveClient.(*APIClient)
	for _, kind := range []string{"control", "evidence_task"} {
		var title string
		var candidates []create
		counts := make(map[string]int)
		for i, entity := range entities {
			itemKind, itemTitle, data, ids := p.singleRow(entity)
			if itemKind != kind || !p.IncludesLocal(entity) {
				continue
			}
			if (*ids)["gdrive"] != "" {
				result[i] = nothingSent{fmt.Errorf("Drive row %s already has a link", (*ids)["gdrive"])} //nolint:staticcheck // ST1005: Drive is the product name.
				continue
			}
			if !canBatch {
				result[i] = p.publishRow(ctx, entity)
				continue
			}
			title = itemTitle
			ref := data.Rows[0][0]
			counts[ref]++
			candidates = append(candidates, create{i, ref, data, ids})
		}
		candidates = slices.DeleteFunc(candidates, func(item create) bool {
			if strings.TrimSpace(item.ref) != "" && counts[item.ref] == 1 {
				return false
			}
			result[item.index] = nothingSent{fmt.Errorf("blank or duplicate Reference ID %q for a new Drive row", item.ref)}
			return true
		})
		if len(candidates) == 0 {
			continue
		}
		sheet, err := p.sheetForCreate(ctx, title)
		var current *SheetData
		var records map[string]*grcsync.RemoteRecord
		if err == nil {
			current, records, err = p.readSheetRows(ctx, kind, sheet)
		}
		if err != nil {
			for _, item := range candidates {
				result[item.index] = nothingSent{err}
			}
			continue
		}
		headers := slices.Clone(current.Headers)
		var values []*sheets.ValueRange
		var staged []create
		for _, item := range candidates {
			switch {
			case current.invalidRows[item.ref] != nil:
				result[item.index] = nothingSent{current.invalidRows[item.ref]}
			case records[item.ref] != nil:
				result[item.index] = nothingSent{fmt.Errorf("row %s already exists in Drive sheet %s; verify the link before publishing", item.ref, sheet)}
			default:
				before := len(headers)
				var cells []string
				headers, cells = sheetRow(headers, nil, item.data, nil, true)
				values = append(values, sheetRowValues(current.tabTitle, headers, nil, cells, len(current.Rows)+len(staged)+2, before)...)
				staged = append(staged, item)
			}
		}
		if len(staged) == 0 {
			continue
		}
		if kind == "control" {
			if formatErr := client.ensureStatusFormatting(readContext(ctx), sheet, current.tabID, headers); formatErr != nil {
				for _, item := range staged {
					result[item.index] = nothingSent{formatErr}
				}
				continue
			}
		}
		err = client.writeSheetBatch(guardRowCreate(ctx), sheet, values)
		if err == nil {
			if p.batchSheets == nil {
				p.batchSheets = make(map[string]bool)
				p.batchReadbacks = make(map[string]rowReadback)
			}
			p.batchSheets[sheetKey(kind, sheet)] = true
		}
		for _, item := range staged {
			result[item.index] = err
			if err == nil {
				if *item.ids == nil {
					*item.ids = make(map[string]string)
				}
				id := rowID(sheet, item.ref)
				(*item.ids)["gdrive"] = id
				p.batchReadbacks[sheetKey(kind, id)] = rowReadback{}
			}
		}
	}
	return result
}

type singleSheetAttemptKey struct{}

func guardRowCreate(ctx context.Context) context.Context {
	return context.WithValue(ctx, singleSheetAttemptKey{}, true)
}

func (p *GDriveSyncProvider) updateRow(ctx context.Context, entity any, id string, names []string) error {
	sheet, ref, ok := strings.Cut(id, "#")
	if !ok {
		return missingRow{id}
	}
	kind, _, data, _ := p.singleRow(entity)
	return p.writeRow(ctx, kind, sheet, ref, data, names, false)
}

type sheetFieldUpdate struct {
	index, row int
	ref        string
	request    grcsync.BatchFieldWrite
	wanted     map[string]string
}

func (p *GDriveSyncProvider) BatchFieldWritesSupported() bool {
	_, ok := p.driveClient.(*APIClient)
	return ok
}

// UpdateSyncRecords groups ordinary outbound row edits. Each sheet is read
// just before building its write, then read back once to confirm the cells.
func (p *GDriveSyncProvider) UpdateSyncRecords(ctx context.Context, updates []grcsync.BatchFieldWrite) []grcsync.BatchFieldResult {
	results := make([]grcsync.BatchFieldResult, len(updates))
	groups := make(map[string][]sheetFieldUpdate)
	for i, request := range updates {
		sheet, ref, ok := strings.Cut(request.ID, "#")
		if !ok {
			results[i].Err = missingRow{request.ID}
			continue
		}
		kind, _, _, _ := p.singleRow(request.Entity)
		key := sheetKey(kind, sheet)
		groups[key] = append(groups[key], sheetFieldUpdate{index: i, ref: ref, request: request, wanted: p.SyncFields(request.Entity)})
	}
	client, supportsBatch := p.driveClient.(*APIClient)
	if !supportsBatch {
		for i := range results {
			results[i].Err = fmt.Errorf("Drive client cannot write a row batch") //nolint:staticcheck // ST1005: Drive is the product name.
		}
		return results
	}
	for _, key := range slices.Sorted(maps.Keys(groups)) {
		work := groups[key]
		kind, sheet, _ := strings.Cut(key, "/")
		current, rows, err := p.readSheetRows(ctx, kind, sheet)
		if err != nil {
			for _, item := range work {
				results[item.index].Err = err
			}
			continue
		}
		headers := slices.Clone(current.Headers)
		refColumn := slices.Index(headers, "Reference ID")
		positions := make(map[string]int, len(rows))
		for i, row := range current.Rows {
			positions[getCell(row, refColumn)] = i
		}
		var staged []sheetFieldUpdate
		var values []*sheets.ValueRange
		for _, item := range work {
			record, err := findSheetRow(current, rows, item.ref, item.request.ID, nil)
			switch {
			case err != nil:
				results[item.index].Err = err
			case !matchesRowComparison(record, item.request.Expected):
				if rowHoldsWrite(record, item) {
					results[item.index] = grcsync.BatchFieldResult{Accepted: true, After: record, Note: "the row already held the change"}
				} else {
					results[item.index].Changed = record
				}
			default:
				_, _, data, _ := p.singleRow(item.request.Entity)
				item.row = positions[item.ref]
				old := current.Rows[item.row]
				before := len(headers)
				var row []string
				headers, row = sheetRow(headers, old, data, item.request.Names, false)
				values = append(values, sheetRowValues(current.tabTitle, headers, old, row, item.row+2, before)...)
				staged = append(staged, item)
			}
		}
		if len(staged) == 0 {
			continue
		}
		if kind == "control" {
			if err := client.ensureStatusFormatting(readContext(ctx), sheet, current.tabID, headers); err != nil {
				for _, item := range staged {
					results[item.index].Err = err
				}
				continue
			}
		}
		writeCtx := httpretry.WithRetryCheck(ctx, func() error {
			present, records, err := p.readSheetRows(ctx, kind, sheet)
			if err != nil {
				return err
			}
			if present.tabID != current.tabID || present.tabTitle != current.tabTitle || !slices.Equal(present.Headers, current.Headers) {
				return grcsync.ErrRecordChanged
			}
			for _, item := range staged {
				record := records[item.ref]
				if item.row >= len(present.Rows) || getCell(present.Rows[item.row], refColumn) != item.ref ||
					record == nil || !matchesRowComparison(record, item.request.Expected) {
					return grcsync.ErrRecordChanged
				}
			}
			return nil
		})
		writeErr := client.writeSheetBatch(writeCtx, sheet, values)
		present, records, readErr := p.readSheetRows(ctx, kind, sheet)
		for _, item := range staged {
			record, err := findSheetRow(present, records, item.ref, item.request.ID, readErr)
			switch {
			case writeErr == nil:
				results[item.index] = grcsync.BatchFieldResult{Accepted: true, After: record, Err: err}
			case err == nil && rowHoldsWrite(record, item):
				results[item.index] = grcsync.BatchFieldResult{Accepted: true, After: record, Note: "the row holds the change after the write error"}
			case err == nil && (errors.Is(writeErr, grcsync.ErrRecordChanged) || !matchesRowComparison(record, item.request.Expected)):
				results[item.index].Changed = record
			default:
				results[item.index].Err = writeErr
			}
		}
	}
	return results
}

func matchesRowComparison(record *grcsync.RemoteRecord, expected map[string]string) bool {
	fields := maps.Clone(record.Fields)
	for _, name := range record.Unreported {
		fields[name] = expected[name]
	}
	return len(grcsync.ChangedFields(expected, fields)) == 0
}

func rowHoldsWrite(record *grcsync.RemoteRecord, item sheetFieldUpdate) bool {
	for _, name := range item.request.Names {
		value, present := record.Fields[name]
		if !present || slices.Contains(record.Absent, name) || value != item.wanted[name] {
			return false
		}
	}
	return true
}

var rowColumnFields = map[string]string{
	"Reference ID": "reference_id", "Name": "name", "Status": "status",
	"Description": "description", "Mapped Policies": "mapped_policies", "Mapped Evidence Tasks": "mapped_evidence_tasks",
	"Risk Level": "risk_level", "Category": "category", "Framework Codes": "framework_codes",
	"Implemented Date": "implemented_date", "Tested Date": "tested_date", "Priority": "priority",
	"Collection Interval": "collection_interval", "Framework": "framework", "Last Collected": "last_collected", "Next Due": "next_due",
}

func (p *GDriveSyncProvider) writeRow(ctx context.Context, kind, sheet, ref string, data *SheetData, names []string, create bool) error {
	current, records, err := p.readSheetRows(ctx, kind, sheet)
	if err != nil {
		if create {
			return nothingSent{err}
		}
		return err
	}
	if err := current.invalidRows[ref]; err != nil {
		return nothingSent{err}
	}
	// This read locates the row and checks duplicate IDs. The engine checked
	// the compared values immediately before calling the adapter.
	if create && records[ref] != nil {
		return nothingSent{fmt.Errorf("row %s already exists in Drive sheet %s; verify the link before publishing", ref, sheet)}
	}
	if !create && records[ref] == nil {
		return missingRow{rowID(sheet, ref)}
	}
	if compared := grcsync.ComparedWriteFields(ctx); !create && compared != nil && !maps.Equal(compared, records[ref].Fields) {
		return fmt.Errorf("row %s in Drive changed while locating it: %w", ref, grcsync.ErrRecordChanged)
	}
	headers := slices.Clone(current.Headers)
	refColumn := slices.Index(headers, "Reference ID")
	rowIndex := len(current.Rows)
	if !create {
		for i, row := range current.Rows {
			if getCell(row, refColumn) == ref {
				rowIndex = i
				break
			}
		}
	}
	var old []string
	if !create {
		old = current.Rows[rowIndex]
	}
	headers, row := sheetRow(headers, old, data, names, create)
	if kind == "control" {
		if client, ok := p.driveClient.(*APIClient); ok {
			if err := client.ensureStatusFormatting(readContext(ctx), sheet, current.tabID, headers); err != nil {
				return nothingSent{err}
			}
		}
	}
	if create {
		ctx = guardRowCreate(ctx)
	} else {
		before := ctx
		ctx = httpretry.WithRetryCheck(ctx, func() error {
			if err := httpretry.CheckRetry(before); err != nil {
				return err
			}
			present, _, err := p.readSheetRows(before, kind, sheet)
			if err != nil {
				return err
			}
			if current.tabID != present.tabID || current.tabTitle != present.tabTitle ||
				!slices.Equal(current.Headers, present.Headers) || rowIndex >= len(present.Rows) ||
				getCell(present.Rows[rowIndex], refColumn) != ref {
				return fmt.Errorf("row %s in Drive moved before the write could be retried: %w", ref, grcsync.ErrRecordChanged)
			}
			return nil
		})
	}
	if client, ok := p.driveClient.(interface {
		updateSheetRow(context.Context, string, string, []string, []string, []string, int, int) error
	}); ok {
		return client.updateSheetRow(ctx, sheet, current.tabTitle, headers, old, row, rowIndex+2, len(current.Headers))
	}
	current.Headers, current.Title = headers, data.Title
	if create {
		current.Rows = append(current.Rows, row)
	} else {
		current.Rows[rowIndex] = row
	}
	return p.driveClient.UpdateSheetData(ctx, sheet, current)
}

func sheetRow(headers, old []string, data *SheetData, names []string, create bool) ([]string, []string) {
	row := slices.Clone(old)
	index := map[string]int{}
	for i, header := range data.Headers {
		index[header] = i
		if slices.Contains(headers, header) {
			continue
		}
		headers = append(headers, header)
	}
	for len(row) < len(headers) {
		row = append(row, "")
	}
	for i, header := range headers {
		field := rowColumnFields[header]
		if strings.HasPrefix(header, frameworkHeaderPrefix) {
			field = "framework_codes"
		}
		if field == "" || !create && !slices.Contains(names, field) {
			continue
		}
		if candidate, found := index[header]; found {
			row[i] = data.Rows[0][candidate]
		} else if field == "framework_codes" {
			row[i] = ""
		}
	}
	return headers, row
}

// readContext keeps cancellation and values while clearing the guard for resending a write.
func readContext(ctx context.Context) context.Context {
	return httpretry.WithRetryCheck(ctx, func() error { return nil })
}
