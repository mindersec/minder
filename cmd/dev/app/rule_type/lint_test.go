// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package rule_type

import (
	"bytes"
	"context"
	"io"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	regoeval "github.com/mindersec/minder/internal/engine/eval/rego"
	"github.com/mindersec/minder/internal/remediationparams"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

func TestValidateRegoRuleRequiresV1(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		def        string
		wantErr    string
		wantOutput bool
	}{
		{
			name: "accepts Rego V1",
			def: `package minder

import rego.v1

default allow := false

allow if {
	input.allowed
}`,
			wantOutput: true,
		},
		{
			name: "rejects Rego V0 with migration guidance",
			def: `package minder

default allow = false

allow {
	input.allowed
}`,
			wantErr: regoeval.V0MigrationMessage,
		},
		{
			name:    "rejects invalid Rego",
			def:     "package minder\n\nallow {",
			wantErr: "failed parsing rego rule",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var output bytes.Buffer
			err := validateRegoRule(context.Background(), &minderv1.RuleType_Definition_Eval_Rego{
				Def: tt.def,
			}, "rule.rego", &output)

			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}

			require.NoError(t, err)
			require.Equal(t, tt.wantOutput, output.Len() > 0)
		})
	}
}

func TestValidateRestRemediationBody(t *testing.T) {
	t.Parallel()

	body := func(s string) *string { return &s }

	tests := []struct {
		name    string
		rest    *minderv1.RestType
		wantErr string
	}{
		{
			name: "no rest remediation",
			rest: nil,
		},
		{
			name: "no body",
			rest: &minderv1.RestType{Endpoint: "/repos/{{.Entity.Owner}}/{{.Entity.Name}}"},
		},
		{
			name: "whitespace-only body",
			rest: &minderv1.RestType{Body: body("   \n\t ")},
		},
		{
			name: "static JSON object",
			rest: &minderv1.RestType{Body: body(`{"security_and_analysis": {"secret_scanning": {"status": "enabled"}}}`)},
		},
		{
			name: "static JSON array",
			rest: &minderv1.RestType{Body: body(`["enabled"]`)},
		},
		{
			name: "templated body is only checked for template syntax",
			rest: &minderv1.RestType{Body: body(`{"allow_forking": {{ .Profile.allow_forking }}}`)},
		},
		{
			name: "templated body can use the remediator's template functions",
			rest: &minderv1.RestType{Body: body(`{"settings": {{ toJson .Profile.settings }}}`)},
		},
		{
			name: "template comment before valid static JSON",
			rest: &minderv1.RestType{Body: body(`{{/* turn it on */}}{"enabled": true}`)},
		},
		{
			name: "comment-only template",
			rest: &minderv1.RestType{Body: body(`{{/* no body */}}`)},
		},
		{
			name:    "template comment before invalid static JSON",
			rest:    &minderv1.RestType{Body: body(`{{/* turn it on */}}{"enabled":}`)},
			wantErr: "body is not valid JSON",
		},
		{
			name:    "trailing comma",
			rest:    &minderv1.RestType{Body: body(`{"required_approving_review_count": 1,}`)},
			wantErr: "body is not valid JSON",
		},
		{
			name:    "unterminated template action",
			rest:    &minderv1.RestType{Body: body(`{"allow_forking": {{ .Profile.allow_forking }`)},
			wantErr: "body is not a valid template",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := remediationparams.ValidateStaticTemplateJSON(tt.rest.GetBody(), "body", false)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestValidateDefinitionRemediation(t *testing.T) {
	t.Parallel()

	yqValidParams, err := structpb.NewStruct(map[string]any{
		"patterns": []any{
			map[string]any{
				"pattern": "foo",
				"type":    "glob",
			},
		},
		"expression": ".bar = true",
	})
	require.NoError(t, err)

	yqMissingPatterns, err := structpb.NewStruct(map[string]any{
		"expression": ".bar = true",
	})
	require.NoError(t, err)

	deleteInvalidType, err := structpb.NewStruct(map[string]any{
		"patterns": []any{
			map[string]any{
				"pattern": "foo.txt",
				"type":    "exact",
			},
		},
	})
	require.NoError(t, err)

	tests := []struct {
		name      string
		inEntity  string
		remediate *minderv1.RuleType_Definition_Remediate
		wantErr   string
	}{
		{
			name:     "rejects pull_request remediation on artifact entity",
			inEntity: "artifact",
			remediate: &minderv1.RuleType_Definition_Remediate{
				Type: "pull_request",
				PullRequest: &minderv1.RuleType_Definition_Remediate_PullRequestRemediation{
					Method: "minder.content",
				},
			},
			wantErr: "pull_request remediation only supports repository entities, got artifact",
		},
		{
			name:     "rejects pull_request_comment remediation on repository entity",
			inEntity: "repository",
			remediate: &minderv1.RuleType_Definition_Remediate{
				Type: "pull_request_comment",
			},
			wantErr: "pull_request_comment remediation only supports pull_request entities, got repository",
		},
		{
			name:     "rejects yq.evaluate without patterns",
			inEntity: "repository",
			remediate: &minderv1.RuleType_Definition_Remediate{
				Type: "pull_request",
				PullRequest: &minderv1.RuleType_Definition_Remediate_PullRequestRemediation{
					Method: "minder.yq.evaluate",
					Params: yqMissingPatterns,
				},
			},
			wantErr: "yq modification requires at least one valid pattern",
		},
		{
			name:     "rejects delete with unsupported pattern type",
			inEntity: "repository",
			remediate: &minderv1.RuleType_Definition_Remediate{
				Type: "pull_request",
				PullRequest: &minderv1.RuleType_Definition_Remediate_PullRequestRemediation{
					Method: "minder.delete",
					Params: deleteInvalidType,
				},
			},
			wantErr: `unsupported type "exact"`,
		},
		{
			name:     "accepts valid yq.evaluate on repository",
			inEntity: "repository",
			remediate: &minderv1.RuleType_Definition_Remediate{
				Type: "pull_request",
				PullRequest: &minderv1.RuleType_Definition_Remediate_PullRequestRemediation{
					Method: "minder.yq.evaluate",
					Params: yqValidParams,
				},
			},
		},
		{
			name:     "accepts pull_request_comment on pull_request entity",
			inEntity: "pull_request",
			remediate: &minderv1.RuleType_Definition_Remediate{
				Type: "pull_request_comment",
			},
		},
		{
			name:     "rejects invalid gh_branch_protection static JSON patch",
			inEntity: "repository",
			remediate: &minderv1.RuleType_Definition_Remediate{
				Type: "gh_branch_protection",
				GhBranchProtection: &minderv1.RuleType_Definition_Remediate_GhBranchProtectionType{
					Patch: `["not-an-object"]`,
				},
			},
			wantErr: "patch must be a JSON object",
		},
		{
			name:     "accepts pull_request content with leading dot-slash path",
			inEntity: "repository",
			remediate: &minderv1.RuleType_Definition_Remediate{
				Type: "pull_request",
				PullRequest: &minderv1.RuleType_Definition_Remediate_PullRequestRemediation{
					Method: "minder.content",
					Title:  "Fix",
					Body:   "Fix",
					Contents: []*minderv1.RuleType_Definition_Remediate_PullRequestRemediation_Content{
						{Path: "./.github/dependabot.yml", Content: "test"},
					},
				},
			},
		},
		{
			name:     "rejects static pull_request content absolute path",
			inEntity: "repository",
			remediate: &minderv1.RuleType_Definition_Remediate{
				Type: "pull_request",
				PullRequest: &minderv1.RuleType_Definition_Remediate_PullRequestRemediation{
					Method: "minder.content",
					Title:  "Fix",
					Body:   "Fix",
					Contents: []*minderv1.RuleType_Definition_Remediate_PullRequestRemediation_Content{
						{Path: "/etc/passwd", Content: "test"},
					},
				},
			},
			wantErr: "must be relative to the repository",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rt := &minderv1.RuleType{
				Def: &minderv1.RuleType_Definition{
					InEntity: tt.inEntity,
					Ingest: &minderv1.RuleType_Definition_Ingest{
						Type: "rest",
					},
					Eval: &minderv1.RuleType_Definition_Eval{
						Type: "jq",
					},
					Remediate: tt.remediate,
				},
			}

			err := validateDefinition(context.Background(), rt, "test-rule.yaml", true, io.Discard)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				require.NotContains(t, err.Error(), "INVALID_ARGUMENT")
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestValidateDefinitionEngineAndTraitsParity(t *testing.T) {
	t.Parallel()

	baseRT := func() *minderv1.RuleType {
		return &minderv1.RuleType{
			Def: &minderv1.RuleType_Definition{
				InEntity: "repository",
				Ingest:   &minderv1.RuleType_Definition_Ingest{Type: "rest"},
				Eval:     &minderv1.RuleType_Definition_Eval{Type: "jq"},
			},
		}
	}

	tests := []struct {
		name    string
		mutate  func(*minderv1.RuleType)
		wantErr string
	}{
		{
			name:    "rejects unknown provider_traits",
			mutate:  func(rt *minderv1.RuleType) { rt.Def.ProviderTraits = []string{"githbu"} },
			wantErr: "invalid provider_traits",
		},
		{
			name:    "rejects unsupported eval type",
			mutate:  func(rt *minderv1.RuleType) { rt.Def.Eval.Type = "regoo" },
			wantErr: "unsupported eval type",
		},
		{
			name:    "rejects unsupported ingest type",
			mutate:  func(rt *minderv1.RuleType) { rt.Def.Ingest.Type = "unknown" },
			wantErr: "unsupported ingest type",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rt := baseRT()
			tt.mutate(rt)
			err := validateDefinition(context.Background(), rt, "test-rule.yaml", true, io.Discard)
			require.ErrorContains(t, err, tt.wantErr)
			require.NotContains(t, err.Error(), "INVALID_ARGUMENT")
		})
	}
}
