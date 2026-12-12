// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package adapters

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/grctool/grctool/internal/domain"
	tugboatmodels "github.com/grctool/grctool/internal/tugboat/models"
)

// link is an entry of a list of linked records: the ID of one, and the record
// itself when the answer embeds it.
type link struct {
	id     string
	object json.RawMessage
}

// said reports whether an answer carried a field. Null says nothing.
func said(raw json.RawMessage) bool {
	raw = bytes.TrimSpace(raw)
	return len(raw) > 0 && !bytes.Equal(raw, []byte("null"))
}

// readLinks reads a list of linked records. An entry is an ID, as a string or a
// number, or an object that has one. If it holds anything else the list as a
// whole is not read: which records it names is then not known.
func readLinks(field string, raw json.RawMessage) ([]link, error) {
	if !said(raw) {
		return nil, nil
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, fmt.Errorf("cannot read %s: it is not a list", field)
	}
	links := make([]link, 0, len(entries))
	for i, entry := range entries {
		item := link{id: readID(entry)}
		var object struct {
			ID json.RawMessage `json:"id"`
		}
		if item.id == "" && json.Unmarshal(entry, &object) == nil {
			item = link{id: readID(object.ID), object: entry}
		}
		if item.id == "" {
			return nil, fmt.Errorf("cannot read %s: entry %d has no ID", field, i+1)
		}
		links = append(links, item)
	}
	return links, nil
}

// readID reads an ID, or returns "".
func readID(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return strings.TrimSpace(text)
	}
	var number int64
	if json.Unmarshal(raw, &number) == nil && number > 0 {
		return strconv.FormatInt(number, 10)
	}
	return ""
}

// preferred returns the first of two fields for the same links, unless only the
// second names any.
func preferred(first, second json.RawMessage) bool {
	var entries []json.RawMessage
	empty := !said(first) || json.Unmarshal(first, &entries) == nil && len(entries) == 0
	return !empty || !said(second)
}

// Every conversion of links returns a copy of each linked record. One for which
// only the ID was sent has nothing but that ID, and is completed from the
// stored record.

// taskControls converts the controls of an evidence task. Asked for, they come
// in parent_org_controls, and else in controls.
func (t *TugboatToDomain) taskControls(parents, controls json.RawMessage) ([]domain.Control, error) {
	if preferred(parents, controls) {
		return t.ConvertControls("parent_org_controls", parents)
	}
	links, err := readLinks("controls", controls)
	if err != nil {
		return nil, err
	}
	converted := make([]domain.Control, len(links))
	for i, l := range links {
		converted[i] = t.embeddedControl(l)
	}
	return converted, nil
}

// ConvertControls converts a list of controls that another record is linked to.
func (t *TugboatToDomain) ConvertControls(field string, raw json.RawMessage) ([]domain.Control, error) {
	links, err := readLinks(field, raw)
	if err != nil {
		return nil, err
	}
	converted := make([]domain.Control, len(links))
	for i, l := range links {
		var control tugboatmodels.Control
		if l.object != nil && json.Unmarshal(l.object, &control) == nil {
			converted[i] = t.ConvertControl(control)
			continue
		}
		converted[i] = t.embeddedControl(l)
		converted[i].ExternalIDs = map[string]string{"tugboat": l.id}
	}
	return converted, nil
}

func (t *TugboatToDomain) embeddedControl(l link) domain.Control {
	var control domain.Control
	if l.object != nil {
		fields := map[string]any{}
		if json.Unmarshal(l.object, &fields) == nil {
			control = t.convertEmbeddedControl(fields)
		}
	}
	control.ID = l.id
	return control
}

// controlTasks converts the evidence tasks that a control lists, which come in
// either field.
func (t *TugboatToDomain) controlTasks(tasks, evidence json.RawMessage) ([]domain.EvidenceTask, error) {
	field, raw := "org_evidence", evidence
	if preferred(tasks, evidence) {
		field, raw = "evidence_tasks", tasks
	}
	links, err := readLinks(field, raw)
	if err != nil {
		return nil, err
	}
	converted := make([]domain.EvidenceTask, len(links))
	for i, l := range links {
		if l.object != nil {
			fields := map[string]any{}
			var within struct {
				Controls json.RawMessage `json:"controls"`
			}
			if json.Unmarshal(l.object, &fields) == nil {
				converted[i] = t.convertEmbeddedEvidenceTask(fields)
			}
			if err = json.Unmarshal(l.object, &within); err != nil {
				return nil, errors.Join(fmt.Errorf("cannot read %s", field), err)
			}
			controls, err := readLinks("controls", within.Controls)
			if err != nil {
				return nil, fmt.Errorf("%s: entry %d: %w", field, i+1, err)
			}
			converted[i].Controls = linkIDs(controls)
		}
		converted[i].ID = l.id
	}
	return converted, nil
}

func linkIDs(links []link) []string {
	if links == nil {
		return nil
	}
	ids := make([]string, len(links))
	for i, l := range links {
		ids[i] = l.id
	}
	return ids
}
