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

package tools

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/grctool/grctool/internal/vcr"
	"github.com/stretchr/testify/require"
)

// writeNamedCassette writes a single-interaction cassette file under dir
// using an explicit filename, independent of VCR's request-derived naming.
func writeNamedCassette(t *testing.T, dir, name string) {
	t.Helper()

	cassette := vcr.Cassette{
		Name: name,
		Interactions: []vcr.Interaction{
			{
				Request: vcr.Request{
					Method: http.MethodGet,
					URL:    "http://example.com/status",
				},
				Response: vcr.Response{
					StatusCode: 200,
					Status:     "200 OK",
					Body:       `{"ok":true}`,
				},
			},
		},
	}

	data, err := json.Marshal(cassette)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), data, 0644))
}

// TestSetupVCRTest_UsesConfiguredCassetteName is a regression test: if
// VCRTestConfig.CassetteName is not threaded through to vcr.Config, VCR
// falls back to a request-derived auto-generated name and this named
// cassette (which uses a name that would never be auto-generated) is
// never found, causing the playback request to fail.
func TestSetupVCRTest_UsesConfiguredCassetteName(t *testing.T) {
	cassetteDir := t.TempDir()
	const cassetteName = "explicitly-named-cassette.json"
	writeNamedCassette(t, cassetteDir, cassetteName)

	client, _ := SetupVCRTest(t, &VCRTestConfig{
		Mode:         vcr.ModePlayback,
		CassetteName: cassetteName,
		CassetteDir:  cassetteDir,
	})

	req, err := http.NewRequest(http.MethodGet, "http://example.com/status", nil)
	require.NoError(t, err)

	resp, err := client.Do(req)
	require.NoError(t, err, "request should be served from the configured named cassette")
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
}

// TestSetupLayerVCR_UsesConfiguredCassetteName mirrors the above for
// SetupLayerVCR, the shared implementation behind SetupUnitVCR and
// SetupIntegrationVCR.
func TestSetupLayerVCR_UsesConfiguredCassetteName(t *testing.T) {
	cassetteDir := t.TempDir()
	const cassetteName = "explicitly-named-layer-cassette.json"
	writeNamedCassette(t, cassetteDir, cassetteName)

	client, _ := SetupLayerVCR(t, &VCRTestConfig{
		Mode:         vcr.ModePlayback,
		CassetteName: cassetteName,
		CassetteDir:  cassetteDir,
		SanitizeData: true,
	})

	req, err := http.NewRequest(http.MethodGet, "http://example.com/status", nil)
	require.NoError(t, err)

	resp, err := client.Do(req)
	require.NoError(t, err, "request should be served from the configured named cassette")
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
}
