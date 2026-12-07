// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/google/go-github/v63/github"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newPagedCommentsClient returns a provider backed by a fake GitHub API which
// serves one comment per page. Pages from failFrom onwards return an error.
func newPagedCommentsClient(t *testing.T, pages, failFrom int) *GitHub {
	t.Helper()

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		page := 1
		if p := q.Get("page"); p != "" {
			_, err := fmt.Sscan(p, &page)
			assert.NoError(t, err)
		}
		assert.Equal(t, "100", q.Get("per_page"))
		assert.Equal(t, "updated", q.Get("sort"))
		assert.Equal(t, "asc", q.Get("direction"))

		if page >= failFrom {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if page < pages {
			w.Header().Set("Link", fmt.Sprintf(`<%s%s?page=%d>; rel="next"`, srvURL, r.URL.Path, page+1))
		}
		_, _ = fmt.Fprintf(w, `[{"id": %d}]`, page)
	}))
	t.Cleanup(srv.Close)
	srvURL = srv.URL

	client := github.NewClient(nil)
	base, err := url.Parse(srv.URL + "/")
	require.NoError(t, err)
	client.BaseURL = base
	return &GitHub{client: client}
}

func TestListIssueCommentsReadsAllPages(t *testing.T) {
	t.Parallel()

	gh := newPagedCommentsClient(t, 3, 100)
	opts := &github.IssueListCommentsOptions{
		Sort:      github.String("updated"),
		Direction: github.String("asc"),
	}

	comments, err := gh.ListIssueComments(context.Background(), "acme", "widgets", 7, opts)
	require.NoError(t, err)

	var ids []int64
	for _, c := range comments {
		ids = append(ids, c.GetID())
	}
	assert.Equal(t, []int64{1, 2, 3}, ids)
	// the caller's options are left as they were
	assert.Equal(t, github.ListOptions{}, opts.ListOptions)
}

func TestListIssueCommentsErrorOnLaterPage(t *testing.T) {
	t.Parallel()

	gh := newPagedCommentsClient(t, 3, 2)
	_, err := gh.ListIssueComments(context.Background(), "acme", "widgets", 7, &github.IssueListCommentsOptions{
		Sort:      github.String("updated"),
		Direction: github.String("asc"),
	})
	require.Error(t, err)
}
