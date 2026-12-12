// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package requests

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	digestLimit = 300 // characters in a whole digest
	digestValue = 80  // characters in one quoted value
)

var digestNoise = regexp.MustCompile("^(```.*|[-=|:+*_ ]+)$")

// Digest is a short readable account of one tool's output. Structured output is
// described field by field and text by its first lines. It never ends in the
// middle of a JSON document; the full output stays in the evidence file.
func Digest(body string) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return "the tool returned no output"
	}
	var doc any
	dec := json.NewDecoder(strings.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&doc); err == nil && !dec.More() {
		switch v := doc.(type) {
		case map[string]any:
			return joinDigest(digestFields("", v, 1))
		case []any:
			parts := []string{plural(len(v), "item")}
			if len(v) > 0 {
				if first, ok := v[0].(map[string]any); ok {
					parts = append(parts, digestFields("first.", first, 0)...)
				}
			}
			return joinDigest(parts)
		}
	}
	var parts []string
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || digestNoise.MatchString(line) {
			continue
		}
		line = strings.TrimSpace(strings.TrimLeft(line, "#>*- "))
		if line != "" {
			parts = append(parts, line)
		}
	}
	return clip(strings.Join(parts, "; "), digestLimit)
}

// digestFields describes an object: plain values first, then the size of each
// list, then nested objects down to depth.
func digestFields(prefix string, obj map[string]any, depth int) []string {
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var values, lists, nested []string
	for _, k := range keys {
		name := prefix + k
		switch v := obj[k].(type) {
		case string:
			if s := strings.Join(strings.Fields(v), " "); s != "" {
				values = append(values, name+": "+clip(s, digestValue))
			}
		case bool:
			values = append(values, name+": "+strconv.FormatBool(v))
		case json.Number:
			values = append(values, name+": "+v.String())
		case []any:
			lists = append(lists, name+": "+plural(len(v), "item"))
		case map[string]any:
			if depth > 0 {
				nested = append(nested, digestFields(name+".", v, depth-1)...)
			} else {
				nested = append(nested, name+": "+plural(len(v), "field"))
			}
		}
	}
	return append(append(values, lists...), nested...)
}

// joinDigest keeps whole entries up to the length limit and counts the rest.
func joinDigest(parts []string) string {
	if len(parts) == 0 {
		return "no reportable fields"
	}
	out := ""
	for i, part := range parts {
		if i > 0 && len(out)+len(part)+2 > digestLimit {
			return fmt.Sprintf("%s; and %d more", out, len(parts)-i)
		}
		if i > 0 {
			out += "; "
		}
		out += part
	}
	return clip(out, digestLimit)
}

// clip shortens s at a word boundary and marks that it did.
func clip(s string, limit int) string {
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	cut := string([]rune(s)[:limit])
	if i := strings.LastIndex(cut, " "); i > limit/2 {
		cut = cut[:i]
	}
	return cut + "..."
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
