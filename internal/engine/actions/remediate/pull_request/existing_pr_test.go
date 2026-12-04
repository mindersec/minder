// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package pull_request

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/go-github/v63/github"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	mockghclient "github.com/mindersec/minder/internal/providers/github/mock"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

// githubPageSize is the number of results GitHub returns per page when the
// caller does not set PerPage.
const githubPageSize = 30

// fakeOpenPRs stands in for the pulls list endpoint: it honours the head
// filter ("owner:branch") and returns one page of results, newest first.
func fakeOpenPRs(all []*github.PullRequest) func(
	context.Context, string, string, *github.PullRequestListOptions,
) ([]*github.PullRequest, error) {
	return func(
		_ context.Context, _, _ string, opts *github.PullRequestListOptions,
	) ([]*github.PullRequest, error) {
		matching := make([]*github.PullRequest, 0, len(all))
		for _, pr := range all {
			if opts.Head != "" && opts.Head != fmt.Sprintf("%s:%s", repoOwner, pr.GetHead().GetRef()) {
				continue
			}
			matching = append(matching, pr)
		}

		start := max(opts.Page-1, 0) * githubPageSize
		if start >= len(matching) {
			return nil, nil
		}
		return matching[start:min(start+githubPageSize, len(matching))], nil
	}
}

func openPR(number int, ref string) *github.PullRequest {
	return &github.PullRequest{
		Number: github.Int(number),
		Head:   &github.PullRequestBranch{Ref: github.String(ref)},
	}
}

func TestGetPRNumberFromBranch(t *testing.T) {
	t.Parallel()

	const branch = "minder_add_dependabot_configuration_for_gomod"
	repo := &pb.Repository{Owner: repoOwner, Name: repoName}

	// 40 unrelated open PRs, newer than the remediation PR.
	busyRepo := make([]*github.PullRequest, 0, 41)
	for i := range 40 {
		busyRepo = append(busyRepo, openPR(200-i, fmt.Sprintf("feature-%d", i)))
	}
	busyRepo = append(busyRepo, openPR(143, branch))

	tests := []struct {
		name string
		prs  []*github.PullRequest
		want int
	}{
		{
			name: "no open PRs",
			want: 0,
		},
		{
			name: "remediation PR is the only open PR",
			prs:  []*github.PullRequest{openPR(143, branch)},
			want: 143,
		},
		{
			name: "remediation PR is on the second page of open PRs",
			prs:  busyRepo,
			want: 143,
		},
		{
			name: "other branches only",
			prs:  busyRepo[:40],
			want: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			ghClient := mockghclient.NewMockGitHub(ctrl)
			ghClient.EXPECT().
				ListPullRequests(gomock.Any(), repoOwner, repoName, gomock.Any()).
				DoAndReturn(fakeOpenPRs(tt.prs)).
				AnyTimes()

			got := getPRNumberFromBranch(context.Background(), ghClient, repo, branch)
			require.Equal(t, tt.want, got)
		})
	}
}
