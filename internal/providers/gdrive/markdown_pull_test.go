// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package gdrive

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/grctool/grctool/internal/testhelpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMergeMarkdownKeepsAnUnmatchedUnchangedBlockBetweenAnchors(t *testing.T) {
	provider := &GDriveSyncProvider{}
	const local = "# Scope\n\nlocal bytes stay here.  \n\n## End\n\nLast line."
	old := strings.Replace(local, "local bytes stay here.  ", "unexpected converted text", 1)
	next := strings.Replace(old, "Last line.", "Changed line.", 1)
	merged, lost, err := provider.mergeExportedBlocks(local, old, next)
	require.NoError(t, err)
	assert.Empty(t, lost)
	assert.Equal(t, strings.Replace(local, "Last line.", "Changed line.", 1), merged)

	next = strings.Replace(next, "unexpected converted text", "unplaceable edit", 1)
	_, _, err = provider.mergeExportedBlocks(local, old, next)
	require.ErrorContains(t, err, "paragraph at line 3")
}

func TestMergeMarkdownDuplicateKeysUseOrder(t *testing.T) {
	provider := &GDriveSyncProvider{}
	const local = "- Repeat!\n- Repeat?\n\nEnd."
	const old = "* Repeat!\n\n* Repeat?\n\nEnd."
	next := strings.Replace(old, "Repeat?", "Repeat.", 1)
	merged, lost, err := provider.mergeExportedBlocks(local, old, next)
	require.NoError(t, err)
	assert.Empty(t, lost)
	assert.Equal(t, "- Repeat!\n- Repeat.\n\nEnd.", merged)
	_, _, err = provider.mergeExportedBlocks(local, old, strings.Replace(old, "Repeat?", "Another.", 1))
	require.ErrorContains(t, err, "duplicate block count changed")
}

func TestMergeMarkdownExactExportMatchKeepsLocalBytesAmongDuplicateKeys(t *testing.T) {
	provider := &GDriveSyncProvider{}
	const local = "- Repeat!\n+ Repeat?  \n\nEnd."
	const old = "* Repeat!\n\n* Repeat?\n\nEnd."
	const next = "* Repeat?\n\n* Repeat.\n\nEnd."
	merged, lost, err := provider.mergeExportedBlocks(local, old, next)
	require.NoError(t, err)
	assert.Empty(t, lost)
	assert.Equal(t, "+ Repeat?  \n\n* Repeat.\n\nEnd.", merged)
}

func TestMergeMarkdownOnlyRestoresUntouchedVariables(t *testing.T) {
	provider := &GDriveSyncProvider{variables: map[string]string{"team": "Security"}}
	const local = "[team] leads every review."
	const old = "Security leads every review."
	merged, lost, err := provider.mergeExportedBlocks(local, old, "Security leads every quarterly review.")
	require.NoError(t, err)
	assert.Empty(t, lost)
	assert.Equal(t, "[team] leads every quarterly review.", merged)
	_, lost, err = provider.mergeExportedBlocks(local, old, "Finance leads every review.")
	require.NoError(t, err)
	assert.Equal(t, []string{"team"}, lost)
	_, lost, err = provider.mergeExportedBlocks(local, old, "SecurityOps leads every review.")
	require.NoError(t, err)
	assert.Equal(t, []string{"team"}, lost)

	localWithContext := "Please review with [team] before Friday."
	oldWithContext := "Please review with Security before Friday."
	merged, lost, err = provider.mergeExportedBlocks(localWithContext, oldWithContext, "Always review with Security before Monday.")
	require.NoError(t, err)
	assert.Empty(t, lost)
	assert.Equal(t, "Always review with [team] before Monday.", merged)
}

func TestMergeMarkdownRandomizedPreservesUntouchedBytes(t *testing.T) {
	provider := &GDriveSyncProvider{variables: map[string]string{"team": "Security"}}
	for _, mode := range []struct {
		name  string
		harsh bool
	}{{"standard", false}, {"harsh", true}} {
		t.Run(mode.name, func(t *testing.T) {
			rng := rand.New(rand.NewPCG(7711, 29041))
			var applied int
			for i := 0; i < 600; i++ {
				const marker = "edit target"
				groups := []string{
					"## Access [team]",
					"- first item\n  - nested item\n  - another item\n- last item",
					"1. Alpha\n2. Beta",
					"| Rule | Value |\n|---|---|\n| first | **enabled** |\n| second | disabled |",
					"See [guidance](https://example.test/guide), file_name and \"this quote\" - verbatim.",
					"[team] checks weekly.",
				}
				targets := []string{"Access", "nested item", "Beta", "disabled", "this quote", "weekly"}
				edit := rng.IntN(len(groups))
				if rng.IntN(2) == 0 {
					groups[edit] = strings.Replace(groups[edit], targets[edit], marker, 1)
				} else {
					groups[edit] += "\n\n" + marker
				}
				rng.Shuffle(len(groups), func(i, j int) { groups[i], groups[j] = groups[j], groups[i] })
				gap := strings.Repeat("\n", 2+rng.IntN(3))
				local := strings.Repeat("\n", rng.IntN(3)) + strings.Join(groups, gap) + strings.Repeat("\n", rng.IntN(3))
				rendered, _, err := provider.expandTemplate(local)
				require.NoError(t, err)
				old := testhelpers.DriveMarkdownExport(rendered, mode.harsh)
				editText := fmt.Sprintf("changed %d", rng.Uint64())
				want := strings.Replace(local, marker, editText, 1)
				proposal := strings.Replace(rendered, marker, editText, 1)
				if rng.IntN(4) == 0 {
					section := "## New section\n\n" + editText + "\n\n"
					group := groups[rng.IntN(len(groups))]
					renderedGroup, _, err := provider.expandTemplate(group)
					require.NoError(t, err)
					want = strings.Replace(local, group, section+group, 1)
					proposal = strings.Replace(rendered, renderedGroup, section+renderedGroup, 1)
				}
				next := testhelpers.DriveMarkdownExport(proposal, mode.harsh)
				merged, lost, err := provider.mergeExportedBlocks(local, old, next)
				if err != nil || len(lost) > 0 {
					continue
				}
				applied++
				require.Equal(t, want, merged, "case %d", i)
			}
			require.GreaterOrEqual(t, applied, 500, "a matcher that rejects most generated edits cannot pass")
			t.Logf("Applied %d of 600 generated edits", applied)
		})
	}
}
