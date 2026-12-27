// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/google/go-github/v63/github"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	mock_github "github.com/mindersec/minder/internal/providers/github/mock"
	ghprops "github.com/mindersec/minder/internal/providers/github/properties"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/entities/properties"
)

func newTestGitHubWithServer(t *testing.T, handler http.Handler) *GitHub {
	t.Helper()

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	ctrl := gomock.NewController(t)
	delegate := mock_github.NewMockDelegate(ctrl)
	delegate.EXPECT().IsOrg().Return(false).AnyTimes()

	client := github.NewClient(srv.Client())
	baseURL, err := url.Parse(srv.URL + "/")
	require.NoError(t, err)
	client.BaseURL = baseURL

	return &GitHub{
		client:           client,
		delegate:         delegate,
		propertyFetchers: ghprops.NewPropertyFetcherFactory(),
	}
}

func writeJSONResponse(t *testing.T, w http.ResponseWriter, payload any) {
	t.Helper()

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	require.NoError(t, json.NewEncoder(w).Encode(payload))
}

func TestFetchAllProperties_RefreshesUpstreamWithoutStaleCacheOverwrite(t *testing.T) {
	t.Parallel()

	t.Run("release has no operational properties so stale cache does not overwrite fresh values", func(t *testing.T) {
		t.Parallel()

		mux := http.NewServeMux()
		mux.HandleFunc("/repos/octo/repo/releases/101", func(w http.ResponseWriter, _ *http.Request) {
			writeJSONResponse(t, w, map[string]any{
				"id":               101,
				"tag_name":         "v2.0.0",
				"target_commitish": "release-v2",
			})
		})
		mux.HandleFunc("/repos/octo/repo/branches/release-v2", func(w http.ResponseWriter, _ *http.Request) {
			writeJSONResponse(t, w, map[string]any{
				"name":   "release-v2",
				"commit": map[string]any{"sha": "branchsha222"},
			})
		})
		mux.HandleFunc("/repos/octo/repo/commits/refs/tags/v2.0.0", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/vnd.github.v3.sha")
			w.WriteHeader(http.StatusOK)
			_, err := w.Write([]byte("newtagsha333"))
			require.NoError(t, err)
		})

		gh := newTestGitHubWithServer(t, mux)
		getByProps := properties.NewProperties(map[string]any{
			properties.PropertyUpstreamID: "101",
			ghprops.ReleasePropertyOwner:  "octo",
			ghprops.ReleasePropertyRepo:   "repo",
		})
		cachedProps := properties.NewProperties(map[string]any{
			properties.PropertyUpstreamID:    "101",
			properties.PropertyName:          "octo/repo/v1.0.0",
			ghprops.ReleasePropertyOwner:     "octo",
			ghprops.ReleasePropertyRepo:      "repo",
			properties.ReleasePropertyTag:    "v1.0.0",
			properties.ReleasePropertyBranch: "main",
			properties.ReleaseCommitSHA:      "oldtagsha111",
		})

		got, err := gh.FetchAllProperties(
			context.Background(),
			getByProps,
			minderv1.Entity_ENTITY_RELEASE,
			cachedProps,
		)
		require.NoError(t, err)
		assert.Equal(t, "v2.0.0", got.GetProperty(properties.ReleasePropertyTag).GetString())
		assert.Equal(t, "release-v2", got.GetProperty(properties.ReleasePropertyBranch).GetString())
		assert.Equal(t, "newtagsha333", got.GetProperty(properties.ReleaseCommitSHA).GetString())
		assert.Equal(t, "octo/repo/v2.0.0", got.GetProperty(properties.PropertyName).GetString())
	})

	t.Run("artifact has no operational properties so stale cache does not overwrite fresh values", func(t *testing.T) {
		t.Parallel()

		mux := http.NewServeMux()
		mux.HandleFunc("/users/octo/packages/container/app", func(w http.ResponseWriter, _ *http.Request) {
			writeJSONResponse(t, w, map[string]any{
				"id":           42,
				"name":         "app",
				"package_type": "container",
				"visibility":   "private",
				"created_at":   "2026-01-02T03:04:05Z",
				"owner":        map[string]any{"login": "octo"},
				"repository": map[string]any{
					"name":      "new-repo",
					"full_name": "octo/new-repo",
					"owner":     map[string]any{"login": "octo"},
				},
			})
		})

		gh := newTestGitHubWithServer(t, mux)
		getByProps := properties.NewProperties(map[string]any{
			ghprops.ArtifactPropertyOwner: "octo",
			ghprops.ArtifactPropertyName:  "app",
			ghprops.ArtifactPropertyType:  "container",
		})
		cachedProps := properties.NewProperties(map[string]any{
			properties.PropertyUpstreamID:      "42",
			properties.PropertyName:            "octo/app",
			ghprops.ArtifactPropertyOwner:      "octo",
			ghprops.ArtifactPropertyName:       "app",
			ghprops.ArtifactPropertyType:       "container",
			ghprops.ArtifactPropertyVisibility: "public",
			ghprops.ArtifactPropertyRepoName:   "old-repo",
			ghprops.ArtifactPropertyRepo:       "octo/old-repo",
		})

		got, err := gh.FetchAllProperties(
			context.Background(),
			getByProps,
			minderv1.Entity_ENTITY_ARTIFACTS,
			cachedProps,
		)
		require.NoError(t, err)
		assert.Equal(t, "private", got.GetProperty(ghprops.ArtifactPropertyVisibility).GetString())
		assert.Equal(t, "new-repo", got.GetProperty(ghprops.ArtifactPropertyRepoName).GetString())
		assert.Equal(t, "octo/new-repo", got.GetProperty(ghprops.ArtifactPropertyRepo).GetString())
	})

	t.Run("repository preserves operational properties while refreshing upstream properties", func(t *testing.T) {
		t.Parallel()

		mux := http.NewServeMux()
		mux.HandleFunc("/repos/octo/repo", func(w http.ResponseWriter, _ *http.Request) {
			writeJSONResponse(t, w, map[string]any{
				"id":             99,
				"name":           "repo",
				"private":        true,
				"fork":           false,
				"archived":       false,
				"default_branch": "main",
				"clone_url":      "https://github.com/octo/repo.git",
				"owner":          map[string]any{"login": "octo"},
			})
		})

		gh := newTestGitHubWithServer(t, mux)
		getByProps := properties.NewProperties(map[string]any{
			properties.PropertyName: "octo/repo",
		})
		cachedProps := properties.NewProperties(map[string]any{
			ghprops.RepoPropertyHookId:        int64(777),
			ghprops.RepoPropertyHookUrl:       "https://minder.example/hooks/777",
			ghprops.RepoPropertyDefaultBranch: "master",
			properties.RepoPropertyIsPrivate:  false,
		})

		got, err := gh.FetchAllProperties(
			context.Background(),
			getByProps,
			minderv1.Entity_ENTITY_REPOSITORIES,
			cachedProps,
		)
		require.NoError(t, err)
		assert.Equal(t, int64(777), got.GetProperty(ghprops.RepoPropertyHookId).GetInt64())
		assert.Equal(t, "https://minder.example/hooks/777", got.GetProperty(ghprops.RepoPropertyHookUrl).GetString())
		assert.Equal(t, "main", got.GetProperty(ghprops.RepoPropertyDefaultBranch).GetString())
		assert.True(t, got.GetProperty(properties.RepoPropertyIsPrivate).GetBool())
	})

	t.Run("nil cachedProps succeeds without operational properties", func(t *testing.T) {
		t.Parallel()

		mux := http.NewServeMux()
		mux.HandleFunc("/users/octo/packages/container/app", func(w http.ResponseWriter, _ *http.Request) {
			writeJSONResponse(t, w, map[string]any{
				"id":           42,
				"name":         "app",
				"package_type": "container",
				"visibility":   "public",
				"created_at":   "2026-01-02T03:04:05Z",
				"owner":        map[string]any{"login": "octo"},
				"repository": map[string]any{
					"name":      "repo",
					"full_name": "octo/repo",
					"owner":     map[string]any{"login": "octo"},
				},
			})
		})

		gh := newTestGitHubWithServer(t, mux)
		getByProps := properties.NewProperties(map[string]any{
			ghprops.ArtifactPropertyOwner: "octo",
			ghprops.ArtifactPropertyName:  "app",
			ghprops.ArtifactPropertyType:  "container",
		})

		got, err := gh.FetchAllProperties(
			context.Background(),
			getByProps,
			minderv1.Entity_ENTITY_ARTIFACTS,
			nil,
		)
		require.NoError(t, err)
		assert.Equal(t, "public", got.GetProperty(ghprops.ArtifactPropertyVisibility).GetString())
	})

	t.Run("unsupported entity type returns error instead of panicking", func(t *testing.T) {
		t.Parallel()

		gh := &GitHub{
			propertyFetchers: ghprops.NewPropertyFetcherFactory(),
		}

		got, err := gh.FetchAllProperties(
			context.Background(),
			properties.NewProperties(map[string]any{}),
			minderv1.Entity_ENTITY_UNSPECIFIED,
			nil,
		)
		require.Error(t, err)
		assert.Nil(t, got)
		assert.Contains(t, err.Error(), "not supported")
	})

	t.Run("uninitialized propertyFetchers returns error", func(t *testing.T) {
		t.Parallel()

		gh := &GitHub{}

		got, err := gh.FetchAllProperties(
			context.Background(),
			properties.NewProperties(map[string]any{}),
			minderv1.Entity_ENTITY_REPOSITORIES,
			nil,
		)
		require.Error(t, err)
		assert.Nil(t, got)
		assert.Contains(t, err.Error(), "property fetchers not initialized")
	})
}
