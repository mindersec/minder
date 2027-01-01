// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package profiles_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	mockdb "github.com/mindersec/minder/database/mock"
	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/util"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/profiles"
)

func TestValidatorScenarios(t *testing.T) {
	t.Parallel()
	var err error
	// load this data once, since it shared across all tests
	rawRuleDefinition, err := loadRawRuleTypeDef()
	if err != nil {
		t.Fatalf("Could not load test data: %s", err)
	}
	dbReturnsRuleType := dbMockWithRuleType(rawRuleDefinition)
	rawArtifactRuleDefinition, err := loadRawRuleTypeDefFrom(artifactRuleTypeContent)
	if err != nil {
		t.Fatalf("Could not load test data: %s", err)
	}
	dbReturnsArtifactRuleType := dbMockWithRuleType(rawArtifactRuleDefinition)

	validatorTestScenarios := []struct {
		Name           string
		Profile        *minderv1.Profile
		DBSetup        func(store *mockdb.MockStore)
		ExpectedError  string
		ExpectedResult profiles.RuleMapping
	}{
		{
			Name:          "Validator rejects profile without mandatory fields",
			Profile:       makeProfile(),
			ExpectedError: "invalid profile",
		},
		{
			Name:          "Validator rejects profile with multiple unnamed rules of same type",
			Profile:       makeProfile(withBasicProfileData, withRules(makeRule(withEmptyRuleName), makeRule(withEmptyRuleName))),
			ExpectedError: "multiple rules with empty name and same type in entity",
		},
		{
			Name:          "Validator rejects profile with multiple rules with same name",
			Profile:       makeProfile(withBasicProfileData, withRules(makeRule(), makeRule())),
			ExpectedError: "multiple rules of same type with same name",
		},
		{
			Name: "Validator rejects profile with multiple rules with same name but different cases",
			Profile: makeProfile(withBasicProfileData, withRules(
				makeRule(withRuleName("myrule")),
				makeRule(withRuleName("MYRULE")),
			)),
			ExpectedError: "multiple rules of same type with same name",
		},
		{
			Name:          "Validator rejects profile with multiple rules with same name and different types",
			Profile:       makeProfile(withBasicProfileData, withRules(makeRule(), makeRule(withRuleType("foo")))),
			ExpectedError: "conflicts with rule name of type",
		},
		{
			Name:          "Validator rejects profile where a rule shares the name of a different type of rule",
			Profile:       makeProfile(withBasicProfileData, withRules(makeRule(withRuleType(ruleName)), makeRule())),
			ExpectedError: "rule name cannot match other rule types",
		},
		{
			Name: "Validator rejects profile where a rule shares the name of a later rule type",
			Profile: makeProfile(withBasicProfileData, withRules(
				makeRule(withRuleType("foo"), withRuleName(ruleName)),
				makeRule(withRuleType(ruleName), withRuleName("custom")),
			)),
			ExpectedError: "rule name cannot match other rule types",
		},
		{
			Name: "Validator rejects profile where a rule shares the name of a later unnamed rule",
			Profile: makeProfile(withBasicProfileData, withRules(
				makeRule(withRuleType("foo"), withRuleName(ruleName)),
				makeRule(withEmptyRuleName, withRuleType(ruleName)),
			)),
			ExpectedError: "rule name cannot match other rule types",
		},
		{
			Name: "Validator rejects profile where a rule shares another rule type case-insensitively",
			Profile: makeProfile(withBasicProfileData, withRules(
				makeRule(withRuleType("foo"), withRuleName(strings.ToUpper(ruleName))),
				makeRule(withRuleType(ruleName), withRuleName("custom")),
			)),
			ExpectedError: "rule name cannot match other rule types",
		},
		{
			Name: "Validator rejects profile where a named rule shares the default name of an empty rule",
			Profile: makeProfile(withBasicProfileData, withRules(
				makeRule(withEmptyRuleName, withRuleType(ruleName)),
				makeRule(withRuleType(ruleName)),
			)),
			ExpectedError: "conflicts with default rule name of unnamed rule",
		},
		{
			Name: "Validator rejects profile where a named rule shares the default name of an empty rule case-insensitively",
			Profile: makeProfile(withBasicProfileData, withRules(
				makeRule(withEmptyRuleName, withRuleType(ruleName)),
				makeRule(withRuleType(ruleName), withRuleName(strings.ToUpper(ruleName))),
			)),
			ExpectedError: "conflicts with default rule name of unnamed rule",
		},
		{
			Name: "Validator rejects profile with multiple unnamed rules of same type differing in case",
			Profile: makeProfile(withBasicProfileData, withRules(
				makeRule(withEmptyRuleName, withRuleType(ruleName)),
				makeRule(withEmptyRuleName, withRuleType(strings.ToUpper(ruleName))),
			)),
			ExpectedError: "multiple rules with empty name and same type in entity",
		},
		{
			Name:          "Validator rejects profile which cannot be found in DB",
			Profile:       makeProfile(withBasicProfileData, withRules(makeRule())),
			DBSetup:       dbReturnsError,
			ExpectedError: "cannot find rule type",
		},
		{
			Name:          "Validator rejects rule instance with missing defs",
			Profile:       makeProfile(withBasicProfileData, withRules(makeRule())),
			DBSetup:       dbReturnsRuleType,
			ExpectedError: "error validating rule",
		},
		{
			Name:          "Validator rejects rule instance with missing params",
			Profile:       makeProfile(withBasicProfileData, withRules(makeRule(withRuleDefs))),
			DBSetup:       dbReturnsRuleType,
			ExpectedError: "error validating rule",
		},
		{
			Name:           "Validator accepts well-formed profile",
			Profile:        makeProfile(withBasicProfileData, withRules(makeRule(withRuleDefs, withRuleParams))),
			DBSetup:        dbReturnsRuleType,
			ExpectedResult: expectation(ruleName, ruleName),
		},
		{
			Name:    "Validator accepts well-formed profile with empty rule name",
			Profile: makeProfile(withBasicProfileData, withRules(makeRule(withRuleDefs, withRuleParams, withEmptyRuleName))),
			DBSetup: dbReturnsRuleType,
			// if rule name is empty in the profile, it should be set to the name of the rule by the validator
			ExpectedResult: expectation("", ruleTypeDisplayName),
		},
		{
			Name: "Validator rejects profile with with rule type that doesn't match entity",
			// Note that this should fail since the default rule definition we have is for a repo entity and not for artifacts
			Profile:       makeProfile(withBasicProfileData, withArtifactRules(makeRule(withRuleDefs, withRuleParams))),
			DBSetup:       dbReturnsRuleType,
			ExpectedError: "expects entity repository, but was given entity artifact",
		},
		{
			Name: "Validator accepts artifact rule with valid tag_regex",
			Profile: makeProfile(withBasicProfileData, withArtifactRules(
				makeRule(withRuleParam("tag_regex", "^v[0-9]+$")),
			)),
			DBSetup:        dbReturnsArtifactRuleType,
			ExpectedResult: expectation(ruleName, ruleName),
		},
		{
			Name: "Validator rejects artifact rule with invalid tag_regex",
			Profile: makeProfile(withBasicProfileData, withArtifactRules(
				makeRule(withRuleParam("tag_regex", "(")),
			)),
			DBSetup:       dbReturnsArtifactRuleType,
			ExpectedError: "error compiling tag regex",
		},
		{
			Name: "Validator validates and extracts pipeline_run rule",
			Profile: makeProfile(withBasicProfileData, withPipelineRunRules(
				makeRule(withRuleDefs, withRuleParams),
			)),
			DBSetup: dbMockWithRuleType(func() json.RawMessage {
				raw, err := loadRawRuleTypeDefFrom(strings.ReplaceAll(ruleTypeContent, "in_entity: repository", "in_entity: pipeline_run"))
				require.NoError(t, err)
				return raw
			}()),
			ExpectedResult: expectation(ruleName, ruleName),
		},
	}

	for _, testScenario := range validatorTestScenarios {
		t.Run(testScenario.Name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			store := mockdb.NewMockStore(ctrl)
			if testScenario.DBSetup != nil {
				testScenario.DBSetup(store)
			}

			v := &profiles.Validator{}
			result, err := v.ValidateAndExtractRules(context.Background(), store, projectID, testScenario.Profile)

			if testScenario.ExpectedError != "" && testScenario.ExpectedResult == nil {
				require.Nil(t, result)
				require.ErrorContains(t, err, testScenario.ExpectedError)
				require.Equal(t, codes.InvalidArgument, status.Code(err))
			} else if testScenario.ExpectedError == "" && testScenario.ExpectedResult != nil {
				require.NoError(t, err)
				require.Equal(t, testScenario.ExpectedResult, result)
			} else {
				t.Fatal("Test must define ExpectedError or ExpectedResult, but not both")
			}
		})
	}
}

// fixtures

var ruleTypeName = "branch_protection_allow_force_pushes"
var ruleTypeDisplayName = "Allow force pushes to the branch"
var ruleTypeContent = `
---
version: v1
release_phase: beta
type: rule-type
name: branch_protection_allow_force_pushes
display_name: Prevent overwriting git history
short_failure_message: Force pushes are allowed
severity:
  value: medium
context:
  provider: github
description: Disallow force pushes to the branch
guidance: |
  Ensure that the appropriate setting is disabled for the branch
  protection rule.

  This setting prevents users with push access to force push to the
  branch.

  For more information, see [GitHub's
  documentation](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-protected-branches/managing-a-branch-protection-rule).
def:
  # Defines the section of the pipeline the rule will appear in.
  # This will affect the template used to render multiple parts
  # of the rule.
  in_entity: repository
  # Defines the schema for parameters that will be passed to the rule
  param_schema:
    properties:
      branch:
        type: string
        description: "The name of the branch to check. If left empty, the default branch will be used."
    required:
      - branch
  # Defines the schema for writing a rule with this rule being checked
  rule_schema:
    type: object
    properties: {}
  # Defines the configuration for ingesting data relevant for the rule
  ingest:
    type: rest
    rest:
      # This is the path to the data source. Given that this will evaluate
      # for each repository in the organization, we use a template that
      # will be evaluated for each repository. The structure to use is the
      # protobuf structure for the entity that is being evaluated.
      endpoint: '{{ $branch_param := index .Params "branch" }}/repos/{{.Entity.Owner}}/{{.Entity.Name}}/branches/{{if ne $branch_param "" }}{{ $branch_param }}{{ else }}{{ .Entity.DefaultBranch }}{{ end }}/protection'
      # This is the method to use to retrieve the data. It should already default to JSON
      parse: json
      fallback:
        - http_code: 404
          body: |
            {"http_status": 404, "message": "Not Protected"}
  # Defines the configuration for evaluating data ingested against the given policy
  eval:
    type: jq
    jq:
      - ingested:
          def: ".allow_force_pushes.enabled"
        constant: false
  # Defines the configuration for remediating the rule
  remediate:
    type: gh_branch_protection
    gh_branch_protection:
      patch: |
        {"allow_force_pushes": false }
  # Defines the configuration for alerting on the rule
  alert:
    type: security_advisory
    security_advisory: {}
`
var artifactRuleTypeContent = `
---
version: v1
release_phase: beta
type: rule-type
name: branch_protection_allow_force_pushes
display_name: Artifact signature check
context:
  provider: github
description: Check artifact signatures
guidance: Sign your artifacts.
def:
  in_entity: artifact
  param_schema:
    properties:
      tags:
        type: array
        items:
          type: string
      tag_regex:
        type: string
  rule_schema:
    type: object
    properties: {}
  ingest:
    type: artifact
    artifact: {}
  eval:
    type: jq
    jq:
      - ingested:
          def: ".is_signed"
        constant: true
`
var ruleName = "MyRule"
var ruleUUID = uuid.New()
var projectID = uuid.New()

func withBasicProfileData(profile *minderv1.Profile) {
	profile.Name = "MyProfile"
	profile.Type = minderv1.ProfileType
	profile.Version = minderv1.ProfileTypeVersion
}

// Assumption: for the purposes of unit testing the validation logic, the
// entity types are interchangeable, and we only need to test one type.
func withRules(rules ...*minderv1.Profile_Rule) func(*minderv1.Profile) {
	return func(profile *minderv1.Profile) {
		profile.Repository = rules
	}
}

func withArtifactRules(rules ...*minderv1.Profile_Rule) func(*minderv1.Profile) {
	return func(profile *minderv1.Profile) {
		profile.Artifact = rules
	}
}

func withPipelineRunRules(rules ...*minderv1.Profile_Rule) func(*minderv1.Profile) {
	return func(profile *minderv1.Profile) {
		profile.PipelineRun = rules
	}
}

func dbReturnsError(store *mockdb.MockStore) {
	store.EXPECT().
		GetParentProjects(gomock.Any(), gomock.Any()).
		Return([]uuid.UUID{uuid.New()}, nil).
		AnyTimes()
	store.EXPECT().
		GetRuleTypeByName(gomock.Any(), gomock.Any()).
		Return(db.RuleType{}, sql.ErrNoRows).
		AnyTimes()
}

func dbMockWithRuleType(rawRuleDefinition json.RawMessage) func(*mockdb.MockStore) {
	return func(store *mockdb.MockStore) {
		ruleType := db.RuleType{
			ID:          ruleUUID,
			Name:        ruleTypeName,
			DisplayName: ruleTypeDisplayName,
			Definition:  rawRuleDefinition,
		}

		store.EXPECT().
			GetParentProjects(gomock.Any(), gomock.Any()).
			Return([]uuid.UUID{uuid.New()}, nil).
			AnyTimes()
		store.EXPECT().
			GetRuleTypeByName(gomock.Any(), gomock.Any()).
			Return(ruleType, nil).
			AnyTimes()
	}
}

func expectation(profileRuleName string, expectedRuleName string) profiles.RuleMapping {
	return profiles.RuleMapping{
		profiles.RuleTypeAndNamePair{
			RuleType: ruleTypeName,
			RuleName: profileRuleName,
		}: profiles.RuleIdAndNamePair{
			RuleID:          ruleUUID,
			DerivedRuleName: expectedRuleName,
		},
	}
}

func makeRule(opts ...func(rule *minderv1.Profile_Rule)) *minderv1.Profile_Rule {
	rule := &minderv1.Profile_Rule{
		Type:   ruleTypeName,
		Name:   ruleName,
		Def:    &structpb.Struct{},
		Params: &structpb.Struct{},
	}
	for _, opt := range opts {
		opt(rule)
	}
	return rule
}

func withEmptyRuleName(rule *minderv1.Profile_Rule) {
	rule.Name = ""
}

func withRuleName(name string) func(rule *minderv1.Profile_Rule) {
	return func(rule *minderv1.Profile_Rule) {
		rule.Name = name
	}
}

func withRuleType(typeName string) func(rule *minderv1.Profile_Rule) {
	return func(rule *minderv1.Profile_Rule) {
		rule.Type = typeName
	}
}

func withRuleParams(rule *minderv1.Profile_Rule) {
	rule.Params.Fields = map[string]*structpb.Value{
		"branch": {
			Kind: &structpb.Value_StringValue{
				StringValue: "main",
			},
		},
	}
}

func withRuleParam(key, value string) func(rule *minderv1.Profile_Rule) {
	return func(rule *minderv1.Profile_Rule) {
		rule.Params.Fields = map[string]*structpb.Value{key: structpb.NewStringValue(value)}
	}
}

func withRuleDefs(rule *minderv1.Profile_Rule) {
	rule.Def.Fields = map[string]*structpb.Value{
		"allow_force_pushes": {
			Kind: &structpb.Value_BoolValue{
				BoolValue: false,
			},
		},
	}
}

func makeProfile(opts ...func(*minderv1.Profile)) *minderv1.Profile {
	profile := &minderv1.Profile{}
	for _, opt := range opts {
		opt(profile)
	}
	return profile
}

func loadRawRuleTypeDef() (json.RawMessage, error) {
	return loadRawRuleTypeDefFrom(ruleTypeContent)
}

func loadRawRuleTypeDefFrom(content string) (json.RawMessage, error) {
	// read rule type from disk and set it up as a fixture
	f := strings.NewReader(content)

	ruleType := &minderv1.RuleType{}
	if err := minderv1.ParseResource(f, ruleType); err != nil {
		return nil, err
	}

	raw, err := util.GetBytesFromProto(ruleType.GetDef())
	if err != nil {
		return nil, err
	}
	return raw, nil
}

func TestValidateDerivedRuleNames(t *testing.T) {
	t.Parallel()

	rawRepoRuleDef, err := loadRawRuleTypeDef()
	require.NoError(t, err)

	rawPRRuleDef, err := loadRawRuleTypeDefFrom(strings.ReplaceAll(ruleTypeContent, "in_entity: repository", "in_entity: pull_request"))
	require.NoError(t, err)

	makeDBSetup := func(displayNames map[string]string, defs map[string]json.RawMessage) func(*mockdb.MockStore) {
		return func(store *mockdb.MockStore) {
			store.EXPECT().GetParentProjects(gomock.Any(), gomock.Any()).Return([]uuid.UUID{}, nil).AnyTimes()
			store.EXPECT().GetRuleTypeByName(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, params db.GetRuleTypeByNameParams) (db.RuleType, error) {
					def, ok := defs[params.Name]
					if !ok {
						def = rawRepoRuleDef
					}
					return db.RuleType{
						ID:          uuid.New(),
						Name:        params.Name,
						DisplayName: displayNames[params.Name],
						Definition:  def,
					}, nil
				},
			).AnyTimes()
		}
	}

	tests := []struct {
		name        string
		profile     *minderv1.Profile
		dbSetup     func(*mockdb.MockStore)
		wantErr     string
		wantResults int
	}{
		{
			name: "rejects unnamed rule before named rule matching its display name case-insensitively",
			profile: makeProfile(withBasicProfileData, withRules(
				makeRule(withEmptyRuleName, withRuleDefs, withRuleParams),
				makeRule(withRuleName(strings.ToUpper(ruleTypeDisplayName)), withRuleDefs, withRuleParams),
			)),
			dbSetup: makeDBSetup(map[string]string{ruleTypeName: ruleTypeDisplayName}, nil),
			wantErr: "conflicts with existing rule name",
		},
		{
			name: "rejects named rule before unnamed rule matching its display name case-insensitively",
			profile: makeProfile(withBasicProfileData, withRules(
				makeRule(withRuleName(strings.ToUpper(ruleTypeDisplayName)), withRuleDefs, withRuleParams),
				makeRule(withEmptyRuleName, withRuleDefs, withRuleParams),
			)),
			dbSetup: makeDBSetup(map[string]string{ruleTypeName: ruleTypeDisplayName}, nil),
			wantErr: "conflicts with existing rule name",
		},
		{
			name: "rejects two unnamed rules of different types sharing display name case-insensitively",
			profile: makeProfile(withBasicProfileData, withRules(
				makeRule(withEmptyRuleName, withRuleType("rule_a"), withRuleDefs, withRuleParams),
				makeRule(withEmptyRuleName, withRuleType("rule_b"), withRuleDefs, withRuleParams),
			)),
			dbSetup: makeDBSetup(map[string]string{
				"rule_a": "Shared Display Name",
				"rule_b": "shared display name",
			}, nil),
			wantErr: "conflicts with rule name of type",
		},
		{
			name: "allows unnamed rules with the same display name in different entities",
			profile: makeProfile(
				withBasicProfileData,
				withRules(makeRule(withEmptyRuleName, withRuleType("repo_rule"), withRuleDefs, withRuleParams)),
				func(p *minderv1.Profile) {
					p.PullRequest = []*minderv1.Profile_Rule{
						makeRule(withEmptyRuleName, withRuleType("pr_rule"), withRuleDefs, withRuleParams),
					}
				},
			),
			dbSetup: makeDBSetup(
				map[string]string{
					"repo_rule": "Shared Display Name",
					"pr_rule":   "Shared Display Name",
				},
				map[string]json.RawMessage{
					"repo_rule": rawRepoRuleDef,
					"pr_rule":   rawPRRuleDef,
				},
			),
			wantResults: 2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			t.Cleanup(ctrl.Finish)
			store := mockdb.NewMockStore(ctrl)
			if tt.dbSetup != nil {
				tt.dbSetup(store)
			}

			v := profiles.NewValidator(nil)
			res, err := v.ValidateAndExtractRules(context.Background(), store, uuid.New(), tt.profile)
			if tt.wantErr != "" {
				require.Error(t, err)
				require.Contains(t, err.Error(), tt.wantErr)
				return
			}

			require.NoError(t, err)
			require.Len(t, res, tt.wantResults)
		})
	}
}
