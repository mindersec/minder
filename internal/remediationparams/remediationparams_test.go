// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package remediationparams_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mindersec/minder/internal/remediationparams"
)

func TestValidatePullRequestParams_Glob(t *testing.T) {
	t.Parallel()

	methods := []string{remediationparams.MethodYQEvaluate, remediationparams.MethodDelete}
	tests := []struct {
		name    string
		pattern string
		wantErr bool
	}{
		{name: "valid wildcard", pattern: ".github/workflows/*.yml"},
		{name: "valid class", pattern: "file[12].txt"},
		{name: "valid escaped brackets", pattern: `app/\[slug\]/*.tsx`},
		{name: "valid double slash", pattern: "a//b/*.yml"},
		{name: "valid colon", pattern: "foo:bar/*.yml"},
		{name: "unclosed class", pattern: ".github/workflows/[old.yml", wantErr: true},
		{name: "bad class after wildcard", pattern: "*[", wantErr: true},
	}

	for _, method := range methods {
		for _, tt := range tests {
			t.Run(method+"/"+tt.name, func(t *testing.T) {
				t.Parallel()

				err := remediationparams.ValidatePullRequestParams(method, map[string]any{
					"patterns": []any{map[string]any{"pattern": tt.pattern, "type": "glob"}},
				})
				if tt.wantErr {
					require.ErrorIs(t, err, filepath.ErrBadPattern)
					return
				}
				require.NoError(t, err)
			})
		}
	}
}

func TestParseYQConfig_ExpressionTemplate(t *testing.T) {
	t.Parallel()

	validPatterns := []any{
		map[string]any{"pattern": ".github/workflows/*.yml", "type": "glob"},
	}

	tests := []struct {
		name       string
		expression string
		wantErr    string
	}{
		{
			name:       "valid templated expression",
			expression: `.on = {{ toJson .Params.trigger }}`,
		},
		{
			name:       "empty expression",
			expression: "",
		},
		{
			name:       "unclosed template expression",
			expression: `.on = {{ .Params.trigger`,
			wantErr:    "invalid expression template",
		},
		{
			name:       "unknown template function in expression",
			expression: `.on = {{ env "HOME" }}`,
			wantErr:    "invalid expression template",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := remediationparams.ParseYQConfig(map[string]any{
				"expression": tt.expression,
				"patterns":   validPatterns,
			})
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestValidatePullRequestParams_GlobPathSafety(t *testing.T) {
	t.Parallel()

	methods := []string{remediationparams.MethodYQEvaluate, remediationparams.MethodDelete}
	badGlobs := []string{
		"../outside/*.yml",
		"a/../../outside.yml",
		"/etc/*.conf",
		".",
	}

	for _, method := range methods {
		for _, pattern := range badGlobs {
			t.Run(method+"/"+pattern, func(t *testing.T) {
				t.Parallel()
				err := remediationparams.ValidatePullRequestParams(method, map[string]any{
					"patterns": []any{map[string]any{"pattern": pattern, "type": "glob"}},
				})
				require.ErrorContains(t, err, "must be relative to the repository")
			})
		}
	}
}
