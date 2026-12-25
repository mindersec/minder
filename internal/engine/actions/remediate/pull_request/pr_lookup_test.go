// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package pull_request

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/go-github/v94/github"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	mockghclient "github.com/mindersec/minder/internal/providers/github/mock"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

// openPRs returns n open pull requests on unrelated branches, numbered from first.
func openPRs(first, n int) []*github.PullRequest {
	prs := make([]*github.PullRequest, n)
	for i := range prs {
		prs[i] = &github.PullRequest{
			Number: github.Int(first + i),
			Head:   &github.PullRequestBranch{Ref: github.String(fmt.Sprintf("feature-%d", first+i))},
		}
	}
	return prs
}

func withHead(prs []*github.PullRequest, i int, ref string) []*github.PullRequest {
	prs[i].Head.Ref = github.String(ref)
	return prs
}

// TestGetPRNumberFromBranchPages covers #7592: the lookup must check every
// page of open pull requests, not only the first.
func TestGetPRNumberFromBranchPages(t *testing.T) {
	t.Parallel()
	repo := &pb.Repository{Owner: "owner", Name: "repo"}
	const branch, legacy = "minder_remediation_x", "minder_remediation_legacy"

	// pages are served by opts.Page (page 1 when unset); a 100-item page is full.
	tests := []struct {
		name    string
		pages   [][]*github.PullRequest
		meta    *pullRequestMetadata
		want    int
		wantErr string
	}{
		{
			name:  "remediation PR on the second page",
			pages: [][]*github.PullRequest{openPRs(1, prListPageSize), withHead(openPRs(101, 5), 2, branch)},
			want:  103,
		},
		{
			name:  "tracked legacy-branch PR on the second page",
			pages: [][]*github.PullRequest{openPRs(1, prListPageSize), withHead(openPRs(101, 5), 4, legacy)},
			meta:  &pullRequestMetadata{Number: 105},
			want:  105,
		},
		{
			name:  "no remediation PR after a full first page",
			pages: [][]*github.PullRequest{openPRs(1, prListPageSize), openPRs(101, 3)},
			want:  0,
		},
		{
			name:  "a short first page is the only request",
			pages: [][]*github.PullRequest{withHead(openPRs(1, 3), 0, branch)},
			want:  1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			gh := mockghclient.NewMockGitHub(ctrl)
			var requested []int
			gh.EXPECT().ListPullRequests(gomock.Any(), "owner", "repo", gomock.Any()).AnyTimes().
				DoAndReturn(func(_ context.Context, _, _ string, opts *github.PullRequestListOptions) ([]*github.PullRequest, error) {
					page := max(opts.Page, 1)
					requested = append(requested, page)
					require.Equal(t, "open", opts.State)
					if page > len(tt.pages) {
						return nil, nil
					}
					return tt.pages[page-1], nil
				})

			got, err := getPRNumberFromBranch(context.Background(), gh, repo, branch, legacy, tt.meta)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, got, "PR number")
			require.Len(t, requested, len(tt.pages), "pages requested")
		})
	}

	t.Run("stops after the page limit", func(t *testing.T) {
		t.Parallel()
		ctrl := gomock.NewController(t)
		gh := mockghclient.NewMockGitHub(ctrl)
		gh.EXPECT().ListPullRequests(gomock.Any(), "owner", "repo", gomock.Any()).
			Return(openPRs(1, prListPageSize), nil).Times(prListMaxPages)
		_, err := getPRNumberFromBranch(context.Background(), gh, repo, branch, legacy, nil)
		require.ErrorContains(t, err, "more than 50 pages")
	})
}
