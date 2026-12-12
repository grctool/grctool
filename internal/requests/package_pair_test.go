// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package requests

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pairInput is a package whose list names its run.
func pairInput(dir, run string) (PackageInput, error) {
	evidence := filepath.Join(dir, "data", "evidence", "ET-0001", "2026-Q4")
	list := filepath.Join(dir, "list-"+run+".csv")
	err := errors.Join(
		os.MkdirAll(evidence, 0o700),
		os.WriteFile(filepath.Join(evidence, "a.csv"), []byte("alice"), 0o600),
		os.WriteFile(list, []byte("Request,Team\nUsers,"+run+"\n"), 0o600))
	return PackageInput{DataDir: filepath.Join(dir, "data"), Period: "audit", FromCSV: list, OutputZip: filepath.Join(dir, "pair.zip"), Window: "2026-Q4",
		Catalog: Catalog{Requests: []Request{{ID: "AR-0001", Statement: "Users", Period: "audit", TaskRefs: []string{"ET-0001"}}}}}, err
}

func buildPair(dir, run string) error {
	in, err := pairInput(dir, run)
	if err == nil {
		_, err = BuildPackage(in)
	}
	return err
}

// pairLists reads the list beside the zip and the one inside it.
func pairLists(t *testing.T, dir string) (beside, inside string) {
	t.Helper()
	list, err := os.ReadFile(filepath.Join(dir, "pair.csv"))
	require.NoError(t, err)
	archive, err := zip.OpenReader(filepath.Join(dir, "pair.zip"))
	require.NoError(t, err)
	defer archive.Close()
	file, err := archive.Open("request.csv")
	require.NoError(t, err)
	defer file.Close()
	data, err := io.ReadAll(file)
	require.NoError(t, err)
	return string(list), string(data)
}

func assertNoWorkLeft(t *testing.T, dir string) {
	t.Helper()
	left, err := filepath.Glob(filepath.Join(dir, ".grctool-package-*"))
	require.NoError(t, err)
	assert.Empty(t, left)
}

// TestPairHelper is the other process of the tests below.
func TestPairHelper(t *testing.T) {
	dir := os.Getenv("GRCTOOL_PAIR_DIR")
	if dir == "" {
		t.Skip("run by other tests")
	}
	run := os.Getenv("GRCTOOL_PAIR_RUN")
	if at, err := strconv.Atoi(os.Getenv("GRCTOOL_PAIR_DIE")); err == nil {
		renameOutput = func(from, to string) error {
			if at--; at == 0 {
				os.Exit(9)
			}
			return os.Rename(from, to)
		}
	}
	for i := range 40 {
		require.NoError(t, buildPair(dir, fmt.Sprintf("%s-%d", run, i)))
	}
}

func pairHelper(dir, run, die string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run=^TestPairHelper$")
	cmd.Env = append(os.Environ(), "GRCTOOL_PAIR_DIR="+dir, "GRCTOOL_PAIR_RUN="+run, "GRCTOOL_PAIR_DIE="+die)
	return cmd
}

func TestBuildPackage_ConcurrentRunsLeaveOnePair(t *testing.T) {
	dir := t.TempDir()
	for i := range 60 {
		var wg sync.WaitGroup
		for j := range 8 {
			wg.Go(func() { assert.NoError(t, buildPair(dir, fmt.Sprintf("%d-%d", i, j))) })
		}
		wg.Wait()
		beside, inside := pairLists(t, dir)
		require.Equal(t, beside, inside, "round %d", i)
	}
	assertNoWorkLeft(t, dir)
}

func TestBuildPackage_ProcessesLeaveOnePair(t *testing.T) {
	dir := t.TempDir()
	for range 4 {
		var wg sync.WaitGroup
		for j := range 4 {
			wg.Go(func() {
				out, err := pairHelper(dir, strconv.Itoa(j), "").CombinedOutput()
				assert.NoError(t, err, string(out))
			})
		}
		wg.Wait()
		beside, inside := pairLists(t, dir)
		require.Equal(t, beside, inside)
	}
	assertNoWorkLeft(t, dir)
}

// A run that ends between the two renames leaves a new list beside an old zip.
func TestBuildPackage_NextRunMendsAnEndedOne(t *testing.T) {
	for _, had := range []bool{true, false} {
		for _, die := range []string{"1", "2"} {
			for _, next := range []string{"refused", "runs"} {
				t.Run(fmt.Sprintf("old pair %t, died at %s, next %s", had, die, next), func(t *testing.T) {
					dir := t.TempDir()
					if had {
						require.NoError(t, buildPair(dir, "old"))
					}
					var exit *exec.ExitError
					require.ErrorAs(t, pairHelper(dir, "dead", die).Run(), &exit)
					require.Equal(t, 9, exit.ExitCode())
					if next == "refused" {
						in, err := pairInput(dir, "next")
						require.NoError(t, err)
						in.MatchColumn = "none"
						_, err = BuildPackage(in)
						require.ErrorContains(t, err, "not found")
					} else {
						require.NoError(t, buildPair(dir, "next"))
					}
					assertNoWorkLeft(t, dir)
					if !had && next == "refused" {
						assert.NoFileExists(t, filepath.Join(dir, "pair.csv"))
						assert.NoFileExists(t, filepath.Join(dir, "pair.zip"))
						return
					}
					beside, inside := pairLists(t, dir)
					assert.Equal(t, beside, inside)
					assert.Contains(t, beside, map[string]string{"refused": "old", "runs": "next"}[next])
				})
			}
		}
	}
}

func TestBuildPackage_KeepsAListMadeSinceAnEndedRun(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, buildPair(dir, "old"))
	require.Error(t, pairHelper(dir, "dead", "2").Run())
	path := filepath.Join(dir, "pair.csv")
	require.NoError(t, os.WriteFile(path, []byte("mine"), 0o600))
	require.NoError(t, mendOutputs(path))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "mine", string(data))
	assertNoWorkLeft(t, dir)
}

func TestBuildPackage_FailedRenameRestoresThePair(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, buildPair(dir, "old"))
	defer func() { renameOutput = os.Rename }()
	calls := 0
	renameOutput = func(from, to string) error {
		if calls++; calls == 2 {
			return errors.New("disk is gone")
		}
		return os.Rename(from, to)
	}
	require.ErrorContains(t, buildPair(dir, "new"), "disk is gone")
	beside, inside := pairLists(t, dir)
	assert.Equal(t, beside, inside)
	assert.Contains(t, beside, "old")
	assertNoWorkLeft(t, dir)
}

func TestBuildPackage_RefusesARowForTwoRequests(t *testing.T) {
	dir := t.TempDir()
	in, err := pairInput(dir, "x")
	require.NoError(t, err)
	in.Catalog.Requests = append(in.Catalog.Requests, Request{ID: "AR-0002", Statement: "Keys", Period: "audit"}, Request{ID: "AR-0003", Statement: "Users", Period: "audit"})
	_, err = BuildPackage(in)
	require.ErrorContains(t, err, "row 2 matches the requests AR-0001 and AR-0003")
	require.NoError(t, os.WriteFile(in.FromCSV, []byte("Request,Also\nUsers, Keys \n"), 0o600))
	in.Catalog.Requests = in.Catalog.Requests[:2]
	_, err = BuildPackage(in)
	require.ErrorContains(t, err, "--match-column")
	in.MatchColumn = "Also"
	rows, err := BuildPackage(in)
	require.NoError(t, err)
	assert.Contains(t, rows[0].Folder, "AR-0002")
}
