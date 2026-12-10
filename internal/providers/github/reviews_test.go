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

// newPagedReviewsClient returns a provider backed by a fake GitHub API which
// serves one review per page. Pages from failFrom onwards return an error.
func newPagedReviewsClient(t *testing.T, pages, failFrom int) *GitHub {
	t.Helper()

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page := 1
		if p := r.URL.Query().Get("page"); p != "" {
			_, err := fmt.Sscan(p, &page)
			assert.NoError(t, err)
		}
		assert.Equal(t, "100", r.URL.Query().Get("per_page"))

		if page >= failFrom {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if page < pages {
			w.Header().Set("Link", fmt.Sprintf(`<%s%s?page=%d>; rel="next"`, srvURL, r.URL.Path, page+1))
		}
		_, err := fmt.Fprintf(w, `[{"id": %d}]`, page)
		assert.NoError(t, err)
	}))
	t.Cleanup(srv.Close)
	srvURL = srv.URL

	client := github.NewClient(nil)
	baseURL, err := url.Parse(srv.URL + "/")
	require.NoError(t, err)
	client.BaseURL = baseURL

	return &GitHub{client: client}
}

func TestListReviewsPagination(t *testing.T) {
	t.Parallel()

	t.Run("returns reviews from all pages", func(t *testing.T) {
		t.Parallel()

		gh := newPagedReviewsClient(t, 3, 4)
		reviews, err := gh.ListReviews(context.Background(), "owner", "repo", 1, nil)
		require.NoError(t, err)
		require.Len(t, reviews, 3)
		assert.Equal(t, int64(3), reviews[2].GetID())
	})

	t.Run("does not modify the caller's options", func(t *testing.T) {
		t.Parallel()

		gh := newPagedReviewsClient(t, 2, 3)
		opt := &github.ListOptions{PerPage: 100}
		reviews, err := gh.ListReviews(context.Background(), "owner", "repo", 1, opt)
		require.NoError(t, err)
		assert.Len(t, reviews, 2)
		assert.Equal(t, github.ListOptions{PerPage: 100}, *opt)
	})

	t.Run("fails if a later page fails", func(t *testing.T) {
		t.Parallel()

		gh := newPagedReviewsClient(t, 3, 2)
		reviews, err := gh.ListReviews(context.Background(), "owner", "repo", 1, nil)
		require.Error(t, err)
		assert.Nil(t, reviews)
	})
}
