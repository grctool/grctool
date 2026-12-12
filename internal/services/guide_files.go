// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package services

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/grctool/grctool/internal/naming"

	"github.com/grctool/grctool/internal/config"
)

// AgentGuideNames are the files grctool writes under .grctool/docs.
var AgentGuideNames = []string{
	"directory-structure.md",
	"evidence-workflow.md",
	"tool-capabilities.md",
	"status-commands.md",
	"submission-process.md",
	"bulk-operations.md",
	"commands.md",
}

const guideDigestFile = "doc-digests.json"

// GuidePlan is what init will do with one generated file. Planning does not
// write. Applying does, after every other check has passed.
type GuidePlan struct {
	Name    string
	Path    string
	Action  string // write, replace, leave, backup
	Backup  string
	Message string
}

// PlanGuides decides how each generated file will be written. A symbolic link
// is an error. A file whose recorded digest still matches is replaced. An
// edited file is left in place unless force is set, in which case it is
// backed up first. A file with no recorded digest is backed up, then replaced.
func PlanGuides(dir string, names []string, force bool) ([]GuidePlan, error) {
	digestPath := filepath.Join(filepath.Dir(dir), guideDigestFile)
	if err := refuseSymlink(digestPath); err != nil {
		return nil, err
	}
	recorded, err := readDigests(digestPath)
	if err != nil {
		return nil, err
	}
	plans := make([]GuidePlan, 0, len(names))
	for _, name := range names {
		path := filepath.Join(dir, name)
		if err := refuseSymlink(path); err != nil {
			return nil, err
		}
		info, statErr := os.Lstat(path)
		if statErr != nil && !os.IsNotExist(statErr) {
			return nil, statErr
		}
		if os.IsNotExist(statErr) {
			plans = append(plans, GuidePlan{Name: name, Path: path, Action: "write"})
			continue
		}
		sum, err := fileDigest(path)
		if err != nil {
			return nil, err
		}
		known, hasDigest := recorded[name]
		plan := GuidePlan{Name: name, Path: path}
		switch {
		case hasDigest && known == sum:
			plan.Action = "replace"
		case force || !hasDigest:
			backup, err := unusedSibling(path)
			if err != nil {
				return nil, err
			}
			plan.Action = "backup"
			plan.Backup = backup
			if !hasDigest {
				plan.Message = fmt.Sprintf("Saved the previous %s at %s before replacing it", name, backup)
			} else {
				plan.Message = fmt.Sprintf("Saved the edited %s at %s", name, backup)
			}
		default:
			plan.Action = "leave"
			plan.Message = fmt.Sprintf("Left %s unchanged because it was edited. Use --force to replace it after a backup.", name)
		}
		if plan.Action != "leave" && info.Mode().Perm()&0o200 == 0 {
			return nil, fmt.Errorf("%s is not writable", path)
		}
		plans = append(plans, plan)
	}
	return plans, nil
}

// ApplyGuides writes the planned files and updates the digest record for
// every file it wrote. Files left in place keep their previous digest.
func ApplyGuides(dir string, plans []GuidePlan, bodies map[string][]byte) error {
	digestPath := filepath.Join(filepath.Dir(dir), guideDigestFile)
	recorded, err := readDigests(digestPath)
	if err != nil {
		return err
	}
	if recorded == nil {
		recorded = map[string]string{}
	}
	for _, plan := range plans {
		if plan.Action == "leave" {
			continue
		}
		body, ok := bodies[plan.Name]
		if !ok {
			return fmt.Errorf("no generated text for %s", plan.Name)
		}
		if plan.Action == "backup" {
			current, readErr := os.ReadFile(plan.Path)
			if readErr != nil {
				return readErr
			}
			if backupErr := config.WriteNewFile(plan.Backup, current, 0o644); backupErr != nil {
				return backupErr
			}
		}
		if writeErr := config.WriteNewFile(plan.Path, body, 0o644); writeErr != nil {
			return writeErr
		}
		recorded[plan.Name] = digestBytes(body)
	}
	raw, err := json.MarshalIndent(recorded, "", "  ")
	if err != nil {
		return err
	}
	return config.WriteNewFile(digestPath, append(raw, '\n'), 0o600)
}

func refuseSymlink(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is a symbolic link; grctool will not write through it", path)
	}
	return nil
}

func unusedSibling(path string) (string, error) {
	for i := 1; i < 1000; i++ {
		candidate := path + ".bak"
		if i > 1 {
			candidate = fmt.Sprintf("%s.bak%d", path, i)
		}
		if _, err := os.Lstat(candidate); os.IsNotExist(err) {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("no unused backup name beside %s", path)
}

func readDigests(path string) (map[string]string, error) {
	data, err := naming.ReadRegularFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]string{}, nil
		}
		return nil, err
	}
	out := map[string]string{}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("could not read the guide digest record")
	}
	return out, nil
}

func fileDigest(path string) (string, error) {
	data, err := naming.ReadRegularFile(path)
	if err != nil {
		return "", err
	}
	return digestBytes(data), nil
}

func digestBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
