// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/events"
	"github.com/grctool/grctool/internal/registry"
	"github.com/grctool/grctool/internal/storage"
	"github.com/spf13/cobra"
)

// Creating and importing policies and controls without a provider.
//
//   - Entries are JSON: the shape `policy view`/the stored files use, one object
//     or an array.
//   - Policies get POL-NNNN from the ledger when the entry has no reference.
//     Controls must carry a framework code (CC6.1, AC1); no C<n> is issued here.
//   - An entry is the same entity as a stored one when its id matches. Importing
//     it again updates the stored record with the fields the file carries and
//     keeps its reference. An entry without an id is identified by its name
//     (policy) or reference (control), so re-running the same file never
//     duplicates. `add` never updates: an existing entity is an error.
//   - A reference that belongs to a different entity is rejected, never replaced.
//   - Every entry is checked before anything is written. One rejection means
//     nothing is written and the command exits non-zero.
//   - If writing fails after that (read-only directory, full disk), the ledger
//     and the entity files are put back, so nothing is left behind. If putting
//     them back fails too, the error says so and a second run of the same
//     command finishes the import.

var entityIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.\-]*$`)

type createMode int

const (
	modeAdd    createMode = iota // the entity must not exist
	modeImport                   // an existing entity with the same id is updated
)

// entityResult is one line of the success report.
type entityResult struct {
	Action      string `json:"action"` // created or updated
	ID          string `json:"id"`
	ReferenceID string `json:"reference_id"`
	Name        string `json:"name"`
}

// entityOps adapts one entity type to the shared create/import flow.
type entityOps[T any] struct {
	kind        string
	refRequired bool
	checkRef    func(string) error // nil when the reference may be claimed
	refForm     string             // human description of a valid reference
	fields      func(*T) (id, ref, name string)
	set         func(e *T, id, ref string)
	existing    []T
	holderOf    func(ref string) (string, bool) // live holder of a reference
	allocated   func(ref string) bool           // ever allocated (retired, reserved)
	register    func(*T) (string, error)
	saveLedger  func() error
	// snapshot records the ledgers and every entity file of this kind and
	// returns a function that puts them back.
	snapshot func() (func() error, error)
	save     func(*T) error
	saveNew  func(*T) error // save for an entity that is not stored yet
	prepare  func(*T)       // defaults for a new entity
	deriveID func(ref, name string) string
}

// normalizeName folds case, punctuation and spacing so that "Access  Control",
// "access-control" and "ACCESS CONTROL." are the same name.
func normalizeName(name string) string {
	var b strings.Builder
	space := true
	for _, r := range strings.ToLower(name) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			space = false
		} else if !space {
			b.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSpace(b.String())
}

func plural(kind string) string {
	if strings.HasSuffix(kind, "y") {
		return strings.TrimSuffix(kind, "y") + "ies"
	}
	return kind + "s"
}

func entityHash(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:6])
}

func applyEntities[T any](ops entityOps[T], raws []json.RawMessage, mode createMode, nowID string) ([]entityResult, error) {
	type planned struct {
		raw      json.RawMessage
		entity   T
		existing *T
		id, ref  string
	}
	byID := map[string]*T{}
	byName := map[string][]*T{}
	for i := range ops.existing {
		id, _, name := ops.fields(&ops.existing[i])
		byID[id] = &ops.existing[i]
		byName[normalizeName(name)] = append(byName[normalizeName(name)], &ops.existing[i])
	}

	var plans []planned
	var rejected []string
	reject := func(i int, name, why string) {
		label := fmt.Sprintf("entry %d", i+1)
		if name != "" {
			label += fmt.Sprintf(" (%s)", name)
		}
		rejected = append(rejected, fmt.Sprintf("  %s: %s", label, why))
	}
	seenID, seenRef := map[string]int{}, map[string]int{}

	for i, raw := range raws {
		var e T
		if err := json.Unmarshal(raw, &e); err != nil {
			reject(i, "", fmt.Sprintf("not a valid %s object: %v", ops.kind, err))
			continue
		}
		id, ref, name := ops.fields(&e)
		ref = strings.TrimSpace(ref)
		if name == "" {
			reject(i, "", "name is required")
			continue
		}
		if ref == "" && ops.refRequired {
			reject(i, name, fmt.Sprintf("reference_id is required (a framework code such as %s)", ops.refForm))
			continue
		}
		if ref != "" {
			if err := ops.checkRef(ref); err != nil {
				reject(i, name, err.Error())
				continue
			}
		}
		if id != "" && !entityIDPattern.MatchString(id) {
			reject(i, name, fmt.Sprintf("id %q may only contain letters, digits, '.' and '-'", id))
			continue
		}
		if id == "" && mode == modeImport {
			matches := byName[normalizeName(name)]
			if len(matches) > 1 {
				var ids []string
				for _, m := range matches {
					mid, mref, _ := ops.fields(m)
					ids = append(ids, fmt.Sprintf("%s (%s)", mid, mref))
				}
				reject(i, name, fmt.Sprintf("%d stored %s have this name: %s; add an \"id\" to say which one", len(matches), plural(ops.kind), strings.Join(ids, ", ")))
				continue
			}
			if len(matches) == 1 {
				id, _, _ = ops.fields(matches[0])
			}
		}
		if id == "" {
			if nowID != "" {
				id = nowID
				if i > 0 {
					id = fmt.Sprintf("%s-%d", nowID, i)
				}
			} else {
				id = ops.deriveID(ref, name)
			}
		}

		ex := byID[id]
		switch {
		case ex != nil && mode == modeAdd:
			_, exRef, _ := ops.fields(ex)
			reject(i, name, fmt.Sprintf("already exists as %s", exRef))
			continue
		case ex != nil:
			_, exRef, _ := ops.fields(ex)
			if ref != "" && registry.ReferenceKey(exRef) != registry.ReferenceKey(ref) {
				reject(i, name, fmt.Sprintf("id %s already has reference %s; a reference does not change (file says %s)", id, exRef, ref))
				continue
			}
			ref = exRef
		case ref != "":
			if holder, ok := ops.holderOf(ref); ok && holder != id {
				reject(i, name, fmt.Sprintf("reference %s already belongs to %s", ref, holder))
				continue
			}
			if _, live := ops.holderOf(ref); !live && ops.allocated(ref) {
				reject(i, name, fmt.Sprintf("reference %s is already taken by a ledger row or an entity file (one with no id, an unreadable one, or one named for it)", ref))
				continue
			}
		}
		if prev, dup := seenID[id]; dup {
			reject(i, name, fmt.Sprintf("same entity as entry %d (id %s)", prev+1, id))
			continue
		}
		seenID[id] = i
		if ref != "" {
			key := registry.ReferenceKey(ref)
			if prev, dup := seenRef[key]; dup {
				reject(i, name, fmt.Sprintf("reference %s is also used by entry %d", ref, prev+1))
				continue
			}
			seenRef[key] = i
		}
		plans = append(plans, planned{raw: raw, entity: e, existing: ex, id: id, ref: ref})
	}

	if len(rejected) > 0 {
		return nil, fmt.Errorf("%d of %d %s entries rejected; nothing was written:\n%s",
			len(rejected), len(raws), ops.kind, strings.Join(rejected, "\n"))
	}

	// All entries are valid. Allocate through the ledger, save it, then write files.
	var results []entityResult
	var out []T
	for _, p := range plans {
		var e T
		if p.existing != nil {
			e = *p.existing
			if err := json.Unmarshal(p.raw, &e); err != nil {
				return nil, err
			}
		} else {
			e = p.entity
			ops.prepare(&e)
		}
		ops.set(&e, p.id, p.ref)
		_, exRef, _ := ops.fields(&e)
		if p.existing == nil || exRef == "" {
			ref, err := ops.register(&e)
			if err != nil {
				return nil, fmt.Errorf("allocate reference for %s: %w", p.id, err)
			}
			ops.set(&e, p.id, ref)
		}
		out = append(out, e)
	}
	// The write phase can still fail (a read-only directory, a full disk). Keep
	// enough to put everything back, so the import is all or nothing for I/O
	// failures too.
	undo, err := ops.snapshot()
	if err != nil {
		return nil, fmt.Errorf("prepare to write %s: %w", plural(ops.kind), err)
	}
	fail := func(what string, cause error) error {
		if uerr := undo(); uerr != nil {
			return fmt.Errorf("%s: %w\nthe import could not be undone: %v\nSome ledger rows or files may remain. Fix the cause and run the same command again: entries are matched by id, name or reference, so it finishes the import without duplicates", what, cause, uerr)
		}
		return fmt.Errorf("%s: %w\nnothing was changed: files written so far and the ledger were put back", what, cause)
	}
	if err := ops.saveLedger(); err != nil {
		return nil, fail("save "+ops.kind+" ledger", err)
	}
	for i := range out {
		save := ops.save
		if plans[i].existing == nil {
			save = ops.saveNew
		}
		if err := save(&out[i]); err != nil {
			return nil, fail("save "+ops.kind, err)
		}
		id, ref, name := ops.fields(&out[i])
		action := "created"
		if plans[i].existing != nil {
			action = "updated"
		}
		results = append(results, entityResult{Action: action, ID: id, ReferenceID: ref, Name: name})
	}
	return results, nil
}

// readEntries reads one JSON object or an array of objects from path ("-" is stdin).
func readEntries(path string) ([]json.RawMessage, error) {
	var data []byte
	var err error
	if path == "-" {
		data, err = io.ReadAll(os.Stdin)
	} else {
		data, err = os.ReadFile(path) // #nosec G304 -- The operator explicitly selects the input file for policy or control import.
	}
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return nil, fmt.Errorf("%s is empty", path)
	}
	if strings.HasPrefix(trimmed, "[") {
		var raws []json.RawMessage
		if err := json.Unmarshal([]byte(trimmed), &raws); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if len(raws) == 0 {
			return nil, fmt.Errorf("%s has no entries", path)
		}
		return raws, nil
	}
	if !strings.HasPrefix(trimmed, "{") {
		return nil, fmt.Errorf("%s: expected a JSON object or an array of objects (Markdown is not imported; use `policy add --content-file`)", path)
	}
	return []json.RawMessage{json.RawMessage(trimmed)}, nil
}

// ---- policies ----

// entityContext is an open allocator (lock held) with the storage it scans.
type entityContext struct {
	store *storage.Storage
	alloc *registry.Allocator
}

func (c *entityContext) close() { _ = c.alloc.Close() }

// snapshot records the three ledgers and every entity file of kind. The
// returned function restores the ledgers, rewrites files that changed or were
// removed, and deletes files that did not exist before.
func (c *entityContext) snapshot(kind registry.Kind) (func() error, error) {
	ledgers, err := c.alloc.Snapshot()
	if err != nil {
		return nil, err
	}
	claims, err := c.store.ScanFileClaims(kind)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	unreadable := map[string]bool{} // listed but not a readable file: never restored or deleted
	for _, claim := range claims {
		data, err := os.ReadFile(claim.Path)
		if err != nil {
			unreadable[claim.Path] = true
			continue
		}
		files[claim.Path] = data
	}
	return func() error {
		var failed []string
		now, err := c.store.ScanFileClaims(kind)
		if err != nil {
			failed = append(failed, err.Error())
		}
		for _, claim := range now {
			if _, had := files[claim.Path]; !had && !unreadable[claim.Path] {
				if err := os.Remove(claim.Path); err != nil && !os.IsNotExist(err) {
					failed = append(failed, err.Error())
				}
			}
		}
		for path, data := range files {
			if cur, err := os.ReadFile(path); err == nil && bytes.Equal(cur, data) { // #nosec G304 -- These are the local store paths captured before the entity update.
				continue
			}
			if err := config.WriteNewFile(path, data, 0o600); err != nil {
				failed = append(failed, err.Error())
			}
		}
		if len(failed) == 0 {
			events.Drop(events.PostChange) // nothing is left changed
		}
		if err := c.alloc.Restore(ledgers); err != nil {
			failed = append(failed, err.Error())
		}
		if len(failed) > 0 {
			return fmt.Errorf("%s", strings.Join(failed, "; "))
		}
		return nil
	}, nil
}

func openEntityContext(cmd *cobra.Command) (*entityContext, error) {
	cfg, err := loadConfigForEntities()
	if err != nil {
		return nil, err
	}
	store, err := storage.NewStorage(cfg.Storage)
	if err != nil {
		return nil, err
	}
	alloc, err := registry.OpenAllocator(cfg.Storage.DataDir, store, nil)
	if err != nil {
		return nil, err
	}
	for _, w := range alloc.Warnings {
		fmt.Fprintln(cmd.ErrOrStderr(), "warning:", w)
	}
	return &entityContext{store: store, alloc: alloc}, nil
}

func policyOps(ec *entityContext) (entityOps[domain.Policy], error) {
	existing, err := ec.store.GetAllPolicies()
	if err != nil {
		return entityOps[domain.Policy]{}, err
	}
	reg := ec.alloc.Policies
	return entityOps[domain.Policy]{
		kind: "policy",
		checkRef: func(ref string) error {
			if registry.ValidPolicyReference(ref) {
				return nil
			}
			return fmt.Errorf("reference %q is not valid; use POL-0001 (or an existing P36-style reference)", ref)
		},
		refForm:    "POL-0001",
		fields:     func(p *domain.Policy) (string, string, string) { return p.ID, p.ReferenceID, p.Name },
		set:        func(p *domain.Policy, id, ref string) { p.ID, p.ReferenceID = id, ref },
		existing:   existing,
		holderOf:   reg.GetPolicyID,
		allocated:  reg.IsReferenceAllocated,
		register:   reg.RegisterPolicyChecked,
		saveLedger: ec.alloc.Save,
		snapshot:   func() (func() error, error) { return ec.snapshot(registry.KindPolicy) },
		save:       ec.store.SavePolicy,
		saveNew:    func(p *domain.Policy) error { return ec.store.SaveNew(p) },
		prepare: func(p *domain.Policy) {
			now := time.Now().UTC()
			if p.Status == "" {
				p.Status = "draft"
			}
			if p.CreatedAt.IsZero() {
				p.CreatedAt = now
			}
			p.UpdatedAt = now
		},
		deriveID: func(_, name string) string { return "local-" + entityHash("policy", normalizeName(name)) },
	}, nil
}

// ---- controls ----

func controlOps(ec *entityContext) (entityOps[domain.Control], error) {
	existing, err := ec.store.GetAllControls()
	if err != nil {
		return entityOps[domain.Control]{}, err
	}
	reg := ec.alloc.Controls
	return entityOps[domain.Control]{
		kind:        "control",
		refRequired: true,
		checkRef:    registry.CheckNativeControlReference,
		refForm:     "CC6.1, CC-06.1, AC1, A.5.1 or AC-2(1)",
		fields:      func(c *domain.Control) (string, string, string) { return c.ID, c.ReferenceID, c.Name },
		set:         func(c *domain.Control, id, ref string) { c.ID, c.ReferenceID = id, ref },
		existing:    existing,
		holderOf:    reg.GetControlID,
		allocated:   reg.IsReferenceAllocated,
		register:    reg.RegisterControlChecked,
		saveLedger:  ec.alloc.Save,
		snapshot:    func() (func() error, error) { return ec.snapshot(registry.KindControl) },
		save:        ec.store.SaveControl,
		saveNew:     func(c *domain.Control) error { return ec.store.SaveNew(c) },
		prepare: func(c *domain.Control) {
			if c.Status == "" {
				c.Status = "draft"
			}
		},
		deriveID: func(ref, _ string) string { return "local-" + entityHash("control", registry.ReferenceKey(ref)) },
	}, nil
}

func finishCreate(cmd *cobra.Command, results []entityResult, err error) error {
	if err != nil {
		cmd.SilenceUsage = true
		return err
	}
	return writeJSON(cmd.OutOrStdout(), results)
}

// ---- commands ----

func init() {
	policyAdd := &cobra.Command{
		Use:   "add",
		Short: "Create a policy locally; the reference is allocated through the ledger",
		Long: `Create a policy without any provider. The reference is POL-NNNN, allocated
by the ledger, unless --ref claims one that is free. An existing policy is an error.

--content-file may hold Markdown; its text becomes the policy content.`,
		Args: cobra.NoArgs,
		RunE: runPolicyAdd,
	}
	policyAdd.Flags().String("name", "", "policy name")
	policyAdd.Flags().String("description", "", "short description")
	policyAdd.Flags().String("framework", "", "framework (SOC2, ISO27001, ...)")
	policyAdd.Flags().String("content-file", "", "file whose text becomes the policy content")
	policyAdd.Flags().String("ref", "", "claim this reference (POL-NNNN) instead of allocating one")
	policyAdd.Flags().StringArray("control", nil, "control reference to link to the new policy (repeatable)")
	_ = policyAdd.MarkFlagRequired("name")

	policyImport := &cobra.Command{
		Use:   "import <file>",
		Short: "Import policies from a JSON file (one object or an array; - reads stdin)",
		Long: `Import policies without any provider. Entries with no reference get POL-NNNN
from the ledger. An entry whose reference belongs to a different policy is
rejected. An entry whose id matches a stored policy updates it (fields in the
file replace stored ones; the reference stays). An entry with no id is
identified by its name, so importing the same file again updates, not duplicates.

All entries are checked first. If any is rejected, each is reported with its
reason, nothing is written, and the exit code is non-zero. If writing fails
after that (a read-only directory, a full disk), what was written is undone and
the error says nothing was changed. If the undo fails too, the error says so;
run the same command again and it finishes the import without duplicates.`,
		Args: cobra.ExactArgs(1),
		RunE: runPolicyImport,
	}
	policyCmd.AddCommand(policyAdd, policyImport)

	controlAdd := &cobra.Command{
		Use:   "add",
		Short: "Create a control locally with a framework reference",
		Long: `Create a control without any provider. --ref is required: a framework code
such as CC6.1, CC-06.1, AC1 or SO-19, claimed through the ledger. No C<n>
reference is issued. An existing control is an error.`,
		Args: cobra.NoArgs,
		RunE: runControlAdd,
	}
	controlAdd.Flags().String("name", "", "control name")
	controlAdd.Flags().String("ref", "", "framework reference (required)")
	controlAdd.Flags().String("description", "", "description")
	controlAdd.Flags().String("framework", "", "framework (SOC2, ISO27001, ...)")
	_ = controlAdd.MarkFlagRequired("name")
	_ = controlAdd.MarkFlagRequired("ref")

	controlImport := &cobra.Command{
		Use:   "import <file>",
		Short: "Import controls from a JSON file (one object or an array; - reads stdin)",
		Long: `Import controls without any provider. Every entry needs a reference_id that is
a framework code. An entry whose reference belongs to a different control is
rejected. An entry whose id matches a stored control updates it; an entry with
no id is identified by its reference, so importing the same file again updates,
not duplicates.

All entries are checked first. If any is rejected, each is reported with its
reason, nothing is written, and the exit code is non-zero. If writing fails
after that (a read-only directory, a full disk), what was written is undone and
the error says nothing was changed. If the undo fails too, the error says so;
run the same command again and it finishes the import without duplicates.`,
		Args: cobra.ExactArgs(1),
		RunE: runControlImport,
	}
	controlCmd.AddCommand(controlAdd, controlImport)
}

func runPolicyAdd(cmd *cobra.Command, _ []string) error {
	name, _ := cmd.Flags().GetString("name")
	desc, _ := cmd.Flags().GetString("description")
	fw, _ := cmd.Flags().GetString("framework")
	ref, _ := cmd.Flags().GetString("ref")
	contentFile, _ := cmd.Flags().GetString("content-file")
	p := domain.Policy{Name: strings.TrimSpace(name), Description: desc, Framework: fw, ReferenceID: ref}
	if contentFile != "" {
		data, err := os.ReadFile(contentFile) // #nosec G304 -- The operator explicitly selects the policy input via the content-file flag.
		if err != nil {
			return err
		}
		p.Content = string(data)
	}
	raw, _ := json.Marshal(p)
	ec, err := openEntityContext(cmd)
	if err != nil {
		return err
	}
	defer ec.close()
	ops, err := policyOps(ec)
	if err != nil {
		return err
	}
	controlRefs, _ := cmd.Flags().GetStringArray("control")
	controls, err := resolveControls(ec.store, controlRefs)
	if err != nil {
		cmd.SilenceUsage = true
		return err
	}
	res, err := applyEntities(ops, []json.RawMessage{raw}, modeAdd, fmt.Sprintf("local-%d", time.Now().UTC().UnixNano()))
	if err == nil && len(controls) > 0 {
		var policy *domain.Policy
		if policy, err = ec.store.GetPolicy(res[0].ID); err == nil {
			for _, control := range controls {
				if _, err = changeLinks(ec.store, control, nil, []*domain.Policy{policy}, true); err != nil {
					break
				}
			}
		}
		if err != nil {
			err = fmt.Errorf("policy %s was created, but linking it failed: %w", res[0].ReferenceID, err)
		}
	}
	return finishCreate(cmd, res, err)
}

func runPolicyImport(cmd *cobra.Command, args []string) error {
	raws, err := readEntries(args[0])
	if err != nil {
		return err
	}
	ec, err := openEntityContext(cmd)
	if err != nil {
		return err
	}
	defer ec.close()
	defer ec.store.Hold()()
	ops, err := policyOps(ec)
	if err != nil {
		return err
	}
	res, err := applyEntities(ops, raws, modeImport, "")
	return finishCreate(cmd, res, err)
}

func runControlAdd(cmd *cobra.Command, _ []string) error {
	name, _ := cmd.Flags().GetString("name")
	ref, _ := cmd.Flags().GetString("ref")
	desc, _ := cmd.Flags().GetString("description")
	fw, _ := cmd.Flags().GetString("framework")
	c := domain.Control{Name: strings.TrimSpace(name), ReferenceID: ref, Description: desc, Framework: fw}
	raw, _ := json.Marshal(c)
	ec, err := openEntityContext(cmd)
	if err != nil {
		return err
	}
	defer ec.close()
	ops, err := controlOps(ec)
	if err != nil {
		return err
	}
	res, err := applyEntities(ops, []json.RawMessage{raw}, modeAdd, fmt.Sprintf("local-%d", time.Now().UTC().UnixNano()))
	return finishCreate(cmd, res, err)
}

func runControlImport(cmd *cobra.Command, args []string) error {
	raws, err := readEntries(args[0])
	if err != nil {
		return err
	}
	ec, err := openEntityContext(cmd)
	if err != nil {
		return err
	}
	defer ec.close()
	defer ec.store.Hold()()
	ops, err := controlOps(ec)
	if err != nil {
		return err
	}
	res, err := applyEntities(ops, raws, modeImport, "")
	return finishCreate(cmd, res, err)
}

func loadConfigForEntities() (*config.Config, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	if cfg.Storage.DataDir == "" {
		return nil, fmt.Errorf("storage.data_dir is required")
	}
	return cfg, nil
}
