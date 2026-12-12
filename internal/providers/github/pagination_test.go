// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"

	"github.com/google/go-github/v63/github"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newPagedAPI returns a client for a fake GitHub API that serves pages of
// listing results with body. Every page but the last links to the next one,
// and pages from failFrom onwards return an error. Requests other than GET are
// passed to other, if it is set.
func newPagedAPI(
	t *testing.T, pages, failFrom int, body func(page int) string, other http.HandlerFunc,
) *github.Client {
	t.Helper()

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && other != nil {
			other(w, r)
			return
		}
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
			w.Header().Set("Link", fmt.Sprintf(`<%s%s?page=%d&per_page=100>; rel="next"`, srvURL, r.URL.Path, page+1))
		}
		_, err := fmt.Fprint(w, body(page))
		assert.NoError(t, err)
	}))
	t.Cleanup(srv.Close)
	srvURL = srv.URL

	client := github.NewClient(nil)
	baseURL, err := url.Parse(srv.URL + "/")
	require.NoError(t, err)
	client.BaseURL = baseURL
	return client
}

// hookPage serves one hook per page. Even pages hold a Minder hook.
func hookPage(page int) string {
	host := "ci.example.com"
	if page%2 == 0 {
		host = "minder.example.com"
	}
	return fmt.Sprintf(`[{"id": %d, "config": {"url": "https://%s/hook"}}]`, page, host)
}

func TestListHooksPagination(t *testing.T) {
	t.Parallel()

	t.Run("returns hooks from all pages", func(t *testing.T) {
		t.Parallel()

		gh := &GitHub{client: newPagedAPI(t, 3, 4, hookPage, nil)}
		hooks, err := gh.ListHooks(context.Background(), "owner", "repo")
		require.NoError(t, err)
		require.Len(t, hooks, 3)
		assert.Equal(t, int64(3), hooks[2].GetID())
	})

	t.Run("fails if a later page fails", func(t *testing.T) {
		t.Parallel()

		gh := &GitHub{client: newPagedAPI(t, 3, 2, hookPage, nil)}
		hooks, err := gh.ListHooks(context.Background(), "owner", "repo")
		require.Error(t, err)
		assert.Nil(t, hooks)
	})

	t.Run("reports a missing repository as not found", func(t *testing.T) {
		t.Parallel()

		srv := httptest.NewServer(http.NotFoundHandler())
		t.Cleanup(srv.Close)
		client := github.NewClient(nil)
		baseURL, err := url.Parse(srv.URL + "/")
		require.NoError(t, err)
		client.BaseURL = baseURL

		hooks, err := (&GitHub{client: client}).ListHooks(context.Background(), "owner", "repo")
		require.ErrorIs(t, err, ErrNotFound)
		assert.Empty(t, hooks)
	})
}

func TestCleanupStaleHooksDeletesHooksOnLaterPages(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	var deleted []string
	// Page 1 holds another service's hook, page 2 the stale Minder hook.
	client := newPagedAPI(t, 2, 3, hookPage, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodDelete, r.Method)
		mu.Lock()
		deleted = append(deleted, r.URL.Path)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})

	err := (&GitHub{client: client}).cleanupStaleHooks(context.Background(), "owner", "repo", "minder.example.com")
	require.NoError(t, err)
	assert.Equal(t, []string{"/repos/owner/repo/hooks/2"}, deleted)
}

func TestListUserInstallationsPagination(t *testing.T) {
	t.Parallel()

	installationPage := func(page int) string {
		return fmt.Sprintf(`{"total_count": 3, "installations": [{"id": %d}]}`, page)
	}

	t.Run("returns installations from all pages", func(t *testing.T) {
		t.Parallel()

		installations, err := listUserInstallations(context.Background(), newPagedAPI(t, 3, 4, installationPage, nil))
		require.NoError(t, err)
		require.Len(t, installations, 3)
		assert.Equal(t, int64(3), installations[2].GetID())
	})

	t.Run("fails if a later page fails", func(t *testing.T) {
		t.Parallel()

		installations, err := listUserInstallations(context.Background(), newPagedAPI(t, 3, 2, installationPage, nil))
		require.Error(t, err)
		assert.Nil(t, installations)
	})
}
