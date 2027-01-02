// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package vulncheck

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/go-github/v63/github"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/mindersec/minder/internal/engine/eval/pr_actions"
	"github.com/mindersec/minder/internal/engine/eval/templates"
	pbinternal "github.com/mindersec/minder/internal/proto"
	mock_ghclient "github.com/mindersec/minder/internal/providers/github/mock"
	evalerrors "github.com/mindersec/minder/pkg/engine/errors"
	"github.com/mindersec/minder/pkg/engine/v1/interfaces"
)

func TestEvaluationDetailRendering(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		msg     string
		msgArgs []any
		tmpl    string
		args    any
		error   string
		details string
	}{
		// vulncheck template
		{
			name:    "vulncheck template",
			msg:     "this is the message",
			tmpl:    templates.VulncheckTemplate,
			args:    map[string]any{"packages": []string{"boto3", "urllib3", "python-oauth2"}},
			error:   "evaluation failure: this is the message",
			details: "Vulnerable packages found:\n* boto3\n* urllib3\n* python-oauth2\n",
		},
	}

	for _, tt := range tests {

		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := evalerrors.NewDetailedErrEvaluationFailed(
				tt.tmpl,
				tt.args,
				tt.msg,
				tt.msgArgs...,
			)

			require.Equal(t, tt.error, err.Error())
			evalErr, ok := err.(*evalerrors.EvaluationError)
			require.True(t, ok)
			require.Equal(t, tt.details, evalErr.Details())
		})
	}
}

func TestEvalEmptyDeps(t *testing.T) {
	t.Parallel()

	pr := &pbinternal.PullRequest{
		Url:       "https://api.github.com/repos/jakubtestorg/bad-npm/pulls/43",
		CommitSha: commitSHA,
		Number:    43,
		RepoOwner: "jakubtestorg",
		RepoName:  "bad-npm",
		AuthorId:  githubSubmitterID,
	}

	priorCommentWithReview, err := render(minderTemplateMagicCommentName, statusBodyMagicComment, magicCommentInfo{
		ContentSha: anotherCommitSha,
		ReviewID:   minderReviewID,
	})
	require.NoError(t, err)

	priorCommentNoReview, err := render(minderTemplateMagicCommentName, statusBodyMagicComment, magicCommentInfo{
		ContentSha: anotherCommitSha,
		ReviewID:   0,
	})
	require.NoError(t, err)

	tests := []struct {
		name      string
		pol       map[string]any
		setupMock func(mockClient *mock_ghclient.MockGitHub)
	}{
		{
			name: "review mode dismisses stale review and updates prior status comment",
			pol: map[string]any{
				"action": pr_actions.ActionReviewPr,
			},
			setupMock: func(mockClient *mock_ghclient.MockGitHub) {
				mockClient.EXPECT().GetUserId(gomock.Any()).Return(int64(githubMinderID), nil)
				mockClient.EXPECT().
					ListIssueComments(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), gomock.Any()).
					Return([]*github.IssueComment{{
						ID:   github.Int64(12345),
						User: &github.User{ID: github.Int64(githubMinderID)},
						Body: github.String(priorCommentWithReview),
					}}, nil)
				mockClient.EXPECT().
					DismissReview(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), int64(minderReviewID),
						&github.PullRequestReviewDismissalRequest{
							Message: github.String(reviewBodyDismissCommentText),
						})
				mockClient.EXPECT().
					UpdateIssueComment(gomock.Any(), pr.RepoOwner, pr.RepoName, int64(12345), gomock.Any()).
					Return(nil)
			},
		},
		{
			name: "review mode skips creating comment when no prior status comment exists",
			pol: map[string]any{
				"action": pr_actions.ActionReviewPr,
			},
			setupMock: func(mockClient *mock_ghclient.MockGitHub) {
				mockClient.EXPECT().GetUserId(gomock.Any()).Return(int64(githubMinderID), nil)
				mockClient.EXPECT().
					ListIssueComments(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), gomock.Any()).
					Return([]*github.IssueComment{}, nil)
			},
		},
		{
			name: "comment mode updates prior status comment",
			pol: map[string]any{
				"action": pr_actions.ActionComment,
			},
			setupMock: func(mockClient *mock_ghclient.MockGitHub) {
				mockClient.EXPECT().GetUserId(gomock.Any()).Return(int64(githubMinderID), nil)
				mockClient.EXPECT().
					ListIssueComments(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), gomock.Any()).
					Return([]*github.IssueComment{{
						ID:   github.Int64(12345),
						User: &github.User{ID: github.Int64(githubMinderID)},
						Body: github.String(priorCommentNoReview),
					}}, nil)
				mockClient.EXPECT().
					UpdateIssueComment(gomock.Any(), pr.RepoOwner, pr.RepoName, int64(12345), gomock.Any()).
					Return(nil)
			},
		},
		{
			name: "commit_status mode does not set commit status when no prior comment exists",
			pol: map[string]any{
				"action": pr_actions.ActionCommitStatus,
			},
			setupMock: func(mockClient *mock_ghclient.MockGitHub) {
				mockClient.EXPECT().GetUserId(gomock.Any()).Return(int64(githubMinderID), nil)
				mockClient.EXPECT().
					ListIssueComments(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), gomock.Any()).
					Return([]*github.IssueComment{}, nil)
			},
		},
		{
			name: "commit_status mode updates prior comment without setting commit status",
			pol: map[string]any{
				"action": pr_actions.ActionCommitStatus,
			},
			setupMock: func(mockClient *mock_ghclient.MockGitHub) {
				mockClient.EXPECT().GetUserId(gomock.Any()).Return(int64(githubMinderID), nil)
				mockClient.EXPECT().
					ListIssueComments(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), gomock.Any()).
					Return([]*github.IssueComment{{
						ID:   github.Int64(12345),
						User: &github.User{ID: github.Int64(githubMinderID)},
						Body: github.String(priorCommentNoReview),
					}}, nil)
				mockClient.EXPECT().
					UpdateIssueComment(gomock.Any(), pr.RepoOwner, pr.RepoName, int64(12345), gomock.Any()).
					Return(nil)
			},
		},
		{
			name: "summary mode does not post empty comment",
			pol: map[string]any{
				"action": pr_actions.ActionSummary,
			},
			setupMock: func(_ *mock_ghclient.MockGitHub) {},
		},
		{
			name: "profile_only mode is a no-op",
			pol: map[string]any{
				"action": pr_actions.ActionProfileOnly,
			},
			setupMock: func(_ *mock_ghclient.MockGitHub) {},
		},
		{
			name: "nil policy defaults to review mode without panicking",
			pol:  nil,
			setupMock: func(mockClient *mock_ghclient.MockGitHub) {
				mockClient.EXPECT().GetUserId(gomock.Any()).Return(int64(githubMinderID), nil)
				mockClient.EXPECT().
					ListIssueComments(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), gomock.Any()).
					Return([]*github.IssueComment{}, nil)
			},
		},
		{
			name: "review mode still passes when GetUserId fails",
			pol: map[string]any{
				"action": pr_actions.ActionReviewPr,
			},
			setupMock: func(mockClient *mock_ghclient.MockGitHub) {
				mockClient.EXPECT().GetUserId(gomock.Any()).Return(int64(0), errors.New("github unavailable"))
			},
		},
		{
			name: "review mode still passes when ListIssueComments fails",
			pol: map[string]any{
				"action": pr_actions.ActionReviewPr,
			},
			setupMock: func(mockClient *mock_ghclient.MockGitHub) {
				mockClient.EXPECT().GetUserId(gomock.Any()).Return(int64(githubMinderID), nil)
				mockClient.EXPECT().
					ListIssueComments(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), gomock.Any()).
					Return(nil, errors.New("list comments failed"))
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			t.Cleanup(ctrl.Finish)

			mockClient := mock_ghclient.NewMockGitHub(ctrl)
			tt.setupMock(mockClient)

			eval, err := NewVulncheckEvaluator(mockClient)
			require.NoError(t, err)

			ingested := &interfaces.Ingested{
				Object: &pbinternal.PrDependencies{
					Pr:   pr,
					Deps: nil,
				},
			}

			res, err := eval.Eval(context.Background(), tt.pol, nil, nil, ingested)
			require.NoError(t, err)
			require.Equal(t, &interfaces.EvaluationResult{}, res)
		})
	}
}

func TestEvalClearThenSubmitVulnerableDepSameCommit(t *testing.T) {
	t.Parallel()

	pr := &pbinternal.PullRequest{
		Url:       "https://api.github.com/repos/jakubtestorg/bad-npm/pulls/43",
		CommitSha: commitSHA,
		Number:    43,
		RepoOwner: "jakubtestorg",
		RepoName:  "bad-npm",
		AuthorId:  githubSubmitterID,
	}

	priorCommentWithReview, err := render(minderTemplateMagicCommentName, statusBodyMagicComment, magicCommentInfo{
		ContentSha: anotherCommitSha,
		ReviewID:   minderReviewID,
	})
	require.NoError(t, err)

	mux := http.NewServeMux()
	mux.HandleFunc("POST /osv", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"vulns": [{
				"id": "GHSA-test-1234",
				"affected": [{
					"ranges": [{
						"type": "SEMVER",
						"events": [{"introduced": "0"}, {"fixed": "0.6.0"}]
					}]
				}]
			}]
		}`))
	})
	mux.HandleFunc("GET /pkg/mongodb/0.6.0", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"name": "mongodb",
			"version": "0.6.0",
			"dist": {
				"integrity": "sha512-test",
				"tarball": "https://registry.npmjs.org/mongodb/-/mongodb-0.6.0.tgz"
			}
		}`))
	})
	mux.HandleFunc("GET /patch", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("+    \"mongodb\": {\n+      \"version\": \"0.5.0\",\n"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	mockClient := mock_ghclient.NewMockGitHub(ctrl)

	eval, err := NewVulncheckEvaluator(mockClient)
	require.NoError(t, err)

	// Pass 1: another ecosystem rule evaluates on commitSHA with no dependencies and clears
	// the stale review from anotherCommitSha.
	var clearedCommentBody string
	mockClient.EXPECT().GetUserId(gomock.Any()).Return(int64(githubMinderID), nil)
	mockClient.EXPECT().
		ListIssueComments(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), gomock.Any()).
		Return([]*github.IssueComment{{
			ID:   github.Int64(12345),
			User: &github.User{ID: github.Int64(githubMinderID)},
			Body: github.String(priorCommentWithReview),
		}}, nil)
	mockClient.EXPECT().
		DismissReview(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), int64(minderReviewID),
			&github.PullRequestReviewDismissalRequest{
				Message: github.String(reviewBodyDismissCommentText),
			})
	mockClient.EXPECT().
		UpdateIssueComment(gomock.Any(), pr.RepoOwner, pr.RepoName, int64(12345), gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, _ int64, body string) error {
			clearedCommentBody = body
			return nil
		})

	clearPol := map[string]any{"action": pr_actions.ActionReviewPr}
	res, err := eval.Eval(context.Background(), clearPol, nil, nil, &interfaces.Ingested{
		Object: &pbinternal.PrDependencies{Pr: pr},
	})
	require.NoError(t, err)
	require.Equal(t, &interfaces.EvaluationResult{}, res)

	clearedMeta, err := extractContentShaAndReviewID(clearedCommentBody)
	require.NoError(t, err)
	require.NotEqual(t, commitSHA, clearedMeta.ContentSha)
	require.Zero(t, clearedMeta.ReviewID)

	// Pass 2: an npm rule evaluates on the same commitSHA with a vulnerable dependency and
	// must still submit a REQUEST_CHANGES review.
	const newReviewID int64 = 555666
	var finalCommentBody string
	mockClient.EXPECT().GetUserId(gomock.Any()).Return(int64(githubMinderID), nil)
	mockClient.EXPECT().
		NewRequest("GET", srv.URL+"/patch", nil).
		Return(http.NewRequest("GET", srv.URL+"/patch", nil))
	mockClient.EXPECT().
		Do(gomock.Any(), gomock.Any()).
		Return(&http.Response{
			StatusCode: http.StatusOK,
			Body:       npmLockPatchBody("mongodb", "0.5.0"),
		}, nil)
	mockClient.EXPECT().
		ListIssueComments(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), gomock.Any()).
		Return([]*github.IssueComment{{
			ID:   github.Int64(12345),
			User: &github.User{ID: github.Int64(githubMinderID)},
			Body: github.String(clearedCommentBody),
		}}, nil)
	mockClient.EXPECT().
		CreateReview(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, _ int, rev *github.PullRequestReviewRequest) (*github.PullRequestReview, error) {
			require.Equal(t, commitSHA, rev.GetCommitID())
			require.Equal(t, "REQUEST_CHANGES", rev.GetEvent())
			return &github.PullRequestReview{ID: github.Int64(newReviewID)}, nil
		})
	mockClient.EXPECT().
		UpdateIssueComment(gomock.Any(), pr.RepoOwner, pr.RepoName, int64(12345), gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, _ int64, body string) error {
			finalCommentBody = body
			return nil
		})

	vulnPol := map[string]any{
		"action": pr_actions.ActionReviewPr,
		"ecosystem_config": []map[string]any{{
			"name":                            "npm",
			"vulnerability_database_type":     "osv",
			"vulnerability_database_endpoint": srv.URL + "/osv",
			"package_repository":              map[string]any{"url": srv.URL + "/pkg"},
			"sum_repository":                  map[string]any{"url": srv.URL + "/sum"},
		}},
	}
	vulnIngested := &interfaces.Ingested{
		Object: &pbinternal.PrDependencies{
			Pr: pr,
			Deps: []*pbinternal.PrDependencies_ContextualDependency{{
				Dep: &pbinternal.Dependency{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_NPM,
					Name:      "mongodb",
					Version:   "0.5.0",
				},
				File: &pbinternal.PrDependencies_ContextualDependency_FilePatch{
					Name:     "package-lock.json",
					PatchUrl: srv.URL + "/patch",
				},
			}},
		},
	}

	_, err = eval.Eval(context.Background(), vulnPol, nil, nil, vulnIngested)
	require.Error(t, err)

	finalMeta, err := extractContentShaAndReviewID(finalCommentBody)
	require.NoError(t, err)
	require.Equal(t, commitSHA, finalMeta.ContentSha)
	require.Equal(t, newReviewID, finalMeta.ReviewID)
}
