// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The values are put together here so that this file passes its own check.
func TestScan(t *testing.T) {
	t.Parallel()
	const pass = "probe-" + "12345"
	long := strings.Repeat("a", 36)
	for _, text := range []string{
		`password="` + pass + `"`, `PASSWORD="` + pass + `"`, `{"password":"` + pass + `"}`, `"{\"password\":\"` + pass + `\"}"`, `password: '` + pass + `'`, "password := `" + pass + "`",
		`password="testing-` + `12345"`, `password="` + pass + `" # ${HOST}`, `password = "hunter2` + `hunter2"`,
		`pass` + `word="p@ss\\w0rd"`, `pass` + `word="abc\def12345"`, "aws_access_key_id=ABIA" + strings.Repeat("A", 16),
		"-----BEGIN PGP " + "PRIVATE KEY BLOCK-----",
		`API_KEY=` + long, `{"api_key":"` + long + `"}`, `apikey: ` + long, `access-token = '` + long + `'`, `client_secret=` + long, `SECRET: ` + long,
		`Authorization: Bearer ` + long, `bearer ` + long,
		`postgres://u:` + pass + `@localhost/app`, `postgresql://u:` + pass + `@db/app`, `mongodb+srv://u:` + pass + `@h/d`, `redis://:` + pass + `@h`,
		"AKIA" + strings.Repeat("A", 16), "AIza" + long[:35], "ghp_" + long, "xoxb-" + long, "sk_live_" + long, "sq0atp-" + long[:22], "SK" + strings.Repeat("0", 32),
		"-----BEGIN " + "PRIVATE KEY-----\nMIIB", "-----BEGIN RSA " + "PRIVATE KEY-----", `"-----BEGIN OPENSSH ` + `PRIVATE KEY-----\nb3Bl"`,
	} {
		assert.Len(t, scan("probe.yaml", []byte("first line\n"+text)), 1, text)
	}
	for _, text := range []string{
		`password="${DB_PASSWORD}"`, `password = "{{ .Password }}"`, `password: "<your password>"`, `password = var.db_password`, `password: ""`,
		`https://h:8080/a@b`, `postgres://u:${PW}@h/db`, `api_key: ${TUGBOAT_API_KEY}`, `the secret: see below`, `-----BEGIN PUBLIC KEY-----`,
	} {
		assert.Empty(t, scan("probe.yaml", []byte(text)), text)
	}
}

func TestScan_MadeUpValueCountsOnlyInItsFileAndWhole(t *testing.T) {
	t.Parallel()
	const path, value = "cmd/config_show_test.go", "DSN-PASSWORD"
	assert.Empty(t, scan(path, []byte("postgres://u:"+value+"@h/d")))
	assert.Empty(t, scan("./"+path, []byte("postgres://u:"+value+"@h/d")))
	assert.Len(t, scan("cmd/other_test.go", []byte("postgres://u:"+value+"@h/d")), 1)
	assert.Len(t, scan(path, []byte("postgres://u:"+value+"1@h/d")), 1)
}

func TestRun(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	bad, good := filepath.Join(dir, "sample config.json"), filepath.Join(dir, "good.yaml")
	const pass = "probe-" + "12345"
	require.NoError(t, os.WriteFile(bad, []byte("{\n\"password\": \""+pass+"\"}"), 0o600))
	require.NoError(t, os.WriteFile(good, []byte("a: b"), 0o600))
	link := filepath.Join(dir, "link")
	require.NoError(t, os.Symlink("nowhere", link))

	var out bytes.Buffer
	assert.Equal(t, 0, run([]string{good, link}, &out), out.String())
	out.Reset()
	assert.Equal(t, 1, run([]string{bad, good}, &out))
	assert.Contains(t, out.String(), bad+":2: password\n")
	assert.NotContains(t, out.String(), pass)
	out.Reset()
	assert.Equal(t, 2, run([]string{good, filepath.Join(dir, "missing")}, &out), "what cannot be read is not clean")
}
