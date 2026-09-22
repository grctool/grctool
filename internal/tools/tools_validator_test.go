// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package tools

import (
	"testing"

	"github.com/grctool/grctool/internal/config"
	"github.com/grctool/grctool/internal/domain"
	"github.com/grctool/grctool/internal/storage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ---------------------------------------------------------------------------
// ValidateTaskReference
// ---------------------------------------------------------------------------

func TestValidateTaskReference(t *testing.T) {
	t.Parallel()

	// Use a temp dir with no evidence tasks: every non-empty reference is
	// unresolvable, and ValidateTaskReference must report that via the
	// resolver's not-found error rather than fabricating an ID.
	v := NewValidator(t.TempDir())

	tests := map[string]struct {
		input      string
		wantValid  bool
		wantErrMsg string // substring in first error message, if invalid
	}{
		"empty string": {
			input:      "",
			wantValid:  false,
			wantErrMsg: "required",
		},
		"whitespace only": {
			input:      "   ",
			wantValid:  false,
			wantErrMsg: "evidence task not found",
		},
		"unresolvable native reference": {
			input:      "ET-101",
			wantValid:  false,
			wantErrMsg: "evidence task not found",
		},
		"unresolvable numeric ID": {
			input:      "328001",
			wantValid:  false,
			wantErrMsg: "evidence task not found",
		},
		"unresolvable random text": {
			input:      "foobar",
			wantValid:  false,
			wantErrMsg: "evidence task not found",
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			result, err := v.ValidateTaskReference(tc.input)
			require.NoError(t, err, "ValidateTaskReference should not return an error")
			require.NotNil(t, result)

			assert.Equal(t, tc.wantValid, result.Valid, "valid flag mismatch")
			require.NotEmpty(t, result.Errors, "expected errors for invalid input")
			if tc.wantErrMsg != "" {
				assert.Contains(t, result.Errors[0].Message, tc.wantErrMsg)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// ValidateTaskReference — resolver-backed resolution
// ---------------------------------------------------------------------------

func TestValidator_ValidateTaskReference_UsesResolver(t *testing.T) {
	t.Parallel()

	dataDir := t.TempDir()
	st, err := storage.NewStorage(config.StorageConfig{DataDir: dataDir})
	require.NoError(t, err)

	task := &domain.EvidenceTask{
		ID:          "327992",
		ReferenceID: "ET-0001",
		Name:        "GitHub Repository Access Controls",
		ExternalIDs: map[string]string{"tugboat": "789"},
	}
	require.NoError(t, st.SaveEvidenceTask(task))

	v := NewValidator(dataDir)

	t.Run("native reference", func(t *testing.T) {
		t.Parallel()
		for _, ref := range []string{"ET-1", "ET1", "et-1", "ET 1"} {
			result, err := v.ValidateTaskReference(ref)
			require.NoError(t, err)
			assert.True(t, result.Valid, "ref %q should be valid", ref)
			assert.Equal(t, "327992", result.Normalized["task_ref"])
		}
	})

	t.Run("external ID", func(t *testing.T) {
		t.Parallel()
		result, err := v.ValidateTaskReference("789")
		require.NoError(t, err)
		assert.True(t, result.Valid)
		assert.Equal(t, "327992", result.Normalized["task_ref"])
	})

	t.Run("unknown ID returns no offset-derived ID", func(t *testing.T) {
		t.Parallel()
		// ET-1000 would have been calculated as 327991+1000=328991 by the
		// old arithmetic-offset fallback. It must not resolve to anything.
		result, err := v.ValidateTaskReference("ET-1000")
		require.NoError(t, err)
		assert.False(t, result.Valid)
		assert.Empty(t, result.Normalized["task_ref"])
		require.NotEmpty(t, result.Errors)
		assert.NotContains(t, result.Errors[0].Message, "328991")
		assert.Contains(t, result.Errors[0].Message, "evidence task not found")
	})
}

// ---------------------------------------------------------------------------
// ValidatePathSafety
// ---------------------------------------------------------------------------

func TestValidatePathSafety(t *testing.T) {
	t.Parallel()

	dataDir := t.TempDir()
	v := NewValidator(dataDir)

	tests := map[string]struct {
		path      string
		wantValid bool
		wantRule  string // expected rule in first error
	}{
		"empty path": {
			path:      "",
			wantValid: false,
			wantRule:  "required",
		},
		"simple relative path": {
			path:      "docs/policies/test.json",
			wantValid: true,
		},
		"path traversal with double dots": {
			path:      "../../../etc/passwd",
			wantValid: false,
			wantRule:  "no_traversal",
		},
		"absolute path": {
			path:      "/etc/passwd",
			wantValid: false,
			wantRule:  "relative_only",
		},
		"dangerous .ssh path": {
			path:      "something/.ssh/keys",
			wantValid: false,
			wantRule:  "no_dangerous_paths",
		},
		"dangerous .env path": {
			path:      ".env",
			wantValid: false,
			wantRule:  "no_dangerous_paths",
		},
		"dangerous .git path": {
			path:      "repo/.git/config",
			wantValid: false,
			wantRule:  "no_dangerous_paths",
		},
		"valid nested path": {
			path:      "evidence/ET-0001/report.md",
			wantValid: true,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			result, err := v.ValidatePathSafety(tc.path)
			require.NoError(t, err)
			require.NotNil(t, result)

			assert.Equal(t, tc.wantValid, result.Valid)

			if !tc.wantValid && tc.wantRule != "" {
				require.NotEmpty(t, result.Errors)
				assert.Equal(t, tc.wantRule, result.Errors[0].Rule)
			}

			if tc.wantValid {
				assert.NotEmpty(t, result.Normalized["path"], "valid path should be normalized")
			}
		})
	}
}

// ---------------------------------------------------------------------------
// NormalizeReferenceID — Evidence
// ---------------------------------------------------------------------------

func TestNormalizeReferenceID_Evidence(t *testing.T) {
	t.Parallel()

	v := NewValidator(t.TempDir())

	tests := map[string]struct {
		input   string
		want    string
		wantErr bool
	}{
		"ET-1":          {input: "ET-1", want: "ET-0001"},
		"ET-101":        {input: "ET-101", want: "ET-0101"},
		"ET-0047":       {input: "ET-0047", want: "ET-0047"},
		"et-47":         {input: "et-47", want: "ET-0047"},
		"ET 47":         {input: "ET 47", want: "ET-0047"},
		"ET47":          {input: "ET47", want: "ET-0047"},
		"plain numeric": {input: "47", want: "ET-0047"},
		"large number":  {input: "ET-9999", want: "ET-9999"},
		"invalid":       {input: "FOOBAR", wantErr: true},
		"negative":      {input: "-5", wantErr: true},
		"zero":          {input: "0", wantErr: true},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := v.NormalizeReferenceID(tc.input, "evidence")
			if tc.wantErr {
				assert.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tc.want, got)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// NormalizeReferenceID — Policy
// ---------------------------------------------------------------------------

func TestNormalizeReferenceID_Policy(t *testing.T) {
	t.Parallel()

	v := NewValidator(t.TempDir())

	tests := map[string]struct {
		input   string
		want    string
		wantErr bool
	}{
		"POL-1":          {input: "POL-1", want: "POL-0001"},
		"POL-0042":       {input: "POL-0042", want: "POL-0042"},
		"pol-42":         {input: "pol-42", want: "POL-0042"},
		"POL 42":         {input: "POL 42", want: "POL-0042"},
		"POL42":          {input: "POL42", want: "POL-0042"},
		"plain numeric":  {input: "42", want: "POL-0042"},
		"invalid string": {input: "FOOBAR", wantErr: true},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := v.NormalizeReferenceID(tc.input, "policy")
			if tc.wantErr {
				assert.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tc.want, got)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// NormalizeReferenceID — Control
// ---------------------------------------------------------------------------

func TestNormalizeReferenceID_Control(t *testing.T) {
	t.Parallel()

	v := NewValidator(t.TempDir())

	tests := map[string]struct {
		input   string
		want    string
		wantErr bool
	}{
		"CC-6.1 with dot":    {input: "CC-6.1", want: "CC-06_1"},
		"CC-06.1":            {input: "CC-06.1", want: "CC-06_1"},
		"AC-1 no subsection": {input: "AC-1", want: "AC-01"},
		"AC1 no dash":        {input: "AC1", want: "AC-01"},
		"ac-1 lowercase":     {input: "ac-1", want: "AC-01"},
		"SO-19":              {input: "SO-19", want: "SO-19"},
		"CC 6.1 with space":  {input: "CC 6.1", want: "CC-06_1"},
		"CC 6 with space":    {input: "CC 6", want: "CC-06"},
		"CC6.1 no dash dot":  {input: "CC6.1", want: "CC-06_1"},
		"CC6 no dash no dot": {input: "CC6", want: "CC-06"},
		"plain numeric":      {input: "42", wantErr: true},
		"invalid prefix":     {input: "ZZ-1", wantErr: true},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := v.NormalizeReferenceID(tc.input, "control")
			if tc.wantErr {
				assert.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tc.want, got)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// NormalizeReferenceID — unsupported doc type
// ---------------------------------------------------------------------------

func TestNormalizeReferenceID_UnsupportedDocType(t *testing.T) {
	t.Parallel()

	v := NewValidator(t.TempDir())
	_, err := v.NormalizeReferenceID("test", "unknown")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported document type")
}

// ---------------------------------------------------------------------------
// ValidateParameters
// ---------------------------------------------------------------------------

func TestValidateParameters(t *testing.T) {
	t.Parallel()

	v := NewValidator(t.TempDir())

	t.Run("required parameter missing", func(t *testing.T) {
		t.Parallel()

		rules := map[string]ValidationRule{
			"name": {Required: true, Type: "string"},
		}
		result, err := v.ValidateParameters(map[string]interface{}{}, rules)
		require.NoError(t, err)
		assert.False(t, result.Valid)
		assert.Equal(t, "required", result.Errors[0].Rule)
	})

	t.Run("required parameter present and valid", func(t *testing.T) {
		t.Parallel()

		rules := map[string]ValidationRule{
			"name": {Required: true, Type: "string"},
		}
		result, err := v.ValidateParameters(map[string]interface{}{"name": "hello"}, rules)
		require.NoError(t, err)
		assert.True(t, result.Valid)
	})

	t.Run("wrong type - int expected", func(t *testing.T) {
		t.Parallel()

		rules := map[string]ValidationRule{
			"count": {Required: true, Type: "int"},
		}
		result, err := v.ValidateParameters(map[string]interface{}{"count": "not-a-number"}, rules)
		require.NoError(t, err)
		assert.False(t, result.Valid)
		assert.Equal(t, "type", result.Errors[0].Rule)
	})

	t.Run("wrong type - bool expected", func(t *testing.T) {
		t.Parallel()

		rules := map[string]ValidationRule{
			"active": {Required: true, Type: "bool"},
		}
		result, err := v.ValidateParameters(map[string]interface{}{"active": "not-a-bool"}, rules)
		require.NoError(t, err)
		assert.False(t, result.Valid)
	})

	t.Run("min length violation", func(t *testing.T) {
		t.Parallel()

		rules := map[string]ValidationRule{
			"name": {Required: true, Type: "string", MinLength: 5},
		}
		result, err := v.ValidateParameters(map[string]interface{}{"name": "ab"}, rules)
		require.NoError(t, err)
		assert.False(t, result.Valid)
		assert.Equal(t, "min_length", result.Errors[0].Rule)
	})

	t.Run("max length violation", func(t *testing.T) {
		t.Parallel()

		rules := map[string]ValidationRule{
			"name": {Required: true, Type: "string", MaxLength: 3},
		}
		result, err := v.ValidateParameters(map[string]interface{}{"name": "toolong"}, rules)
		require.NoError(t, err)
		assert.False(t, result.Valid)
		assert.Equal(t, "max_length", result.Errors[0].Rule)
	})

	t.Run("pattern mismatch", func(t *testing.T) {
		t.Parallel()

		rules := map[string]ValidationRule{
			"code": {Required: true, Type: "string", Pattern: `^[A-Z]{2}-\d+$`},
		}
		result, err := v.ValidateParameters(map[string]interface{}{"code": "bad"}, rules)
		require.NoError(t, err)
		assert.False(t, result.Valid)
		assert.Equal(t, "pattern", result.Errors[0].Rule)
	})

	t.Run("pattern match", func(t *testing.T) {
		t.Parallel()

		rules := map[string]ValidationRule{
			"code": {Required: true, Type: "string", Pattern: `^[A-Z]{2}-\d+$`},
		}
		result, err := v.ValidateParameters(map[string]interface{}{"code": "CC-01"}, rules)
		require.NoError(t, err)
		assert.True(t, result.Valid)
	})

	t.Run("allowed values - valid", func(t *testing.T) {
		t.Parallel()

		rules := map[string]ValidationRule{
			"level": {Required: true, Type: "string", AllowedValues: []string{"basic", "standard", "comprehensive"}},
		}
		result, err := v.ValidateParameters(map[string]interface{}{"level": "standard"}, rules)
		require.NoError(t, err)
		assert.True(t, result.Valid)
	})

	t.Run("allowed values - invalid", func(t *testing.T) {
		t.Parallel()

		rules := map[string]ValidationRule{
			"level": {Required: true, Type: "string", AllowedValues: []string{"basic", "standard"}},
		}
		result, err := v.ValidateParameters(map[string]interface{}{"level": "extreme"}, rules)
		require.NoError(t, err)
		assert.False(t, result.Valid)
		assert.Equal(t, "allowed_values", result.Errors[0].Rule)
	})

	t.Run("optional parameter absent is OK", func(t *testing.T) {
		t.Parallel()

		rules := map[string]ValidationRule{
			"opt": {Required: false, Type: "string"},
		}
		result, err := v.ValidateParameters(map[string]interface{}{}, rules)
		require.NoError(t, err)
		assert.True(t, result.Valid)
	})

	t.Run("path safety validation", func(t *testing.T) {
		t.Parallel()

		rules := map[string]ValidationRule{
			"file": {Required: true, Type: "path", PathSafety: true},
		}
		result, err := v.ValidateParameters(map[string]interface{}{"file": "../../etc/passwd"}, rules)
		require.NoError(t, err)
		assert.False(t, result.Valid)
	})
}

// ---------------------------------------------------------------------------
// ValidationError.Error()
// ---------------------------------------------------------------------------

func TestValidationError_Error(t *testing.T) {
	t.Parallel()

	ve := ValidationError{
		Field:   "task_ref",
		Value:   "",
		Rule:    "required",
		Message: "task reference is required",
	}
	assert.Contains(t, ve.Error(), "task_ref")
	assert.Contains(t, ve.Error(), "task reference is required")
}
