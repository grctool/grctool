// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package requests

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Collection is one captured window for one evidence task. Later windows are
// appended. A second record for the same task and window is not written.
type Collection struct {
	TaskRef     string    `json:"task_ref"`
	Window      string    `json:"window"`
	CollectedAt time.Time `json:"collected_at"`
	Tools       []string  `json:"tools,omitempty"`
	Summary     string    `json:"summary,omitempty"`
	Score       float64   `json:"score,omitempty"`
	Pass        bool      `json:"pass,omitempty"`
	Evaluated   bool      `json:"evaluated"`
}

// Collections is the package record of what was gathered, separate from the
// evidence files themselves.
type Collections struct {
	Records []Collection `json:"records"`
}

func collectionsPath(dataDir string) string {
	return filepath.Join(dataDir, "docs", "evidence_collections.json")
}

// LoadCollections reads the package records. A missing file is empty.
func LoadCollections(dataDir string) (Collections, error) {
	data, err := os.ReadFile(collectionsPath(dataDir))
	if err != nil {
		if os.IsNotExist(err) {
			return Collections{}, nil
		}
		return Collections{}, fmt.Errorf("read evidence collections: %w", err)
	}
	var cols Collections
	if err := json.Unmarshal(data, &cols); err != nil {
		return Collections{}, fmt.Errorf("parse evidence collections: %w", err)
	}
	return cols, nil
}

// SaveCollections writes the package records atomically.
func SaveCollections(dataDir string, cols Collections) error {
	if cols.Records == nil {
		cols.Records = []Collection{}
	}
	data, err := json.MarshalIndent(cols, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	path := collectionsPath(dataDir)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Find returns the record for a task and window.
func (c Collections) Find(taskRef, window string) (Collection, bool) {
	for _, rec := range c.Records {
		if rec.TaskRef == taskRef && rec.Window == window {
			return rec, true
		}
	}
	return Collection{}, false
}

// Put inserts or replaces the record for its task and window.
func (c *Collections) Put(rec Collection) {
	for i := range c.Records {
		if c.Records[i].TaskRef == rec.TaskRef && c.Records[i].Window == rec.Window {
			c.Records[i] = rec
			return
		}
	}
	c.Records = append(c.Records, rec)
}
