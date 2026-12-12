// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

//go:build functional

package functional

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func runBin(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	bin := ensureBinaryExists(t)
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "HOME="+dir)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestConfigShow_RedactsSecretsInTheBinary(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("API_TOKEN", "expanded-api-token-value")
	t.Setenv("TEST_API_TOKEN", "ENV-MATCH-SECRET-VALUE")
	body := []byte(`storage:
  data_dir: ./data
tugboat:
  base_url: https://secretuser:PASS-IN-URL@app.example.test/app?token=QUERY-SECRET#frag
  org_id: org-123
  password: ""
  collector_urls:
    default: https://secretuser:PASS-IN-URL@c.example/collect?key=COLLECTOR-QUERY-SECRET#frag
providers:
  providers:
    - name: primary
      type: accountablehq
      enabled: false
      settings:
        dsn: postgres://secretuser:DSN-PASSWORD@db.example/app
        authorization: Bearer BEARER-TOKEN-SECRET
        service_account: SERVICE-ACCOUNT-SECRET
        base_url: https://secretuser:PASS-IN-URL@api.example/v1
        root_folder_id: folder-visible
        policies_include: "policies/*"
        auditor_exclude: "drafts/*"
        auditor_folder: "true"
        apiToken: camel-case-token-value
sync:
  alerts:
    webhook_url: https://secretuser:PASS-IN-URL@alerts.example/notify?token=WEBHOOK-QUERY-SECRET
interpolation:
  enabled: false
  variables:
    keyboard: not-a-secret
    echo: ENV-MATCH-SECRET-VALUE
    handoff: ${API_TOKEN}
    passPhrase: passphrase-secret-value
`)
	cfgPath := filepath.Join(dir, ".grctool.yaml")
	require.NoError(t, os.WriteFile(cfgPath, body, 0o600))

	help, err := runBin(t, dir, "config", "show", "--help")
	require.NoError(t, err, help)
	assert.NotContains(t, help, "effective")
	assert.Contains(t, help, "as written")

	out, err := runBin(t, dir, "--config", cfgPath, "config", "show")
	require.NoError(t, err, out)

	assert.Contains(t, out, "https://app.example.test/app")
	assert.Contains(t, out, "https://c.example/collect")
	assert.Contains(t, out, "https://api.example/v1")
	assert.Contains(t, out, "[REDACTED]")
	for _, secret := range []string{
		"PASS-IN-URL",
		"secretuser",
		"QUERY-SECRET",
		"COLLECTOR-QUERY-SECRET",
		"DSN-PASSWORD",
		"BEARER-TOKEN-SECRET",
		"SERVICE-ACCOUNT-SECRET",
		"WEBHOOK-QUERY-SECRET",
		"camel-case-token-value",
		"passphrase-secret-value",
		"ENV-MATCH-SECRET-VALUE",
		"expanded-api-token-value",
		"folder-visible",
		"policies/*",
		"drafts/*",
		"not-a-secret",
		"${API_TOKEN}",
		"alerts.example",
		"/notify",
		"org-123",
	} {
		assert.NotContains(t, out, secret)
	}
}

func TestInit_LeavesUnmarkedNotesAndKeepsEditedGuides(t *testing.T) {
	dir := t.TempDir()
	notes := "USER NOTES KEEP ME\n"
	claude := filepath.Join(dir, "CLAUDE.md")
	require.NoError(t, os.WriteFile(claude, []byte(notes), 0o644))
	configPath := filepath.Join(dir, ".grctool.yaml")

	out, err := runBin(t, dir, "init", "--output", configPath, "--no-log-file")
	require.NoError(t, err, out)
	body, err := os.ReadFile(claude)
	require.NoError(t, err)
	text := string(body)
	assert.Contains(t, text, "USER NOTES KEEP ME")
	assert.Equal(t, 1, strings.Count(text, "<!-- grctool-claude-md-start -->"))
	assert.Equal(t, 1, strings.Count(text, "<!-- grctool-claude-md-end -->"))
	_, err = os.Stat(configPath)
	require.NoError(t, err)

	require.NoError(t, os.Remove(claude))
	out, err = runBin(t, dir, "init", "--output", configPath, "--no-log-file")
	require.NoError(t, err, out)
	body, err = os.ReadFile(claude)
	require.NoError(t, err)
	assert.Contains(t, string(body), "**Data Directory**:")
	assert.NotRegexp(t, `(?m)^\*\*Data Directory\*\*:\s*$`, string(body))

	docPath := filepath.Join(dir, ".grctool", "docs", "directory-structure.md")
	original, err := os.ReadFile(docPath)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(docPath, append(original, []byte("\nUSER DOC NOTE\n")...), 0o644))
	commands := filepath.Join(dir, ".grctool", "docs", "commands.md")
	cmdOriginal, err := os.ReadFile(commands)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(commands, append(cmdOriginal, []byte("\nUSER COMMANDS NOTE\n")...), 0o644))

	out, err = runBin(t, dir, "init", "--output", configPath, "--no-log-file")
	require.NoError(t, err, out)
	assert.Contains(t, out, "Left directory-structure.md unchanged")
	assert.Contains(t, out, "Left commands.md unchanged")
	edited, err := os.ReadFile(docPath)
	require.NoError(t, err)
	editedCommands, err := os.ReadFile(commands)
	require.NoError(t, err)
	assert.Contains(t, string(edited), "USER DOC NOTE")
	assert.Contains(t, string(editedCommands), "USER COMMANDS NOTE")
}

func TestSyncValidate_RunsWithoutTugboat(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	require.NoError(t, os.MkdirAll(dataDir, 0o755))
	cfg := "storage:\n  data_dir: " + dataDir + "\n"
	cfgPath := filepath.Join(dir, ".grctool.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte(cfg), 0o600))

	out, err := runBin(t, dir, "--config", cfgPath, "sync", "validate")
	require.NoError(t, err, out)
	assert.Contains(t, out, "Local checks:")
	assert.Contains(t, out, "Remote checks not run:")
	assert.Contains(t, out, "remote provider not configured")
	assert.NotContains(t, out, "Tugboat is not configured")
}

func TestSyncValidate_CorruptFileExitsNonzero(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	jsonDir := filepath.Join(dataDir, "docs", "policies", "json")
	mdDir := filepath.Join(dataDir, "docs", "policies", "markdown")
	require.NoError(t, os.MkdirAll(jsonDir, 0o755))
	require.NoError(t, os.MkdirAll(mdDir, 0o755))
	cfg := `storage:
  data_dir: ` + dataDir + `
tugboat:
  base_url: http://127.0.0.1:1
  org_id: test-org
`
	cfgPath := filepath.Join(dir, ".grctool.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte(cfg), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(jsonDir, "POL-1_p1_Synced.json"), []byte(`{"id":"p1","reference_id":"POL-1","name":"Synced","description":"d","external_ids":{"tugboat":"99"}}`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(jsonDir, "POL-2_p2_Local.json"), []byte(`{"id":"p2","reference_id":"POL-2","name":"Local","description":"d"}`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(jsonDir, "bad.json"), []byte("{"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(jsonDir, "notes.txt"), []byte("x"), 0o644))
	badMD := filepath.Join(mdDir, "bad.md")
	require.NoError(t, os.WriteFile(badMD, []byte("# twin"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(mdDir, "orphan.md"), []byte("# orphan"), 0o644))

	out, err := runBin(t, dir, "--config", cfgPath, "sync", "validate")
	require.Error(t, err, out)
	assert.Contains(t, out, "corrupt: ")
	assert.Contains(t, out, "bad.json")
	assert.NotContains(t, out, "missing: ")
	assert.NotContains(t, out, "markdown not verified")
	assert.NotContains(t, out, "POL-1_p1_Synced.md")
	assert.NotContains(t, out, "POL-2_p2_Local.md")
	assert.Contains(t, out, "extra: ")
	assert.Contains(t, out, "notes.txt")
	assert.Contains(t, out, "orphan.md")
	assert.NotContains(t, out, badMD)
}

func TestSyncValidate_AddedEntitiesAreNotMissingMarkdown(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	require.NoError(t, os.MkdirAll(dataDir, 0o755))
	cfg := `storage:
  data_dir: ` + dataDir + `
tugboat:
  base_url: http://127.0.0.1:1
  org_id: test-org
lifecycle:
  audit_periods:
    - name: Annual-2026
      start: "2026-01-01"
      end: "2026-12-31"
`
	cfgPath := filepath.Join(dir, ".grctool.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte(cfg), 0o600))

	out, err := runBin(t, dir, "--config", cfgPath, "policy", "add", "--name", "Local policy", "--framework", "SOC2")
	require.NoError(t, err, out)
	importPolicy := filepath.Join(dir, "policy.json")
	require.NoError(t, os.WriteFile(importPolicy, []byte(`{"name":"Imported policy","description":"d","framework":"SOC2"}`), 0o644))
	out, err = runBin(t, dir, "--config", cfgPath, "policy", "import", importPolicy)
	require.NoError(t, err, out)

	out, err = runBin(t, dir, "--config", cfgPath, "control", "add", "--name", "Local control", "--ref", "CC6.1", "--framework", "SOC2")
	require.NoError(t, err, out)
	importControl := filepath.Join(dir, "control.json")
	require.NoError(t, os.WriteFile(importControl, []byte(`{"name":"Imported control","reference_id":"CC6.2","description":"d","framework":"SOC2"}`), 0o644))
	out, err = runBin(t, dir, "--config", cfgPath, "control", "import", importControl)
	require.NoError(t, err, out)

	out, err = runBin(t, dir, "--config", cfgPath, "request", "add", "--period", "Annual-2026", "--statement", "need the access policy")
	require.NoError(t, err, out)
	var added struct {
		ID string `json:"id"`
	}
	start := strings.Index(out, "{")
	require.GreaterOrEqual(t, start, 0, out)
	dec := json.NewDecoder(strings.NewReader(out[start:]))
	require.NoError(t, dec.Decode(&added), out)
	require.NotEmpty(t, added.ID)
	out, err = runBin(t, dir, "--config", cfgPath, "request", "task", "add", "--for", added.ID, "--name", "Collect the policy")
	require.NoError(t, err, out)

	for _, rel := range []string{
		"docs/policies/markdown/unrelated.md",
		"docs/controls/markdown/unrelated.md",
		"docs/evidence_tasks/markdown/unrelated.md",
	} {
		path := filepath.Join(dataDir, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte("# unrelated"), 0o644))
	}

	out, err = runBin(t, dir, "--config", cfgPath, "sync", "validate")
	require.NoError(t, err, out)
	assert.NotContains(t, out, "missing:")
	assert.NotContains(t, out, "markdown not verified")
	assert.Contains(t, out, "extra:")
	assert.Contains(t, out, "unrelated.md")
}

func TestConfigOutput_HidesEveryPlantedMarker(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TEST_API_TOKEN", "ZmkrEnvExact")
	t.Setenv("TEST_SHORT_TOKEN", "q7k2m")
	markers := []string{
		"ZmkrCamelPass", "ZmkrUserName", "ZmkrListUser", "ZmkrListPass", "ZmkrListQuery", "ZmkrListFrag",
		"ZmkrMixedKeep", "ZmkrMixedPass", "ZmkrInclude", "ZmkrBadUser", "ZmkrBadPass", "ZmkrFragPass",
		"ZmkrAlice", "ZmkrSchemePass", "ZmkrEnvExact", "ZmkrEnvInside", "q7k2m", "ZmkrNested",
		"ZmkrHookUser", "ZmkrHookPass", "ZmkrHookQuery", "ZmkrOrg", "ZmkrFolder", "ZmkrInterp",
		"ZmkrTimeout", "ZmkrBool", "ZmkrEmbed",
	}
	body := []byte(`storage:
  data_dir: ./data
  local_data_dir: ./local/ZmkrEmbed
  cache_dir: ./cache/q7k2m
tugboat:
  base_url: https://app.example.test/app
  timeout: 30
  PaSsWoRd: ZmkrCamelPass
  username: ZmkrUserName
  org_id: ZmkrOrg
  password: ZmkrEmbed
  auth_mode: form
  collector_urls:
    clean: https://c.example/collect
    scheme: "//ZmkrAlice:ZmkrSchemePass@collect.example/hook"
evidence:
  tools:
    terraform:
      enabled: false
providers:
  providers:
    - name: primary
      type: accountablehq
      enabled: false
      settings:
        arbitrary_include: ZmkrInclude
        base_url: "https://ZmkrBadUser:ZmkrBadPass@bad.example/%ZZ"
        root_folder_id: ZmkrFolder
interpolation:
  enabled: false
  variables:
    handoff: ${API_TOKEN}
    echo: ZmkrEnvExact
    inside: prefix-ZmkrEnvInside
    short: q7k2m
    placeholder: ZmkrInterp
    urls:
      - "https://ZmkrListUser:ZmkrListPass@list.example/p?q=ZmkrListQuery#ZmkrListFrag"
    mixed:
      1: ZmkrMixedKeep
      password: ZmkrMixedPass
    frag: "https://ok.example/p#ZmkrFragPass%ZZ"
custom:
  flag: ZmkrBool
  nested:
    token: ZmkrNested
  timeout: ZmkrTimeout
sync:
  alerts:
    webhook_url: "https://ZmkrHookUser:ZmkrHookPass@alerts.example/notify?token=ZmkrHookQuery"
`)
	cfgPath := filepath.Join(dir, ".grctool.yaml")
	require.NoError(t, os.WriteFile(cfgPath, body, 0o600))

	out, err := runBin(t, dir, "--config", cfgPath, "--no-log-file", "config", "show")
	require.NoError(t, err, out)
	assert.Contains(t, out, "https://app.example.test/app")
	assert.Contains(t, out, "https://c.example/collect")
	assert.Contains(t, out, "./data")
	assert.Contains(t, out, "[REDACTED]")
	assert.NotContains(t, out, "alerts.example")
	assert.NotContains(t, out, "/notify")
	assert.NotContains(t, out, "collect.example")
	assert.NotContains(t, out, "bad.example")
	assert.NotContains(t, out, "list.example")
	assert.NotContains(t, out, "${API_TOKEN}")
	for _, marker := range markers {
		assert.NotContains(t, out, marker)
	}

	t.Setenv("TEST_ATMOS_SECRET", "ZmkrAtmos")
	t.Setenv("TEST_REPO_SECRET", "ZmkrRepo")
	bad := filepath.Join(dir, "bad.yaml")
	require.NoError(t, os.WriteFile(bad, []byte(`storage:
  data_dir: ./data
tugboat:
  base_url: http://127.0.0.1:1
  auth_mode: ZmkrBadMode
evidence:
  generation:
    default_format: ZmkrFmt
  terraform:
    atmos_path: /no/such/ZmkrAtmos
    repo_path: /no/such/ZmkrRepo
`), 0o600))
	for _, args := range [][]string{
		{"--config", bad, "--no-log-file", "config", "show"},
		{"--config", bad, "--no-log-file", "config", "validate"},
		{"--config", bad, "--no-log-file", "version"},
	} {
		out, _ = runBin(t, dir, args...)
		for _, marker := range []string{"ZmkrBadMode", "ZmkrFmt", "ZmkrAtmos", "ZmkrRepo"} {
			assert.NotContains(t, out, marker, strings.Join(args, " "))
		}
		assert.NotContains(t, out, "got:")
		assert.NotContains(t, out, "yaml:")
	}

	scalar := filepath.Join(dir, "scalar.yaml")
	require.NoError(t, os.WriteFile(scalar, []byte("ZmkrTopScalar\n"), 0o600))
	out, err = runBin(t, dir, "--config", scalar, "--no-log-file", "config", "show")
	require.Error(t, err, out)
	assert.NotContains(t, out, "ZmkrTopScalar")
	assert.Contains(t, out, "expected a mapping")
	assert.NotContains(t, out, "yaml:")
	out, err = runBin(t, dir, "--config", scalar, "--no-log-file", "config", "validate")
	require.Error(t, err, out)
	assert.NotContains(t, out, "ZmkrTopScalar")
	assert.NotContains(t, out, "yaml:")

	broken := filepath.Join(dir, "broken.yaml")
	require.NoError(t, os.WriteFile(broken, []byte("tugboat: [ZmkrBroken\n"), 0o600))
	out, err = runBin(t, dir, "--config", broken, "--no-log-file", "config", "show")
	require.Error(t, err, out)
	assert.NotContains(t, out, "ZmkrBroken")
	assert.NotContains(t, out, "yaml:")
	assert.Contains(t, out, "expected valid YAML")
}

func TestInit_ReadOnlyClaudeMdDoesNotRewriteConfig(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, ".grctool.yaml")
	original := "storage:\n  data_dir: ./data\n# DISTINCT-CONFIG-COMMENT\n"
	require.NoError(t, os.WriteFile(cfg, []byte(original), 0o600))
	claude := filepath.Join(dir, "CLAUDE.md")
	require.NoError(t, os.WriteFile(claude, []byte("USER NOTES\n"), 0o444))

	out, err := runBin(t, dir, "init", "--output", cfg, "--force", "--no-log-file")
	require.Error(t, err, out)
	assert.NotContains(t, out, "Configuration file recreated")
	assert.Contains(t, out, "not writable")
	body, err := os.ReadFile(cfg)
	require.NoError(t, err)
	assert.Equal(t, original, string(body))
	notes, err := os.ReadFile(claude)
	require.NoError(t, err)
	assert.Equal(t, "USER NOTES\n", string(notes))
}

func TestInit_RefusesSymbolicLinks(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, ".grctool.yaml")
	target := filepath.Join(dir, "outside.md")
	require.NoError(t, os.WriteFile(target, []byte("ONLY USER\n"), 0o644))
	require.NoError(t, os.Symlink(target, filepath.Join(dir, "CLAUDE.md")))

	out, err := runBin(t, dir, "init", "--output", cfg, "--no-log-file")
	require.Error(t, err, out)
	assert.Contains(t, out, "symbolic link")
	body, err := os.ReadFile(target)
	require.NoError(t, err)
	assert.Equal(t, "ONLY USER\n", string(body))
	_, err = os.Stat(cfg)
	assert.True(t, os.IsNotExist(err))

	require.NoError(t, os.Remove(filepath.Join(dir, "CLAUDE.md")))
	out, err = runBin(t, dir, "init", "--output", cfg, "--no-log-file")
	require.NoError(t, err, out)
	doc := filepath.Join(dir, ".grctool", "docs", "directory-structure.md")
	guide := filepath.Join(dir, "guide-target.md")
	require.NoError(t, os.WriteFile(guide, []byte("Only copy of user document\n"), 0o644))
	require.NoError(t, os.Remove(doc))
	require.NoError(t, os.Symlink(guide, doc))
	comment := "storage:\n  data_dir: ./data\n# KEEP-CONFIG\n"
	require.NoError(t, os.WriteFile(cfg, []byte(comment), 0o600))

	out, err = runBin(t, dir, "init", "--output", cfg, "--force", "--no-log-file")
	require.Error(t, err, out)
	assert.Contains(t, out, "symbolic link")
	assert.NotContains(t, out, "Configuration file recreated")
	kept, err := os.ReadFile(cfg)
	require.NoError(t, err)
	assert.Contains(t, string(kept), "KEEP-CONFIG")
	guideBody, err := os.ReadFile(guide)
	require.NoError(t, err)
	assert.Equal(t, "Only copy of user document\n", string(guideBody))
}

func TestInit_ForceBacksUpAnEditedGuide(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, ".grctool.yaml")
	out, err := runBin(t, dir, "init", "--output", cfg, "--no-log-file")
	require.NoError(t, err, out)
	doc := filepath.Join(dir, ".grctool", "docs", "directory-structure.md")
	original, err := os.ReadFile(doc)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(doc, append(original, []byte("\nUSER DOC NOTE\n")...), 0o644))

	out, err = runBin(t, dir, "init", "--output", cfg, "--force", "--no-log-file")
	require.NoError(t, err, out)
	assert.Contains(t, out, "Saved the edited directory-structure.md")
	edited, err := os.ReadFile(doc)
	require.NoError(t, err)
	assert.NotContains(t, string(edited), "USER DOC NOTE")
	backup, err := os.ReadFile(doc + ".bak")
	require.NoError(t, err)
	assert.Contains(t, string(backup), "USER DOC NOTE")
}

func TestInit_BacksUpClaudeMdFromOlderBinaries(t *testing.T) {
	for _, name := range []string{"claude-v0.0.5.md", "claude-7f36e12.md"} {
		raw, err := os.ReadFile(filepath.Join("testdata", name))
		require.NoError(t, err)
		for _, addition := range []string{"", "\nUSER ADDITION STAYS IN THE BACKUP\n"} {
			dir := t.TempDir()
			original := string(raw) + addition
			claude := filepath.Join(dir, "CLAUDE.md")
			require.NoError(t, os.WriteFile(claude, []byte(original), 0o644))
			cfg := filepath.Join(dir, ".grctool.yaml")
			out, err := runBin(t, dir, "init", "--output", cfg, "--no-log-file")
			require.NoError(t, err, out)
			assert.Contains(t, out, "Saved the previous CLAUDE.md")
			backup, err := os.ReadFile(claude + ".bak")
			require.NoError(t, err)
			assert.Equal(t, original, string(backup))
			body, err := os.ReadFile(claude)
			require.NoError(t, err)
			text := string(body)
			assert.Contains(t, text, "<!-- grctool-claude-md-start -->")
			assert.Equal(t, 1, strings.Count(text, "PROJECT OVERVIEW"))
			if addition != "" {
				assert.NotContains(t, text, "USER ADDITION STAYS IN THE BACKUP")
			}
		}
	}
}

func TestToolHelp_DoesNotCreateDirectories(t *testing.T) {
	dir := t.TempDir()
	out, err := runBin(t, dir, "--no-log-file", "tool", "--help")
	require.NoError(t, err, out)
	assert.Contains(t, out, "Flags")
	assert.Contains(t, out, "Global Flags")
	assert.NotContains(t, out, "terraform-security-indexer")
	_, err = os.Stat(filepath.Join(dir, "data"))
	assert.True(t, os.IsNotExist(err))
	_, err = os.Stat(filepath.Join(dir, ".cache"))
	assert.True(t, os.IsNotExist(err))
}

func TestSyncValidate_PartialTugboatStillReportsLocalFiles(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	jsonDir := filepath.Join(dataDir, "docs", "policies", "json")
	mdDir := filepath.Join(dataDir, "docs", "policies", "markdown")
	require.NoError(t, os.MkdirAll(jsonDir, 0o755))
	require.NoError(t, os.MkdirAll(mdDir, 0o755))
	cfgPath := filepath.Join(dir, ".grctool.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte("storage:\n  data_dir: "+dataDir+"\ntugboat:\n  base_url: http://127.0.0.1:1\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(jsonDir, "P1_one_Test.json"), []byte(`{"id":"one","name":[]}`), 0o644))
	require.NoError(t, os.Symlink("missing.md", filepath.Join(mdDir, "x.md")))
	require.NoError(t, os.WriteFile(filepath.Join(dataDir, "docs", "policy_registry.csv"), []byte("policy_id,reference,name,framework,status,retired\ngone,POL-0001,Deleted policy,SOC2,active,false\n"), 0o644))

	out, err := runBin(t, dir, "--config", cfgPath, "--no-log-file", "sync", "validate")
	require.Error(t, err, out)
	assert.NotContains(t, out, "org_id is required")
	assert.Contains(t, out, "corrupt: ")
	assert.Contains(t, out, "P1_one_Test.json")
	assert.Contains(t, out, "missing: ")
	assert.Contains(t, out, "x.md")
	assert.Contains(t, out, "registry entry POL-0001 has no file")

	out, err = runBin(t, dir, "--config", cfgPath, "--no-log-file", "validate-data")
	require.Error(t, err, out)
	assert.Contains(t, out, "Overall Status: fail")
	assert.NotContains(t, out, "Overall Status: pass")
	assert.Contains(t, out, "P1_one_Test.json")
}

func TestValidateData_FailBelowRejectsNonFinite(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	require.NoError(t, os.MkdirAll(dataDir, 0o755))
	cfgPath := filepath.Join(dir, ".grctool.yaml")
	require.NoError(t, os.WriteFile(cfgPath, []byte("storage:\n  data_dir: "+dataDir+"\nvalidation:\n  fail_below: 100\n"), 0o600))

	out, err := runBin(t, dir, "--config", cfgPath, "--no-log-file", "validate-data")
	require.Error(t, err, out)
	assert.Contains(t, out, "score 0.0% is below the threshold 100.0%")
	assert.Contains(t, out, "Overall Status: fail")

	help, err := runBin(t, dir, "validate-data", "--help")
	require.NoError(t, err, help)
	assert.NotContains(t, help, "0 uses")
	assert.Contains(t, help, "0 does not fail on score")

	out, err = runBin(t, dir, "--config", cfgPath, "--no-log-file", "validate-data", "--fail-below", "NaN")
	require.Error(t, err, out)
	assert.Contains(t, out, "fail-below must be between 0 and 100")
	assert.NotContains(t, out, "Overall Status: pass")
}
