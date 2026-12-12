// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package models

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTerraformModule_JSONRoundTrip(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC().Truncate(time.Second)
	mod := TerraformModule{
		FilePath: "/infra/main.tf",
		Resources: []TerraformResource{
			{
				Type:     "aws_instance",
				Name:     "web",
				Config:   map[string]interface{}{"instance_type": "t3.micro"},
				FilePath: "/infra/main.tf",
			},
		},
		Variables: []TerraformVariable{
			{
				Name:        "region",
				Type:        "string",
				Description: "AWS region",
				Default:     "us-east-1",
				Sensitive:   false,
			},
		},
		Outputs: []TerraformOutput{
			{
				Name:        "instance_id",
				Description: "EC2 instance ID",
			},
		},
		Locals: []TerraformLocal{
			{Name: "env", FilePath: "/infra/main.tf"},
		},
		ModuleCalls: []TerraformModuleCall{
			{
				Name:    "vpc",
				Source:  "terraform-aws-modules/vpc/aws",
				Version: "3.0.0",
			},
		},
		ProviderConfigs: []TerraformProvider{
			{
				Name:    "aws",
				Version: "~> 5.0",
				Config:  map[string]interface{}{"region": "us-east-1"},
			},
		},
		ParsedAt:          now,
		SecurityRelevance: []string{"CC6.1"},
	}

	data, err := json.Marshal(mod)
	require.NoError(t, err)

	var decoded TerraformModule
	err = json.Unmarshal(data, &decoded)
	require.NoError(t, err)

	assert.Equal(t, mod.FilePath, decoded.FilePath)
	assert.Len(t, decoded.Resources, 1)
	assert.Len(t, decoded.Variables, 1)
	assert.Len(t, decoded.Outputs, 1)
	assert.Len(t, decoded.Locals, 1)
	assert.Len(t, decoded.ModuleCalls, 1)
	assert.Len(t, decoded.ProviderConfigs, 1)
}

func TestTerraformParseResult_JSONRoundTrip(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC().Truncate(time.Second)
	result := TerraformParseResult{
		Modules: []TerraformModule{
			{FilePath: "/main.tf"},
		},
		Dependencies: []ResourceDependency{
			{
				From:           ResourceIdentifier{Type: "resource", Kind: "aws_instance", Name: "web"},
				To:             ResourceIdentifier{Type: "resource", Kind: "aws_security_group", Name: "web_sg"},
				DependencyType: "implicit",
				Attribute:      "vpc_security_group_ids",
			},
		},
		SecurityFindings: []SecurityFinding{
			{
				FindingType: "encryption",
				Severity:    "high",
				Title:       "Unencrypted S3 bucket",
			},
		},
		ParseSummary: &ParseSummary{
			FilesProcessed: 5,
			TotalResources: 20,
			ResourceCounts: map[string]int{"aws_instance": 3, "aws_s3_bucket": 2},
			ErrorCount:     0,
		},
		ParsedAt:    now,
		ToolVersion: "1.0.0",
	}

	data, err := json.Marshal(result)
	require.NoError(t, err)

	var decoded TerraformParseResult
	err = json.Unmarshal(data, &decoded)
	require.NoError(t, err)

	assert.Len(t, decoded.Modules, 1)
	assert.Len(t, decoded.Dependencies, 1)
	assert.Equal(t, "implicit", decoded.Dependencies[0].DependencyType)
	assert.Len(t, decoded.SecurityFindings, 1)
	assert.NotNil(t, decoded.ParseSummary)
	assert.Equal(t, 5, decoded.ParseSummary.FilesProcessed)
}

func TestHCLRange_JSONRoundTrip(t *testing.T) {
	t.Parallel()
	r := HCLRange{
		Filename: "main.tf",
		Start:    HCLPos{Line: 10, Column: 1, Byte: 100},
		End:      HCLPos{Line: 20, Column: 3, Byte: 250},
	}

	data, err := json.Marshal(r)
	require.NoError(t, err)

	var decoded HCLRange
	err = json.Unmarshal(data, &decoded)
	require.NoError(t, err)

	assert.Equal(t, "main.tf", decoded.Filename)
	assert.Equal(t, 10, decoded.Start.Line)
	assert.Equal(t, 20, decoded.End.Line)
}
