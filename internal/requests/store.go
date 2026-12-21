// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package requests

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/events"
	"github.com/grctool/grctool/internal/naming"
)

// Request is one thing an auditor asked for in an audit period.
type Request struct {
	ID        string   `json:"id"`
	Period    string   `json:"period"`
	Statement string   `json:"statement"`
	Notes     string   `json:"notes,omitempty"`
	TaskRefs  []string `json:"task_refs,omitempty"`
}

// Catalog is the local auditor-request list. It is not an evidence-task file
// and it is not a provider document.
type Catalog struct {
	Next     int       `json:"next"`
	Requests []Request `json:"requests"`
}

// LoadCatalog reads the request list. A missing file is an empty catalog.
func LoadCatalog(dataDir string) (Catalog, error) {
	path := catalogPath(dataDir)
	data, err := naming.ReadRegularFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Catalog{Next: 1}, nil
		}
		return Catalog{}, fmt.Errorf("read auditor requests: %w", err)
	}
	var cat Catalog
	if err := json.Unmarshal(data, &cat); err != nil {
		return Catalog{}, fmt.Errorf("parse auditor requests: %w", err)
	}
	if cat.Next < 1 {
		cat.Next = 1
	}
	return cat, nil
}

// SaveCatalog writes the request list atomically.
func SaveCatalog(dataDir string, cat Catalog) error {
	if cat.Next < 1 {
		cat.Next = 1
	}
	if cat.Requests == nil {
		cat.Requests = []Request{}
	}
	data, err := json.MarshalIndent(cat, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	path := catalogPath(dataDir)
	before, err := os.ReadFile(path) // #nosec G304 -- The catalog path is a fixed filename under the selected local data directory.
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := config.WriteNewFile(path, data, 0o600); err != nil {
		return err
	}
	if !bytes.Equal(before, data) {
		events.Raise(events.PostChange)
	}
	return nil
}

func catalogPath(dataDir string) string {
	return filepath.Join(dataDir, "docs", "auditor_requests.json")
}

// Add appends a request and allocates AR-NNNN. It does not create a task.
func (c *Catalog) Add(period, statement, notes string) (Request, error) {
	period = strings.TrimSpace(period)
	statement = strings.TrimSpace(statement)
	if period == "" || statement == "" {
		return Request{}, fmt.Errorf("period and statement are required")
	}
	req := Request{
		ID:        fmt.Sprintf("AR-%04d", c.Next),
		Period:    period,
		Statement: statement,
		Notes:     strings.TrimSpace(notes),
	}
	c.Next++
	c.Requests = append(c.Requests, req)
	return req, nil
}

// Find returns the request with id.
func (c *Catalog) Find(id string) (*Request, error) {
	for i := range c.Requests {
		if c.Requests[i].ID == id {
			return &c.Requests[i], nil
		}
	}
	return nil, fmt.Errorf("request %s not found", id)
}

// Edit changes the statement or notes. Empty arguments are left unchanged.
func (c *Catalog) Edit(id, statement, notes string, setNotes bool) (Request, error) {
	req, err := c.Find(id)
	if err != nil {
		return Request{}, err
	}
	if strings.TrimSpace(statement) != "" {
		req.Statement = strings.TrimSpace(statement)
	}
	if setNotes {
		req.Notes = strings.TrimSpace(notes)
	}
	return *req, nil
}

// Remove drops the request and its mappings. It does not delete tasks.
func (c *Catalog) Remove(id string) (Request, error) {
	for i := range c.Requests {
		if c.Requests[i].ID == id {
			gone := c.Requests[i]
			c.Requests = append(c.Requests[:i], c.Requests[i+1:]...)
			return gone, nil
		}
	}
	return Request{}, fmt.Errorf("request %s not found", id)
}

// Map links a task to a request. Mapping the same pair again changes nothing.
func (c *Catalog) Map(id, taskRef string) (Request, error) {
	req, err := c.Find(id)
	if err != nil {
		return Request{}, err
	}
	taskRef = strings.TrimSpace(taskRef)
	if taskRef == "" {
		return Request{}, fmt.Errorf("task reference is required")
	}
	for _, existing := range req.TaskRefs {
		if existing == taskRef {
			return *req, nil
		}
	}
	req.TaskRefs = append(req.TaskRefs, taskRef)
	return *req, nil
}

// Unmap removes one link. The task itself is untouched.
func (c *Catalog) Unmap(id, taskRef string) (Request, error) {
	req, err := c.Find(id)
	if err != nil {
		return Request{}, err
	}
	next := req.TaskRefs[:0]
	found := false
	for _, existing := range req.TaskRefs {
		if existing == taskRef {
			found = true
			continue
		}
		next = append(next, existing)
	}
	if !found {
		return Request{}, fmt.Errorf("request %s is not mapped to %s", id, taskRef)
	}
	req.TaskRefs = next
	return *req, nil
}

// Canonicalize replaces a saved short or external form of a task reference with
// the reference of the task, which earlier versions did not do when mapping. A
// link to a task that is not known is kept.
func (c *Catalog) Canonicalize(tasks []Task) {
	for i := range c.Requests {
		var refs []string
		for _, ref := range c.Requests[i].TaskRefs {
			if task, ok := findTask(tasks, ref); ok {
				ref = task.Reference
			}
			if !slices.Contains(refs, ref) {
				refs = append(refs, ref)
			}
		}
		c.Requests[i].TaskRefs = refs
	}
}

// InPeriod returns requests for period in list order.
func (c Catalog) InPeriod(period string) []Request {
	var out []Request
	for _, req := range c.Requests {
		if req.Period == period {
			out = append(out, req)
		}
	}
	return out
}
