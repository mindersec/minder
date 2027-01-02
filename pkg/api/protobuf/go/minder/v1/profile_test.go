// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package v1

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/reflect/protoreflect"
)

func TestGetAllRules(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		profile  *Profile
		expected int
	}{
		{
			name:     "nil profile fields",
			profile:  &Profile{},
			expected: 0,
		},
		{
			name: "rules in single entity type",
			profile: &Profile{
				Repository: []*Profile_Rule{
					{Type: "rule-a"},
					{Type: "rule-b"},
				},
			},
			expected: 2,
		},
		{
			name: "rules across multiple entity types",
			profile: &Profile{
				Repository:  []*Profile_Rule{{Type: "rule-a"}},
				Artifact:    []*Profile_Rule{{Type: "rule-b"}},
				PullRequest: []*Profile_Rule{{Type: "rule-c"}},
			},
			expected: 3,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rules := tt.profile.GetAllRules()
			assert.Len(t, rules, tt.expected)
		})
	}
}

func TestGetAllRulesCoversAllRuleFields(t *testing.T) {
	t.Parallel()

	p := &Profile{}
	fields := p.ProtoReflect().Descriptor().Fields()
	want := 0
	for i := 0; i < fields.Len(); i++ {
		fd := fields.Get(i)
		if fd.IsList() && fd.Message() != nil &&
			fd.Message().FullName() == (&Profile_Rule{}).ProtoReflect().Descriptor().FullName() {
			list := p.ProtoReflect().Mutable(fd).List()
			list.Append(protoreflect.ValueOfMessage((&Profile_Rule{Type: string(fd.Name())}).ProtoReflect()))
			want++
		}
	}

	assert.Len(t, p.GetAllRules(), want)
}

func TestProfile_Validate_RuleTypes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		profile *Profile
		wantErr string
	}{
		{
			name: "valid rules across all entity types",
			profile: &Profile{
				Type:             ProfileType,
				Version:          ProfileTypeVersion,
				Name:             "valid-profile",
				Repository:       []*Profile_Rule{{Type: "repo_rule"}},
				BuildEnvironment: []*Profile_Rule{{Type: "build_env_rule"}},
				Artifact:         []*Profile_Rule{{Type: "artifact_rule"}},
				PullRequest:      []*Profile_Rule{{Type: "pr_rule"}},
				Release:          []*Profile_Rule{{Type: "release_rule"}},
				PipelineRun:      []*Profile_Rule{{Type: "pipeline_run_rule"}},
				TaskRun:          []*Profile_Rule{{Type: "task_run_rule"}},
				Build:            []*Profile_Rule{{Type: "build_rule"}},
			},
		},
		{
			name: "empty repository rule type",
			profile: &Profile{
				Name:       "bad-profile",
				Repository: []*Profile_Rule{{Type: ""}},
			},
			wantErr: "repository rule 0 is invalid",
		},
		{
			name: "empty build environment rule type",
			profile: &Profile{
				Name:             "bad-profile",
				BuildEnvironment: []*Profile_Rule{{Type: ""}},
			},
			wantErr: "build environment rule 0 is invalid",
		},
		{
			name: "empty artifact rule type",
			profile: &Profile{
				Name:     "bad-profile",
				Artifact: []*Profile_Rule{{Type: ""}},
			},
			wantErr: "artifact rule 0 is invalid",
		},
		{
			name: "empty pull request rule type",
			profile: &Profile{
				Name:        "bad-profile",
				PullRequest: []*Profile_Rule{{Type: ""}},
			},
			wantErr: "pull request rule 0 is invalid",
		},
		{
			name: "empty release rule type",
			profile: &Profile{
				Name:    "bad-profile",
				Release: []*Profile_Rule{{Type: ""}},
			},
			wantErr: "release rule 0 is invalid",
		},
		{
			name: "empty pipeline run rule type",
			profile: &Profile{
				Name:        "bad-profile",
				PipelineRun: []*Profile_Rule{{Type: ""}},
			},
			wantErr: "pipeline run rule 0 is invalid",
		},
		{
			name: "empty task run rule type",
			profile: &Profile{
				Name:    "bad-profile",
				TaskRun: []*Profile_Rule{{Type: ""}},
			},
			wantErr: "task run rule 0 is invalid",
		},
		{
			name: "empty build rule type",
			profile: &Profile{
				Name:  "bad-profile",
				Build: []*Profile_Rule{{Type: ""}},
			},
			wantErr: "build rule 0 is invalid",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := tt.profile.Validate()
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.ErrorIs(t, err, ErrValidationFailed)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}
}
