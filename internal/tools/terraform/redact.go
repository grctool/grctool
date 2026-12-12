// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package terraform

import (
	"regexp"
	"strings"
)

// redacted stands in evidence for a secret that is written in the code.
const redacted = "(redacted)"

var (
	secretWords = regexp.MustCompile(`(?i)passw(or)?d|secret|token|private_?key|access_?key|api_?key|credential|connection_?string`)
	// These say which secret is meant, or how it is kept, not what it is.
	secretAbout = regexp.MustCompile(`(?i)(_arn|_arns|_name|_names|_path|_type|_url|_uri|_version|_prefix|_length|_enabled|secret_id|token_id|_policy)$`)
	secretText  = regexp.MustCompile(`([A-Za-z0-9_-]+)(\\?"?\s*[=:]\s*\\?")((?:[^"\\]|\\[^"])+)`)
	secretLine  = regexp.MustCompile(`^(\s*(?:export\s+)?"?([A-Za-z0-9_-]+)"?\s*[=:]\s*)(\S.*)$`)
	// What is not a secret itself: a reference, a call, or the start of a block.
	notLiteral = regexp.MustCompile(`^(null|true|false|[\[{(]|<<[-~]?\w+|"?\$\{.*|(var|local|data|module|each|self|random_\w+|\w+_\w+)\.[A-Za-z_].*|[a-z][a-z0-9_]*\(.*)$`)
	privateKey = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(-----END [A-Z ]*PRIVATE KEY-----|$)`)
)

// secretName reports whether a setting of this name holds a secret.
func secretName(name string) bool {
	return secretWords.MatchString(name) && !secretAbout.MatchString(name)
}

// redactText removes the secrets that are set in a piece of source text.
func redactText(text string) string {
	text = privateKey.ReplaceAllString(text, redacted)
	return secretText.ReplaceAllStringFunc(text, func(match string) string {
		parts := secretText.FindStringSubmatch(match)
		if !secretName(parts[1]) || strings.HasPrefix(parts[3], "${") {
			return match
		}
		return parts[1] + parts[2] + redacted
	})
}

// redactLine removes the secrets from one line of source text. Unlike
// redactText it also knows values without quotation marks and lists.
func redactLine(line string) string {
	line = redactText(line)
	parts := secretLine.FindStringSubmatch(line)
	if parts == nil || !secretName(parts[2]) || strings.Contains(parts[3], redacted) || notLiteral.MatchString(parts[3]) {
		return line
	}
	return parts[1] + redacted
}

// redact removes the secrets from a value that was set under a name.
func redact(name string, value interface{}) interface{} {
	switch typed := value.(type) {
	case string:
		if typed != "" && secretName(name) {
			return redacted
		}
		return redactText(typed)
	case []interface{}:
		for i := range typed {
			typed[i] = redact(name, typed[i])
		}
	case map[string]interface{}:
		for key := range typed {
			typed[key] = redact(key, typed[key])
		}
	}
	return value
}
