// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package communication_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-github/v63/github"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/mindersec/minder/internal/engine/eval/homoglyphs/communication"
	"github.com/mindersec/minder/internal/engine/eval/homoglyphs/util"
	pbinternal "github.com/mindersec/minder/internal/proto"
	mockgh "github.com/mindersec/minder/internal/providers/github/mock"
)

func newTestPullRequest(number int64, sha string) *pbinternal.PullRequest {
	return &pbinternal.PullRequest{
		Number:    number,
		RepoOwner: "mindersec",
		RepoName:  "minder",
		CommitSha: sha,
	}
}

func TestGhReviewPrHandler_SubmitReview(t *testing.T) {
	t.Parallel()

	errListFailed := errors.New("list reviews failed")
	errDismissFailed := errors.New("dismiss review failed")
	errCreateFailed := errors.New("create review failed")

	const (
		reviewText = "potential homoglyph detected"
		commitSHA  = "abc123"
		oldSHA     = "old456"
	)

	expectedBody, err := util.CreateReviewBody(reviewText)
	require.NoError(t, err)

	sampleComments := []*github.DraftReviewComment{
		{
			Path:     github.String("main.go"),
			Position: github.Int(3),
			Body:     github.String("mixed script identifier"),
		},
	}

	tests := []struct {
		name      string
		comments  []*github.DraftReviewComment
		setupMock func(m *mockgh.MockGitHub)
		wantErr   error
	}{
		{
			name:     "submits review when no previous reviews exist",
			comments: sampleComments,
			setupMock: func(m *mockgh.MockGitHub) {
				m.EXPECT().
					ListReviews(gomock.Any(), "mindersec", "minder", 42, nil).
					Return([]*github.PullRequestReview{}, nil)
				m.EXPECT().
					CreateReview(
						gomock.Any(),
						"mindersec",
						"minder",
						42,
						&github.PullRequestReviewRequest{
							CommitID: github.String(commitSHA),
							Event:    github.String("COMMENT"),
							Comments: sampleComments,
							Body:     github.String(expectedBody),
						},
					).
					Return(&github.PullRequestReview{}, nil)
			},
		},
		{
			name: "ignores non-minder reviews and submits new review",
			setupMock: func(m *mockgh.MockGitHub) {
				m.EXPECT().
					ListReviews(gomock.Any(), "mindersec", "minder", 42, nil).
					Return([]*github.PullRequestReview{
						{
							ID:       github.Int64(10),
							Body:     github.String("human review comment"),
							State:    github.String("COMMENTED"),
							CommitID: github.String(commitSHA),
						},
					}, nil)
				m.EXPECT().
					CreateReview(gomock.Any(), "mindersec", "minder", 42, gomock.Any()).
					Return(&github.PullRequestReview{}, nil)
			},
		},
		{
			name: "ignores dismissed minder review on same commit and submits new review",
			setupMock: func(m *mockgh.MockGitHub) {
				m.EXPECT().
					ListReviews(gomock.Any(), "mindersec", "minder", 42, nil).
					Return([]*github.PullRequestReview{
						{
							ID:       github.Int64(11),
							Body:     github.String(util.ReviewBodyMagicComment + "\n\nold"),
							State:    github.String("DISMISSED"),
							CommitID: github.String(commitSHA),
						},
					}, nil)
				m.EXPECT().
					CreateReview(gomock.Any(), "mindersec", "minder", 42, gomock.Any()).
					Return(&github.PullRequestReview{}, nil)
			},
		},
		{
			name: "keeps existing minder review when commit SHA matches",
			setupMock: func(m *mockgh.MockGitHub) {
				m.EXPECT().
					ListReviews(gomock.Any(), "mindersec", "minder", 42, nil).
					Return([]*github.PullRequestReview{
						{
							ID:       github.Int64(12),
							Body:     github.String(util.ReviewBodyMagicComment + "\n\nexisting"),
							State:    github.String("COMMENTED"),
							CommitID: github.String(commitSHA),
						},
					}, nil)
			},
		},
		{
			name: "dismisses previous minder review on older commit and submits new review",
			setupMock: func(m *mockgh.MockGitHub) {
				m.EXPECT().
					ListReviews(gomock.Any(), "mindersec", "minder", 42, nil).
					Return([]*github.PullRequestReview{
						{
							ID:       github.Int64(13),
							Body:     github.String(util.ReviewBodyMagicComment + "\n\nstale"),
							State:    github.String("COMMENTED"),
							CommitID: github.String(oldSHA),
						},
					}, nil)
				m.EXPECT().
					DismissReview(
						gomock.Any(),
						"mindersec",
						"minder",
						42,
						int64(13),
						&github.PullRequestReviewDismissalRequest{
							Message: github.String(util.ReviewBodyDismissCommentText),
						},
					).
					Return(&github.PullRequestReview{}, nil)
				m.EXPECT().
					CreateReview(
						gomock.Any(),
						"mindersec",
						"minder",
						42,
						&github.PullRequestReviewRequest{
							CommitID: github.String(commitSHA),
							Event:    github.String("COMMENT"),
							Comments: []*github.DraftReviewComment{},
							Body:     github.String(expectedBody),
						},
					).
					Return(&github.PullRequestReview{}, nil)
			},
		},
		{
			name: "dismisses previous minder review when commit ID is nil",
			setupMock: func(m *mockgh.MockGitHub) {
				m.EXPECT().
					ListReviews(gomock.Any(), "mindersec", "minder", 42, nil).
					Return([]*github.PullRequestReview{
						{
							ID:       github.Int64(14),
							Body:     github.String(util.ReviewBodyMagicComment + "\n\nno commit id"),
							State:    github.String("COMMENTED"),
							CommitID: nil,
						},
					}, nil)
				m.EXPECT().
					DismissReview(
						gomock.Any(),
						"mindersec",
						"minder",
						42,
						int64(14),
						&github.PullRequestReviewDismissalRequest{
							Message: github.String(util.ReviewBodyDismissCommentText),
						},
					).
					Return(&github.PullRequestReview{}, nil)
				m.EXPECT().
					CreateReview(gomock.Any(), "mindersec", "minder", 42, gomock.Any()).
					Return(&github.PullRequestReview{}, nil)
			},
		},
		{
			name: "still submits new review when dismissing previous review fails",
			setupMock: func(m *mockgh.MockGitHub) {
				m.EXPECT().
					ListReviews(gomock.Any(), "mindersec", "minder", 42, nil).
					Return([]*github.PullRequestReview{
						{
							ID:       github.Int64(15),
							Body:     github.String(util.ReviewBodyMagicComment + "\n\nstale"),
							State:    github.String("COMMENTED"),
							CommitID: github.String(oldSHA),
						},
					}, nil)
				m.EXPECT().
					DismissReview(gomock.Any(), "mindersec", "minder", 42, int64(15), gomock.Any()).
					Return(nil, errDismissFailed)
				m.EXPECT().
					CreateReview(gomock.Any(), "mindersec", "minder", 42, gomock.Any()).
					Return(&github.PullRequestReview{}, nil)
			},
		},
		{
			name: "uses first active minder review when multiple reviews exist",
			setupMock: func(m *mockgh.MockGitHub) {
				m.EXPECT().
					ListReviews(gomock.Any(), "mindersec", "minder", 42, nil).
					Return([]*github.PullRequestReview{
						{
							ID:       github.Int64(16),
							Body:     github.String(util.ReviewBodyMagicComment + "\n\ndismissed"),
							State:    github.String("DISMISSED"),
							CommitID: github.String(oldSHA),
						},
						{
							ID:       github.Int64(17),
							Body:     github.String(util.ReviewBodyMagicComment + "\n\nactive"),
							State:    github.String("COMMENTED"),
							CommitID: github.String(oldSHA),
						},
						{
							ID:       github.Int64(18),
							Body:     github.String(util.ReviewBodyMagicComment + "\n\nignored"),
							State:    github.String("COMMENTED"),
							CommitID: github.String(commitSHA),
						},
					}, nil)
				m.EXPECT().
					DismissReview(gomock.Any(), "mindersec", "minder", 42, int64(17), gomock.Any()).
					Return(&github.PullRequestReview{}, nil)
				m.EXPECT().
					CreateReview(gomock.Any(), "mindersec", "minder", 42, gomock.Any()).
					Return(&github.PullRequestReview{}, nil)
			},
		},
		{
			name: "returns wrapped error when listing reviews fails",
			setupMock: func(m *mockgh.MockGitHub) {
				m.EXPECT().
					ListReviews(gomock.Any(), "mindersec", "minder", 42, nil).
					Return(nil, errListFailed)
			},
			wantErr: errListFailed,
		},
		{
			name: "returns wrapped error when creating review fails",
			setupMock: func(m *mockgh.MockGitHub) {
				m.EXPECT().
					ListReviews(gomock.Any(), "mindersec", "minder", 42, nil).
					Return([]*github.PullRequestReview{}, nil)
				m.EXPECT().
					CreateReview(gomock.Any(), "mindersec", "minder", 42, gomock.Any()).
					Return(nil, errCreateFailed)
			},
			wantErr: errCreateFailed,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			mockClient := mockgh.NewMockGitHub(ctrl)
			tc.setupMock(mockClient)

			handler := communication.NewGhReviewPrHandler(mockClient)
			handler.Hydrate(context.Background(), newTestPullRequest(42, commitSHA))
			for _, c := range tc.comments {
				handler.AddComment(c)
			}

			gotErr := handler.SubmitReview(context.Background(), reviewText)
			if tc.wantErr != nil {
				require.ErrorIs(t, gotErr, tc.wantErr)
				return
			}
			require.NoError(t, gotErr)
		})
	}
}

func TestGhReviewPrHandler_HydrateResetsComments(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	mockClient := mockgh.NewMockGitHub(ctrl)
	handler := communication.NewGhReviewPrHandler(mockClient)

	handler.Hydrate(context.Background(), newTestPullRequest(1, "sha-one"))
	require.Empty(t, handler.GetComments())

	first := &github.DraftReviewComment{Path: github.String("a.go"), Body: github.String("first")}
	second := &github.DraftReviewComment{Path: github.String("b.go"), Body: github.String("second")}
	handler.AddComment(first)
	handler.AddComment(second)
	require.Equal(t, []*github.DraftReviewComment{first, second}, handler.GetComments())

	handler.Hydrate(context.Background(), newTestPullRequest(2, "sha-two"))
	require.Empty(t, handler.GetComments())
}
