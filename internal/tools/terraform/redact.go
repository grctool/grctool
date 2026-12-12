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
	// A setting in a command line or a script, such as DB_PASSWORD=x.
	secretWord = regexp.MustCompile(`([A-Za-z0-9_-]+)=([^\s"'\\,;]+)`)
	// The form of an environment variable in a container definition.
	secretPair = regexp.MustCompile(`(\bname\\?"?\s*[=:]\s*\\?"([A-Za-z0-9_-]+)\\?"\s*,?\s*\\?"?value\\?"?\s*[=:]\s*\\?")([^"\\]+)`)
	// What is a secret by its form, whatever the setting is called.
	secretForm = regexp.MustCompile(`\b((AKIA|ASIA)[A-Z0-9]{16}\b|[sr]k_(live|test)_\w{8,}|gh[pousr]_\w{20,}|github_pat_\w{20,}|glpat-[\w-]{16,}|xox[a-z]-[\w-]{10,}|AIza[\w-]{35}|eyJ[\w-]{8,}\.[\w-]{8,}\.[\w-]*)`)
	secretAuth = regexp.MustCompile(`(?i)(authorization\\?["']?\s*[=:]\s*\\?["']?(?:bearer|basic|token)\s+)([^\s"'\\$]+)`)
	secretURL  = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://[^\s/:@"']*:)([^\s/@"'$][^\s/@"']*)@`)
)

// secretName reports whether a setting of this name holds a secret.
func secretName(name string) bool {
	return secretWords.MatchString(name) && !secretAbout.MatchString(name)
}

// redactText removes the secrets from a piece of source text or from a value.
// The lines of the text keep their numbers.
func redactText(text string) string {
	text = privateKey.ReplaceAllStringFunc(text, func(key string) string {
		return redacted + strings.Repeat("\n", strings.Count(key, "\n"))
	})
	text = secretPair.ReplaceAllStringFunc(text, func(match string) string {
		parts := secretPair.FindStringSubmatch(match)
		if !secretName(parts[2]) || strings.HasPrefix(parts[3], "${") {
			return match
		}
		return parts[1] + redacted
	})
	lines := strings.Split(text, "\n")
	for i := range lines {
		lines[i] = redactLine(lines[i])
	}
	return strings.Join(lines, "\n")
}

func redactLine(line string) string {
	line = secretForm.ReplaceAllString(line, redacted)
	line = secretAuth.ReplaceAllString(line, "${1}"+redacted)
	line = secretURL.ReplaceAllString(line, "${1}"+redacted+"@")
	line = secretText.ReplaceAllStringFunc(line, func(match string) string {
		parts := secretText.FindStringSubmatch(match)
		if !secretName(parts[1]) || strings.HasPrefix(parts[3], "${") {
			return match
		}
		return parts[1] + parts[2] + redacted
	})
	line = secretWord.ReplaceAllStringFunc(line, func(match string) string {
		parts := secretWord.FindStringSubmatch(match)
		if !secretName(parts[1]) || strings.Contains(parts[2], redacted) || notLiteral.MatchString(parts[2]) {
			return match
		}
		return parts[1] + "=" + redacted
	})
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
		redactPair(typed)
		for key := range typed {
			typed[key] = redact(key, typed[key])
		}
	}
	return value
}

// redactPair handles a setting that is given as a name and a value.
func redactPair(config map[string]interface{}) {
	if about, ok := config["name"].(string); ok && secretName(about) && config["value"] != nil {
		config["value"] = redact(about, config["value"])
	}
}
