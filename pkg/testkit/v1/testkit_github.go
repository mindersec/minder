// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package v1

import (
	"context"

	"github.com/google/go-github/v94/github"

	"github.com/mindersec/minder/pkg/engine/v1/interfaces"
	provifv1 "github.com/mindersec/minder/pkg/providers/v1"
)

// Ensure that TestKit implements the GitHub interfaces used by the diff
// ingester and the vulncheck evaluator.
var (
	_ interfaces.GitHubListAndClone  = &TestKit{}
	_ interfaces.GitHubIssuePRClient = &TestKit{}
	_ interfaces.SelfAwareness       = &TestKit{}
	_ provifv1.ReviewPublisher       = &TestKit{}
)

// githubClient returns a GitHub client whose requests are served by the
// TestKit's HTTP handler, so tests can mock GitHub API responses the same way
// as any other REST call.
func (tk *TestKit) githubClient() (*github.Client, error) {
	return github.NewClient(github.WithTransport(tk))
}

// ListFiles lists the files changed in a pull request
func (tk *TestKit) ListFiles(
	ctx context.Context, owner, repo string, prNumber int, perPage, page int,
) ([]*github.CommitFile, *github.Response, error) {
	client, err := tk.githubClient()
	if err != nil {
		return nil, nil, err
	}
	return client.PullRequests.ListFiles(ctx, owner, repo, prNumber,
		&github.ListOptions{PerPage: perPage, Page: page})
}

// ListReviews lists the reviews on a pull request
func (tk *TestKit) ListReviews(
	ctx context.Context, owner, repo string, number int, opts *github.ListOptions,
) ([]*github.PullRequestReview, error) {
	client, err := tk.githubClient()
	if err != nil {
		return nil, err
	}
	reviews, _, err := client.PullRequests.ListReviews(ctx, owner, repo, number, opts)
	return reviews, err
}

// CreateReview creates a review on a pull request
func (tk *TestKit) CreateReview(
	ctx context.Context, owner, repo string, number int, review *github.PullRequestReviewRequest,
) (*github.PullRequestReview, error) {
	client, err := tk.githubClient()
	if err != nil {
		return nil, err
	}
	res, _, err := client.PullRequests.CreateReview(ctx, owner, repo, number, *review)
	return res, err
}

// UpdateReview updates an existing review on a pull request
func (tk *TestKit) UpdateReview(
	ctx context.Context, owner, repo string, number int, reviewID int64, body string,
) (*github.PullRequestReview, error) {
	client, err := tk.githubClient()
	if err != nil {
		return nil, err
	}
	res, _, err := client.PullRequests.UpdateReview(ctx, owner, repo, number, reviewID, body)
	return res, err
}

// GetPullRequest gets a pull request
func (tk *TestKit) GetPullRequest(
	ctx context.Context, owner, repo string, number int,
) (*github.PullRequest, error) {
	client, err := tk.githubClient()
	if err != nil {
		return nil, err
	}
	res, _, err := client.PullRequests.Get(ctx, owner, repo, number)
	return res, err
}

// DismissReview dismisses a review on a pull request
func (tk *TestKit) DismissReview(
	ctx context.Context, owner, repo string, number int, reviewID int64,
	req *github.PullRequestDismissReviewRequest,
) (*github.PullRequestReview, error) {
	client, err := tk.githubClient()
	if err != nil {
		return nil, err
	}
	res, _, err := client.PullRequests.DismissReview(ctx, owner, repo, number, reviewID, *req)
	return res, err
}

// SetCommitStatus sets the status of a commit
func (tk *TestKit) SetCommitStatus(
	ctx context.Context, owner, repo string, sha string, status *github.RepoStatus,
) (*github.RepoStatus, error) {
	client, err := tk.githubClient()
	if err != nil {
		return nil, err
	}
	res, _, err := client.Repositories.CreateStatus(ctx, owner, repo, sha, *status)
	return res, err
}

// ListIssueComments lists the comments on an issue or pull request
func (tk *TestKit) ListIssueComments(
	ctx context.Context, owner, repo string, number int, opts *github.IssueListCommentsOptions,
) ([]*github.IssueComment, error) {
	client, err := tk.githubClient()
	if err != nil {
		return nil, err
	}
	comments, _, err := client.Issues.ListComments(ctx, owner, repo, number, opts)
	return comments, err
}

// CreateIssueComment creates a comment on an issue or pull request
func (tk *TestKit) CreateIssueComment(
	ctx context.Context, owner, repo string, number int, comment string,
) (*github.IssueComment, error) {
	client, err := tk.githubClient()
	if err != nil {
		return nil, err
	}
	res, _, err := client.Issues.CreateComment(ctx, owner, repo, number,
		github.IssueCommentRequest{Body: comment})
	return res, err
}

// UpdateIssueComment updates a comment on an issue or pull request
func (tk *TestKit) UpdateIssueComment(ctx context.Context, owner, repo string, id int64, comment string) error {
	client, err := tk.githubClient()
	if err != nil {
		return err
	}
	_, _, err = client.Issues.UpdateComment(ctx, owner, repo, id,
		github.IssueCommentRequest{Body: comment})
	return err
}

// GetUserId returns the ID of the authenticated user
func (tk *TestKit) GetUserId(ctx context.Context) (int64, error) {
	client, err := tk.githubClient()
	if err != nil {
		return 0, err
	}
	user, _, err := client.Users.Get(ctx, "")
	if err != nil {
		return 0, err
	}
	return user.GetID(), err
}
