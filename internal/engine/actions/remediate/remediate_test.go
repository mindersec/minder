// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package remediate_test provides tests for the remediate package.
package remediate_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/protobuf/proto"

	"github.com/mindersec/minder/internal/engine/actions/alert/pull_request_comment"
	"github.com/mindersec/minder/internal/engine/actions/remediate"
	"github.com/mindersec/minder/internal/engine/actions/remediate/gh_branch_protect"
	"github.com/mindersec/minder/internal/engine/actions/remediate/issue"
	"github.com/mindersec/minder/internal/engine/actions/remediate/noop"
	"github.com/mindersec/minder/internal/engine/actions/remediate/pull_request"
	"github.com/mindersec/minder/internal/engine/actions/remediate/rest"
	engif "github.com/mindersec/minder/internal/engine/interfaces"
	"github.com/mindersec/minder/internal/providers/credentials"
	"github.com/mindersec/minder/internal/providers/telemetry"
	"github.com/mindersec/minder/internal/providers/testproviders"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/profiles/models"
	provifv1 "github.com/mindersec/minder/pkg/providers/v1"
	mockprovifv1 "github.com/mindersec/minder/pkg/providers/v1/mock"
)

var (
	simpleBodyTemplate = "{\"foo\": \"bar\"}"
)

func TestNewRuleRemediator(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		ruleType  *pb.RuleType
		wantError bool
		wantType  engif.Action
		provider  func() (provifv1.Provider, error)
	}{
		{
			name: "Test Noop Remediate",
			ruleType: &pb.RuleType{
				Def: &pb.RuleType_Definition{}, // No remediate field set
			},
			wantError: false, // Expecting a NoopRemediate instance (or whichever condition you check for)
			wantType:  &noop.Remediator{},
		},
		{
			name: "Test REST Remediate",
			ruleType: &pb.RuleType{
				Def: &pb.RuleType_Definition{
					Remediate: &pb.RuleType_Definition_Remediate{
						Type: rest.RemediateType,
						Rest: &pb.RestType{
							Method:   "POST",
							Endpoint: "{{.Profile.endpoint}}",
							Body:     &simpleBodyTemplate,
						},
					},
				},
			},
			provider:  HTTPProvider,
			wantError: false, // Expecting a NoopRemediate instance (or whichever condition you check for)
			wantType:  &rest.Remediator{},
		},
		{
			name: "Test REST Remediate with wrong provider type",
			ruleType: &pb.RuleType{
				Def: &pb.RuleType_Definition{
					Remediate: &pb.RuleType_Definition_Remediate{
						Type: rest.RemediateType,
						Rest: &pb.RestType{
							Method:   "POST",
							Endpoint: "{{.Profile.endpoint}}",
							Body:     &simpleBodyTemplate,
						},
					},
				},
			},
			provider:  GitProvider,
			wantError: true,
		},
		{
			name: "Test Rest Remediate Without Config",
			ruleType: &pb.RuleType{
				Def: &pb.RuleType_Definition{
					Remediate: &pb.RuleType_Definition_Remediate{
						Type: rest.RemediateType,
					},
				},
			},
			provider:  HTTPProvider,
			wantError: true,
		},
		{
			name: "Test made up remediator",
			ruleType: &pb.RuleType{
				Def: &pb.RuleType_Definition{
					Remediate: &pb.RuleType_Definition_Remediate{
						Type: "madeup",
					},
				},
			},
			wantError: true,
		},
		// ... Add more test cases as needed
	}

	for _, tt := range tests {

		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var err error
			var provider provifv1.Provider
			if tt.provider != nil {
				provider, err = tt.provider()
				require.NoError(t, err)
			}
			result, err := remediate.NewRuleRemediator(
				tt.ruleType, provider, models.ActionOptOn)
			if tt.wantError {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)
			assert.IsType(t, tt.wantType, result) // Or whichever condition you check for
		})
	}
}

func TestNewRuleRemediatorProviderTraits(t *testing.T) {
	t.Parallel()

	gitOnly := func(_ *gomock.Controller) provifv1.Provider {
		return testproviders.NewGitProvider(credentials.NewEmptyCredential())
	}
	gitHub := func(ctrl *gomock.Controller) provifv1.Provider {
		return mockprovifv1.NewMockGitHub(ctrl)
	}
	issuePublisher := func(ctrl *gomock.Controller) provifv1.Provider {
		return mockprovifv1.NewMockIssuePublisher(ctrl)
	}
	reviewPublisher := func(ctrl *gomock.Controller) provifv1.Provider {
		return mockprovifv1.NewMockReviewPublisher(ctrl)
	}

	branchProtection := &pb.RuleType_Definition_Remediate{
		Type: gh_branch_protect.RemediateType,
		GhBranchProtection: &pb.RuleType_Definition_Remediate_GhBranchProtectionType{
			Patch: `{"enforce_admins": true}`,
		},
	}
	pullRequest := &pb.RuleType_Definition_Remediate{
		Type: pull_request.RemediateType,
		PullRequest: &pb.RuleType_Definition_Remediate_PullRequestRemediation{
			Title: "Fix the rule",
			Body:  "This pull request fixes the rule.",
		},
	}
	issueRem := &pb.RuleType_Definition_Remediate{
		Type: issue.RemediateType,
		Issue: &pb.RuleType_Definition_Remediate_IssueRemediation{
			Title: "Fix the rule",
			Body:  "This issue tracks the fix.",
		},
	}
	prComment := &pb.RuleType_Definition_Remediate{
		Type: pull_request_comment.AlertType,
		PullRequestComment: &pb.RuleType_Definition_Alert_AlertTypePRComment{
			ReviewMessage: "Please fix this",
		},
	}

	tests := []struct {
		name      string
		remediate *pb.RuleType_Definition_Remediate
		provider  func(*gomock.Controller) provifv1.Provider
		// wantType is the type of the built remediator; unused when an error is expected
		wantType        engif.Action
		wantErrContains string
		wantUnsupported bool
	}{
		{
			name:            "branch protection on a plain git provider is rejected",
			remediate:       branchProtection,
			provider:        gitOnly,
			wantErrContains: "provider is not a GitHub provider",
			wantUnsupported: true,
		},
		{
			name:            "branch protection without its configuration is rejected",
			remediate:       &pb.RuleType_Definition_Remediate{Type: gh_branch_protect.RemediateType},
			provider:        gitHub,
			wantErrContains: "missing gh_branch_protection configuration",
		},
		{
			name:      "branch protection on GitHub provider builds a branch protection remediator",
			remediate: branchProtection,
			provider:  gitHub,
			wantType:  &gh_branch_protect.GhBranchProtectRemediator{},
		},
		{
			name:            "pull request on a plain git provider is rejected",
			remediate:       pullRequest,
			provider:        gitOnly,
			wantErrContains: "provider is not a GitHub provider",
			wantUnsupported: true,
		},
		{
			name:            "pull request without its configuration is rejected",
			remediate:       &pb.RuleType_Definition_Remediate{Type: pull_request.RemediateType},
			provider:        gitHub,
			wantErrContains: "missing pull request configuration",
		},
		{
			name:      "pull request on GitHub provider builds a pull request remediator",
			remediate: pullRequest,
			provider:  gitHub,
			wantType:  &pull_request.Remediator{},
		},
		{
			name:            "issue on provider that cannot publish issues is rejected",
			remediate:       issueRem,
			provider:        gitOnly,
			wantErrContains: "provider does not implement issue trait",
			wantUnsupported: true,
		},
		{
			name:            "issue without its configuration is rejected",
			remediate:       &pb.RuleType_Definition_Remediate{Type: issue.RemediateType},
			provider:        issuePublisher,
			wantErrContains: "missing issue configuration",
		},
		{
			name:      "issue on issue publisher builds an issue remediator",
			remediate: issueRem,
			provider:  issuePublisher,
			wantType:  &issue.Remediator{},
		},
		{
			name:            "pull request comment on provider that cannot publish reviews is rejected",
			remediate:       prComment,
			provider:        gitOnly,
			wantErrContains: "provider does not implement pull_request_comment trait",
			wantUnsupported: true,
		},
		{
			name:            "pull request comment without its configuration is rejected",
			remediate:       &pb.RuleType_Definition_Remediate{Type: pull_request_comment.AlertType},
			provider:        reviewPublisher,
			wantErrContains: "missing pull_request_comment configuration",
		},
		{
			name:      "pull request comment on review publisher builds a pull request comment action",
			remediate: prComment,
			provider:  reviewPublisher,
			wantType:  &pull_request_comment.Alert{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// No expectations: building a remediator must not call the provider.
			ctrl := gomock.NewController(t)

			ruleType := &pb.RuleType{
				Name: "rule_type_1",
				Def:  &pb.RuleType_Definition{Remediate: tt.remediate},
			}

			result, err := remediate.NewRuleRemediator(ruleType, tt.provider(ctrl), models.ActionOptDryRun)
			if tt.wantErrContains != "" {
				require.ErrorContains(t, err, tt.wantErrContains)
				if tt.wantUnsupported {
					require.ErrorIs(t, err, engif.ErrActionUnsupportedByProvider)
				} else {
					require.NotErrorIs(t, err, engif.ErrActionUnsupportedByProvider)
				}
				require.Nil(t, result)
				return
			}

			require.NoError(t, err)
			require.IsType(t, tt.wantType, result)
			require.Equal(t, remediate.ActionType, result.Class())
			require.Equal(t, models.ActionOptDryRun, result.GetOnOffState())
		})
	}
}

func HTTPProvider() (provifv1.Provider, error) {
	cfg := pb.RESTProviderConfig{BaseUrl: proto.String("https://api.github.com/")}
	return testproviders.NewRESTProvider(
		&cfg,
		telemetry.NewNoopMetrics(),
		credentials.NewGitHubTokenCredential("token"),
	)
}

func GitProvider() (provifv1.Provider, error) {
	return testproviders.NewGitProvider(credentials.NewEmptyCredential()), nil
}
