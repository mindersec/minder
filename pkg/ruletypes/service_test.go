// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package ruletypes_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/mindersec/minder/internal/db"
	dbf "github.com/mindersec/minder/internal/db/fixtures"
	"github.com/mindersec/minder/internal/remediationparams"
	"github.com/mindersec/minder/internal/util"
	"github.com/mindersec/minder/internal/util/ptr"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/flags"
	"github.com/mindersec/minder/pkg/ruletypes"
)

// both create and update are bundled together since the testing harness is
// basically the same
func TestRuleTypeService(t *testing.T) {
	t.Parallel()

	scenarios := []struct {
		Name                string
		RuleType            *pb.RuleType
		DBSetup             dbf.DBMockBuilder
		ExpectedError       string
		ExpectedUserVisible bool
		TestMethod          method
		SubscriptionID      uuid.UUID
		FeatureFlags        map[string]any
	}{
		{
			Name:          "CreateRuleType rejects nil rule",
			RuleType:      nil,
			ExpectedError: ruletypes.ErrRuleTypeInvalid.Error(),
			TestMethod:    create,
		},
		// TODO: these tests should live with the validator, not this service
		{
			Name:          "CreateRuleType rejects trusty eval type when flag is off",
			RuleType:      newRuleType(withBasicStructure, withEvalType("trusty")),
			ExpectedError: ruletypes.ErrRuleTypeInvalid.Error(),
			TestMethod:    create,
		},
		{
			Name:         "CreateRuleType accepts trusty eval type when flag is on",
			RuleType:     newRuleType(withBasicStructure, withEvalType("trusty")),
			DBSetup:      dbf.NewDBMock(withHierarchyGet, withNotFoundGet, withSuccessfulCreate, withSuccessfulDeleteRuleTypeDataSource),
			TestMethod:   create,
			FeatureFlags: map[string]any{string(flags.TrustyEvaluator): true},
		},
		{
			Name:          "CreateRuleType rejects rule with empty name",
			RuleType:      newRuleType(withBasicStructure, withRuleName("")),
			ExpectedError: ruletypes.ErrRuleTypeInvalid.Error(),
			TestMethod:    create,
		},
		{
			Name:          "CreateRuleType rejects rule with invalid name",
			RuleType:      newRuleType(withBasicStructure, withRuleName("I'm a little teapot")),
			ExpectedError: ruletypes.ErrRuleTypeInvalid.Error(),
			TestMethod:    create,
		},
		{
			Name:          "CreateRuleType rejects rule with multiple slashes",
			RuleType:      newRuleType(withBasicStructure, withRuleName("I'm a little teapot")),
			ExpectedError: ruletypes.ErrRuleTypeInvalid.Error(),
			TestMethod:    create,
		},
		{
			Name:          "CreateRuleType rejects rule where part of a namespaced name is invalid",
			RuleType:      newRuleType(withBasicStructure, withRuleName("validnamespace/I'm a little teapot")),
			ExpectedError: ruletypes.ErrRuleTypeInvalid.Error(),
			TestMethod:    create,
		},
		{
			Name:          "CreateRuleType rejects attempt to create a namespaced rule when no subscription ID is passed",
			RuleType:      newRuleType(withBasicStructure, withRuleName(namespacedRuleName)),
			ExpectedError: "cannot create a rule type, data source or profile with a namespace through the API",
			DBSetup:       dbf.NewDBMock(),
			TestMethod:    create,
		},
		{
			Name:           "CreateRuleType rejects attempt to create a non-namespaced rule when no subscription ID is passed",
			RuleType:       newRuleType(withBasicStructure),
			ExpectedError:  "rule types, data sources and profiles from subscriptions must have namespaced names",
			DBSetup:        dbf.NewDBMock(),
			SubscriptionID: subscriptionID,
			TestMethod:     create,
		},
		{
			Name:          "CreateRuleType rejects attempt to overwrite an existing rule",
			RuleType:      newRuleType(withBasicStructure),
			ExpectedError: ruletypes.ErrRuleAlreadyExists.Error(),
			DBSetup:       dbf.NewDBMock(withHierarchyGet, withSuccessfulGet),
			TestMethod:    create,
		},
		{
			Name:          "CreateRuleType returns error on rule type lookup failure",
			RuleType:      newRuleType(withBasicStructure),
			ExpectedError: "failed to get rule type",
			DBSetup:       dbf.NewDBMock(withHierarchyGet, withFailedGet),
			TestMethod:    create,
		},
		{
			Name:          "CreateRuleType returns error when unable to create rule type in database",
			RuleType:      newRuleType(withBasicStructure),
			ExpectedError: "failed to create rule type",
			DBSetup:       dbf.NewDBMock(withHierarchyGet, withNotFoundGet, withFailedCreate),
			TestMethod:    create,
		},
		{
			Name:       "CreateRuleType successfully creates a new rule type",
			RuleType:   newRuleType(withBasicStructure),
			DBSetup:    dbf.NewDBMock(withHierarchyGet, withNotFoundGet, withSuccessfulCreate, withSuccessfulDeleteRuleTypeDataSource),
			TestMethod: create,
		},
		{
			Name:           "CreateRuleType successfully creates a new namespaced rule type",
			RuleType:       newRuleType(withBasicStructure, withRuleName(namespacedRuleName)),
			DBSetup:        dbf.NewDBMock(withHierarchyGet, withNotFoundGet, withSuccessfulNamespaceCreate, withSuccessfulDeleteRuleTypeDataSource),
			SubscriptionID: subscriptionID,
			TestMethod:     create,
		},
		{
			Name:          "UpdateRuleType rejects malformed rule",
			RuleType:      newRuleType(),
			ExpectedError: ruletypes.ErrRuleTypeInvalid.Error(),
			TestMethod:    update,
		},
		{
			Name:          "UpdateRuleType rejects attempt to update non existent rule",
			RuleType:      newRuleType(withBasicStructure),
			ExpectedError: ruletypes.ErrRuleNotFound.Error(),
			DBSetup:       dbf.NewDBMock(withNotFoundGet),
			TestMethod:    update,
		},
		{
			Name:          "UpdateRuleType returns error on rule type lookup failure",
			RuleType:      newRuleType(withBasicStructure),
			ExpectedError: "failed to get rule type",
			DBSetup:       dbf.NewDBMock(withFailedGet),
			TestMethod:    update,
		},
		{
			Name:          "UpdateRuleType rejects attempt to update a rule type from a bundle",
			RuleType:      newRuleType(withBasicStructure, withRuleName(namespacedRuleName)),
			ExpectedError: "attempted to edit a rule type or profile which belongs to a bundle",
			DBSetup:       dbf.NewDBMock(withSuccessfulNamespaceGet),
			TestMethod:    update,
		},
		{
			Name:           "UpdateRuleType rejects attempt to another subscription's rule types",
			RuleType:       newRuleType(withBasicStructure, withRuleName(namespacedRuleName)),
			ExpectedError:  "attempted to edit a rule type or profile which belongs to a bundle",
			DBSetup:        dbf.NewDBMock(withSuccessfulNamespaceGet),
			SubscriptionID: uuid.New(),
			TestMethod:     update,
		},
		{
			Name:           "UpdateSubscriptionRuleType rejects attempt to update a customer rule",
			RuleType:       newRuleType(withBasicStructure),
			ExpectedError:  "attempted to edit a customer rule type or profile with bundle operation",
			DBSetup:        dbf.NewDBMock(withSuccessfulGet),
			SubscriptionID: subscriptionID,
			TestMethod:     update,
		},
		{
			Name:          "UpdateRuleType rejects update with incompatible rule schema",
			RuleType:      newRuleType(withBasicStructure, withIncompatibleDef),
			ExpectedError: ruletypes.ErrRuleTypeInvalid.Error(),
			DBSetup:       dbf.NewDBMock(withSuccessfulGet),
			TestMethod:    update,
		},
		{
			Name:          "UpdateRuleType rejects update with incompatible param schema",
			RuleType:      newRuleType(withBasicStructure, withIncompatibleParams),
			ExpectedError: ruletypes.ErrRuleTypeInvalid.Error(),
			DBSetup:       dbf.NewDBMock(withSuccessfulGet),
			TestMethod:    update,
		},
		{
			Name:          "UpdateRuleType returns error when unable to update rule type in database",
			RuleType:      newRuleType(withBasicStructure),
			ExpectedError: "failed to update rule type",
			DBSetup:       dbf.NewDBMock(withSuccessfulGet, withFailedUpdate),
			TestMethod:    update,
		},
		{
			Name:       "UpdateRuleType successfully updates an existing rule",
			RuleType:   newRuleType(withBasicStructure),
			DBSetup:    dbf.NewDBMock(withHierarchyGet, withSuccessfulGet, withSuccessfulUpdate, withSuccessfulDeleteRuleTypeDataSource),
			TestMethod: update,
		},
		{
			Name:           "UpdateRuleType successfully updates an existing rule with subscription",
			RuleType:       newRuleType(withBasicStructure),
			DBSetup:        dbf.NewDBMock(withHierarchyGet, withSuccessfulNamespaceGet, withSuccessfulUpdate, withSuccessfulDeleteRuleTypeDataSource),
			TestMethod:     update,
			SubscriptionID: subscriptionID,
		},
		{
			Name:           "UpsertRuleType successfully creates a new namespaced rule type",
			RuleType:       newRuleType(withBasicStructure, withRuleName(namespacedRuleName)),
			DBSetup:        dbf.NewDBMock(withHierarchyGet, withNotFoundGet, withSuccessfulNamespaceCreate, withSuccessfulDeleteRuleTypeDataSource),
			SubscriptionID: subscriptionID,
			TestMethod:     upsert,
		},
		{
			Name:           "UpsertRuleType successfully updates an existing rule",
			RuleType:       newRuleType(withBasicStructure, withRuleName(namespacedRuleName)),
			DBSetup:        dbf.NewDBMock(withHierarchyGet, withHierarchyGet, withSuccessfulNamespaceGet, withSuccessfulUpdate, withSuccessfulDeleteRuleTypeDataSource),
			TestMethod:     upsert,
			SubscriptionID: subscriptionID,
		},
		{
			Name:       "CreateRuleType with EvaluationFailureMessage",
			RuleType:   newRuleType(withBasicStructure, withEvaluationFailureMessage(shortFailureMessage)),
			DBSetup:    dbf.NewDBMock(withHierarchyGet, withNotFoundGet, withSuccessfulCreateWithEvaluationFailureMessage, withSuccessfulDeleteRuleTypeDataSource),
			TestMethod: create,
		},
		{
			Name:       "UpdateRuleType with EvaluationFailureMessage",
			RuleType:   newRuleType(withBasicStructure, withEvaluationFailureMessage(shortFailureMessage)),
			DBSetup:    dbf.NewDBMock(withHierarchyGet, withSuccessfulGet, withSuccessfulUpdateWithEvaluationFailureMessage, withSuccessfulDeleteRuleTypeDataSource),
			TestMethod: update,
		},
		{
			Name:       "UpdateRuleType persists updated guidance",
			RuleType:   newRuleType(withBasicStructure, withGuidance(updatedGuidance)),
			DBSetup:    dbf.NewDBMock(withHierarchyGet, withSuccessfulGet, withSuccessfulUpdateForGuidance(updatedGuidance), withSuccessfulDeleteRuleTypeDataSource),
			TestMethod: update,
		},
		{
			Name:       "UpdateRuleType clears guidance when empty",
			RuleType:   newRuleType(withBasicStructure, withGuidance("")),
			DBSetup:    dbf.NewDBMock(withHierarchyGet, withSuccessfulGet, withSuccessfulUpdateForGuidance(""), withSuccessfulDeleteRuleTypeDataSource),
			TestMethod: update,
		},
		{
			Name:       "CreateRuleType with Data Sources",
			RuleType:   newRuleType(withBasicStructure, withDataSources),
			DBSetup:    dbf.NewDBMock(withHierarchyGet, withNotFoundGet, withSuccessfulCreate, withSuccessfulGetDataSourcesByName(1), withSuccessfulDeleteRuleTypeDataSource, withSuccessfulAddRuleTypeDataSourceReference),
			TestMethod: create,
		},
		{
			Name:       "UpdateRuleType with Data Sources",
			RuleType:   newRuleType(withBasicStructure, withDataSources),
			DBSetup:    dbf.NewDBMock(withHierarchyGet, withSuccessfulGet, withSuccessfulUpdate, withSuccessfulGetDataSourcesByName(1), withSuccessfulDeleteRuleTypeDataSource, withSuccessfulAddRuleTypeDataSourceReference),
			TestMethod: update,
		},
		{
			Name:          "CreateRuleType with Data Sources not found",
			RuleType:      newRuleType(withBasicStructure, withDataSources),
			ExpectedError: "data source not found",
			DBSetup:       dbf.NewDBMock(withHierarchyGet, withNotFoundGet, withSuccessfulCreate, withNotFoundGetDataSourcesByName),
			TestMethod:    create,
		},
		{
			Name:          "UpdateRuleType with Data Sources not found",
			RuleType:      newRuleType(withBasicStructure, withDataSources),
			ExpectedError: "data source not found",
			DBSetup:       dbf.NewDBMock(withHierarchyGet, withSuccessfulGet, withSuccessfulUpdate, withNotFoundGetDataSourcesByName),
			TestMethod:    update,
		},
		{
			Name:          "CreateRuleType with Data Sources failed get",
			RuleType:      newRuleType(withBasicStructure, withDataSources),
			ExpectedError: "failed getting data sources",
			DBSetup:       dbf.NewDBMock(withHierarchyGet, withNotFoundGet, withSuccessfulCreate, withFailedGetDataSourcesByName),
			TestMethod:    create,
		},
		{
			Name:          "UpdateRuleType with Data Sources failed get",
			RuleType:      newRuleType(withBasicStructure, withDataSources),
			ExpectedError: "failed getting data sources",
			DBSetup:       dbf.NewDBMock(withHierarchyGet, withSuccessfulGet, withSuccessfulUpdate, withFailedGetDataSourcesByName),
			TestMethod:    update,
		},
		{
			Name:          "CreateRuleType with Data Sources failed delete",
			RuleType:      newRuleType(withBasicStructure, withDataSources),
			ExpectedError: "error deleting references to data source",
			DBSetup:       dbf.NewDBMock(withHierarchyGet, withNotFoundGet, withSuccessfulCreate, withSuccessfulGetDataSourcesByName(1), withFailedDeleteRuleTypeDataSource),
			TestMethod:    create,
		},
		{
			Name:          "UpdateRuleType with Data Sources failed delete",
			RuleType:      newRuleType(withBasicStructure, withDataSources),
			ExpectedError: "error adding references to data source",
			DBSetup:       dbf.NewDBMock(withHierarchyGet, withSuccessfulGet, withSuccessfulUpdate, withSuccessfulGetDataSourcesByName(1), withSuccessfulDeleteRuleTypeDataSource, withFailedAddRuleTypeDataSourceReference),
			TestMethod:    update,
		},
		{
			Name:          "CreateRuleType with Data Sources failed add",
			RuleType:      newRuleType(withBasicStructure, withDataSources),
			ExpectedError: "error adding references to data source",
			DBSetup:       dbf.NewDBMock(withHierarchyGet, withNotFoundGet, withSuccessfulCreate, withSuccessfulGetDataSourcesByName(1), withSuccessfulDeleteRuleTypeDataSource, withFailedAddRuleTypeDataSourceReference),
			TestMethod:    create,
		},
		{
			Name:          "UpdateRuleType with Data Sources failed add",
			RuleType:      newRuleType(withBasicStructure, withDataSources),
			ExpectedError: "error adding references to data source",
			DBSetup:       dbf.NewDBMock(withHierarchyGet, withSuccessfulGet, withSuccessfulUpdate, withSuccessfulGetDataSourcesByName(1), withSuccessfulDeleteRuleTypeDataSource, withFailedAddRuleTypeDataSourceReference),
			TestMethod:    update,
		},
		{
			Name:       "CreateRuleType with Data Sources multiple adds",
			RuleType:   newRuleType(withBasicStructure, withDataSources, withDataSources),
			DBSetup:    dbf.NewDBMock(withHierarchyGet, withNotFoundGet, withSuccessfulCreate, withSuccessfulGetDataSourcesByName(2), withSuccessfulDeleteRuleTypeDataSource, withSuccessfulAddRuleTypeDataSourceReference),
			TestMethod: create,
		},
		{
			Name:       "UpdateRuleType with Data Sources multiple add",
			RuleType:   newRuleType(withBasicStructure, withDataSources, withDataSources),
			DBSetup:    dbf.NewDBMock(withHierarchyGet, withSuccessfulGet, withSuccessfulUpdate, withSuccessfulGetDataSourcesByName(2), withSuccessfulDeleteRuleTypeDataSource, withSuccessfulAddRuleTypeDataSourceReference),
			TestMethod: update,
		},
		{
			Name:     "CreateRuleType accepts Rego V1",
			RuleType: newRuleType(withBasicStructure, withRegoV1),
			DBSetup: dbf.NewDBMock(withHierarchyGet, withNotFoundGet,
				withSuccessfulCreateForRegoVersion("v1"), withSuccessfulDeleteRuleTypeDataSource),
			TestMethod: create,
		},
		{
			Name:     "UpdateRuleType accepts Rego V1",
			RuleType: newRuleType(withBasicStructure, withRegoV1),
			DBSetup: dbf.NewDBMock(withHierarchyGet, withSuccessfulGet,
				withSuccessfulUpdateForRegoVersion("v1"), withSuccessfulDeleteRuleTypeDataSource),
			TestMethod: update,
		},
		{
			Name:     "CreateRuleType accepts Rego V0 during migration",
			RuleType: newRuleType(withBasicStructure, withV0OnlyRego),
			DBSetup: dbf.NewDBMock(withHierarchyGet, withNotFoundGet,
				withSuccessfulCreateForRegoVersion("v0"), withSuccessfulDeleteRuleTypeDataSource),
			TestMethod: create,
		},
		{
			Name:     "UpdateRuleType accepts Rego V0 during migration",
			RuleType: newRuleType(withBasicStructure, withV0OnlyRego),
			DBSetup: dbf.NewDBMock(withHierarchyGet, withSuccessfulGet,
				withSuccessfulUpdateForRegoVersion("v0"), withSuccessfulDeleteRuleTypeDataSource),
			TestMethod: update,
		},
		{
			Name:          "CreateRuleType rejects Rego V0 when refusal is enabled",
			RuleType:      newRuleType(withBasicStructure, withV0OnlyRego),
			ExpectedError: "opa fmt --v0-v1",
			TestMethod:    create,
			FeatureFlags:  map[string]any{string(flags.RegoV1RefuseV0): true},
		},
		{
			Name:          "UpdateRuleType rejects Rego V0 when refusal is enabled",
			RuleType:      newRuleType(withBasicStructure, withV0OnlyRego),
			ExpectedError: "opa fmt --v0-v1",
			TestMethod:    update,
			FeatureFlags:  map[string]any{string(flags.RegoV1RefuseV0): true},
		},
		{
			Name:     "CreateRuleType accepts V1-compatible Rego when refusal is enabled",
			RuleType: newRuleType(withBasicStructure, withRegoCompatibleWithV1),
			DBSetup: dbf.NewDBMock(withHierarchyGet, withNotFoundGet,
				withSuccessfulCreateForRegoVersion("v1"), withSuccessfulDeleteRuleTypeDataSource),
			TestMethod:   create,
			FeatureFlags: map[string]any{string(flags.RegoV1RefuseV0): true},
		},
		{
			Name:     "CreateRuleType without Rego stores default version",
			RuleType: newRuleType(withBasicStructure),
			DBSetup: dbf.NewDBMock(withHierarchyGet, withNotFoundGet,
				withSuccessfulCreateForRegoVersion("v0"), withSuccessfulDeleteRuleTypeDataSource),
			TestMethod: create,
		},
		{
			Name:          "CreateRuleType rejects invalid rego syntax",
			RuleType:      newRuleType(withBasicStructure, withInvalidRego),
			ExpectedError: "rego definition is invalid",
			TestMethod:    create,
		},
		{
			Name:          "UpdateRuleType rejects invalid rego syntax",
			RuleType:      newRuleType(withBasicStructure, withInvalidRego),
			ExpectedError: "rego definition is invalid",
			TestMethod:    update,
		},
		{
			Name:       "CreateRuleType accepts valid provider_traits",
			RuleType:   newRuleType(withBasicStructure, withProviderTraits("git", "github")),
			DBSetup:    dbf.NewDBMock(withHierarchyGet, withNotFoundGet, withSuccessfulCreate, withSuccessfulDeleteRuleTypeDataSource),
			TestMethod: create,
		},
		{
			Name:          "CreateRuleType rejects invalid provider_traits",
			RuleType:      newRuleType(withBasicStructure, withProviderTraits("gihtub")),
			ExpectedError: ruletypes.ErrRuleTypeInvalid.Error(),
			TestMethod:    create,
		},
		{
			Name:       "UpdateRuleType accepts valid provider_traits",
			RuleType:   newRuleType(withBasicStructure, withProviderTraits("git", "github")),
			DBSetup:    dbf.NewDBMock(withHierarchyGet, withSuccessfulGet, withSuccessfulUpdate, withSuccessfulDeleteRuleTypeDataSource),
			TestMethod: update,
		},
		{
			Name:          "UpdateRuleType rejects invalid provider_traits",
			RuleType:      newRuleType(withBasicStructure, withProviderTraits("gihtub")),
			ExpectedError: ruletypes.ErrRuleTypeInvalid.Error(),
			TestMethod:    update,
		},
		{
			Name: "CreateRuleType rejects yq remediation without patterns",
			RuleType: newRuleType(withBasicStructure, withPullRequestRemediation(remediationparams.MethodYQEvaluate, map[string]any{
				"expression": `.on = "workflow_dispatch"`,
			})),
			ExpectedError:       "yq modification requires at least one valid pattern",
			ExpectedUserVisible: true,
			TestMethod:          create,
		},
		{
			Name: "UpdateRuleType rejects yq remediation without patterns",
			RuleType: newRuleType(withBasicStructure, withPullRequestRemediation(remediationparams.MethodYQEvaluate, map[string]any{
				"expression": `.on = "workflow_dispatch"`,
			})),
			ExpectedError:       "yq modification requires at least one valid pattern",
			ExpectedUserVisible: true,
			TestMethod:          update,
		},
		{
			Name: "CreateRuleType rejects invalid yq eval_output template",
			RuleType: newRuleType(withBasicStructure, withPullRequestRemediation(remediationparams.MethodYQEvaluate, map[string]any{
				"expression": `.on = "workflow_dispatch"`,
				"patterns": []any{
					map[string]any{"pattern": "{{ toJson .EvalResultOutput.files", "type": "eval_output"},
				},
			})),
			ExpectedError:       "patterns[0] invalid eval_output template",
			ExpectedUserVisible: true,
			TestMethod:          create,
		},
		{
			Name: "CreateRuleType rejects invalid yq expression template",
			RuleType: newRuleType(withBasicStructure, withPullRequestRemediation(remediationparams.MethodYQEvaluate, map[string]any{
				"expression": `.on = {{ .Params.trigger`,
				"patterns": []any{
					map[string]any{"pattern": ".github/workflows/*.yml", "type": "glob"},
				},
			})),
			ExpectedError:       "invalid expression template",
			ExpectedUserVisible: true,
			TestMethod:          create,
		},
		{
			Name: "CreateRuleType rejects delete remediation with empty patterns",
			RuleType: newRuleType(withBasicStructure, withPullRequestRemediation(remediationparams.MethodDelete, map[string]any{
				"patterns": []any{},
			})),
			ExpectedError:       "delete modification requires at least one valid pattern",
			ExpectedUserVisible: true,
			TestMethod:          create,
		},
		{
			Name: "CreateRuleType accepts valid yq remediation",
			RuleType: newRuleType(withBasicStructure, withPullRequestRemediation(remediationparams.MethodYQEvaluate, map[string]any{
				"expression": `.on = "workflow_dispatch"`,
				"patterns": []any{
					map[string]any{"pattern": ".github/workflows/*.yml", "type": "glob"},
					map[string]any{"pattern": "{{ toJson .EvalResultOutput.files }}", "type": "eval_output"},
				},
			})),
			DBSetup:    dbf.NewDBMock(withHierarchyGet, withNotFoundGet, withSuccessfulCreate, withSuccessfulDeleteRuleTypeDataSource),
			TestMethod: create,
		},
		{
			Name: "UpdateRuleType accepts valid delete remediation",
			RuleType: newRuleType(withBasicStructure, withPullRequestRemediation(remediationparams.MethodDelete, map[string]any{
				"patterns": []any{
					map[string]any{"pattern": ".github/workflows/*.yml", "type": "glob"},
				},
			})),
			DBSetup:    dbf.NewDBMock(withHierarchyGet, withSuccessfulGet, withSuccessfulUpdate, withSuccessfulDeleteRuleTypeDataSource),
			TestMethod: update,
		},
		{
			Name: "CreateRuleType rejects pull_request remediation on artifacts",
			RuleType: newRuleType(withBasicStructure, withInEntity(pb.ArtifactEntity),
				withPullRequestRemediation(remediationparams.MethodContent, nil)),
			ExpectedError:       "pull_request remediation only supports repository entities, got artifact",
			ExpectedUserVisible: true,
			TestMethod:          create,
		},
		{
			Name:                "UpdateRuleType rejects issue remediation on pull requests",
			RuleType:            newRuleType(withBasicStructure, withInEntity(pb.PullRequestEntity), withIssueRemediation),
			ExpectedError:       "issue remediation only supports repository entities, got pull_request",
			ExpectedUserVisible: true,
			TestMethod:          update,
		},
		{
			Name: "CreateRuleType rejects gh_branch_protection remediation on pull requests",
			RuleType: newRuleType(withBasicStructure, withInEntity(pb.PullRequestEntity),
				withGhBranchProtectionRemediation),
			ExpectedError:       "gh_branch_protection remediation only supports repository entities, got pull_request",
			ExpectedUserVisible: true,
			TestMethod:          create,
		},
		{
			Name:       "CreateRuleType accepts issue remediation on repositories",
			RuleType:   newRuleType(withBasicStructure, withIssueRemediation),
			DBSetup:    dbf.NewDBMock(withHierarchyGet, withNotFoundGet, withSuccessfulCreate, withSuccessfulDeleteRuleTypeDataSource),
			TestMethod: create,
		},
		{
			Name:       "CreateRuleType accepts rest remediation on artifacts",
			RuleType:   newRuleType(withBasicStructure, withInEntity(pb.ArtifactEntity), withRestRemediation),
			DBSetup:    dbf.NewDBMock(withHierarchyGet, withNotFoundGet, withSuccessfulCreate, withSuccessfulDeleteRuleTypeDataSource),
			TestMethod: create,
		},
		{
			Name: "CreateRuleType rejects gh_branch_protection with invalid static JSON patch",
			RuleType: func() *pb.RuleType {
				rt := newRuleType(withBasicStructure)
				rt.Def.Remediate = &pb.RuleType_Definition_Remediate{
					Type: "gh_branch_protection",
					GhBranchProtection: &pb.RuleType_Definition_Remediate_GhBranchProtectionType{
						Patch: `{"enforce_admins": true`,
					},
				}
				return rt
			}(),
			ExpectedError: "patch is not valid JSON",
			TestMethod:    create,
		},
		{
			Name: "CreateRuleType rejects gh_branch_protection with non-object JSON patch",
			RuleType: func() *pb.RuleType {
				rt := newRuleType(withBasicStructure)
				rt.Def.Remediate = &pb.RuleType_Definition_Remediate{
					Type: "gh_branch_protection",
					GhBranchProtection: &pb.RuleType_Definition_Remediate_GhBranchProtectionType{
						Patch: `["not-an-object"]`,
					},
				}
				return rt
			}(),
			ExpectedError: "patch must be a JSON object",
			TestMethod:    create,
		},
		{
			Name: "CreateRuleType rejects pull_request content with path traversal",
			RuleType: func() *pb.RuleType {
				rt := newRuleType(withBasicStructure)
				rt.Def.Remediate = &pb.RuleType_Definition_Remediate{
					Type: "pull_request",
					PullRequest: &pb.RuleType_Definition_Remediate_PullRequestRemediation{
						Method: "minder.content",
						Title:  "Fix file",
						Body:   "Fix",
						Contents: []*pb.RuleType_Definition_Remediate_PullRequestRemediation_Content{
							{Path: "../outside.yml", Content: "foo: bar"},
						},
					},
				}
				return rt
			}(),
			ExpectedError: "must be relative to the repository",
			TestMethod:    create,
		},
		{
			Name: "CreateRuleType accepts pull_request content with leading dot-slash path",
			RuleType: func() *pb.RuleType {
				rt := newRuleType(withBasicStructure)
				rt.Def.Remediate = &pb.RuleType_Definition_Remediate{
					Type: "pull_request",
					PullRequest: &pb.RuleType_Definition_Remediate_PullRequestRemediation{
						Method: "minder.content",
						Title:  "Fix file",
						Body:   "Fix",
						Contents: []*pb.RuleType_Definition_Remediate_PullRequestRemediation_Content{
							{Path: "./.github/dependabot.yml", Content: "foo: bar"},
						},
					},
				}
				return rt
			}(),
			DBSetup:    dbf.NewDBMock(withHierarchyGet, withNotFoundGet, withSuccessfulCreate, withSuccessfulDeleteRuleTypeDataSource),
			TestMethod: create,
		},
		{
			Name:                "CreateRuleType rejects an unknown severity value",
			RuleType:            newRuleType(withBasicStructure, withSeverity(pb.Severity_Value(99))),
			ExpectedError:       "invalid severity value 99",
			ExpectedUserVisible: true,
			DBSetup:             dbf.NewDBMock(),
			TestMethod:          create,
		},
		{
			Name:                "CreateRuleType rejects a data source listed under two aliases",
			RuleType:            newRuleType(withBasicStructure, withDataSourceRefs("osv:first", "osv:second")),
			ExpectedError:       `data source "osv" is listed more than once`,
			ExpectedUserVisible: true,
			DBSetup:             dbf.NewDBMock(),
			TestMethod:          create,
		},
		{
			Name:                "UpdateRuleType rejects an unknown severity value",
			RuleType:            newRuleType(withBasicStructure, withSeverity(pb.Severity_Value(99))),
			ExpectedError:       "invalid severity value 99",
			ExpectedUserVisible: true,
			DBSetup:             dbf.NewDBMock(),
			TestMethod:          update,
		},
		{
			Name:                "UpdateRuleType rejects a data source listed under two aliases",
			RuleType:            newRuleType(withBasicStructure, withDataSourceRefs("osv:first", "osv:second")),
			ExpectedError:       `data source "osv" is listed more than once`,
			ExpectedUserVisible: true,
			DBSetup:             dbf.NewDBMock(),
			TestMethod:          update,
		},
		{
			Name:     "CreateRuleType accepts two different data sources",
			RuleType: newRuleType(withBasicStructure, withDataSourceRefs("osv:first", "ghapi:second")),
			DBSetup: dbf.NewDBMock(withHierarchyGet, withNotFoundGet, withSuccessfulCreate,
				withSuccessfulGetDataSourcesByName(1), withSuccessfulGetDataSourcesByName(1),
				withSuccessfulDeleteRuleTypeDataSource,
				withSuccessfulAddRuleTypeDataSourceReference, withSuccessfulAddRuleTypeDataSourceReference),
			TestMethod: create,
		},
	}

	for _, scenario := range scenarios {
		t.Run(scenario.Name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			ctx := context.Background()

			var store db.Store
			if scenario.DBSetup != nil {
				store = scenario.DBSetup(ctrl)
			}

			var featureFlags flags.Interface
			if scenario.FeatureFlags != nil {
				featureFlags = &flags.FakeClient{Data: scenario.FeatureFlags}
			}

			var err error
			var res *pb.RuleType
			svc := ruletypes.NewRuleTypeService(featureFlags)
			switch scenario.TestMethod {
			case create:
				res, err = svc.CreateRuleType(
					ctx,
					projectID,
					scenario.SubscriptionID,
					scenario.RuleType,
					store,
				)
			case update:
				res, err = svc.UpdateRuleType(
					ctx,
					projectID,
					scenario.SubscriptionID,
					scenario.RuleType,
					store,
				)
			case upsert:
				err = svc.UpsertRuleType(
					ctx,
					projectID,
					scenario.SubscriptionID,
					scenario.RuleType,
					store,
				)
			default:
				t.Fatal("unexpected method value")
			}

			if scenario.ExpectedError == "" {
				// due to the presence of autogenerated UUIDs and timestamps,
				// limit our assertions to the subset we deliberately set
				require.NoError(t, err)
				if scenario.TestMethod != upsert {
					require.Equal(t, scenario.RuleType.Id, res.Id)
					require.Equal(t, scenario.RuleType.Description, res.Description)
					require.Equal(t, scenario.RuleType.Guidance, res.Guidance)
					require.Equal(t, scenario.RuleType.Name, res.Name)
					// By default this should be the name
					require.Equal(t, scenario.RuleType.Name, res.DisplayName)
					require.Equal(t, scenario.RuleType.Severity.Value, res.Severity.Value)
					require.Equal(t, scenario.RuleType.ShortFailureMessage, res.ShortFailureMessage)
				}
			} else {
				require.Nil(t, res)
				require.ErrorContains(t, err, scenario.ExpectedError)

				if scenario.ExpectedUserVisible {
					niceErr, ok := errors.AsType[*util.NiceStatus](err)
					require.True(t, ok)
					require.Equal(t, codes.InvalidArgument, niceErr.Code)
					require.Contains(t, niceErr.Details, scenario.ExpectedError)
				}
			}
		})
	}
}

type method int

const (
	create method = iota
	update
	upsert
	ruleName            = "rule_type"
	namespacedRuleName  = "namespace/rule_type"
	description         = "this is my awesome rule"
	updatedGuidance     = "Follow these updated remediation steps."
	shortFailureMessage = "Custom failure message"
)

var (
	ruleTypeID                          = uuid.New()
	projectID                           = uuid.New()
	subscriptionID                      = uuid.New()
	errDefault                          = errors.New("oh no")
	oldRuleType                         = newDBRuleType("low", uuid.Nil, "")
	namespacedOldRuleType               = newDBRuleType("low", subscriptionID, "")
	expectation                         = newDBRuleType("high", uuid.Nil, "")
	namespacedExpectation               = newDBRuleType("high", subscriptionID, "")
	expectationEvaluationFailureMessage = newDBRuleType("high", uuid.Nil, shortFailureMessage)
	incompatibleSchema                  = &structpb.Struct{
		Fields: map[string]*structpb.Value{
			"required": {
				Kind: &structpb.Value_StringValue{
					StringValue: "foobar",
				},
			},
		},
	}
)

func newRuleType(opts ...func(*pb.RuleType)) *pb.RuleType {
	ruleType := &pb.RuleType{}
	for _, opt := range opts {
		opt(ruleType)
	}
	return ruleType
}

func withBasicStructure(ruleType *pb.RuleType) {
	ruleType.Id = ptr.Ptr(ruleTypeID.String())
	ruleType.Name = ruleName
	ruleType.Description = description
	ruleType.Def = &pb.RuleType_Definition{
		InEntity:   string(pb.RepositoryEntity),
		RuleSchema: &structpb.Struct{},
		// The bunch of tests don't set these payloads, but the
		// validators require a known ingest/eval type, so we use
		// minimal valid rest/jq definitions here. The jq eval (rather
		// than rego) also keeps rego version detection at "v0", which
		// most test expectations rely on.
		Ingest: &pb.RuleType_Definition_Ingest{
			Type: pb.IngestTypeRest,
			Rest: &pb.RestType{
				Endpoint: "https://example.com/api",
			},
		},
		Eval: &pb.RuleType_Definition_Eval{
			Type: "jq",
			Jq: []*pb.RuleType_Definition_Eval_JQComparison{
				{
					Ingested: &pb.RuleType_Definition_Eval_JQComparison_Operator{
						Def: ".",
					},
					Profile: &pb.RuleType_Definition_Eval_JQComparison_Operator{
						Def: ".",
					},
				},
			},
		},
	}
	ruleType.Severity = &pb.Severity{Value: pb.Severity_VALUE_HIGH}
}

func withDataSources(ruleType *pb.RuleType) {
	datasources := []*pb.DataSourceReference{
		{
			// We just need a random string
			Name: fmt.Sprintf("foo-%s", uuid.New().String()),
		},
	}
	ruleType.Def.Eval.DataSources = datasources
}

func withSeverity(value pb.Severity_Value) func(ruleType *pb.RuleType) {
	return func(ruleType *pb.RuleType) {
		ruleType.Severity = &pb.Severity{Value: value}
	}
}

// withDataSourceRefs adds data source references given as "name:alias".
func withDataSourceRefs(refs ...string) func(ruleType *pb.RuleType) {
	return func(ruleType *pb.RuleType) {
		for _, ref := range refs {
			name, alias, _ := strings.Cut(ref, ":")
			ruleType.Def.Eval.DataSources = append(ruleType.Def.Eval.DataSources,
				&pb.DataSourceReference{Name: name, Alias: alias})
		}
	}
}

func withEvalType(evalType string) func(ruleType *pb.RuleType) {
	return func(ruleType *pb.RuleType) {
		ruleType.Def.Eval.Type = evalType
	}
}

func withEvaluationFailureMessage(message string) func(ruleType *pb.RuleType) {
	return func(ruleType *pb.RuleType) {
		ruleType.ShortFailureMessage = message
	}
}

func withGuidance(guidance string) func(ruleType *pb.RuleType) {
	return func(ruleType *pb.RuleType) {
		ruleType.Guidance = guidance
	}
}

func withRuleName(name string) func(ruleType *pb.RuleType) {
	return func(ruleType *pb.RuleType) {
		ruleType.Name = name
	}
}

func withProviderTraits(traits ...string) func(ruleType *pb.RuleType) {
	return func(ruleType *pb.RuleType) {
		ruleType.Def.ProviderTraits = traits
	}
}

func withIncompatibleDef(ruleType *pb.RuleType) {
	ruleType.Def.RuleSchema = incompatibleSchema
}

func withIncompatibleParams(ruleType *pb.RuleType) {
	ruleType.Def.ParamSchema = incompatibleSchema
}

func withPullRequestRemediation(method string, params map[string]any) func(*pb.RuleType) {
	return func(ruleType *pb.RuleType) {
		var paramsStruct *structpb.Struct
		if params != nil {
			var err error
			paramsStruct, err = structpb.NewStruct(params)
			if err != nil {
				panic(err)
			}
		}

		ruleType.Def.Remediate = &pb.RuleType_Definition_Remediate{
			Type: "pull_request",
			PullRequest: &pb.RuleType_Definition_Remediate_PullRequestRemediation{
				Title:  "Fix issue",
				Body:   "This pull request fixes the issue.",
				Method: method,
				Params: paramsStruct,
			},
		}
	}
}

func withInEntity(entity pb.EntityType) func(*pb.RuleType) {
	return func(ruleType *pb.RuleType) {
		ruleType.Def.InEntity = string(entity)
	}
}

func withIssueRemediation(ruleType *pb.RuleType) {
	ruleType.Def.Remediate = &pb.RuleType_Definition_Remediate{
		Type: "issue",
		Issue: &pb.RuleType_Definition_Remediate_IssueRemediation{
			Title: "Fix issue",
			Body:  "This issue tracks the fix.",
		},
	}
}

func withGhBranchProtectionRemediation(ruleType *pb.RuleType) {
	ruleType.Def.Remediate = &pb.RuleType_Definition_Remediate{
		Type: "gh_branch_protection",
		GhBranchProtection: &pb.RuleType_Definition_Remediate_GhBranchProtectionType{
			Patch: `{"enforce_admins": true}`,
		},
	}
}

func withRestRemediation(ruleType *pb.RuleType) {
	ruleType.Def.Remediate = &pb.RuleType_Definition_Remediate{
		Type: "rest",
		Rest: &pb.RestType{Endpoint: "https://example.com/api"},
	}
}

// withV0OnlyRego uses legacy partial-set syntax, which is invalid under Rego V1.
func withV0OnlyRego(ruleType *pb.RuleType) {
	ruleType.Def.Eval = &pb.RuleType_Definition_Eval{
		Type: "rego",
		Rego: &pb.RuleType_Definition_Eval_Rego{
			Type: "deny",
			Def:  "package minder\n\ndenies[msg] {\n    msg := \"something bad\"\n}\n",
		},
	}
}

func withRegoV1(ruleType *pb.RuleType) {
	ruleType.Def.Eval = &pb.RuleType_Definition_Eval{
		Type: "rego",
		Rego: &pb.RuleType_Definition_Eval_Rego{
			Type: "deny",
			Def:  "package minder\n\nimport rego.v1\n\nviolations contains msg if {\n    msg := \"something bad\"\n}\n",
		},
	}
}

// withRegoCompatibleWithV1 is valid under the V1 parser without requiring
// syntax that is exclusive to either dialect.
func withRegoCompatibleWithV1(ruleType *pb.RuleType) {
	ruleType.Def.Eval = &pb.RuleType_Definition_Eval{
		Type: "rego",
		Rego: &pb.RuleType_Definition_Eval_Rego{
			Type: "deny-by-default",
			Def:  "package minder\n\ndefault allow := false\n",
		},
	}
}

// withInvalidRego sets a Rego definition with a syntax error that is
// invalid in Rego V1.
func withInvalidRego(ruleType *pb.RuleType) {
	ruleType.Def.Eval = &pb.RuleType_Definition_Eval{
		Type: "rego",
		Rego: &pb.RuleType_Definition_Eval_Rego{
			Type: "deny",
			Def:  "package minder\n\nallow {",
		},
	}
}

func withHierarchyGet(mock dbf.DBMock) {
	mock.EXPECT().
		GetParentProjects(gomock.Any(), gomock.Any()).
		Return([]uuid.UUID{uuid.New()}, nil)
}

func withSuccessfulGet(mock dbf.DBMock) {
	mock.EXPECT().
		GetRuleTypeByName(gomock.Any(), gomock.Any()).
		Return(oldRuleType, nil)
}

func withSuccessfulNamespaceGet(mock dbf.DBMock) {
	mock.EXPECT().
		GetRuleTypeByName(gomock.Any(), gomock.Any()).
		Return(namespacedOldRuleType, nil).
		MaxTimes(2)
}

func withSuccessfulCreateWithEvaluationFailureMessage(mock dbf.DBMock) {
	mock.EXPECT().
		CreateRuleType(gomock.Any(), gomock.Any()).
		Return(expectationEvaluationFailureMessage, nil)
}

func withSuccessfulUpdateWithEvaluationFailureMessage(mock dbf.DBMock) {
	mock.EXPECT().
		UpdateRuleType(gomock.Any(), gomock.Any()).
		Return(expectationEvaluationFailureMessage, nil)
}

func withNotFoundGet(mock dbf.DBMock) {
	mock.EXPECT().
		GetRuleTypeByName(gomock.Any(), gomock.Any()).
		Return(db.RuleType{}, sql.ErrNoRows)
}

func withFailedGet(mock dbf.DBMock) {
	mock.EXPECT().
		GetRuleTypeByName(gomock.Any(), gomock.Any()).
		Return(db.RuleType{}, errDefault)
}

func withSuccessfulCreate(mock dbf.DBMock) {
	mock.EXPECT().
		CreateRuleType(gomock.Any(), gomock.Any()).
		Return(expectation, nil)
}

func withSuccessfulCreateForRegoVersion(version string) func(dbf.DBMock) {
	return func(mock dbf.DBMock) {
		mock.EXPECT().
			CreateRuleType(gomock.Any(), regoVersionMatcher{version: version}).
			Return(expectation, nil)
	}
}

func withSuccessfulNamespaceCreate(mock dbf.DBMock) {
	mock.EXPECT().
		CreateRuleType(gomock.Any(), gomock.Any()).
		Return(namespacedExpectation, nil)
}

func withFailedCreate(mock dbf.DBMock) {
	mock.EXPECT().
		CreateRuleType(gomock.Any(), gomock.Any()).
		Return(db.RuleType{}, errDefault)
}

func withSuccessfulUpdate(mock dbf.DBMock) {
	mock.EXPECT().
		UpdateRuleType(gomock.Any(), gomock.Any()).
		Return(expectation, nil)
}

func withSuccessfulUpdateForRegoVersion(version string) func(dbf.DBMock) {
	return func(mock dbf.DBMock) {
		mock.EXPECT().
			UpdateRuleType(gomock.Any(), regoVersionMatcher{version: version}).
			Return(expectation, nil)
	}
}

func withSuccessfulUpdateForGuidance(guidance string) func(dbf.DBMock) {
	return func(mock dbf.DBMock) {
		expected := expectation
		expected.Guidance = guidance
		mock.EXPECT().
			UpdateRuleType(gomock.Any(), guidanceMatcher{guidance: guidance}).
			Return(expected, nil)
	}
}

func withFailedUpdate(mock dbf.DBMock) {
	mock.EXPECT().
		UpdateRuleType(gomock.Any(), gomock.Any()).
		Return(db.RuleType{}, errDefault)
}

func withSuccessfulGetDataSourcesByName(times int) func(dbf.DBMock) {
	return func(mock dbf.DBMock) {
		call := mock.EXPECT().
			GetDataSourceByName(gomock.Any(), gomock.Any())
		for i := 0; i < times; i++ {
			call = call.Return(db.DataSource{Name: fmt.Sprintf("foo-%d", i)}, nil)
		}
	}
}

func withNotFoundGetDataSourcesByName(mock dbf.DBMock) {
	mock.EXPECT().
		GetDataSourceByName(gomock.Any(), gomock.Any()).
		Return(db.DataSource{}, sql.ErrNoRows)
}

func withFailedGetDataSourcesByName(mock dbf.DBMock) {
	mock.EXPECT().
		GetDataSourceByName(gomock.Any(), gomock.Any()).
		Return(db.DataSource{}, errDefault)
}

func withSuccessfulDeleteRuleTypeDataSource(mock dbf.DBMock) {
	mock.EXPECT().
		DeleteRuleTypeDataSource(gomock.Any(), gomock.Any()).
		Return(nil)
}

func withFailedDeleteRuleTypeDataSource(mock dbf.DBMock) {
	mock.EXPECT().
		DeleteRuleTypeDataSource(gomock.Any(), gomock.Any()).
		Return(errDefault)
}

func withSuccessfulAddRuleTypeDataSourceReference(mock dbf.DBMock) {
	mock.EXPECT().
		AddRuleTypeDataSourceReference(gomock.Any(), gomock.Any()).
		Return(db.RuleTypeDataSource{}, nil)
}

func withFailedAddRuleTypeDataSourceReference(mock dbf.DBMock) {
	mock.EXPECT().
		AddRuleTypeDataSourceReference(gomock.Any(), gomock.Any()).
		Return(db.RuleTypeDataSource{}, errDefault)
}

type regoVersionMatcher struct {
	version string
}

func (m regoVersionMatcher) Matches(value any) bool {
	switch params := value.(type) {
	case db.CreateRuleTypeParams:
		return params.RegoVersion == m.version
	case db.UpdateRuleTypeParams:
		return params.RegoVersion == m.version
	default:
		return false
	}
}

func (m regoVersionMatcher) String() string {
	return fmt.Sprintf("has RegoVersion %q", m.version)
}

type guidanceMatcher struct {
	guidance string
}

func (m guidanceMatcher) Matches(value any) bool {
	params, ok := value.(db.UpdateRuleTypeParams)
	return ok && params.Guidance == m.guidance
}

func (m guidanceMatcher) String() string {
	return fmt.Sprintf("has Guidance %q", m.guidance)
}

func newDBRuleType(severity db.Severity, subscriptionID uuid.UUID, failureMessage string) db.RuleType {
	name := ruleName
	if subscriptionID != uuid.Nil {
		name = namespacedRuleName
	}
	if failureMessage == "" {
		failureMessage = fmt.Sprintf("Rule %s evaluation failed", name)
	}
	return db.RuleType{
		ID:                  ruleTypeID,
		Name:                name,
		Definition:          []byte(`{}`),
		SeverityValue:       severity,
		Description:         description,
		SubscriptionID:      uuid.NullUUID{Valid: subscriptionID != uuid.Nil, UUID: subscriptionID},
		ShortFailureMessage: failureMessage,
	}
}
