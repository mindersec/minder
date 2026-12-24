// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package vulncheck

import (
	"context"
	"errors"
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
			name: "commit_status mode sets success when no prior status comment exists",
			pol: map[string]any{
				"action": pr_actions.ActionCommitStatus,
			},
			setupMock: func(mockClient *mock_ghclient.MockGitHub) {
				mockClient.EXPECT().GetUserId(gomock.Any()).Return(int64(githubMinderID), nil)
				mockClient.EXPECT().
					ListIssueComments(gomock.Any(), pr.RepoOwner, pr.RepoName, int(pr.Number), gomock.Any()).
					Return([]*github.IssueComment{}, nil)
				mockClient.EXPECT().
					SetCommitStatus(gomock.Any(), pr.RepoOwner, pr.RepoName, commitSHA, &github.RepoStatus{
						Context:     github.String(commitStatusContext),
						State:       github.String("success"),
						Description: github.String(noVulsFoundText),
					}).
					Return(&github.RepoStatus{}, nil)
			},
		},
		{
			name: "commit_status mode updates prior comment and sets success",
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
				mockClient.EXPECT().
					SetCommitStatus(gomock.Any(), pr.RepoOwner, pr.RepoName, commitSHA, &github.RepoStatus{
						Context:     github.String(commitStatusContext),
						State:       github.String("success"),
						Description: github.String(noVulsFoundText),
					}).
					Return(&github.RepoStatus{}, nil)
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
