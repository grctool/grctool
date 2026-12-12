// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/viper"
	"gopkg.in/yaml.v3"
)

// SafeReadError describes a config file that could not be read as a mapping.
// The text names the line and what was expected. It never includes the file's
// contents or the YAML library's own message.
func SafeReadError(path string) error {
	if path == "" {
		return fmt.Errorf("failed to read configuration")
	}
	data, err := os.ReadFile(path) // #nosec G304 -- Only the explicitly selected configuration file is read for diagnostics.
	if err != nil {
		return fmt.Errorf("failed to read configuration")
	}
	var node yaml.Node
	if err := yaml.Unmarshal(data, &node); err != nil {
		if line := yamlErrorLine(err); line > 0 {
			return fmt.Errorf("failed to read configuration: line %d: expected valid YAML", line)
		}
		return fmt.Errorf("failed to read configuration: expected valid YAML")
	}
	root := &node
	if node.Kind == yaml.DocumentNode {
		if len(node.Content) == 0 {
			return fmt.Errorf("failed to read configuration: line 1: expected a mapping")
		}
		root = node.Content[0]
	}
	if root.Kind != yaml.MappingNode {
		line := root.Line
		if line <= 0 {
			line = 1
		}
		return fmt.Errorf("failed to read configuration: line %d: expected a mapping", line)
	}
	return fmt.Errorf("failed to read configuration")
}

// ValueError names a key and what was expected. When the key is in the loaded
// file, the message includes that line. The value itself is never included.
func ValueError(keyPath, expected string) error {
	line := configKeyLine(keyPath)
	if line > 0 {
		return fmt.Errorf("%s at line %d: expected %s", keyPath, line, expected)
	}
	return fmt.Errorf("%s: expected %s", keyPath, expected)
}

func yamlErrorLine(err error) int {
	if err == nil {
		return 0
	}
	text := err.Error()
	idx := strings.Index(strings.ToLower(text), "line ")
	if idx < 0 {
		return 0
	}
	n := 0
	for _, r := range text[idx+len("line "):] {
		if r < '0' || r > '9' {
			break
		}
		n = n*10 + int(r-'0')
	}
	return n
}

func configKeyLine(keyPath string) int {
	path := viper.ConfigFileUsed()
	if path == "" {
		return 0
	}
	data, err := os.ReadFile(path) // #nosec G304 -- Viper provides the path of the configuration file it already loaded.
	if err != nil {
		return 0
	}
	var node yaml.Node
	if err := yaml.Unmarshal(data, &node); err != nil {
		return 0
	}
	return findKeyLine(&node, strings.Split(keyPath, "."))
}

func findKeyLine(node *yaml.Node, keys []string) int {
	if node == nil {
		return 0
	}
	if node.Kind == yaml.DocumentNode {
		if len(node.Content) == 0 {
			return 0
		}
		return findKeyLine(node.Content[0], keys)
	}
	if len(keys) == 0 {
		return node.Line
	}
	if node.Kind != yaml.MappingNode {
		return node.Line
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if strings.EqualFold(node.Content[i].Value, keys[0]) {
			return findKeyLine(node.Content[i+1], keys[1:])
		}
	}
	return 0
}

// ReplacementMode returns the permissions for a replacement or a new file.
// Links and special files cannot be replaced through this write path.
func ReplacementMode(path string, newMode os.FileMode) (os.FileMode, error) {
	info, err := os.Lstat(path)
	switch {
	case os.IsNotExist(err):
		return newMode, nil
	case err != nil:
		return 0, fmt.Errorf("stat %s: %w", path, err)
	case !info.Mode().IsRegular():
		return 0, fmt.Errorf("%s is not a regular file; grctool will not replace it", path)
	default:
		return info.Mode().Perm(), nil
	}
}

// WriteNewFile atomically writes path, keeping the permissions of a regular
// file already there. New files use mode.
func WriteNewFile(path string, data []byte, mode os.FileMode) error {
	return writeReplacement(path, data, mode, true)
}

// WriteEntityFile atomically replaces a JSON entity record without forcing an
// individual disk flush for each record in an import or sync.
func WriteEntityFile(path string, data []byte) error {
	return writeReplacement(path, data, 0o600, false)
}

func writeReplacement(path string, data []byte, mode os.FileMode, flush bool) error {
	replacement, err := ReplacementMode(path, mode)
	if err != nil {
		return err
	}
	return writeFile(path, data, replacement, flush)
}

// WritePrivateFile always gives the resulting file owner-only permissions.
func WritePrivateFile(path string, data []byte) error {
	if _, err := ReplacementMode(path, 0o600); err != nil {
		return err
	}
	return writeFile(path, data, 0o600, true)
}

// WriteOutputFile publishes a user-selected output. Existing permissions are
// kept, and the operating system applies the umask when creating a new file.
func WriteOutputFile(path string, data []byte, createMode os.FileMode) (err error) {
	info, err := os.Lstat(path)
	if err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file; grctool will not replace it", path)
		}
		return writeFile(path, data, info.Mode().Perm(), true)
	}
	if !os.IsNotExist(err) {
		return fmt.Errorf("stat %s: %w", path, err)
	}
	stage, err := os.MkdirTemp(filepath.Dir(path), ".grctool-output-*")
	if err != nil {
		return fmt.Errorf("stage %s: %w", path, err)
	}
	defer func() {
		if removeErr := os.RemoveAll(stage); removeErr != nil {
			err = errors.Join(err, fmt.Errorf("remove staging directory for %s: %w", path, removeErr))
		}
	}()
	tmp, err := os.OpenFile(filepath.Join(stage, "output"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, createMode) // #nosec G304 G302 -- The exclusive staging file is inside a private directory. Its final mode is selected by the caller and umask for an explicit output.
	if err != nil {
		return fmt.Errorf("stage %s: %w", path, err)
	}
	return publishFile(tmp, path, data, nil, true)
}

func writeFile(path string, data []byte, mode os.FileMode, flush bool) (err error) {
	dir := filepath.Dir(path)
	base := filepath.Base(path)
	sharedRead := mode & 0o044
	dirMode := 0o700 | sharedRead | (sharedRead >> 2)
	if mkdirErr := os.MkdirAll(dir, dirMode); mkdirErr != nil {
		return fmt.Errorf("create directory for %s: %w", path, mkdirErr)
	}
	tmp, err := os.CreateTemp(dir, base+".*.tmp")
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	tmpName := tmp.Name()
	defer func() {
		if removeErr := os.Remove(tmpName); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			err = errors.Join(err, fmt.Errorf("remove temporary file for %s: %w", path, removeErr))
		}
	}()
	return publishFile(tmp, path, data, &mode, flush)
}

func publishFile(tmp *os.File, path string, data []byte, mode *os.FileMode, flush bool) error {
	_, writeErr := tmp.Write(data)
	var modeErr error
	if mode != nil {
		modeErr = tmp.Chmod(*mode)
	}
	var syncErr error
	if flush && writeErr == nil && modeErr == nil {
		syncErr = tmp.Sync()
	}
	if err := errors.Join(writeErr, modeErr, syncErr, tmp.Close()); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}
