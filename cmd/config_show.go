// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"fmt"
	"maps"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	internalConfig "github.com/grctool/grctool/internal/config"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"gopkg.in/yaml.v3"
)

const redactedValue = "[REDACTED]"

// referenceKey is a GRCTool reference ID, which is safe to print.
var referenceKey = regexp.MustCompile(`(?i)^(pol|p|c|ctl|et)-?[0-9]{1,6}$`)

// secretValueMinLen is the shortest hidden value that can hide another
// setting by appearing inside it. Shorter strings collide with ordinary words.
const secretValueMinLen = 5

func runConfigShow(cmd *cobra.Command, args []string) error {
	tree, err := loadConfigShowTree()
	if err != nil {
		return err
	}
	cmd.Print(string(redactedConfigYAML(tree)))
	return nil
}

// loadConfigShowTree reads the config file as YAML so unknown keys survive.
// A struct round-trip would drop them.
func loadConfigShowTree() (interface{}, error) {
	if path := viper.ConfigFileUsed(); path != "" {
		raw, err := os.ReadFile(path) // #nosec G304 -- Viper supplies the config file it loaded and the caller redacts its YAML before displaying it.
		if err != nil {
			return nil, internalConfig.SafeReadError(path)
		}
		var tree interface{}
		if err := yaml.Unmarshal(raw, &tree); err != nil {
			return nil, internalConfig.SafeReadError(path)
		}
		if _, ok := tree.(map[string]interface{}); !ok {
			if _, ok := tree.(map[interface{}]interface{}); !ok {
				return nil, internalConfig.SafeReadError(path)
			}
		}
		return tree, nil
	}
	cfg, err := internalConfig.LoadWithoutValidation()
	if err != nil {
		return nil, fmt.Errorf("failed to load configuration")
	}
	raw, err := yaml.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to encode configuration")
	}
	var tree interface{}
	if err := yaml.Unmarshal(raw, &tree); err != nil {
		return nil, fmt.Errorf("failed to read configuration")
	}
	return tree, nil
}

type settingKind int

const (
	kindBool settingKind = iota
	kindNumber
	kindEnum
	kindPath
	kindURL
	kindURLMap
	kindPathList
	kindEnumList
	// kindEnumMap holds a word per document; a key is printed only when it is a
	// reference such as POL-0001, since it may also be a provider's record ID.
	kindEnumMap
	// kindDuration is a number, or a duration such as 30s.
	kindDuration
)

type allowedSetting struct {
	kind  settingKind
	words map[string]struct{}
}

func words(list ...string) map[string]struct{} {
	out := make(map[string]struct{}, len(list))
	for _, word := range list {
		out[strings.ToLower(word)] = struct{}{}
	}
	return out
}

// allowedSettings is the only set of values config show may print. The path
// is the full key, with list indexes omitted and logger names written as "*".
// Comparison ignores letter case. A value is printed only when it also has
// this setting's form.
func allowedSettings() map[string]allowedSetting {
	boolSetting := allowedSetting{kind: kindBool}
	numberSetting := allowedSetting{kind: kindNumber}
	pathSetting := allowedSetting{kind: kindPath}
	urlSetting := allowedSetting{kind: kindURL}
	durationSetting := allowedSetting{kind: kindDuration}
	pathList := allowedSetting{kind: kindPathList}
	conflictPolicy := allowedSetting{kind: kindEnum, words: words("manual", "local_wins", "remote_wins", "newest_wins")}
	return map[string]allowedSetting{
		"tugboat.base_url":          urlSetting,
		"tugboat.timeout":           durationSetting,
		"tugboat.rate_limit":        numberSetting,
		"tugboat.auth_mode":         {kind: kindEnum, words: words("form", "browser")},
		"tugboat.log_api_requests":  boolSetting,
		"tugboat.log_api_responses": boolSetting,
		"tugboat.collector_urls":    {kind: kindURLMap},

		"evidence.generation.output_dir":         pathSetting,
		"evidence.generation.prompt_dir":         pathSetting,
		"evidence.generation.include_reasoning":  boolSetting,
		"evidence.generation.max_tool_calls":     numberSetting,
		"evidence.generation.default_format":     {kind: kindEnum, words: words("csv", "markdown")},
		"evidence.generation.summary_cache_dir":  pathSetting,
		"evidence.generation.max_summary_length": numberSetting,

		"evidence.tools.terraform.enabled":          boolSetting,
		"evidence.tools.terraform.scan_paths":       pathList,
		"evidence.tools.terraform.include_patterns": pathList,
		"evidence.tools.terraform.exclude_patterns": pathList,
		"evidence.tools.github.enabled":             boolSetting,
		"evidence.tools.github.include_workflows":   boolSetting,
		"evidence.tools.github.include_issues":      boolSetting,
		"evidence.tools.github.max_issues":          numberSetting,
		"evidence.tools.github.rate_limit":          numberSetting,
		"evidence.tools.google_docs.enabled":        boolSetting,

		"evidence.quality.min_sources":            numberSetting,
		"evidence.quality.require_reasoning":      boolSetting,
		"evidence.quality.validate_completeness":  boolSetting,
		"evidence.quality.min_completeness_score": numberSetting,
		"evidence.quality.min_quality_score":      numberSetting,

		"evidence.terraform.atmos_path":       pathSetting,
		"evidence.terraform.repo_path":        pathSetting,
		"evidence.terraform.include_patterns": pathList,
		"evidence.terraform.exclude_patterns": pathList,

		"storage.data_dir":                      pathSetting,
		"storage.local_data_dir":                pathSetting,
		"storage.cache_dir":                     pathSetting,
		"storage.paths.docs":                    pathSetting,
		"storage.paths.evidence":                pathSetting,
		"storage.paths.cache":                   pathSetting,
		"storage.paths.prompts":                 pathSetting,
		"storage.paths.policies_json":           pathSetting,
		"storage.paths.policies_markdown":       pathSetting,
		"storage.paths.controls_json":           pathSetting,
		"storage.paths.controls_markdown":       pathSetting,
		"storage.paths.evidence_tasks_json":     pathSetting,
		"storage.paths.evidence_tasks_markdown": pathSetting,
		"storage.paths.evidence_prompts":        pathSetting,
		"storage.paths.prompt_cache":            pathSetting,
		"storage.paths.summary_cache":           pathSetting,
		"storage.paths.tool_cache":              pathSetting,
		"storage.paths.relationship_cache":      pathSetting,
		"storage.paths.validation_cache":        pathSetting,

		"logging.level":  {kind: kindEnum, words: words("trace", "debug", "info", "warn", "warning", "error", "fatal", "panic")},
		"logging.format": {kind: kindEnum, words: words("text", "json")},

		"logging.loggers.*.enabled":       boolSetting,
		"logging.loggers.*.level":         {kind: kindEnum, words: words("trace", "debug", "info", "warn", "warning", "error", "fatal", "panic")},
		"logging.loggers.*.format":        {kind: kindEnum, words: words("text", "json")},
		"logging.loggers.*.output":        {kind: kindEnum, words: words("stdout", "stderr", "file")},
		"logging.loggers.*.file_path":     pathSetting,
		"logging.loggers.*.sanitize_urls": boolSetting,
		"logging.loggers.*.show_caller":   boolSetting,
		"logging.loggers.*.buffer_size":   numberSetting,

		"interpolation.enabled": boolSetting,

		"auth.cache_dir": pathSetting,

		"providers.providers.type":              {kind: kindEnum, words: words("tugboat", "accountablehq", "gdrive")},
		"providers.providers.enabled":           boolSetting,
		"providers.providers.settings.base_url": urlSetting,

		// Switches, numbers, policy words and endpoints of the providers. API
		// keys, credential paths, addresses, names and folder and sheet IDs are
		// not listed.
		"providers.providers.settings.api_endpoint":                 urlSetting,
		"providers.providers.settings.conflict_policy":              conflictPolicy,
		"providers.providers.settings.timeout":                      durationSetting,
		"providers.providers.settings.rate_limit":                   numberSetting,
		"providers.providers.settings.auth_mode":                    {kind: kindEnum, words: words("form", "browser")},
		"providers.providers.settings.log_api_requests":             boolSetting,
		"providers.providers.settings.log_api_responses":            boolSetting,
		"providers.providers.settings.auditor_folder":               boolSetting,
		"providers.providers.settings.auditor_notify":               boolSetting,
		"providers.providers.settings.auditor_revoke_unlisted":      boolSetting,
		"providers.providers.settings.scope_policies_enabled":       boolSetting,
		"providers.providers.settings.scope_controls_enabled":       boolSetting,
		"providers.providers.settings.scope_evidence_tasks_enabled": boolSetting,

		"sync.conflict_policy":          conflictPolicy,
		"sync.policy_conflict_policies": {kind: kindEnumMap, words: conflictPolicy.words},
		"sync.alerts.webhook_timeout":   durationSetting,

		"schedules.parallel":          numberSetting,
		"schedules.schedules.enabled": boolSetting,
		"schedules.schedules.scope":   {kind: kindEnum, words: words("all", "policies", "controls", "evidence")},

		"validation.fail_below": numberSetting,
	}
}

func lookupAllowed(path []string) (allowedSetting, bool) {
	if len(path) == 0 {
		return allowedSetting{}, false
	}
	key := strings.ToLower(strings.Join(path, "."))
	table := allowedSettings()
	if setting, ok := table[key]; ok {
		return setting, true
	}
	if len(path) >= 4 && strings.EqualFold(path[0], "logging") && strings.EqualFold(path[1], "loggers") {
		wild := "logging.loggers.*." + strings.ToLower(strings.Join(path[3:], "."))
		setting, ok := table[wild]
		return setting, ok
	}
	return allowedSetting{}, false
}

func redactedConfigYAML(tree interface{}) []byte {
	secrets := secretEnvValues()
	collectHidden(tree, nil, secrets)
	out, err := yaml.Marshal(renderNode(tree, nil, secrets))
	if err != nil {
		return []byte("failed to encode configuration\n")
	}
	return out
}

func secretEnvValues() map[string]struct{} {
	values := map[string]struct{}{}
	for _, env := range os.Environ() {
		_, val, ok := strings.Cut(env, "=")
		if !ok || !secretMaterial(val) {
			continue
		}
		if val == "true" || val == "false" {
			continue
		}
		values[val] = struct{}{}
	}
	return values
}

func secretMaterial(val string) bool {
	return len(val) >= secretValueMinLen && !strings.Contains(val, "\n")
}

func collectHidden(node interface{}, path []string, secrets map[string]struct{}) {
	switch n := node.(type) {
	case map[string]interface{}:
		if setting, ok := lookupAllowed(path); ok && (setting.kind == kindURLMap || setting.kind == kindEnumMap) {
			for key, value := range n {
				noteHiddenScalar(setting, value, secrets)
				if setting.kind == kindEnumMap && !referenceKey.MatchString(key) {
					noteIfHiddenString(key, secrets)
				}
			}
			return
		}
		for key, value := range n {
			collectHidden(value, append(path, key), secrets)
		}
	case map[interface{}]interface{}:
		for key, value := range n {
			collectHidden(value, append(path, fmt.Sprint(key)), secrets)
		}
	case []interface{}:
		setting, ok := lookupAllowed(path)
		if ok && (setting.kind == kindPathList || setting.kind == kindEnumList) {
			for _, value := range n {
				noteHiddenScalar(setting, value, secrets)
			}
			return
		}
		for _, value := range n {
			switch value.(type) {
			case map[string]interface{}, map[interface{}]interface{}, []interface{}:
				collectHidden(value, path, secrets)
			default:
				noteIfHiddenString(value, secrets)
			}
		}
	default:
		setting, ok := lookupAllowed(path)
		if !ok || setting.kind == kindURLMap || setting.kind == kindPathList || setting.kind == kindEnumList {
			noteIfHiddenString(node, secrets)
			return
		}
		if !scalarMatches(setting, node) {
			noteIfHiddenString(node, secrets)
		}
	}
}

func noteHiddenScalar(setting allowedSetting, value interface{}, secrets map[string]struct{}) {
	elem := setting
	switch setting.kind {
	case kindPathList:
		elem.kind = kindPath
	case kindEnumList:
		elem.kind = kindEnum
	case kindURLMap:
		elem.kind = kindURL
	case kindEnumMap:
		elem.kind = kindEnum
	}
	if !scalarMatches(elem, value) {
		noteIfHiddenString(value, secrets)
	}
}

func noteIfHiddenString(value interface{}, secrets map[string]struct{}) {
	text, ok := value.(string)
	if ok && secretMaterial(text) {
		secrets[text] = struct{}{}
	}
}

func renderNode(node interface{}, path []string, secrets map[string]struct{}) interface{} {
	switch n := node.(type) {
	case map[string]interface{}:
		if setting, ok := lookupAllowed(path); ok && setting.kind == kindURLMap {
			out := make(map[string]interface{}, len(n))
			elem := setting
			elem.kind = kindURL
			for key, value := range n {
				out[key] = renderScalar(elem, value, secrets)
			}
			return out
		}
		if setting, ok := lookupAllowed(path); ok && setting.kind == kindEnumMap {
			out := make(map[string]interface{}, len(n))
			elem := setting
			elem.kind = kindEnum
			hidden := 0
			for _, key := range slices.Sorted(maps.Keys(n)) {
				name := key
				if !referenceKey.MatchString(key) {
					hidden++
					name = fmt.Sprintf("%s %d", redactedValue, hidden)
				}
				out[name] = renderScalar(elem, n[key], secrets)
			}
			return out
		}
		out := make(map[string]interface{}, len(n))
		for key, value := range n {
			out[key] = renderNode(value, append(path, key), secrets)
		}
		return out
	case map[interface{}]interface{}:
		out := make(map[string]interface{}, len(n))
		for key, value := range n {
			name := fmt.Sprint(key)
			out[name] = renderNode(value, append(path, name), secrets)
		}
		return out
	case []interface{}:
		setting, ok := lookupAllowed(path)
		out := make([]interface{}, len(n))
		if ok && (setting.kind == kindPathList || setting.kind == kindEnumList) {
			elem := setting
			if setting.kind == kindPathList {
				elem.kind = kindPath
			} else {
				elem.kind = kindEnum
			}
			for i, value := range n {
				out[i] = renderScalar(elem, value, secrets)
			}
			return out
		}
		for i, value := range n {
			switch value.(type) {
			case map[string]interface{}, map[interface{}]interface{}, []interface{}:
				out[i] = renderNode(value, path, secrets)
			default:
				out[i] = redactedValue
			}
		}
		return out
	default:
		setting, ok := lookupAllowed(path)
		if !ok || setting.kind == kindURLMap || setting.kind == kindPathList || setting.kind == kindEnumList {
			return redactedValue
		}
		return renderScalar(setting, n, secrets)
	}
}

func renderScalar(setting allowedSetting, value interface{}, secrets map[string]struct{}) interface{} {
	if text, ok := value.(string); ok && containsSecret(text, secrets) {
		return redactedValue
	}
	if !scalarMatches(setting, value) {
		return redactedValue
	}
	switch setting.kind {
	case kindBool:
		if b, ok := value.(bool); ok {
			return b
		}
		return strings.EqualFold(strings.TrimSpace(value.(string)), "true")
	case kindNumber, kindDuration:
		return value
	case kindEnum:
		return strings.ToLower(strings.TrimSpace(value.(string)))
	case kindPath:
		return value.(string)
	case kindURL:
		shown, ok := publicURL(value.(string))
		if !ok {
			return redactedValue
		}
		return shown
	default:
		return redactedValue
	}
}

func scalarMatches(setting allowedSetting, value interface{}) bool {
	switch setting.kind {
	case kindBool:
		if _, ok := value.(bool); ok {
			return true
		}
		text, ok := value.(string)
		if !ok {
			return false
		}
		text = strings.ToLower(strings.TrimSpace(text))
		return text == "true" || text == "false"
	case kindNumber:
		// Provider settings are strings, numbers among them.
		if text, ok := value.(string); ok {
			_, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
			return err == nil
		}
		return isNumber(value)
	case kindDuration:
		if text, ok := value.(string); ok {
			if _, err := time.ParseDuration(strings.TrimSpace(text)); err == nil {
				return true
			}
		}
		return scalarMatches(allowedSetting{kind: kindNumber}, value)
	case kindEnum:
		text, ok := value.(string)
		if !ok {
			return false
		}
		_, ok = setting.words[strings.ToLower(strings.TrimSpace(text))]
		return ok
	case kindPath, kindPathList:
		text, ok := value.(string)
		return ok && localPath(text)
	case kindURL, kindURLMap:
		text, ok := value.(string)
		if !ok {
			return false
		}
		_, ok = publicURL(text)
		return ok
	default:
		return false
	}
}

func isNumber(value interface{}) bool {
	switch value.(type) {
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
		return true
	default:
		return false
	}
}

func localPath(value string) bool {
	if value == "" || strings.TrimSpace(value) != value {
		return false
	}
	if strings.ContainsAny(value, " \t?#@") || strings.Contains(value, "://") || strings.HasPrefix(value, "//") {
		return false
	}
	if strings.Contains(value, "${") || strings.Contains(value, "}") {
		return false
	}
	return true
}

// publicURL returns scheme, host, and path. User, query, and fragment are
// dropped. A value that does not parse, or that has no scheme and host, is
// not a URL we can show.
func publicURL(value string) (string, bool) {
	if !strings.Contains(value, "://") {
		return "", false
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", false
	}
	path := parsed.EscapedPath()
	if path == "" || path == "/" {
		return parsed.Scheme + "://" + parsed.Host, true
	}
	return parsed.Scheme + "://" + parsed.Host + path, true
}

func containsSecret(value string, secrets map[string]struct{}) bool {
	if value == "" {
		return false
	}
	for secret := range secrets {
		if secret != "" && strings.Contains(value, secret) {
			return true
		}
	}
	return false
}
