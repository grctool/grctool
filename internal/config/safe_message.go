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

// WriteNewFile replaces path by renaming a temporary file in the same
// directory. It refuses a symbolic link, so the write cannot follow one.
func WriteNewFile(path string, data []byte, mode os.FileMode) (err error) {
	if info, inspectErr := os.Lstat(path); inspectErr == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is a symbolic link; grctool will not write through it", path)
	} else if inspectErr != nil && !os.IsNotExist(inspectErr) {
		return fmt.Errorf("stat %s: %w", path, inspectErr)
	}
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
	_, writeErr := tmp.Write(data)
	if err := errors.Join(writeErr, tmp.Chmod(mode), tmp.Sync(), tmp.Close()); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}
