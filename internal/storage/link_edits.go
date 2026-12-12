// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/naming"
	"github.com/grctool/grctool/internal/registry"
)

// Links between documents live in the records, in the fields a sync writes:
// EvidenceTask.Controls and RelatedControls, and Policy.Controls. A provider
// does not always send them back, so the links a person adds to or removes from
// a record a provider knows are also written to <docs>/link_edits.json, and
// every save of that task, policy or control applies them again. A link made by
// hand therefore survives a sync, and one removed by hand stays removed. No
// sync writes a record that exists only here, so nothing is recorded for one.

// ProviderKnows reports whether a provider may send this record again. Records
// stored by early versions have no external ids but a provider's numeric id.
func ProviderKnows(id string, externalIDs map[string]string) bool {
	return len(externalIDs) > 0 || id != "" && strings.Trim(id, "0123456789") == ""
}

// LinkEdit is the hand-made changes to one record's control links, as control
// entity ids.
type LinkEdit struct {
	Added   []string `json:"added,omitempty"`
	Removed []string `json:"removed,omitempty"`
}

// Set records the latest decision about one control and reports a change.
func (e *LinkEdit) Set(controlID string, linked bool) bool {
	to, from := &e.Added, &e.Removed
	if !linked {
		to, from = from, to
	}
	changed := false
	if i := slices.Index(*from, controlID); i >= 0 {
		*from = slices.Delete(*from, i, i+1)
		changed = true
	}
	if !slices.Contains(*to, controlID) {
		*to = append(*to, controlID)
		changed = true
	}
	return changed
}

// LinkEdits is the whole file, keyed by task or policy entity id.
type LinkEdits struct {
	Tasks    map[string]*LinkEdit `json:"tasks,omitempty"`
	Policies map[string]*LinkEdit `json:"policies,omitempty"`
}

// EditFor returns the entry for id in m, creating it.
func EditFor(m *map[string]*LinkEdit, id string) *LinkEdit {
	if *m == nil {
		*m = map[string]*LinkEdit{}
	}
	if (*m)[id] == nil {
		(*m)[id] = &LinkEdit{}
	}
	return (*m)[id]
}

// LinkedIDs returns, by kind of record, the local IDs that hand-made link
// changes name. A record that is not stored keeps its ID by them.
func (us *Storage) LinkedIDs() (map[string][]string, error) {
	edits, err := us.LoadLinkEdits()
	if err != nil {
		return nil, err
	}
	ids := map[string][]string{"evidence_task": slices.Collect(maps.Keys(edits.Tasks)), "policy": slices.Collect(maps.Keys(edits.Policies))}
	for _, changes := range []map[string]*LinkEdit{edits.Tasks, edits.Policies} {
		for _, edit := range changes {
			if edit != nil {
				ids["control"] = slices.Concat(ids["control"], edit.Added, edit.Removed)
			}
		}
	}
	return ids, nil
}

func (us *Storage) linkEditsPath() string { return filepath.Join(us.docsDir, "link_edits.json") }

// LoadLinkEdits reads the hand-made link changes. A missing file is empty; an
// unreadable one is an error, so that no save silently drops them.
func (us *Storage) LoadLinkEdits() (LinkEdits, error) {
	var edits LinkEdits
	if err := us.checkLinkEditsPath(); err != nil {
		return edits, err
	}
	data, err := naming.ReadRegularFile(us.linkEditsPath())
	if errors.Is(err, os.ErrNotExist) {
		return edits, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &edits)
	}
	if err != nil {
		return edits, fmt.Errorf("read %s: %w", us.linkEditsPath(), err)
	}
	return edits, nil
}

// SaveLinkEdits replaces the file atomically. The caller holds the data lock.
func (us *Storage) SaveLinkEdits(edits LinkEdits) error {
	data, err := json.MarshalIndent(edits, "", "  ")
	if err != nil {
		return err
	}
	if err := us.checkLinkEditsPath(); err != nil {
		return err
	}
	return config.WriteNewFile(us.linkEditsPath(), append(data, '\n'), 0o600)
}

// checkLinkEditsPath refuses a link below the data folder's own folders. A docs
// folder configured outside the data folder is the user's own choice.
func (us *Storage) checkLinkEditsPath() error {
	relative, err := filepath.Rel(us.dataDir, us.linkEditsPath())
	if err != nil || !filepath.IsLocal(relative) {
		return nil
	}
	return naming.CheckDataPath(us.dataDir, us.linkEditsPath())
}

// ControlMatches reports whether a stored link value names the control: its
// id, its Tugboat id, or any spelling of its reference. A control whose Tugboat
// id was already another control's id is only named by its own: a link to that
// number means the other. No other provider sends links by its own ids.
func ControlMatches(control domain.Control, value string) bool {
	value = strings.TrimSpace(value)
	if value == "" {
		return false
	}
	if value == control.ID {
		return true
	}
	if id := domain.ExternalID(control.ExternalIDs, tugboatProvider); domain.SameExternalID(id, value) && !strings.HasPrefix(control.ID, tugboatProvider+"-"+id) {
		return true
	}
	return control.ReferenceID != "" && registry.ReferenceKey(value) == registry.ReferenceKey(control.ReferenceID)
}

// EmbeddedControlMatches is ControlMatches for a control copied into a record.
// The copy's id decides; its reference is used only when it has no id.
func EmbeddedControlMatches(control, embedded domain.Control) bool {
	if embedded.ID != "" {
		return ControlMatches(control, embedded.ID)
	}
	return ControlMatches(control, embedded.ReferenceID)
}

// EmbeddedControl is the copy of a control that a record carries.
func EmbeddedControl(control domain.Control) domain.Control {
	control.RelatedEvidenceTasks = nil
	control.SyncMetadata = nil
	return control
}

// controlsByID returns the controls in which those the values name are found.
func (us *Storage) controlsByID(values ...string) (map[string]domain.Control, []domain.Control, error) {
	all, _, err := recordsFor[domain.Control](us, us.controlsPath(), values...)
	if err != nil {
		return nil, nil, err
	}
	byID := make(map[string]domain.Control, len(all))
	for _, c := range all {
		byID[c.ID] = c
	}
	return byID, all, nil
}

// removedControl stands for a removed link whose control may be gone.
func removedControl(byID map[string]domain.Control, id string) domain.Control {
	if c, ok := byID[id]; ok {
		return c
	}
	return domain.Control{ID: id}
}

// ApplyLinkEdits changes a record's links as every save of it does.
func (us *Storage) ApplyLinkEdits(record any) error {
	switch r := record.(type) {
	case *domain.Policy:
		return us.applyPolicyLinkEdits(r)
	case *domain.Control:
		return us.applyControlLinkEdits(r)
	case *domain.EvidenceTask:
		return us.applyTaskLinkEdits(r)
	}
	return fmt.Errorf("unknown entity %T", record)
}

func (us *Storage) applyTaskLinkEdits(task *domain.EvidenceTask) error {
	if !ProviderKnows(task.ID, task.ExternalIDs) {
		return nil
	}
	edits, err := us.LoadLinkEdits()
	if err != nil {
		return err
	}
	return us.ApplyTaskLinkEdit(task, edits.Tasks[task.ID])
}

// ApplyTaskLinkEdit changes the task's links as the edit says.
func (us *Storage) ApplyTaskLinkEdit(task *domain.EvidenceTask, edit *LinkEdit) error {
	if edit == nil {
		return nil
	}
	byID, all, err := us.controlsByID(slices.Concat(edit.Removed, edit.Added, task.Controls)...)
	if err != nil {
		return err
	}
	for _, id := range edit.Removed {
		control := removedControl(byID, id)
		task.Controls = slices.DeleteFunc(task.Controls, func(v string) bool { return ControlMatches(control, v) })
		task.RelatedControls = slices.DeleteFunc(task.RelatedControls, func(c domain.Control) bool { return EmbeddedControlMatches(control, c) })
	}
	for _, id := range edit.Added {
		control := removedControl(byID, id)
		if !slices.ContainsFunc(task.Controls, func(v string) bool { return ControlMatches(control, v) }) {
			task.Controls = append(task.Controls, id)
		}
	}
	if len(edit.Added) == 0 {
		return nil
	}
	// Some readers look only at the copies once there are any, so every linked
	// control gets one.
	for _, value := range task.Controls {
		for _, control := range all {
			if ControlMatches(control, value) {
				if !slices.ContainsFunc(task.RelatedControls, func(c domain.Control) bool { return EmbeddedControlMatches(control, c) }) {
					task.RelatedControls = append(task.RelatedControls, EmbeddedControl(control))
				}
				break
			}
		}
	}
	return nil
}

func (us *Storage) applyPolicyLinkEdits(policy *domain.Policy) error {
	if !ProviderKnows(policy.ID, policy.ExternalIDs) {
		return nil
	}
	edits, err := us.LoadLinkEdits()
	if err != nil {
		return err
	}
	return us.ApplyPolicyLinkEdit(policy, edits.Policies[policy.ID])
}

// ApplyPolicyLinkEdit changes the policy's links as the edit says.
func (us *Storage) ApplyPolicyLinkEdit(policy *domain.Policy, edit *LinkEdit) error {
	if edit == nil {
		return nil
	}
	byID, _, err := us.controlsByID(slices.Concat(edit.Removed, edit.Added)...)
	if err != nil {
		return err
	}
	for _, id := range edit.Removed {
		control := removedControl(byID, id)
		policy.Controls = slices.DeleteFunc(policy.Controls, func(c domain.Control) bool { return EmbeddedControlMatches(control, c) })
	}
	for _, id := range edit.Added {
		control := removedControl(byID, id)
		if !slices.ContainsFunc(policy.Controls, func(c domain.Control) bool { return EmbeddedControlMatches(control, c) }) {
			policy.Controls = append(policy.Controls, EmbeddedControl(control))
		}
	}
	return nil
}

// applyControlLinkEdits removes, from the control's own list of tasks, the
// tasks a person unlinked from it.
func (us *Storage) applyControlLinkEdits(control *domain.Control) error {
	if !slices.ContainsFunc(control.RelatedEvidenceTasks, func(t domain.EvidenceTask) bool { return ProviderKnows(t.ID, t.ExternalIDs) }) {
		return nil
	}
	edits, err := us.LoadLinkEdits()
	if err != nil {
		return err
	}
	control.RelatedEvidenceTasks = slices.DeleteFunc(control.RelatedEvidenceTasks, func(t domain.EvidenceTask) bool {
		edit := edits.Tasks[t.ID]
		return edit != nil && slices.Contains(edit.Removed, control.ID)
	})
	return nil
}
