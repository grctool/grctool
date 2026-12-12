// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package tugboat

import (
	"encoding/json"
	"maps"
	"strings"

	"github.com/grctool/grctool/internal/domain"
	tugboatmodels "github.com/grctool/grctool/internal/tugboat/models"
)

// A list answer carries whatever the server chose to send, which is more than
// the basic models hold and less than a detail answer. The conversions here map
// every field that was sent and name it in Answered, so that a sync can keep
// the local value of each field the answer said nothing about.

// The domain fields that each API field supplies. A field that is only worked
// out from another is not among them: it fills an empty local field and
// replaces nothing. "a.b" is the field b of the object a.
var (
	policyFields = map[string][]string{
		"name": {"name"}, "description": {"description"}, "summary": {"summary"},
		"details": {"content"}, "framework": {"framework"}, "status": {"status"}, "category": {"category"},
		"version_num": {"version_num"}, "master_version_num": {"master_version_num"},
		"deprecation_notes": {"deprecation_notes"}, "tags": {"tags"}, "assignees": {"assignees"},
		"reviewers": {"reviewers"}, "controls": {"controls"}, "created_at": {"created_at"},
		"updated_at": {"updated_at"}, "current_version": {"version", "current_version"},
		"latest_version":              {"latest_version"},
		"association_counts.controls": {"control_count"}, "association_counts.procedures": {"procedure_count"},
		"association_counts.evidence": {"evidence_count"},
	}
	controlFields = map[string][]string{
		"name": {"name"}, "body": {"description"}, "category": {"category"}, "framework": {"framework"},
		"status": {"status"}, "risk": {"risk"}, "risk_level": {"risk_level"}, "help": {"help"},
		"is_auto_implemented": {"is_auto_implemented"}, "implemented_date": {"implemented_date"},
		"tested_date": {"tested_date"}, "codes": {"codes"}, "master_version_num": {"master_version_num"},
		"master_control_id": {"master_control_id"}, "org_id": {"org_id"}, "org_scope_id": {"org_scope_id"},
		"deprecation_notes": {"deprecation_notes"}, "tags": {"tags"}, "assignees": {"assignees"},
		"audit_projects": {"audit_projects"}, "jira_issues": {"jira_issues"},
		"framework_codes": {"framework_codes"}, "org_scope": {"org_scope"},
		"recommended_evidence_count": {"recommended_evidence_count"},
		"open_incident_count":        {"open_incident_count"}, "master_content": {"master_content"},
		"associations": {"associations"}, "org_evidence_metrics": {"org_evidence_metrics"},
		"evidence_tasks": {"related_evidence_tasks"}, "org_evidence": {"related_evidence_tasks"},
	}
	taskFields = map[string][]string{
		"name": {"name"}, "description": {"description"},
		"guidance": {"guidance"}, "master_content.guidance": {"guidance"},
		"collection_interval": {"collection_interval"}, "priority": {"priority"},
		"completed": {"completed"}, "status": {"status"}, "framework": {"framework"},
		"last_collected": {"last_collected"}, "next_due": {"next_due"},
		"due_days_before_end": {"due_days_before"}, "ad_hoc": {"ad_hoc"}, "sensitive": {"sensitive"},
		"created_at": {"created_at"}, "updated_at": {"updated_at"}, "assignees": {"assignees"},
		"tags": {"tags"}, "aec_status": {"aec_status"}, "audit_projects": {"audit_projects"},
		"jira_issues": {"jira_issues"}, "framework_codes": {"framework_codes"},
		"supported_integrations": {"supported_integrations"}, "subtask_metadata": {"subtask_metadata"},
		"last_reminded_at":    {"last_reminded_at"},
		"parent_org_controls": {"controls", "related_controls"}, "controls": {"controls", "related_controls"},
	}
)

// partial are the objects of which an answer may carry some fields only. The
// others stand for one thing, and are replaced as a whole.
var partial = []string{"association_counts", "master_content", "associations", "org_evidence_metrics"}

// decodeListed reads the item into dst one field at a time when a field does
// not have the type the model expects, and returns the fields that were read.
// A null field says nothing and is not returned.
func decodeListed(raw json.RawMessage, dst any) map[string]json.RawMessage {
	fields := map[string]json.RawMessage{}
	if json.Unmarshal(raw, &fields) != nil {
		return nil
	}
	for key, value := range fields {
		one, err := json.Marshal(map[string]json.RawMessage{key: value})
		if string(value) == "null" || err != nil || json.Unmarshal(one, dst) != nil {
			delete(fields, key)
		}
	}
	for _, key := range partial {
		within := map[string]json.RawMessage{}
		if json.Unmarshal(fields[key], &within) != nil {
			continue
		}
		maps.DeleteFunc(within, func(_ string, value json.RawMessage) bool { return string(value) == "null" })
		for name, value := range within {
			fields[key+"."+name] = value
		}
		if len(within) == 0 {
			delete(fields, key) // it says nothing
		}
	}
	return fields
}

// saysEmpty reports whether a JSON value is empty, however it is written.
func saysEmpty(raw json.RawMessage) bool {
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return false
	}
	switch v := value.(type) {
	case nil:
		return true
	case string:
		return v == ""
	case float64:
		return v == 0
	case bool:
		return !v
	case []any:
		return len(v) == 0
	case map[string]any:
		return len(v) == 0
	}
	return false
}

// answered names the domain fields that the answer's fields supplied. A value
// that was sent but that the conversion could not read is not counted.
func answered(converted any, fields map[string]json.RawMessage, names map[string][]string) map[string]bool {
	body, err := json.Marshal(converted)
	if err != nil {
		return nil
	}
	values := map[string]json.RawMessage{}
	if json.Unmarshal(body, &values) != nil {
		return nil
	}
	said := map[string]bool{}
	for key, sent := range fields {
		empty := saysEmpty(sent)
		if object, _, within := strings.Cut(key, "."); within && len(names[object]) > 0 {
			said[key] = true // the other fields of the object are kept
		}
		for _, name := range names[key] {
			switch string(values[name]) {
			case "", "null", `""`, "[]", "{}", `"0001-01-01T00:00:00Z"`:
				if !empty {
					continue
				}
			}
			said[name] = true
		}
	}
	return said
}

func (p *TugboatDataProvider) listedPolicy(item tugboatmodels.Policy) domain.Policy {
	if item.Raw == nil {
		return p.adapter.ConvertPolicy(item)
	}
	var full tugboatmodels.PolicyDetails
	fields := decodeListed(item.Raw, &full)
	policy := p.adapter.ConvertPolicy(full)
	if _, sent := fields["description"]; sent {
		policy.Description = full.Description // also when it is empty
	}
	if saysEmpty(fields["details"]) {
		policy.Content = "" // the current version stands in for it when it is stored
	}
	policy.Controls, policy.Unread = p.adapter.ConvertControls("controls", full.Controls)
	// The master policy takes part in allocating references, which a list
	// answer has never done.
	policy.MasterPolicyID = ""
	policy.Answered = answered(policy, fields, policyFields)
	var version map[string]json.RawMessage
	if json.Unmarshal(fields["current_version"], &version) == nil && policy.Answered != nil {
		if text, sent := version["content"]; sent && string(text) != "null" {
			policy.Answered[domain.VersionText] = true
		}
	}
	return policy
}

func (p *TugboatDataProvider) listedControl(item tugboatmodels.Control) domain.Control {
	if item.Raw == nil {
		return p.adapter.ConvertControl(item)
	}
	var full tugboatmodels.ControlDetails
	fields := decodeListed(item.Raw, &full)
	control := p.adapter.ConvertControl(full)
	control.Answered = answered(control, fields, controlFields)
	return control
}

func (p *TugboatDataProvider) listedTask(item tugboatmodels.EvidenceTask) domain.EvidenceTask {
	if item.Raw == nil {
		return p.adapter.ConvertEvidenceTask(item)
	}
	var full tugboatmodels.EvidenceTaskDetails
	fields := decodeListed(item.Raw, &full)
	task := p.adapter.ConvertEvidenceTask(full)
	// What was sent empty is empty, and not worked out.
	if _, sent := fields["status"]; sent {
		task.Status = full.Status
	}
	if _, sent := fields["priority"]; sent {
		task.Priority = full.Priority
	}
	if _, sent := fields["framework"]; sent {
		task.Framework = full.Framework
	}
	if saysEmpty(fields["next_due"]) {
		task.NextDue = nil
	}
	// Lists send these; the task models do not declare them.
	var extra struct {
		Guidance      string `json:"guidance"`
		DueDaysBefore int    `json:"due_days_before_end"`
		AdHoc         bool   `json:"ad_hoc"`
		Sensitive     bool   `json:"sensitive"`
	}
	decodeListed(item.Raw, &extra)
	if task.Guidance == "" {
		task.Guidance = extra.Guidance
	}
	task.DueDaysBefore, task.AdHoc, task.Sensitive = extra.DueDaysBefore, extra.AdHoc, extra.Sensitive
	task.Answered = answered(task, fields, taskFields)
	return task
}
