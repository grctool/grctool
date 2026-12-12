// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package validation

import (
	"context"
	"testing"

	"github.com/grctool/grctool/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateRelationships_AcceptsEquivalentControlReferenceForms(t *testing.T) {
	stor, tmpDir := setupValidationStorage(t)
	require.NoError(t, stor.SaveControl(&domain.Control{
		ID:          "778805",
		ReferenceID: "CC-06.1",
		Name:        "Logical Access",
		Description: "desc",
	}))
	require.NoError(t, stor.SaveEvidenceTask(&domain.EvidenceTask{
		ID:          "task-1",
		Name:        "t",
		Description: "desc",
		Controls:    []string{"CC6.1"},
	}))

	v := NewDataValidator(stor, tmpDir)
	_, issues, err := v.ValidateRelationships(context.Background())
	require.NoError(t, err)

	for _, issue := range issues {
		assert.NotEqual(t, "critical", issue.Type, issue.Description)
	}
}

func TestValidateRelationships_ControlReferenceStructuralTable(t *testing.T) {
	t.Parallel()

	run := func(t *testing.T, storedRef, storedID, taskRef string, wantCritical bool) {
		t.Helper()
		stor, tmpDir := setupValidationStorage(t)
		require.NoError(t, stor.SaveControl(&domain.Control{
			ID:          storedID,
			ReferenceID: storedRef,
			Name:        "c",
			Description: "desc",
		}))
		require.NoError(t, stor.SaveEvidenceTask(&domain.EvidenceTask{
			ID:          "task-1",
			Name:        "t",
			Description: "desc",
			Controls:    []string{taskRef},
		}))
		v := NewDataValidator(stor, tmpDir)
		_, issues, err := v.ValidateRelationships(context.Background())
		require.NoError(t, err)
		hasCritical := false
		for _, issue := range issues {
			if issue.Type == "critical" {
				hasCritical = true
				break
			}
		}
		assert.Equal(t, wantCritical, hasCritical, "stored %s id %s task ref %s", storedRef, storedID, taskRef)
	}

	type row struct {
		storedRef, storedID, taskRef string
		wantCritical                 bool
	}
	rows := []row{
		{"CC-06.1", "778805", "CC6.1", false},
		{"CC-06.1", "778805", "cc-6.1", false},
		{"CC-06.1", "778805", "CC-06.1", false},
		{"CC-06.1", "778805", "778805", false},
		{"CC-06.1", "778805", "CC6.10", true},
		{"CC-06.1", "778805", "CC61", true},
		{"CC-06.1", "778805", "CC-60.1", true},
		{"CC-06.1", "778805", "CC6", true},
		{"CC-06.1", "778805", "77880", true},
		{"A1.2", "12", "A-1.2", false},
		{"A1.2", "12", "a1.2", false},
		{"PI-01.1", "13", "PI1.1", false},
		{"A.5.1", "14", "a.5.1", false},
		{"AC-2", "ac2", "AC-2(1)", true},
		{"AC-2(1)", "ac21", "AC-2(1)", false},
	}
	for _, tc := range rows {
		tc := tc
		t.Run(tc.storedRef+"_"+tc.taskRef, func(t *testing.T) {
			t.Parallel()
			run(t, tc.storedRef, tc.storedID, tc.taskRef, tc.wantCritical)
		})
	}
}

func TestValidateRelationships_BareNumericPolicyOnlyMatchesID(t *testing.T) {
	t.Parallel()

	cases := []struct {
		ref      string
		critical bool
	}{
		{"5", true},
		{"POL-5", false},
		{"94641", false},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.ref, func(t *testing.T) {
			t.Parallel()
			stor2, tmp2 := setupValidationStorage(t)
			require.NoError(t, stor2.SavePolicy(&domain.Policy{
				ID:          "94641",
				ReferenceID: "POL-0005",
				Name:        "p",
				Description: "content",
			}))
			require.NoError(t, stor2.SaveEvidenceTask(&domain.EvidenceTask{
				ID:          "et-1",
				Name:        "t",
				Description: "desc",
				Policies:    []string{tc.ref},
			}))
			v := NewDataValidator(stor2, tmp2)
			_, issues, err := v.ValidateRelationships(context.Background())
			require.NoError(t, err)
			hasCritical := false
			for _, issue := range issues {
				if issue.Type == "critical" {
					hasCritical = true
					break
				}
			}
			assert.Equal(t, tc.critical, hasCritical, "ref %q", tc.ref)
		})
	}
}

func TestValidateRelationships_MissingControlCatalogEmitsWarningNotCritical(t *testing.T) {
	stor, tmpDir := setupValidationStorage(t)
	require.NoError(t, stor.SaveEvidenceTask(&domain.EvidenceTask{
		ID:          "task-1",
		Name:        "t",
		Description: "desc",
		Controls:    []string{"778805"},
	}))

	v := NewDataValidator(stor, tmpDir)
	_, issues, err := v.ValidateRelationships(context.Background())
	require.NoError(t, err)
	require.Len(t, issues, 1)
	assert.Equal(t, "warning", issues[0].Type)
	assert.Contains(t, issues[0].Description, "controls not present locally")
}
