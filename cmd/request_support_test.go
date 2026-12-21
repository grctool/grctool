package cmd

import (
	"github.com/grctool/grctool/internal/domain"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestFindEvidenceTaskResolvesAliases(t *testing.T) {
	tasks := []domain.EvidenceTask{{ID: "internal", ReferenceID: "ET-0001", ExternalIDs: map[string]string{"tugboat": "327992"}}}
	for _, ref := range []string{"ET-1", "327992"} {
		got := findEvidenceTask(tasks, ref)
		require.NotNil(t, got, ref)
		require.Equal(t, "ET-0001", got.ReferenceID)
	}
}

func TestCanonicalEvidenceTaskRef(t *testing.T) {
	tasks := []domain.EvidenceTask{{ReferenceID: "ET-0001", ExternalIDs: map[string]string{"tugboat": "327992"}}}
	for _, alias := range []string{"ET-1", "327992"} {
		require.Equal(t, "ET-0001", canonicalEvidenceTaskRef(tasks, alias))
	}
}

// The interval is the reason no window can be chosen, so review says that.
func TestReviewWindowNamesUnsupportedInterval(t *testing.T) {
	_, err := reviewWindow(t.TempDir(), &domain.EvidenceTask{ReferenceID: "ET-0001", CollectionInterval: "weekly"})
	require.ErrorContains(t, err, "weekly collection has no window label")
}
