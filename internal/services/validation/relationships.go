// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"fmt"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/storage"
	"github.com/grctool/grctool/internal/taskref"
)

type entityCatalog struct {
	controls []domain.Control
	policies []domain.Policy
	tasks    []domain.EvidenceTask

	controlKeys map[string]struct{}
	policyKeys  map[string]struct{}
}

func addKey(keys map[string]struct{}, value string) {
	if value == "" {
		return
	}
	keys[value] = struct{}{}
}

func addControlKeys(keys map[string]struct{}, control domain.Control) {
	addKey(keys, control.ReferenceID)
	for _, externalID := range control.ExternalIDs {
		addKey(keys, externalID)
	}
}

func addPolicyKeys(keys map[string]struct{}, policy domain.Policy) {
	addKey(keys, policy.ReferenceID)
	if norm, err := domain.NormalizePolicyReference(policy.ReferenceID); err == nil {
		addKey(keys, norm)
	}
	for _, externalID := range policy.ExternalIDs {
		addKey(keys, externalID)
	}
}

func newEntityCatalog(policies []domain.Policy, controls []domain.Control, tasks []domain.EvidenceTask) *entityCatalog {
	catalog := &entityCatalog{
		controls:    controls,
		policies:    policies,
		tasks:       tasks,
		controlKeys: make(map[string]struct{}),
		policyKeys:  make(map[string]struct{}),
	}
	for _, p := range policies {
		addPolicyKeys(catalog.policyKeys, p)
	}
	for _, c := range controls {
		addControlKeys(catalog.controlKeys, c)
	}
	return catalog
}

func (c *entityCatalog) controlMatchesRef(control domain.Control, ref string) bool {
	if ref == control.ID {
		return true
	}
	for _, externalID := range control.ExternalIDs {
		if ref == externalID {
			return true
		}
	}
	if _, ok := c.controlKeys[ref]; ok {
		return true
	}
	if control.ReferenceID != "" && domain.StructuralReferencesEquivalent(ref, control.ReferenceID) {
		return true
	}
	return false
}

func (c *entityCatalog) hasControl(ref string) bool {
	if ref == "" {
		return true
	}
	if domain.IsBareNumericReference(ref) {
		for _, control := range c.controls {
			if control.ID == ref {
				return true
			}
			for _, externalID := range control.ExternalIDs {
				if externalID == ref {
					return true
				}
			}
		}
		return false
	}
	for _, control := range c.controls {
		if c.controlMatchesRef(control, ref) {
			return true
		}
	}
	return false
}

func (c *entityCatalog) policyMatchesRef(policy domain.Policy, ref string) bool {
	if ref == policy.ID {
		return true
	}
	for _, externalID := range policy.ExternalIDs {
		if ref == externalID {
			return true
		}
	}
	if _, ok := c.policyKeys[ref]; ok {
		return true
	}
	if norm, err := domain.NormalizePolicyReference(ref); err == nil {
		if _, ok := c.policyKeys[norm]; ok {
			return true
		}
	}
	return false
}

func (c *entityCatalog) hasPolicy(ref string) bool {
	if ref == "" {
		return true
	}
	if domain.IsBareNumericReference(ref) {
		for _, policy := range c.policies {
			if policy.ID == ref {
				return true
			}
			for _, externalID := range policy.ExternalIDs {
				if externalID == ref {
					return true
				}
			}
		}
		return false
	}
	for _, policy := range c.policies {
		if c.policyMatchesRef(policy, ref) {
			return true
		}
	}
	return false
}

func (c *entityCatalog) hasEvidenceTask(ref string) bool {
	if ref == "" {
		return true
	}
	if domain.IsBareNumericReference(ref) {
		for _, task := range c.tasks {
			if task.ID == ref {
				return true
			}
			for _, externalID := range task.ExternalIDs {
				if externalID == ref {
					return true
				}
			}
		}
		return false
	}
	if _, err := taskref.Resolve(c.tasks, ref); err == nil {
		return true
	}
	return false
}

func validateStoredRelationships(store *storage.Storage) (*RelationshipValidation, []ValidationIssue, error) {
	policies, err := store.GetAllPolicies()
	if err != nil {
		return nil, nil, err
	}
	controls, err := store.GetAllControls()
	if err != nil {
		return nil, nil, err
	}
	tasks, err := store.GetAllEvidenceTasks()
	if err != nil {
		return nil, nil, err
	}

	catalog := newEntityCatalog(policies, controls, tasks)

	validation := &RelationshipValidation{}
	var issues []ValidationIssue

	var uncheckedControlRefs int
	var uncheckedPolicyRefs int
	var uncheckedTaskRefs int

	for _, policy := range policies {
		first := len(issues)
		for _, ctrl := range policy.Controls {
			if ctrl.ID == "" {
				continue
			}
			if len(controls) == 0 {
				uncheckedControlRefs++
				continue
			}
			if catalog.hasControl(ctrl.ID) {
				continue
			}
			validation.BrokenControlReferences++
			issues = append(issues, ValidationIssue{
				Type:        "critical",
				Category:    "relationship",
				ID:          policy.ID,
				Description: fmt.Sprintf("Policy '%s' references missing control %s", policy.Name, ctrl.ID),
			})
		}
		ofRecord(issues[first:], policy.ReferenceID, policy.ExternalIDs)
	}

	for _, control := range controls {
		first := len(issues)
		for _, task := range control.RelatedEvidenceTasks {
			if task.ID == "" {
				continue
			}
			if len(tasks) == 0 {
				uncheckedTaskRefs++
				continue
			}
			if catalog.hasEvidenceTask(task.ID) {
				continue
			}
			issues = append(issues, ValidationIssue{
				Type:        "critical",
				Category:    "relationship",
				ID:          control.ID,
				Description: fmt.Sprintf("Control '%s' references missing evidence task %s", control.Name, task.ID),
			})
		}
		ofRecord(issues[first:], control.ReferenceID, control.ExternalIDs)
	}

	for _, task := range tasks {
		first := len(issues)
		linked := false
		for _, controlRef := range task.Controls {
			if controlRef == "" {
				continue
			}
			if len(controls) == 0 {
				uncheckedControlRefs++
				continue
			}
			if catalog.hasControl(controlRef) {
				linked = true
				continue
			}
			validation.BrokenControlReferences++
			issues = append(issues, ValidationIssue{
				Type:        "critical",
				Category:    "relationship",
				ID:          task.ID,
				Description: fmt.Sprintf("Evidence task '%s' references missing control %s", task.Name, controlRef),
			})
		}
		for _, policyRef := range task.Policies {
			if policyRef == "" {
				continue
			}
			if len(policies) == 0 {
				uncheckedPolicyRefs++
				continue
			}
			if catalog.hasPolicy(policyRef) {
				continue
			}
			validation.BrokenPolicyReferences++
			issues = append(issues, ValidationIssue{
				Type:        "critical",
				Category:    "relationship",
				ID:          task.ID,
				Description: fmt.Sprintf("Evidence task '%s' references missing policy %s", task.Name, policyRef),
			})
		}
		ofRecord(issues[first:], task.ReferenceID, task.ExternalIDs)
		if linked {
			validation.EvidenceWithControls++
		}
	}

	if uncheckedControlRefs > 0 {
		issues = append(issues, ValidationIssue{
			Type:        "warning",
			Category:    "relationship",
			ID:          "controls",
			Description: fmt.Sprintf("controls not present locally; %d references not checked", uncheckedControlRefs),
		})
	}
	if uncheckedPolicyRefs > 0 {
		issues = append(issues, ValidationIssue{
			Type:        "warning",
			Category:    "relationship",
			ID:          "policies",
			Description: fmt.Sprintf("policies not present locally; %d references not checked", uncheckedPolicyRefs),
		})
	}
	if uncheckedTaskRefs > 0 {
		issues = append(issues, ValidationIssue{
			Type:        "warning",
			Category:    "relationship",
			ID:          "evidence_tasks",
			Description: fmt.Sprintf("evidence tasks not present locally; %d references not checked", uncheckedTaskRefs),
		})
	}

	for _, control := range controls {
		if control.Associations != nil && control.Associations.Policies > 0 {
			validation.ControlsWithPolicies++
		}
	}

	return validation, issues, nil
}
