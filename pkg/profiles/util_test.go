// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package profiles_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/structpb"

	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/profiles"
)

var (
	defaultProvider = "github"
)

func compareEntityRules(t *testing.T, a []*minderv1.Profile_Rule, b []*minderv1.Profile_Rule) {
	t.Helper()

	require.Equal(t, len(a), len(b), "rule sets should have the same length")

	for i := range a {
		compareRule(t, a[i], b[i])
	}
}

func compareRule(t *testing.T, a *minderv1.Profile_Rule, b *minderv1.Profile_Rule) {
	t.Helper()

	require.Equal(t, a.Type, b.Type, "rule types should match")

	if a.Params != nil {
		require.NotNil(t, b.Params, "rule params should not be nil")
		require.Equal(t, len(a.Params.Fields), len(b.Params.Fields), "rule params should have the same length")
		for k := range a.Params.Fields {
			compareValues(t, a.Params.Fields[k], b.Params.Fields[k])
		}
	} else {
		require.Nil(t, b.Params, "rule params should be nil")
	}

	if a.Def != nil {
		require.NotNil(t, b.Def, "rule defs should not be nil")
		require.Equal(t, len(a.Def.Fields), len(b.Def.Fields), "rule defs should have the same length")

		for k := range a.Def.Fields {
			compareValues(t, a.Def.Fields[k], b.Def.Fields[k])
		}
	} else {
		require.Nil(t, b.Def, "rule defs should be nil")
	}
}

func compareValues(t *testing.T, a *structpb.Value, b *structpb.Value) {
	t.Helper()

	require.Equal(t, a.Kind, b.Kind, "value kinds should match")

	switch a.Kind.(type) {
	case *structpb.Value_StringValue:
		require.Equal(t, a.GetStringValue(), b.GetStringValue(), "string values should match")
	case *structpb.Value_BoolValue:
		require.Equal(t, a.GetBoolValue(), b.GetBoolValue(), "bool values should match")
	case *structpb.Value_NumberValue:
		require.Equal(t, a.GetNumberValue(), b.GetNumberValue(), "number values should match")
	case *structpb.Value_StructValue:
		compareStructs(t, a.GetStructValue(), b.GetStructValue())
	}
}

func compareStructs(t *testing.T, a *structpb.Struct, b *structpb.Struct) {
	t.Helper()

	require.Equal(t, len(a.Fields), len(b.Fields), "struct fields should have the same length")

	for k := range a.Fields {
		compareValues(t, a.Fields[k], b.Fields[k])
	}
}

func TestGetRulesForEntity(t *testing.T) {
	t.Parallel()

	pol := &minderv1.Profile{
		Name: "acme-github-profile",
		Context: &minderv1.Context{
			Provider: &defaultProvider,
		},
		Repository: []*minderv1.Profile_Rule{
			{
				Type: "secret_scanning",
				Def: &structpb.Struct{
					Fields: map[string]*structpb.Value{
						"enabled": {
							Kind: &structpb.Value_BoolValue{
								BoolValue: true,
							},
						},
					},
				},
			},
		},
		BuildEnvironment: []*minderv1.Profile_Rule{
			{
				Type: "no_org_wide_github_action_permissions",
				Def: &structpb.Struct{
					Fields: map[string]*structpb.Value{
						"enabled": {
							Kind: &structpb.Value_BoolValue{
								BoolValue: true,
							},
						},
					},
				},
			},
		},
		Artifact: []*minderv1.Profile_Rule{
			{
				Type: "ctlog_entry",
				Params: &structpb.Struct{
					Fields: map[string]*structpb.Value{
						"rekor": {
							Kind: &structpb.Value_StringValue{
								StringValue: "https://rekor.acme.dev/",
							},
						},
						"fulcio": {
							Kind: &structpb.Value_StringValue{
								StringValue: "https://fulcio.acme.dev/",
							},
						},
						"tuf": {
							Kind: &structpb.Value_StringValue{
								StringValue: "https://tuf.acme.dev/",
							},
						},
					},
				},
				Def: &structpb.Struct{
					Fields: map[string]*structpb.Value{
						"state": {
							Kind: &structpb.Value_StringValue{
								StringValue: "exists",
							},
						},
					},
				},
			},
		},
	}

	type args struct {
		p      *minderv1.Profile
		entity minderv1.Entity
	}
	tests := []struct {
		name    string
		args    args
		want    []*minderv1.Profile_Rule
		wantErr bool
	}{
		{
			name: "valid rules for repository",
			args: args{
				p:      pol,
				entity: minderv1.Entity_ENTITY_REPOSITORIES,
			},
			want: []*minderv1.Profile_Rule{
				{
					Type: "secret_scanning",
					Def: &structpb.Struct{
						Fields: map[string]*structpb.Value{
							"enabled": {
								Kind: &structpb.Value_BoolValue{
									BoolValue: true,
								},
							},
						},
					},
				},
			},
		},
		{
			name: "valid rules for build environment",
			args: args{
				p:      pol,
				entity: minderv1.Entity_ENTITY_BUILD_ENVIRONMENTS,
			},
			want: []*minderv1.Profile_Rule{
				{
					Type: "no_org_wide_github_action_permissions",
					Def: &structpb.Struct{
						Fields: map[string]*structpb.Value{
							"enabled": {
								Kind: &structpb.Value_BoolValue{
									BoolValue: true,
								},
							},
						},
					},
				},
			},
		},
		{
			name: "valid rules for artifacts",
			args: args{
				p:      pol,
				entity: minderv1.Entity_ENTITY_ARTIFACTS,
			},
			want: []*minderv1.Profile_Rule{
				{
					Type: "ctlog_entry",
					Params: &structpb.Struct{
						Fields: map[string]*structpb.Value{
							"rekor": {
								Kind: &structpb.Value_StringValue{
									StringValue: "https://rekor.acme.dev/",
								},
							},
							"fulcio": {
								Kind: &structpb.Value_StringValue{
									StringValue: "https://fulcio.acme.dev/",
								},
							},
							"tuf": {
								Kind: &structpb.Value_StringValue{
									StringValue: "https://tuf.acme.dev/",
								},
							},
						},
					},
					Def: &structpb.Struct{
						Fields: map[string]*structpb.Value{
							"state": {
								Kind: &structpb.Value_StringValue{
									StringValue: "exists",
								},
							},
						},
					},
				},
			},
		},
		{
			name: "unspecified entity returns error",
			args: args{
				p:      pol,
				entity: minderv1.Entity_ENTITY_UNSPECIFIED,
			},
			wantErr: true,
		},
		{
			name: "unknown entity returns error",
			args: args{
				p:      pol,
				entity: minderv1.Entity(999),
			},
			wantErr: true,
		},
	}
	for _, tt := range tests {

		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := profiles.GetRulesForEntity(tt.args.p, tt.args.entity)
			if tt.wantErr {
				require.Error(t, err, "should have gotten error")
				return
			}

			compareEntityRules(t, tt.want, got)
		})
	}
}

func TestFilterRulesForType(t *testing.T) {
	t.Parallel()

	crs := []*minderv1.Profile_Rule{
		{
			Type: "secret_scanning",
			Def: &structpb.Struct{
				Fields: map[string]*structpb.Value{
					"enabled": {
						Kind: &structpb.Value_BoolValue{
							BoolValue: true,
						},
					},
				},
			},
		},
		{
			Type: "no_org_wide_github_action_permissions",
			Def: &structpb.Struct{
				Fields: map[string]*structpb.Value{
					"enabled": {
						Kind: &structpb.Value_BoolValue{
							BoolValue: true,
						},
					},
				},
			},
		},
		{
			Type: "ctlog_entry",
			Params: &structpb.Struct{
				Fields: map[string]*structpb.Value{
					"rekor": {
						Kind: &structpb.Value_StringValue{
							StringValue: "https://rekor.acme.dev/",
						},
					},
					"fulcio": {
						Kind: &structpb.Value_StringValue{
							StringValue: "https://fulcio.acme.dev/",
						},
					},
					"tuf": {
						Kind: &structpb.Value_StringValue{
							StringValue: "https://tuf.acme.dev/",
						},
					},
				},
			},
			Def: &structpb.Struct{
				Fields: map[string]*structpb.Value{
					"state": {
						Kind: &structpb.Value_StringValue{
							StringValue: "exists",
						},
					},
				},
			},
		},
	}

	type args struct {
		cr []*minderv1.Profile_Rule
		rt *minderv1.RuleType
	}
	tests := []struct {
		name    string
		args    args
		wantLen int
		wantErr bool
	}{
		{
			name: "valid filter for secret scanning",
			args: args{
				cr: crs,
				rt: &minderv1.RuleType{
					Name: "secret_scanning",
				},
			},
			wantLen: 1,
		},
		{
			name: "valid filter for no_org_wide_github_action_permissions",
			args: args{
				cr: crs,
				rt: &minderv1.RuleType{
					Name: "no_org_wide_github_action_permissions",
				},
			},
			wantLen: 1,
		},
		{
			name: "valid filter for ctlog_entry",
			args: args{
				cr: crs,
				rt: &minderv1.RuleType{
					Name: "ctlog_entry",
				},
			},
			wantLen: 1,
		},
	}
	for _, tt := range tests {

		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := []*minderv1.Profile_Rule{}
			err := profiles.TraverseRules(tt.args.cr, func(pp *minderv1.Profile_Rule) error {
				if pp.Type == tt.args.rt.Name {
					got = append(got, pp)
				}
				return nil
			})
			if tt.wantErr {
				require.Error(t, err, "should have gotten error")
				return
			}

			require.Equal(t, tt.wantLen, len(got), "should have gotten the expected number of rules")
		})
	}
}

func TestDeriveProfileNameFromDisplayName(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name                 string
		profile              *minderv1.Profile
		existingProfileNames []string
		expected             string
	}{
		{
			name: "A short DisplayName with whitespace",
			profile: &minderv1.Profile{
				Name:        "profile_name",
				DisplayName: "",
			},
			existingProfileNames: []string{},
			expected:             "profile_name",
		},
		{
			name: "A short DisplayName with whitespace",
			profile: &minderv1.Profile{
				Name:        "",
				DisplayName: "My custom profile",
			},
			existingProfileNames: []string{},
			expected:             "my_custom_profile",
		},
		{
			name: "A very long DisplayName with whitespaces and more than 63 characters",
			profile: &minderv1.Profile{
				Name:        "",
				DisplayName: "A very long profile name that is longer than sixty three characters and will be trimmed",
			},
			existingProfileNames: []string{},
			expected:             "a_very_long_profile_name_that_is_longer_than_sixty_three_charac",
		},
		{
			name: "A DisplayName with special characters",
			profile: &minderv1.Profile{
				Name:        "",
				DisplayName: "Profile with !#$() characters",
			},
			existingProfileNames: []string{},
			expected:             "profile_with_characters",
		},
		{
			name: "A DisplayName with alphanumeric values",
			profile: &minderv1.Profile{
				Name:        "",
				DisplayName: "My 1st Profile",
			},
			existingProfileNames: []string{},
			expected:             "my_1st_profile",
		},
		{
			name: "A DisplayName with non-alphanumeric characters and leadning & trailing whitespaces",
			profile: &minderv1.Profile{
				Name:        "",
				DisplayName: "  New, Profile! 123. This is a Test Display Name with Special Characters!  ",
			},
			existingProfileNames: []string{},
			expected:             "new_profile_123_this_is_a_test_display_name_with_special_charac",
		},
		{
			name: "A DisplayName with Leading and trailing white spaces",
			profile: &minderv1.Profile{
				Name:        "",
				DisplayName: "   Leading and trailing spaces   ",
			},
			existingProfileNames: []string{},
			expected:             "leading_and_trailing_spaces",
		},
		{
			name: "A DisplayName with mix of upper and low case",
			profile: &minderv1.Profile{
				Name:        "",
				DisplayName: "UPPER CASE to lower case",
			},
			existingProfileNames: []string{},
			expected:             "upper_case_to_lower_case",
		},
		{
			name: "Derived profile name does not exist in the current project",
			profile: &minderv1.Profile{
				Name:        "",
				DisplayName: "My profile",
			},
			existingProfileNames: []string{"other_profile", "custom_profile"},
			expected:             "my_profile",
		},
		{
			name: "Derived profile name that does exist in the current project",
			profile: &minderv1.Profile{
				Name:        "",
				DisplayName: "My profile",
			},
			existingProfileNames: []string{"other_profile", "my_profile"},
			expected:             "my_profile-1",
		},
		{
			name: "Derived profile name  which does exist in the current project, when adding a counter to the name",
			profile: &minderv1.Profile{
				Name:        "",
				DisplayName: "My profile",
			},
			existingProfileNames: []string{"other_profile", "my_profile", "my_profile-1"},
			expected:             "my_profile-2",
		},
		{
			name: "Derived profile name for the edge case: name exceeds 63 characters with single digit counter",
			profile: &minderv1.Profile{
				Name:        "",
				DisplayName: "This is a very long display name that will exceed the limit when counter is added",
			},
			existingProfileNames: []string{"this_is_a_very_long_display_name_that_will_exceed_the_limit_whe"},
			expected:             "this_is_a_very_long_display_name_that_will_exceed_the_limit_w-1",
		},
		{
			name: "Derived profile name for the edge case: name exceeds 63 characters with double digit counter",
			profile: &minderv1.Profile{
				Name:        "",
				DisplayName: "This is a very long display name that will exceed the limit when counter is added",
			},
			existingProfileNames: []string{
				"this_is_a_very_long_display_name_that_will_exceed_the_limit_whe",
				"this_is_a_very_long_display_name_that_will_exceed_the_limit_w-1",
				"this_is_a_very_long_display_name_that_will_exceed_the_limit_w-2",
				"this_is_a_very_long_display_name_that_will_exceed_the_limit_w-3",
				"this_is_a_very_long_display_name_that_will_exceed_the_limit_w-4",
				"this_is_a_very_long_display_name_that_will_exceed_the_limit_w-5",
				"this_is_a_very_long_display_name_that_will_exceed_the_limit_w-6",
				"this_is_a_very_long_display_name_that_will_exceed_the_limit_w-7",
				"this_is_a_very_long_display_name_that_will_exceed_the_limit_w-8",
				"this_is_a_very_long_display_name_that_will_exceed_the_limit_w-9",
			},
			expected: "this_is_a_very_long_display_name_that_will_exceed_the_limit_-10",
		},
	}

	for _, tt := range tests {

		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			emptyProfile := &minderv1.Profile{}
			existingMap := make(map[string]*minderv1.Profile, len(tt.existingProfileNames))
			for _, name := range tt.existingProfileNames {
				existingMap[name] = emptyProfile
			}

			result := profiles.DeriveProfileNameFromDisplayName(tt.profile, existingMap)
			if result != tt.expected {
				t.Errorf("DeriveProfileNameFromDisplayName: for profile %+v, expected %s, but got %s", tt.profile, tt.expected, result)
			}
		})
	}
}

func TestTraverseAllRulesForPipeline(t *testing.T) {
	t.Parallel()

	p := &minderv1.Profile{
		Repository:       []*minderv1.Profile_Rule{{Type: "repo_rule"}},
		BuildEnvironment: []*minderv1.Profile_Rule{{Type: "build_env_rule"}},
		PullRequest:      []*minderv1.Profile_Rule{{Type: "pr_rule"}},
		Artifact:         []*minderv1.Profile_Rule{{Type: "artifact_rule"}},
		Release:          []*minderv1.Profile_Rule{{Type: "release_rule"}},
		PipelineRun:      []*minderv1.Profile_Rule{{Type: "pipeline_run_rule"}},
		TaskRun:          []*minderv1.Profile_Rule{{Type: "task_run_rule"}},
		Build:            []*minderv1.Profile_Rule{{Type: "build_rule"}},
	}

	var visited []string
	err := profiles.TraverseAllRulesForPipeline(p, func(r *minderv1.Profile_Rule) error {
		visited = append(visited, r.GetType())
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, []string{
		"repo_rule",
		"build_env_rule",
		"pr_rule",
		"artifact_rule",
		"release_rule",
		"pipeline_run_rule",
		"task_run_rule",
		"build_rule",
	}, visited)

	var visitedWithEntities []minderv1.Entity
	err = profiles.TraverseRuleTypesForEntities(p, func(e minderv1.Entity, _ *minderv1.Profile_Rule) error {
		visitedWithEntities = append(visitedWithEntities, e)
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, []minderv1.Entity{
		minderv1.Entity_ENTITY_REPOSITORIES,
		minderv1.Entity_ENTITY_BUILD_ENVIRONMENTS,
		minderv1.Entity_ENTITY_PULL_REQUESTS,
		minderv1.Entity_ENTITY_ARTIFACTS,
		minderv1.Entity_ENTITY_RELEASE,
		minderv1.Entity_ENTITY_PIPELINE_RUN,
		minderv1.Entity_ENTITY_TASK_RUN,
		minderv1.Entity_ENTITY_BUILD,
	}, visitedWithEntities)
}

func TestEntityRuleGroupsCoverAllRuleFields(t *testing.T) {
	t.Parallel()

	p := &minderv1.Profile{}
	ruleMsg := (&minderv1.Profile_Rule{}).ProtoReflect().Descriptor().FullName()
	fields := p.ProtoReflect().Descriptor().Fields()
	want := 0
	for i := 0; i < fields.Len(); i++ {
		fd := fields.Get(i)
		if fd.IsList() && fd.Message() != nil && fd.Message().FullName() == ruleMsg {
			rule := &minderv1.Profile_Rule{Type: string(fd.Name())}
			p.ProtoReflect().Mutable(fd).List().Append(protoreflect.ValueOfMessage(rule.ProtoReflect()))
			want++
		}
	}

	gotEntities := 0
	err := profiles.TraverseRuleTypesForEntities(p, func(e minderv1.Entity, r *minderv1.Profile_Rule) error {
		assert.Equal(t, minderv1.EntityFromString(r.GetType()), e, "rule field %s", r.GetType())
		gotEntities++
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, want, gotEntities)

	gotPipeline := 0
	err = profiles.TraverseAllRulesForPipeline(p, func(_ *minderv1.Profile_Rule) error {
		gotPipeline++
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, want, gotPipeline)
}
