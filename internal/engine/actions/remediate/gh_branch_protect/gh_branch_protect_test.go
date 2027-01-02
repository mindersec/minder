// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package gh_branch_protect provides the github branch protection remediation engine
package gh_branch_protect

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/google/go-github/v63/github"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/mindersec/minder/internal/engine/interfaces"
	"github.com/mindersec/minder/internal/providers/credentials"
	mindergh "github.com/mindersec/minder/internal/providers/github"
	"github.com/mindersec/minder/internal/providers/github/clients"
	mock_ghclient "github.com/mindersec/minder/internal/providers/github/mock"
	"github.com/mindersec/minder/internal/providers/github/properties"
	"github.com/mindersec/minder/internal/providers/ratecache"
	"github.com/mindersec/minder/internal/providers/telemetry"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	engerrors "github.com/mindersec/minder/pkg/engine/errors"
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

// A patch template that fails to render should say it was the patch template.
func TestBranchProtectionSkippedDetails(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name   string
		branch string
		reason string
	}{
		{
			name:   "no configured or default branch",
			reason: "No branch was configured and the repository has no default branch.",
		},
		{
			name:   "configured branch not found",
			branch: "release",
			reason: `Branch "release" was not found.`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			client := mock_ghclient.NewMockGitHub(gomock.NewController(t))
			if tt.branch != "" {
				client.EXPECT().GetBranchProtection(gomock.Any(), repoOwner, repoName, tt.branch).
					Return(nil, mindergh.ErrBranchNotFound)
			}
			rem, err := NewGhBranchProtectRemediator(TestActionTypeValid,
				&pb.RuleType_Definition_Remediate_GhBranchProtectionType{Patch: reviewCountPatch},
				client, models.ActionOptOn)
			require.NoError(t, err)

			_, err = rem.Do(t.Context(), interfaces.ActionCmdOn,
				&pb.Repository{Owner: repoOwner, Name: repoName},
				&interfaces.EvalStatusParams{Rule: &models.RuleInstance{
					Params: map[string]any{"branch": tt.branch},
				}}, nil)
			require.ErrorIs(t, err, engerrors.ErrActionSkipped)
			var details *engerrors.ActionDetailsError
			require.ErrorAs(t, err, &details)
			require.Equal(t, tt.reason, details.Reason)
		})
	}
}

func TestBranchProtectionPatchTemplateError(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	mockClient := mock_ghclient.NewMockGitHub(ctrl)
	mockClient.EXPECT().
		GetBranchProtection(gomock.Any(), repoOwner, repoName, "main").
		Return(nil, github.ErrBranchNotProtected)

	engine, err := NewGhBranchProtectRemediator(TestActionTypeValid,
		&pb.RuleType_Definition_Remediate_GhBranchProtectionType{
			Patch: `{"required_pull_request_reviews":{"required_approving_review_count":{{ .Profile.missing }}}}`,
		}, mockClient, models.ActionOptOn)
	require.NoError(t, err)

	_, err = engine.Do(context.Background(), interfaces.ActionCmdOn,
		&pb.Repository{Owner: repoOwner, Name: repoName},
		&interfaces.EvalStatusParams{Rule: &models.RuleInstance{
			Def:    map[string]any{},
			Params: map[string]any{"branch": "main"},
		}}, nil)
	require.ErrorContains(t, err, "cannot execute patch template")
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

func TestBranchProtectionDryRunMatchesRealRequest(t *testing.T) {
	t.Parallel()

	var gotMethod, gotEscapedPath, gotAccept, gotContentType, gotBody string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotEscapedPath = r.URL.EscapedPath()
		gotAccept = r.Header.Get("Accept")
		gotContentType = r.Header.Get("Content-Type")
		b, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		gotBody = strings.TrimRight(string(b), "\r\n")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	baseURL, err := url.Parse(srv.URL + "/api/v3/")
	require.NoError(t, err)
	ghClient, err := clients.NewRestClient(
		nil,
		nil,
		nil,
		&ratecache.NoopRestClientCache{},
		credentials.NewGitHubTokenCredential("token"),
		clients.NewGitHubClientFactory(telemetry.NewNoopMetrics()),
		properties.NewPropertyFetcherFactory(),
		"",
	)
	require.NoError(t, err)
	ghClient.TestAccessToClient().BaseURL = baseURL

	preq := &github.ProtectionRequest{
		EnforceAdmins: true,
		RequiredStatusChecks: &github.RequiredStatusChecks{
			Strict: true,
			Checks: &[]*github.RequiredStatusCheck{
				{Context: "ci<test>&prod"},
			},
		},
	}

	// Real run via go-github RepositoriesService.UpdateBranchProtection.
	require.NoError(t, ghClient.UpdateBranchProtection(context.Background(), repoOwner, repoName, "feature/x", preq))

	// Dry run via GhBranchProtectRemediator.
	rem, err := NewGhBranchProtectRemediator(
		TestActionTypeValid,
		&pb.RuleType_Definition_Remediate_GhBranchProtectionType{Patch: reviewCountPatch},
		ghClient,
		models.ActionOptDryRun,
	)
	require.NoError(t, err)

	curlCmd, err := rem.renderDryRunCurl(context.Background(), repoOwner, repoName, "feature/x", preq)
	require.NoError(t, err)

	assert.Equal(t, "/api/v3/repos/stacklok/minder/branches/feature%2Fx/protection", gotEscapedPath)
	assert.Contains(t, curlCmd, "curl -L -X "+gotMethod+" \\")
	assert.Contains(t, curlCmd, "'"+srv.URL+gotEscapedPath+"'")
	assert.Contains(t, curlCmd, "-H 'Accept: "+gotAccept+"'")
	assert.Contains(t, curlCmd, "-H 'Content-Type: "+gotContentType+"'")
	assert.Contains(t, curlCmd, "-d '"+gotBody+"'")
	// Verify SetEscapeHTML(false) preserved literal <, >, & instead of \u003c / \u0026.
	assert.Contains(t, gotBody, "ci<test>&prod")
	assert.Contains(t, curlCmd, "ci<test>&prod")
}

func TestBranchProtectionDryRunDoNeverSendsPut(t *testing.T) {
	t.Parallel()

	var getCount, putCount int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			getCount++
			assert.Equal(t, "/api/v3/repos/stacklok/minder/branches/feature%2Fx/protection", r.URL.EscapedPath())
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"Branch not protected"}`))
		case http.MethodPut:
			putCount++
			assert.Fail(t, "dry run must not send PUT request")
			w.WriteHeader(http.StatusInternalServerError)
		default:
			assert.Failf(t, "unexpected HTTP method", "got %s", r.Method)
		}
	}))
	defer srv.Close()

	baseURL, err := url.Parse(srv.URL + "/api/v3/")
	require.NoError(t, err)
	ghClient, err := clients.NewRestClient(
		nil,
		nil,
		nil,
		&ratecache.NoopRestClientCache{},
		credentials.NewGitHubTokenCredential("token"),
		clients.NewGitHubClientFactory(telemetry.NewNoopMetrics()),
		properties.NewPropertyFetcherFactory(),
		"",
	)
	require.NoError(t, err)
	ghClient.TestAccessToClient().BaseURL = baseURL

	rem, err := NewGhBranchProtectRemediator(
		TestActionTypeValid,
		&pb.RuleType_Definition_Remediate_GhBranchProtectionType{Patch: reviewCountPatch},
		ghClient,
		models.ActionOptDryRun,
	)
	require.NoError(t, err)

	evalParams := &interfaces.EvalStatusParams{
		Rule: &models.RuleInstance{
			Def:    map[string]any{"required_approving_review_count": 2},
			Params: map[string]any{"branch": "feature/x"},
		},
	}

	meta, err := rem.Do(
		context.Background(),
		interfaces.ActionCmdOn,
		&pb.Repository{Owner: repoOwner, Name: repoName},
		evalParams,
		nil,
	)
	require.NoError(t, err)
	require.Nil(t, meta)
	assert.Equal(t, 1, getCount)
	assert.Equal(t, 0, putCount)
}
