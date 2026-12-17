// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package gh_branch_protect provides the github branch protection remediation engine
package gh_branch_protect

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/go-github/v63/github"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/mindersec/minder/internal/engine/interfaces"
	mock_ghclient "github.com/mindersec/minder/internal/providers/github/mock"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/profiles/models"
)

const (
	reviewCountPatch = `{"required_pull_request_reviews":{"required_approving_review_count":{{ .Profile.required_approving_review_count }}}}`

	repoOwner = "stacklok"
	repoName  = "minder"
)

var TestActionTypeValid interfaces.ActionType = "remediate-test"

type protectionRequestMatcher struct {
	exp *github.ProtectionRequest
}

func (m *protectionRequestMatcher) Matches(x interface{}) bool {
	req, ok := x.(*github.ProtectionRequest)
	if !ok {
		return false
	}

	if m.exp.AllowForcePushes != nil {
		if req.AllowForcePushes == nil {
			return false
		}

		if *req.AllowForcePushes != *m.exp.AllowForcePushes {
			return false
		}
	}

	if m.exp.RequiredStatusChecks != nil {
		if req.RequiredStatusChecks == nil {
			return false
		}

		if req.RequiredStatusChecks.Strict != m.exp.RequiredStatusChecks.Strict {
			return false
		}

		if (req.RequiredStatusChecks.Contexts == nil) != (m.exp.RequiredStatusChecks.Contexts == nil) {
			return false
		}

		if (req.RequiredStatusChecks.Checks == nil) != (m.exp.RequiredStatusChecks.Checks == nil) {
			return false
		}

		if len(req.GetRequiredStatusChecks().GetContexts()) != len(m.exp.GetRequiredStatusChecks().GetContexts()) {
			return false
		}

		for i, c := range req.GetRequiredStatusChecks().GetContexts() {
			if c != m.exp.GetRequiredStatusChecks().GetContexts()[i] {
				return false
			}
		}

		if len(req.GetRequiredStatusChecks().GetChecks()) != len(m.exp.GetRequiredStatusChecks().GetChecks()) {
			return false
		}

		for i, c := range req.GetRequiredStatusChecks().GetChecks() {
			if c.Context != m.exp.GetRequiredStatusChecks().GetChecks()[i].Context ||
				*c.AppID != *m.exp.GetRequiredStatusChecks().GetChecks()[i].AppID {
				return false
			}
		}
	}

	if (req.RequiredPullRequestReviews == nil) != (m.exp.RequiredPullRequestReviews == nil) {
		return false
	}
	if req.RequiredPullRequestReviews != nil &&
		req.RequiredPullRequestReviews.RequiredApprovingReviewCount != m.exp.RequiredPullRequestReviews.RequiredApprovingReviewCount {
		return false
	}

	return req.AllowDeletions == m.exp.AllowDeletions
}

func (m *protectionRequestMatcher) String() string {
	return fmt.Sprintf("is equivalent to proto %+v", m.exp)
}

func eqProtectionRequest(exp *github.ProtectionRequest) gomock.Matcher {
	return &protectionRequestMatcher{exp}
}

func TestBranchProtectionRemediate(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	t.Cleanup(func() {
		ctrl.Finish()
	})

	type remediateArgs struct {
		remAction models.ActionOpt
		ent       protoreflect.ProtoMessage
		pol       map[string]any
		params    map[string]any
	}

	type newBranchProtectionRemediateArgs struct {
		ghp        *pb.RuleType_Definition_Remediate_GhBranchProtectionType
		actionType interfaces.ActionType
	}

	tests := []struct {
		name        string
		newRemArgs  *newBranchProtectionRemediateArgs
		remArgs     *remediateArgs
		mockSetup   func(*mock_ghclient.MockGitHub)
		wantErr     bool
		wantInitErr bool
	}{
		{
			name: "invalid action type",
			newRemArgs: &newBranchProtectionRemediateArgs{
				ghp: &pb.RuleType_Definition_Remediate_GhBranchProtectionType{
					Patch: reviewCountPatch,
				},
				actionType: "",
			},
			mockSetup: func(_ *mock_ghclient.MockGitHub) {
			},
			remArgs: &remediateArgs{
				remAction: models.ActionOptOn,
				ent: &pb.Repository{
					Owner: repoOwner,
					Name:  repoName,
				},
				pol: map[string]any{
					"required_approving_review_count": 2,
				},
				params: map[string]any{
					"branch": "main",
				},
			},
			wantInitErr: true,
		},
		{
			name: "No protection was in place",
			newRemArgs: &newBranchProtectionRemediateArgs{
				ghp: &pb.RuleType_Definition_Remediate_GhBranchProtectionType{
					Patch: reviewCountPatch,
				},
				actionType: TestActionTypeValid,
			},
			remArgs: &remediateArgs{
				remAction: models.ActionOptOn,
				ent: &pb.Repository{
					Owner: repoOwner,
					Name:  repoName,
				},
				pol: map[string]any{
					"required_approving_review_count": 2,
				},
				params: map[string]any{
					"branch": "main",
				},
			},
			mockSetup: func(mockGitHub *mock_ghclient.MockGitHub) {
				mockGitHub.EXPECT().
					GetBranchProtection(gomock.Any(), repoOwner, repoName, "main").
					Return(nil, github.ErrBranchNotProtected)
				mockGitHub.EXPECT().
					UpdateBranchProtection(gomock.Any(), repoOwner, repoName, "main",
						// nested pointers to structs confuse gmock
						eqProtectionRequest(
							&github.ProtectionRequest{
								RequiredPullRequestReviews: &github.PullRequestReviewsEnforcementRequest{
									RequiredApprovingReviewCount: 2,
								},
							},
						),
					).
					Return(nil)
			},
		},
		{
			name: "No branch parameter required",
			newRemArgs: &newBranchProtectionRemediateArgs{
				ghp: &pb.RuleType_Definition_Remediate_GhBranchProtectionType{
					Patch: reviewCountPatch,
				},
				actionType: TestActionTypeValid,
			},
			remArgs: &remediateArgs{
				remAction: models.ActionOptOn,
				ent: &pb.Repository{
					Owner:         repoOwner,
					Name:          repoName,
					DefaultBranch: "main",
				},
				pol: map[string]any{
					"required_approving_review_count": 2,
				},
			},
			mockSetup: func(mockGitHub *mock_ghclient.MockGitHub) {
				mockGitHub.EXPECT().
					GetBranchProtection(gomock.Any(), repoOwner, repoName, "main").
					Return(nil, github.ErrBranchNotProtected)
				mockGitHub.EXPECT().
					UpdateBranchProtection(gomock.Any(), repoOwner, repoName, "main",
						// nested pointers to structs confuse gmock
						eqProtectionRequest(
							&github.ProtectionRequest{
								RequiredPullRequestReviews: &github.PullRequestReviewsEnforcementRequest{
									RequiredApprovingReviewCount: 2,
								},
							},
						),
					).
					Return(nil)
			},
		},
		{
			name: "Some protection was in place, remediator merges the patch",
			newRemArgs: &newBranchProtectionRemediateArgs{
				ghp: &pb.RuleType_Definition_Remediate_GhBranchProtectionType{
					Patch: reviewCountPatch,
				},
				actionType: TestActionTypeValid,
			},
			remArgs: &remediateArgs{
				remAction: models.ActionOptOn,
				ent: &pb.Repository{
					Owner: repoOwner,
					Name:  repoName,
				},
				pol: map[string]any{
					"required_approving_review_count": 2,
				},
				params: map[string]any{
					"branch": "main",
				},
			},
			mockSetup: func(mockGitHub *mock_ghclient.MockGitHub) {
				mockGitHub.EXPECT().
					GetBranchProtection(gomock.Any(), repoOwner, repoName, "main").
					Return(
						&github.Protection{
							RequiredPullRequestReviews: &github.PullRequestReviewsEnforcement{
								RequiredApprovingReviewCount: 1,
							},
							AllowForcePushes: &github.AllowForcePushes{Enabled: true},
							RequiredStatusChecks: &github.RequiredStatusChecks{
								Contexts: &[]string{"ci"},
								Checks: &[]*github.RequiredStatusCheck{
									{
										Context: "ci",
										AppID:   github.Int64(1234),
									},
								},
							},
						},
						nil)

				mockGitHub.EXPECT().
					UpdateBranchProtection(gomock.Any(), repoOwner, repoName, "main",
						// nested pointers to structs confuse gmock
						eqProtectionRequest(
							&github.ProtectionRequest{
								RequiredPullRequestReviews: &github.PullRequestReviewsEnforcementRequest{
									RequiredApprovingReviewCount: 2,
								},
								AllowForcePushes: github.Bool(true),
								RequiredStatusChecks: &github.RequiredStatusChecks{
									Checks: &[]*github.RequiredStatusCheck{
										{
											Context: "ci",
											AppID:   github.Int64(1234),
										},
									},
								},
							},
						),
					).
					Return(nil)
			},
		},
		{
			name: "Empty non-nil Contexts is cleared when Checks is present",
			newRemArgs: &newBranchProtectionRemediateArgs{
				ghp: &pb.RuleType_Definition_Remediate_GhBranchProtectionType{
					Patch: reviewCountPatch,
				},
				actionType: TestActionTypeValid,
			},
			remArgs: &remediateArgs{
				remAction: models.ActionOptOn,
				ent: &pb.Repository{
					Owner: repoOwner,
					Name:  repoName,
				},
				pol: map[string]any{
					"required_approving_review_count": 2,
				},
				params: map[string]any{
					"branch": "main",
				},
			},
			mockSetup: func(mockGitHub *mock_ghclient.MockGitHub) {
				mockGitHub.EXPECT().
					GetBranchProtection(gomock.Any(), repoOwner, repoName, "main").
					Return(
						&github.Protection{
							RequiredPullRequestReviews: &github.PullRequestReviewsEnforcement{
								RequiredApprovingReviewCount: 1,
							},
							RequiredStatusChecks: &github.RequiredStatusChecks{
								Strict:   true,
								Contexts: &[]string{},
								Checks:   &[]*github.RequiredStatusCheck{},
							},
						},
						nil)

				mockGitHub.EXPECT().
					UpdateBranchProtection(gomock.Any(), repoOwner, repoName, "main",
						eqProtectionRequest(
							&github.ProtectionRequest{
								RequiredPullRequestReviews: &github.PullRequestReviewsEnforcementRequest{
									RequiredApprovingReviewCount: 2,
								},
								RequiredStatusChecks: &github.RequiredStatusChecks{
									Strict: true,
									Checks: &[]*github.RequiredStatusCheck{},
								},
							},
						),
					).
					Return(nil)
			},
		},
		{
			name: "Patch setting Checks clears existing Contexts",
			newRemArgs: &newBranchProtectionRemediateArgs{
				ghp: &pb.RuleType_Definition_Remediate_GhBranchProtectionType{
					Patch: `{"required_status_checks": {"checks": [{"context": "build", "app_id": -1}]}}`,
				},
				actionType: TestActionTypeValid,
			},
			remArgs: &remediateArgs{
				remAction: models.ActionOptOn,
				ent: &pb.Repository{
					Owner: repoOwner,
					Name:  repoName,
				},
				params: map[string]any{
					"branch": "main",
				},
			},
			mockSetup: func(mockGitHub *mock_ghclient.MockGitHub) {
				mockGitHub.EXPECT().
					GetBranchProtection(gomock.Any(), repoOwner, repoName, "main").
					Return(
						&github.Protection{
							RequiredStatusChecks: &github.RequiredStatusChecks{
								Strict:   true,
								Contexts: &[]string{"ci/test"},
							},
						},
						nil)

				mockGitHub.EXPECT().
					UpdateBranchProtection(gomock.Any(), repoOwner, repoName, "main",
						eqProtectionRequest(
							&github.ProtectionRequest{
								RequiredStatusChecks: &github.RequiredStatusChecks{
									Strict: true,
									Checks: &[]*github.RequiredStatusCheck{
										{
											Context: "build",
											AppID:   github.Int64(-1),
										},
									},
								},
							},
						),
					).
					Return(nil)
			},
		},
		{
			name: "Patch setting Contexts clears existing Checks",
			newRemArgs: &newBranchProtectionRemediateArgs{
				ghp: &pb.RuleType_Definition_Remediate_GhBranchProtectionType{
					Patch: `{"required_status_checks": {"contexts": ["ci/test"]}}`,
				},
				actionType: TestActionTypeValid,
			},
			remArgs: &remediateArgs{
				remAction: models.ActionOptOn,
				ent: &pb.Repository{
					Owner: repoOwner,
					Name:  repoName,
				},
				params: map[string]any{
					"branch": "main",
				},
			},
			mockSetup: func(mockGitHub *mock_ghclient.MockGitHub) {
				mockGitHub.EXPECT().
					GetBranchProtection(gomock.Any(), repoOwner, repoName, "main").
					Return(
						&github.Protection{
							RequiredStatusChecks: &github.RequiredStatusChecks{
								Strict: true,
								Checks: &[]*github.RequiredStatusCheck{
									{
										Context: "build",
										AppID:   github.Int64(1234),
									},
								},
							},
						},
						nil)

				mockGitHub.EXPECT().
					UpdateBranchProtection(gomock.Any(), repoOwner, repoName, "main",
						eqProtectionRequest(
							&github.ProtectionRequest{
								RequiredStatusChecks: &github.RequiredStatusChecks{
									Strict:   true,
									Contexts: &[]string{"ci/test"},
								},
							},
						),
					).
					Return(nil)
			},
		},
		{
			name: "Patch setting both Checks and Contexts prefers Checks",
			newRemArgs: &newBranchProtectionRemediateArgs{
				ghp: &pb.RuleType_Definition_Remediate_GhBranchProtectionType{
					Patch: `{"required_status_checks": {"contexts": ["ci/test"], "checks": []}}`,
				},
				actionType: TestActionTypeValid,
			},
			remArgs: &remediateArgs{
				remAction: models.ActionOptOn,
				ent: &pb.Repository{
					Owner: repoOwner,
					Name:  repoName,
				},
				params: map[string]any{
					"branch": "main",
				},
			},
			mockSetup: func(mockGitHub *mock_ghclient.MockGitHub) {
				mockGitHub.EXPECT().
					GetBranchProtection(gomock.Any(), repoOwner, repoName, "main").
					Return(&github.Protection{}, nil)

				mockGitHub.EXPECT().
					UpdateBranchProtection(gomock.Any(), repoOwner, repoName, "main",
						eqProtectionRequest(
							&github.ProtectionRequest{
								RequiredStatusChecks: &github.RequiredStatusChecks{
									Checks: &[]*github.RequiredStatusCheck{},
								},
							},
						),
					).
					Return(nil)
			},
		},
		{
			name: "Patch updating Strict keeps existing Contexts",
			newRemArgs: &newBranchProtectionRemediateArgs{
				ghp: &pb.RuleType_Definition_Remediate_GhBranchProtectionType{
					Patch: `{"required_status_checks": {"strict": true}}`,
				},
				actionType: TestActionTypeValid,
			},
			remArgs: &remediateArgs{
				remAction: models.ActionOptOn,
				ent: &pb.Repository{
					Owner: repoOwner,
					Name:  repoName,
				},
				params: map[string]any{
					"branch": "main",
				},
			},
			mockSetup: func(mockGitHub *mock_ghclient.MockGitHub) {
				mockGitHub.EXPECT().
					GetBranchProtection(gomock.Any(), repoOwner, repoName, "main").
					Return(
						&github.Protection{
							RequiredStatusChecks: &github.RequiredStatusChecks{
								Strict:   false,
								Contexts: &[]string{"ci/test"},
							},
						},
						nil)

				mockGitHub.EXPECT().
					UpdateBranchProtection(gomock.Any(), repoOwner, repoName, "main",
						eqProtectionRequest(
							&github.ProtectionRequest{
								RequiredStatusChecks: &github.RequiredStatusChecks{
									Strict:   true,
									Contexts: &[]string{"ci/test"},
								},
							},
						),
					).
					Return(nil)
			},
		},
	}

	for _, tt := range tests {

		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			mockClient := mock_ghclient.NewMockGitHub(ctrl)

			// The mock implements provifv1.GitHub, so it can be passed
			// to the constructor directly.
			engine, err := NewGhBranchProtectRemediator(
				tt.newRemArgs.actionType, tt.newRemArgs.ghp, mockClient, tt.remArgs.remAction)
			if tt.wantInitErr {
				require.Error(t, err, "expected error")
				return
			}

			require.NoError(t, err, "unexpected error creating remediate engine")
			require.NotNil(t, engine, "expected non-nil remediate engine")

			tt.mockSetup(mockClient)

			evalParams := &interfaces.EvalStatusParams{
				Rule: &models.RuleInstance{
					Def:    tt.remArgs.pol,
					Params: tt.remArgs.params,
				},
			}

			retMeta, err := engine.Do(context.Background(), interfaces.ActionCmdOn, tt.remArgs.ent, evalParams, nil)
			if tt.wantErr {
				require.Error(t, err, "expected error")
				require.Nil(t, retMeta, "expected nil metadata")
				return
			}

			require.NoError(t, err, "unexpected error running remediate engine")
		})
	}
}

func TestBranchRestrictionResponseToRequest(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		res  *github.BranchRestrictions
		want *github.BranchRestrictionsRequest
	}{
		{
			name: "no restrictions",
			res:  nil,
			want: nil,
		},
		{
			name: "users, teams and apps keep their own lists",
			res: &github.BranchRestrictions{
				Users: []*github.User{{Login: github.String("octocat")}},
				Teams: []*github.Team{{Slug: github.String("release-team")}},
				Apps:  []*github.App{{Slug: github.String("renovate")}},
			},
			want: &github.BranchRestrictionsRequest{
				Users: []string{"octocat"},
				Teams: []string{"release-team"},
				Apps:  []string{"renovate"},
			},
		},
		{
			name: "apps only",
			res: &github.BranchRestrictions{
				Apps: []*github.App{{Slug: github.String("renovate")}},
			},
			want: &github.BranchRestrictionsRequest{
				Users: []string{},
				Teams: []string{},
				Apps:  []string{"renovate"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, branchRestrictionResponseToRequest(tt.res))
		})
	}
}
