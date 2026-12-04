// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExplicitPeriodRequired(t *testing.T) {
	cmd := &cobra.Command{}
	cmd.Flags().String("period", "", "audit period")
	_, err := explicitPeriod(cmd)
	require.Error(t, err)

	require.NoError(t, cmd.Flags().Set("period", "  Q1-2026  "))
	got, err := explicitPeriod(cmd)
	require.NoError(t, err)
	assert.Equal(t, "Q1-2026", got)
}
