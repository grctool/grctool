// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package storage

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/interfaces"
	"github.com/grctool/grctool/internal/naming"
	"github.com/grctool/grctool/internal/utils"
)

// FileStorage provides simple file-based storage for any JSON-serializable type
// and implements the FileService interface
type FileStorage struct {
	baseDir           string
	mu                sync.RWMutex
	lists             atomic.Int64 // of collections
	filenameGenerator *utils.FilenameGenerator
}

// Ensure FileStorage implements the FileService interface
var _ interfaces.FileService = (*FileStorage)(nil)

// NewFileStorage creates a new file-based storage instance
func NewFileStorage(baseDir string) (*FileStorage, error) {
	if err := os.MkdirAll(baseDir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create storage directory: %w", err)
	}

	return &FileStorage{
		baseDir:           baseDir,
		filenameGenerator: utils.NewFilenameGenerator(),
	}, nil
}

// resolvePath joins baseDir, collection, and id into the final entity file path
// and rejects any result that escapes the collection directory after cleaning.
// Collections carry configuration-supplied data and may legitimately point
// outside baseDir (for example a custom policies_json next to data_dir), so the
// collection directory—not baseDir—is the containment boundary. IDs carry
// provider- and user-supplied data and must never traverse out of it even if a
// caller skips ID validation.
func (fs *FileStorage) resolvePath(collection, id string) (string, error) {
	collectionDir := filepath.Clean(filepath.Join(fs.baseDir, collection))
	path := filepath.Clean(filepath.Join(collectionDir, id+".json"))
	rel, err := filepath.Rel(collectionDir, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("storage path %q escapes collection directory %q", path, collectionDir)
	}
	return path, nil
}

// Save stores an object as a JSON file
// The filename will be: {collection}/{id}.json
func (fs *FileStorage) Save(collection, id string, data interface{}) error {
	fs.mu.Lock()
	defer fs.mu.Unlock()

	path, err := fs.resolvePath(collection, id)
	if err != nil {
		return err
	}

	// Create collection directory if it doesn't exist
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return fmt.Errorf("failed to create collection directory: %w", err)
	}

	// Save as JSON file
	return fs.saveJSONFile(path, data)
}

// Load retrieves an object from a JSON file
func (fs *FileStorage) Load(collection, id string, target interface{}) error {
	fs.mu.RLock()
	defer fs.mu.RUnlock()

	path, err := fs.resolvePath(collection, id)
	if err != nil {
		return err
	}
	return fs.loadJSONFile(path, target)
}

// List returns all IDs in a collection
func (fs *FileStorage) List(collection string) ([]string, error) {
	fs.mu.RLock()
	defer fs.mu.RUnlock()

	fs.lists.Add(1)
	collectionDir := filepath.Join(fs.baseDir, collection)
	files, err := os.ReadDir(collectionDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, fmt.Errorf("failed to read collection directory: %w", err)
	}

	var ids []string
	for _, file := range files {
		if isStoredEntityName(file.Name()) {
			id := strings.TrimSuffix(file.Name(), ".json")
			ids = append(ids, id)
		}
	}

	return ids, nil
}

// LoadAll loads all objects from a collection
func (fs *FileStorage) LoadAll(collection string, targetSlice interface{}) error {
	ids, err := fs.List(collection)
	if err != nil {
		return err
	}

	// This is a bit tricky with Go's type system, but we'll handle it in the wrapper
	// For now, just return the IDs and let the caller handle loading each one
	_ = ids
	_ = targetSlice
	return fmt.Errorf("LoadAll not implemented - use List() and Load() for each ID")
}

// Delete removes an object file
func (fs *FileStorage) Delete(collection, id string) error {
	fs.mu.Lock()
	defer fs.mu.Unlock()

	path, err := fs.resolvePath(collection, id)
	if err != nil {
		return err
	}

	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to delete %s/%s: %w", collection, id, err)
	}

	return nil
}

// Exists checks if an object file exists
func (fs *FileStorage) Exists(collection, id string) bool {
	fs.mu.RLock()
	defer fs.mu.RUnlock()

	path, err := fs.resolvePath(collection, id)
	if err != nil {
		return false
	}

	_, err = os.Stat(path)
	return err == nil
}

// Clear removes all files from a collection
func (fs *FileStorage) Clear(collection string) error {
	fs.mu.Lock()
	defer fs.mu.Unlock()

	collectionDir := filepath.Join(fs.baseDir, collection)
	files, err := os.ReadDir(collectionDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("failed to read collection directory: %w", err)
	}

	for _, file := range files {
		if isStoredEntityName(file.Name()) {
			path := filepath.Join(collectionDir, file.Name())
			if err := os.Remove(path); err != nil {
				return fmt.Errorf("failed to remove file %s: %w", path, err)
			}
		}
	}

	return nil
}

// ClearAll removes all data from storage
func (fs *FileStorage) ClearAll() error {
	fs.mu.Lock()
	defer fs.mu.Unlock()

	return os.RemoveAll(fs.baseDir)
}

// GetStats returns storage statistics
func (fs *FileStorage) GetStats() map[string]interface{} {
	fs.mu.RLock()
	defer fs.mu.RUnlock()

	stats := map[string]interface{}{
		"base_dir": fs.baseDir,
	}

	// Count files in each collection
	collections, err := os.ReadDir(fs.baseDir)
	if err != nil {
		return stats
	}

	for _, collection := range collections {
		if !collection.IsDir() {
			continue
		}

		collectionDir := filepath.Join(fs.baseDir, collection.Name())
		files, err := os.ReadDir(collectionDir)
		if err != nil {
			continue
		}

		count := 0
		for _, file := range files {
			if isStoredEntityName(file.Name()) {
				count++
			}
		}
		stats[collection.Name()+"_count"] = count
	}

	return stats
}

// CreateDirectory creates a new directory at the specified path
func (fs *FileStorage) CreateDirectory(path string) error {
	fs.mu.Lock()
	defer fs.mu.Unlock()

	return os.MkdirAll(path, 0700)
}

// DeleteDirectory removes a directory and all its contents
func (fs *FileStorage) DeleteDirectory(path string) error {
	fs.mu.Lock()
	defer fs.mu.Unlock()

	return os.RemoveAll(path)
}

// ListDirectories returns all directories in the given base path
func (fs *FileStorage) ListDirectories(basePath string) ([]string, error) {
	fs.mu.RLock()
	defer fs.mu.RUnlock()

	entries, err := os.ReadDir(basePath)
	if err != nil {
		return nil, fmt.Errorf("failed to read directory %s: %w", basePath, err)
	}

	var directories []string
	for _, entry := range entries {
		if entry.IsDir() {
			directories = append(directories, entry.Name())
		}
	}

	return directories, nil
}

// GetFullPath returns the full filesystem path for a category and ID
func (fs *FileStorage) GetFullPath(category, id string) string {
	filename := fmt.Sprintf("%s.json", id)
	return filepath.Join(fs.baseDir, category, filename)
}

// GetSize returns the total size of the storage in bytes
func (fs *FileStorage) GetSize() (int64, error) {
	fs.mu.RLock()
	defer fs.mu.RUnlock()

	var totalSize int64

	err := filepath.Walk(fs.baseDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() {
			totalSize += info.Size()
		}
		return nil
	})

	if err != nil {
		return 0, fmt.Errorf("failed to calculate storage size: %w", err)
	}

	return totalSize, nil
}

// Private helper methods

// isStoredEntityName reports a JSON entity file. Finder's .DS_Store and
// AppleDouble twins are not records.
func isStoredEntityName(name string) bool {
	return strings.HasSuffix(name, ".json") && !naming.IsFilesystemMetadata(name)
}

func (fs *FileStorage) loadJSONFile(path string, target interface{}) error {
	// Reading a pipe or device could wait forever.
	if info, err := os.Stat(path); err == nil && !info.Mode().IsRegular() {
		return fmt.Errorf("failed to read file %s: not a regular file", path)
	}
	data, err := naming.ReadRegularFile(path)
	if err != nil {
		return fmt.Errorf("failed to read file %s: %w", path, err)
	}

	if err := decodeEntityFile(data, target); err != nil {
		return fmt.Errorf("failed to unmarshal JSON from %s: %w", path, err)
	}

	return nil
}

// decodeEntityFile is the one JSON decoder for entity files. Collection loads
// and the integrity check both use it, so a file that fails to load cannot
// still be reported as healthy.
func decodeEntityFile(data []byte, target interface{}) error {
	return json.Unmarshal(data, target)
}

func (fs *FileStorage) saveJSONFile(path string, data interface{}) error {
	jsonData, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal JSON: %w", err)
	}

	// A separate staging file leaves the previous entity intact on write failure.
	return config.WriteEntityFile(path, jsonData)
}
