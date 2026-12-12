// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"fmt"
	"slices"
	"strings"

	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/registry"
	"github.com/grctool/grctool/internal/storage"
	"github.com/spf13/cobra"
)

// The control is the common end of both kinds of link, so the commands live
// under `control` and name the other end with a typed flag.

func init() {
	for _, linked := range []bool{true, false} {
		use, short := "link", "Link a control to evidence tasks and policies"
		if !linked {
			use, short = "unlink", "Remove links between a control and evidence tasks or policies"
		}
		c := &cobra.Command{
			Use:   use + " <control-ref>",
			Short: short,
			Long: short + `.

References may be written in any spelling the ledger accepts (CC6.1, CC-06.1),
and --task and --policy may be repeated. An unknown, ambiguous or wrong-type
reference is an error and nothing is changed. Linking twice is harmless;
unlinking what is not linked is an error.

The links are kept in the task and policy records. For a record a provider
knows, changes made here are also written to docs/link_edits.json and applied
again whenever a sync saves the record, so a sync neither drops a link you
added nor brings back one you removed.

No provider is needed.`,
			Example: "  grctool control " + use + " CC6.1 --task ET-0001 --policy POL-0001",
			Args:    cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return runControlLink(cmd, args[0], linked)
			},
			SilenceUsage: true,
		}
		c.Flags().StringArray("task", nil, "evidence task reference (repeatable)")
		c.Flags().StringArray("policy", nil, "policy reference (repeatable)")
		controlCmd.AddCommand(c)
	}
}

func runControlLink(cmd *cobra.Command, controlRef string, linked bool) error {
	taskRefs, _ := cmd.Flags().GetStringArray("task")
	policyRefs, _ := cmd.Flags().GetStringArray("policy")
	if len(taskRefs)+len(policyRefs) == 0 {
		return fmt.Errorf("name what to %s with --task or --policy", cmd.Name())
	}
	cfg, err := loadConfigForEntities()
	if err != nil {
		return err
	}
	return withDataLock(cfg.Storage.DataDir, func() error {
		store, err := storage.NewStorage(cfg.Storage)
		if err != nil {
			return err
		}
		docs, err := loadLinkDocuments(store)
		if err != nil {
			return err
		}
		control, err := docs.control(controlRef)
		if err != nil {
			return err
		}
		var tasks []*domain.EvidenceTask
		for _, ref := range taskRefs {
			task, taskErr := docs.task(ref)
			if taskErr != nil {
				return taskErr
			}
			tasks = append(tasks, task)
		}
		var policies []*domain.Policy
		for _, ref := range policyRefs {
			policy, policyErr := docs.policy(ref)
			if policyErr != nil {
				return policyErr
			}
			policies = append(policies, policy)
		}
		lines, err := changeLinks(store, *control, tasks, policies, linked)
		if err != nil {
			return err
		}
		for _, line := range lines {
			fmt.Fprintln(cmd.OutOrStdout(), line)
		}
		return nil
	})
}

// changeLinks links or unlinks one control and reports each pair. Every check
// is made before the first write. The caller holds the data lock.
func changeLinks(store *storage.Storage, control domain.Control, tasks []*domain.EvidenceTask, policies []*domain.Policy, linked bool) ([]string, error) {
	// The file of recorded edits matters only for records a provider knows.
	recorded := slices.ContainsFunc(tasks, func(t *domain.EvidenceTask) bool { return storage.ProviderKnows(t.ID, t.ExternalIDs) }) ||
		slices.ContainsFunc(policies, func(p *domain.Policy) bool { return storage.ProviderKnows(p.ID, p.ExternalIDs) })
	var edits storage.LinkEdits
	if recorded {
		var err error
		if edits, err = store.LoadLinkEdits(); err != nil {
			return nil, err
		}
	}
	name := refOrID(control.ReferenceID, control.ID)
	var lines []string
	var saves []func() error
	changedEdits := false
	reverse := false // the control record itself lists one of the tasks

	// plan checks one pair. The edit it hands to save is also recorded if a
	// provider knows the record.
	plan := func(kind, ref, id string, has, known bool, recordedIn *map[string]*storage.LinkEdit, save func(*storage.LinkEdit) error) error {
		if !linked && !has {
			return fmt.Errorf("%s is not linked to %s %s; nothing was changed", name, kind, ref)
		}
		edit := &storage.LinkEdit{}
		edit.Set(control.ID, linked)
		if known {
			changedEdits = storage.EditFor(recordedIn, id).Set(control.ID, linked) || changedEdits
		}
		switch {
		case linked && has:
			lines = append(lines, fmt.Sprintf("%s is already linked to %s %s", name, kind, ref))
			return nil
		case linked:
			lines = append(lines, fmt.Sprintf("Linked %s to %s %s", name, kind, ref))
		default:
			lines = append(lines, fmt.Sprintf("Unlinked %s from %s %s", name, kind, ref))
		}
		saves = append(saves, func() error { return save(edit) })
		return nil
	}

	for _, task := range tasks {
		fromControl := slices.ContainsFunc(control.RelatedEvidenceTasks, func(t domain.EvidenceTask) bool { return t.ID == task.ID })
		reverse = reverse || fromControl
		has := fromControl || taskHasControl(*task, control)
		err := plan("evidence task", refOrID(task.ReferenceID, task.ID), task.ID, has, storage.ProviderKnows(task.ID, task.ExternalIDs), &edits.Tasks,
			func(edit *storage.LinkEdit) error {
				if err := store.ApplyTaskLinkEdit(task, edit); err != nil {
					return err
				}
				return store.SaveEvidenceTask(task)
			})
		if err != nil {
			return nil, err
		}
	}
	for _, policy := range policies {
		err := plan("policy", refOrID(policy.ReferenceID, policy.ID), policy.ID, policyHasControl(*policy, control),
			storage.ProviderKnows(policy.ID, policy.ExternalIDs), &edits.Policies,
			func(edit *storage.LinkEdit) error {
				if err := store.ApplyPolicyLinkEdit(policy, edit); err != nil {
					return err
				}
				return store.SavePolicy(policy)
			})
		if err != nil {
			return nil, err
		}
	}

	// The edits go first: saving a record applies them, and a run stopped half
	// way is finished by running it again.
	if changedEdits {
		if err := store.SaveLinkEdits(edits); err != nil {
			return nil, err
		}
	}
	for _, save := range saves {
		if err := save(); err != nil {
			return nil, err
		}
	}
	if reverse && !linked {
		control.RelatedEvidenceTasks = slices.DeleteFunc(control.RelatedEvidenceTasks, func(t domain.EvidenceTask) bool {
			return slices.ContainsFunc(tasks, func(task *domain.EvidenceTask) bool { return task.ID == t.ID })
		})
		if err := store.SaveControl(&control); err != nil {
			return nil, err
		}
	}
	return lines, nil
}

func taskHasControl(task domain.EvidenceTask, control domain.Control) bool {
	return slices.ContainsFunc(task.Controls, func(v string) bool { return storage.ControlMatches(control, v) }) ||
		slices.ContainsFunc(task.RelatedControls, func(c domain.Control) bool { return storage.EmbeddedControlMatches(control, c) })
}

func policyHasControl(policy domain.Policy, control domain.Control) bool {
	return slices.ContainsFunc(policy.Controls, func(c domain.Control) bool { return storage.EmbeddedControlMatches(control, c) })
}

func refOrID(ref, id string) string {
	if strings.TrimSpace(ref) != "" {
		return ref
	}
	return id
}

// linkDocuments resolves references among the stored documents.
type linkDocuments struct {
	controls []domain.Control
	tasks    []domain.EvidenceTask
	policies []domain.Policy
}

func loadLinkDocuments(store *storage.Storage) (*linkDocuments, error) {
	var d linkDocuments
	var err error
	if d.controls, err = store.GetAllControls(); err != nil {
		return nil, err
	}
	if d.tasks, err = store.GetAllEvidenceTasks(); err != nil {
		return nil, err
	}
	if d.policies, err = store.GetAllPolicies(); err != nil {
		return nil, err
	}
	return &d, nil
}

// matchDocuments returns the documents ref names: the one with that id, or
// every one whose reference or external id it is.
func matchDocuments[T any](items []T, ref string, fields func(*T) (string, string, map[string]string)) []*T {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil
	}
	key := registry.ReferenceKey(ref)
	var found []*T
	for i := range items {
		id, reference, external := fields(&items[i])
		if id == ref {
			return []*T{&items[i]}
		}
		match := reference != "" && registry.ReferenceKey(reference) == key
		for _, externalID := range external {
			match = match || externalID == ref
		}
		if match {
			found = append(found, &items[i])
		}
	}
	return found
}

func (d *linkDocuments) matchControls(ref string) []*domain.Control {
	return matchDocuments(d.controls, ref, func(c *domain.Control) (string, string, map[string]string) {
		return c.ID, c.ReferenceID, c.ExternalIDs
	})
}

func (d *linkDocuments) matchTasks(ref string) []*domain.EvidenceTask {
	found := matchDocuments(d.tasks, ref, func(t *domain.EvidenceTask) (string, string, map[string]string) {
		return t.ID, t.ReferenceID, t.ExternalIDs
	})
	if len(found) > 0 {
		return found
	}
	// ET1 and ET 1 are ET-0001.
	if task, err := storage.ResolveEvidenceTask(d.tasks, ref); err == nil {
		return []*domain.EvidenceTask{task}
	}
	return nil
}

func (d *linkDocuments) matchPolicies(ref string) []*domain.Policy {
	return matchDocuments(d.policies, ref, func(p *domain.Policy) (string, string, map[string]string) {
		return p.ID, p.ReferenceID, p.ExternalIDs
	})
}

func oneDocument[T any](d *linkDocuments, kind, ref string, found []*T, id func(*T) string) (*T, error) {
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		for _, other := range []struct {
			kind string
			n    int
		}{
			{"a control", len(d.matchControls(ref))},
			{"an evidence task", len(d.matchTasks(ref))},
			{"a policy", len(d.matchPolicies(ref))},
		} {
			if other.n > 0 {
				return nil, fmt.Errorf("%s is %s, not %s; nothing was changed", ref, other.kind, article(kind))
			}
		}
		return nil, fmt.Errorf("no %s %s; nothing was changed", kind, ref)
	default:
		ids := make([]string, len(found))
		for i := range found {
			ids[i] = id(found[i])
		}
		return nil, fmt.Errorf("%s names more than one %s (ids %s); use an id; nothing was changed", ref, kind, strings.Join(ids, ", "))
	}
}

func article(kind string) string {
	if strings.HasPrefix(kind, "e") {
		return "an " + kind
	}
	return "a " + kind
}

func (d *linkDocuments) control(ref string) (*domain.Control, error) {
	return oneDocument(d, "control", ref, d.matchControls(ref), func(c *domain.Control) string { return c.ID })
}

func (d *linkDocuments) task(ref string) (*domain.EvidenceTask, error) {
	return oneDocument(d, "evidence task", ref, d.matchTasks(ref), func(t *domain.EvidenceTask) string { return t.ID })
}

func (d *linkDocuments) policy(ref string) (*domain.Policy, error) {
	return oneDocument(d, "policy", ref, d.matchPolicies(ref), func(p *domain.Policy) string { return p.ID })
}

// resolveControls resolves the --control values of a command that creates a
// record, before anything is created.
func resolveControls(store *storage.Storage, refs []string) ([]domain.Control, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	docs, err := loadLinkDocuments(store)
	if err != nil {
		return nil, err
	}
	var controls []domain.Control
	for _, ref := range refs {
		control, err := docs.control(ref)
		if err != nil {
			return nil, err
		}
		controls = append(controls, *control)
	}
	return controls, nil
}

// linkedPoliciesSection lists the policies linked to a control. The section is
// always present so a control with none is explicit.
func linkedPoliciesSection(control *domain.Control, policies []domain.Policy) string {
	var lines []string
	for _, policy := range policies {
		if policyHasControl(policy, *control) {
			lines = append(lines, fmt.Sprintf("- %s %s", refOrID(policy.ReferenceID, policy.ID), policy.Name))
		}
	}
	return linkSection("Related policies", lines)
}

// linkedControlsSection lists the controls linked to a policy.
func linkedControlsSection(policy *domain.Policy, controls []domain.Control) string {
	var lines []string
	for _, linked := range policy.Controls {
		line := "- " + refOrID(linked.ReferenceID, linked.ID) + " " + linked.Name
		for _, control := range controls {
			if storage.EmbeddedControlMatches(control, linked) {
				line = fmt.Sprintf("- %s %s", refOrID(control.ReferenceID, control.ID), control.Name)
				break
			}
		}
		lines = append(lines, line)
	}
	return linkSection("Linked controls", lines)
}

func linkSection(title string, lines []string) string {
	slices.Sort(lines)
	if len(lines) == 0 {
		lines = []string{"None"}
	}
	return "\n\n## " + title + "\n\n" + strings.Join(lines, "\n") + "\n"
}
