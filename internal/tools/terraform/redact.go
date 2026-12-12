// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package terraform

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strings"
)

// redacted stands in evidence for a secret that is written in the code.
const redacted = "(redacted)"

var (
	secretWords = regexp.MustCompile(`(?i)passw(or)?d|secret|token|private_?key|access_?key|api_?key|credential|connection_?string`)
	// These say which secret is meant, or how it is kept, not what it is.
	secretAbout = regexp.MustCompile(`(?i)(_arn|_arns|_name|_names|_path|_type|_url|_uri|_version|_prefix|_length|_enabled|_endpoint|_region|_file|_description|_issuer|_audience|_scopes?|_kms_key_id|secret_id|token_id|_policy|_strategy)$`)
	secretText  = regexp.MustCompile(`([A-Za-z0-9_-]+)(\\?"?\s*[=:]\s*\\?")((?:[^"\\]|\\[^"])+)`)
	secretLine  = regexp.MustCompile(`^(\s*(?:export\s+)?"?([A-Za-z0-9_-]+)"?\s*[=:]\s*)(\S.*)$`)
	// What is not a secret itself: a reference, a call, or the start of a block.
	notLiteral = regexp.MustCompile(`^(null|true|false|[\[{(]|<<[-~]?\w+|"?\$\{.*|(var|local|data|module|each|self|count|path|terraform|random_\w+|\w+_\w+)\.[A-Za-z_].*|[a-z][a-z0-9_]*\(.*)$`)
	privateKey = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(-----END [A-Z ]*PRIVATE KEY-----|$)`)
	// A setting in a command line or a script, such as DB_PASSWORD=x.
	secretWord = regexp.MustCompile(`([A-Za-z0-9_-]+)=([^\s"'\\,;]+)`)
	// The form of an environment variable in a container definition.
	secretPair = regexp.MustCompile(`(\b(?:name|key)\\?"?\s*[=:]\s*\\?"([\w./-]+)\\?"[^{}]*?\bvalue\\?"?\s*[=:]\s*\\?")([^"\\]+)`)
	// The same with the value first, and as YAML without quotes.
	secretPairBefore = regexp.MustCompile(`(\bvalue\\?"?\s*[=:]\s*\\?")([^"\\]+)(\\?"\s*,?\s*\\?"?(?:name|key)\\?"?\s*[=:]\s*\\?"([\w./-]+))`)
	secretPairPlain  = regexp.MustCompile(`(\b(?:name|key):[ \t]*["']?([\w./-]+)["']?[ \t]*\n\s*value:[ \t]*)([^\s$].*)`)
	// What is a secret by its form, whatever the setting is called.
	secretForm = regexp.MustCompile(`\b((AKIA|ASIA)[A-Z0-9]{16}\b|[sr]k_(live|test)_\w{8,}|gh[pousr]_\w{20,}|github_pat_\w{20,}|glpat-[\w-]{16,}|xox[a-z]-[\w-]{10,}|AIza[\w-]{35}|eyJ[\w-]{8,}\.[\w-]{8,}\.[\w-]*)`)
	secretAuth = regexp.MustCompile(`(?i)(authorization\\?["']?\s*[=:]\s*\\?["']?(?:bearer|basic|token)\s+)([^\s"'\\$]+)`)
	secretURL  = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://[^\s/:@"']*:)([^\s/@"'$][^\s/@"']*)@`)
)

// secretName reports whether a setting of this name holds a secret.
func secretName(name string) bool {
	return secretWords.MatchString(name) && !secretAbout.MatchString(name)
}

// pairKeys are the settings that name the setting whose value is in "value".
var pairKeys = []string{"name", "key"}

// aboutSecret reports whether a setting next to a secret only describes it.
func aboutSecret(name string) bool {
	switch strings.ToLower(name) {
	case "name", "key", "arn", "valuefrom", "value_from", "path", "type", "id", "description", "namespace", "version", "region", "provider", "engine", "kind":
		return true
	}
	return secretAbout.MatchString(name)
}

var (
	nameParts = regexp.MustCompile(`[A-Z]+[a-z0-9]*|[a-z0-9]+`)
	// A name with one of these parts is about how a secret is used.
	settingPart = regexp.MustCompile(`(?i)^(validity|ttl|lifetime|expir\w*|duration|timeout|retention|rotat\w*|max|maximum|min|minimum|age|length|days|hours|minutes|seconds|count|limit|requires?|required|enabled?|disabled?|encryption|algorithm|method|format|source|provider|mode|units?|stages?|interval|window|period|reuse|revocation|reset|status|state|hop|size|rate|usage|deletion|recovery)$`)
	// These are the secret itself, whatever comes before them.
	secretPart = regexp.MustCompile(`(?i)^(passw(or)?d|passphrase|secret|key)s?$`)
	number     = regexp.MustCompile(`^[-+]?\d+(\.\d+)?$`)
	duration   = regexp.MustCompile(`(?i)^((\d+(\.\d+)?\s*(ns|us|ms|s|m|h|d|w|y|seconds?|minutes?|hours?|days?|weeks?|months?|years?))+|P(\d+[YMWD])*(T(\d+[HMS])+)?)$`)
	choices    = regexp.MustCompile(`(?i)^(required|optional|enabled?|disabled?|on|off|yes|no|none|default|auto|automatic|manual|always|never|inherit|inactive|active|preferred|supported|(nano|micro|milli)?seconds|minutes|hours|days|weeks|months|years|basic|bearer|jwt|opaque|header|authorizer|cookie|json|environment|ec2instancemetadata|ecscontainer|legacy|rotating|standard|strict|md5|scram-sha-256|aws_iam|aws(current|previous|pending)|client_secret_(basic|post)|[reph]s(256|384|512)|sha-?(256|384|512))$`)
	// A value that refers to a secret: ${...}, {{ ... }}, or the ARN of one.
	reference = regexp.MustCompile(`^((\$\{[^}]*\}|\{\{[^}]*\}\})+$|arn:)`)
)

// harmless reports whether the value of a setting with a secret-sounding name
// is plainly no secret: a switch, a choice from a known list, a number or a
// duration. A number can be a password, so it depends on the name.
func harmless(name, value string, quoted bool) bool {
	value = strings.TrimSpace(value)
	switch value {
	case "", "true", "false", "null", redacted:
		return true
	}
	if reference.MatchString(value) {
		return true
	}
	parts := nameParts.FindAllString(name, -1)
	if len(parts) == 0 || secretPart.MatchString(parts[len(parts)-1]) {
		return false
	}
	setting, token := false, false
	for _, part := range parts {
		setting = setting || settingPart.MatchString(part)
		token = token || strings.HasPrefix(strings.ToLower(part), "token")
	}
	switch {
	case !setting && !token:
		return false
	case number.MatchString(value):
		return setting || !quoted
	}
	return duration.MatchString(value) && len(value) > 1 || choices.MatchString(value)
}

// redactText removes the secrets from a piece of source text or from a value.
// The lines of the text keep their numbers.
func redactText(text string) string {
	text = privateKey.ReplaceAllStringFunc(text, func(key string) string {
		return redacted + strings.Repeat("\n", strings.Count(key, "\n"))
	})
	text = secretPair.ReplaceAllStringFunc(text, func(match string) string {
		parts := secretPair.FindStringSubmatch(match)
		if !secretName(parts[2]) || keeps(parts[2], parts[3]) {
			return match
		}
		return parts[1] + redacted
	})
	text = secretPairBefore.ReplaceAllStringFunc(text, func(match string) string {
		parts := secretPairBefore.FindStringSubmatch(match)
		if !secretName(parts[4]) || keeps(parts[4], parts[2]) {
			return match
		}
		return parts[1] + redacted + parts[3]
	})
	text = secretPairPlain.ReplaceAllStringFunc(text, func(match string) string {
		parts := secretPairPlain.FindStringSubmatch(match)
		if !secretName(parts[2]) || keeps(parts[2], strings.Trim(parts[3], `"'`)) {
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
		if !secretName(parts[1]) || keeps(parts[1], parts[3]) {
			return match
		}
		return parts[1] + parts[2] + redacted
	})
	line = secretWord.ReplaceAllStringFunc(line, func(match string) string {
		parts := secretWord.FindStringSubmatch(match)
		if !secretName(parts[1]) || strings.Contains(parts[2], redacted) || notLiteral.MatchString(parts[2]) || harmless(parts[1], parts[2], false) {
			return match
		}
		return parts[1] + "=" + redacted
	})
	parts := secretLine.FindStringSubmatch(line)
	if parts == nil || !secretName(parts[2]) || strings.Contains(parts[3], redacted) || notLiteral.MatchString(parts[3]) {
		return line
	}
	value, _, _ := strings.Cut(parts[3], " #")
	plain := strings.Trim(strings.TrimRight(value, ", \t;"), `"'`)
	if strings.HasPrefix(parts[3], `"`) && keeps(parts[2], plain) || harmless(parts[2], plain, plain != value) {
		return line
	}
	return parts[1] + redacted
}

// keeps reports whether a quoted value may stay. What follows a reference in
// the same text can be a secret; a reference that the match cut off is whole.
func keeps(name, value string) bool {
	rest := complete.ReplaceAllString(value, "")
	return rest != value && strings.Trim(rest, " -_:/@.,") == "" || strings.HasPrefix(rest, "${") || harmless(name, value, true)
}

var complete = regexp.MustCompile(`\$\{[^}]*\}`)

// redact removes the secrets from a value that was set under a name.
func redact(name string, value interface{}) interface{} {
	switch typed := value.(type) {
	case nil, bool:
		return value
	case string:
		if secretName(name) && !harmless(name, typed, true) {
			return redacted
		}
		return redactDocument(typed)
	case []interface{}:
		for i := range typed {
			typed[i] = redact(name, typed[i])
		}
		return typed
	case map[string]interface{}:
		redactPair(typed)
		for key := range typed {
			about := key
			if secretName(name) && !aboutSecret(key) {
				about = name + "_" + key
			}
			typed[key] = redact(about, typed[key])
		}
		return typed
	}
	if secretName(name) && !harmless(name, fmt.Sprint(value), false) {
		return redacted
	}
	return value
}

// redactDocument cleans a text. JSON, such as a container definition, is
// cleaned by its settings.
func redactDocument(text string) string {
	if trimmed := strings.TrimSpace(text); strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		var before, after interface{}
		if json.Unmarshal([]byte(text), &before) == nil && json.Unmarshal([]byte(text), &after) == nil {
			if after = redact("", after); !reflect.DeepEqual(before, after) {
				if cleaned, err := json.Marshal(after); err == nil {
					text = string(cleaned)
				}
			}
		}
	}
	return redactText(text)
}

// redactInPlace cleans source text, which keeps its form and its lines. What
// redactDocument finds in JSON is taken out of the text as it is written.
func redactInPlace(text string) string {
	var document interface{}
	if trimmed := strings.TrimSpace(text); (strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")) && json.Unmarshal([]byte(text), &document) == nil {
		for _, secret := range secretsIn("", document) {
			if written, err := json.Marshal(secret); err == nil {
				text = strings.ReplaceAll(text, string(written), `"`+redacted+`"`)
			}
		}
	}
	return redactText(text)
}

// secretsIn lists the texts that redact would replace as a whole.
func secretsIn(name string, value interface{}) []interface{} {
	var found []interface{}
	switch typed := value.(type) {
	case []interface{}:
		for _, item := range typed {
			found = append(found, secretsIn(name, item)...)
		}
	case map[string]interface{}:
		for key, item := range typed {
			about := key
			for _, pair := range pairKeys {
				if named, ok := typed[pair].(string); ok && key == "value" && secretName(named) {
					about = named
				}
			}
			if secretName(name) && !aboutSecret(key) {
				about = name + "_" + key
			}
			found = append(found, secretsIn(about, item)...)
		}
	case string:
		if redact(name, typed) == redacted {
			found = append(found, typed)
		}
	}
	return found
}

// redactPair handles a setting that is given as a name and a value.
func redactPair(config map[string]interface{}) {
	for _, key := range pairKeys {
		if about, ok := config[key].(string); ok && secretName(about) && config["value"] != nil {
			config["value"] = redact(about, config["value"])
		}
	}
}
