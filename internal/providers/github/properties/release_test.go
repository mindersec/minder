// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package properties

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	go_github "github.com/google/go-github/v63/github"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/entities/properties"
)

func TestNewReleaseFetcher(t *testing.T) {
	t.Parallel()

	fetcher := NewReleaseFetcher()
	require.NotNil(t, fetcher)
	assert.Len(t, fetcher.propertyOrigins, 1)
	assert.Len(t, fetcher.propertyOrigins[0].keys, 6)
	assert.Empty(t, fetcher.OperationalProperties())

	// Verify key definitions
	assert.Contains(t, fetcher.propertyOrigins[0].keys, properties.PropertyName)
	assert.Contains(t, fetcher.propertyOrigins[0].keys, properties.PropertyUpstreamID)
	assert.Contains(t, fetcher.propertyOrigins[0].keys, properties.ReleasePropertyTag)
	assert.Contains(t, fetcher.propertyOrigins[0].keys, properties.ReleasePropertyBranch)
	assert.Contains(t, fetcher.propertyOrigins[0].keys, ReleasePropertyOwner)
	assert.Contains(t, fetcher.propertyOrigins[0].keys, ReleasePropertyRepo)

	// Verify wrapper lookup
	wrapper := fetcher.WrapperForProperty(ReleasePropertyOwner)
	assert.NotNil(t, wrapper)
	assert.Nil(t, fetcher.WrapperForProperty("non_existent_key"))

	allWrappers := fetcher.AllPropertyWrappers()
	assert.Len(t, allWrappers, 1)
}

func TestReleaseFetcher_GetName(t *testing.T) {
	t.Parallel()

	fetcher := NewReleaseFetcher()

	tests := []struct {
		name         string
		props        map[string]any
		expectedName string
		expectedErr  string
	}{
		{
			name: "valid release with owner, repo, tag",
			props: map[string]any{
				ReleasePropertyOwner:          "mindersec",
				ReleasePropertyRepo:           "minder",
				properties.ReleasePropertyTag: "v1.0.0",
			},
			expectedName: "mindersec/minder/v1.0.0",
		},
		{
			name: "valid release without owner",
			props: map[string]any{
				ReleasePropertyOwner:          "",
				ReleasePropertyRepo:           "minder",
				properties.ReleasePropertyTag: "v1.0.0",
			},
			expectedName: "minder/v1.0.0",
		},
		{
			name: "missing repo property",
			props: map[string]any{
				ReleasePropertyOwner:          "mindersec",
				properties.ReleasePropertyTag: "v1.0.0",
			},
			expectedErr: "failed to get repo name",
		},
		{
			name: "missing tag property",
			props: map[string]any{
				ReleasePropertyOwner: "mindersec",
				ReleasePropertyRepo:  "minder",
			},
			expectedErr: "failed to get tag name",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			p := properties.NewProperties(tt.props)

			name, err := fetcher.GetName(p)
			if tt.expectedErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.expectedErr)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tt.expectedName, name)
			}
		})
	}
}

func TestGetReleaseNameFromParams(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "mindersec/minder/v1.0.0", getReleaseNameFromParams("mindersec", "minder", "v1.0.0"))
	assert.Equal(t, "minder/v1.0.0", getReleaseNameFromParams("", "minder", "v1.0.0"))
}

func TestNewPropertyFetcherFactory(t *testing.T) {
	t.Parallel()

	factory := NewPropertyFetcherFactory()
	require.NotNil(t, factory)

	prFetcher := factory.EntityPropertyFetcher(minderv1.Entity_ENTITY_PULL_REQUESTS)
	assert.NotNil(t, prFetcher)
	assert.IsType(t, &PullRequestFetcher{}, prFetcher)

	repoFetcher := factory.EntityPropertyFetcher(minderv1.Entity_ENTITY_REPOSITORIES)
	assert.NotNil(t, repoFetcher)
	assert.IsType(t, &RepositoryFetcher{}, repoFetcher)

	artifactFetcher := factory.EntityPropertyFetcher(minderv1.Entity_ENTITY_ARTIFACTS)
	assert.NotNil(t, artifactFetcher)
	assert.IsType(t, &ArtifactFetcher{}, artifactFetcher)

	releaseFetcher := factory.EntityPropertyFetcher(minderv1.Entity_ENTITY_RELEASE)
	assert.NotNil(t, releaseFetcher)
	assert.IsType(t, &ReleaseFetcher{}, releaseFetcher)

	unsupportedFetcher := factory.EntityPropertyFetcher(minderv1.Entity_ENTITY_UNSPECIFIED)
	assert.Nil(t, unsupportedFetcher)
}

func TestGetReleaseWrapper_UsesTagCommit(t *testing.T) {
	t.Parallel()

	const branchTip = "d3b4cc39a9a3aebe37223eca795d57e74eb79bbd"

	tests := []struct {
		name               string
		targetCommitish    string
		releaseID          int64
		tagName            string
		tagCommit          string
		tagStatus          int
		draft              bool
		expectedCommit     string
		expectedBranch     string
		expectedErrContain string
	}{
		{
			name:            "tag commit wins over moving branch tip",
			targetCommitish: "main",
			releaseID:       431849689,
			tagName:         "v0.4.0",
			tagCommit:       "70f5f9ca2c0ae43966df920ae44b457eb485217d",
			tagStatus:       http.StatusOK,
			expectedCommit:  "70f5f9ca2c0ae43966df920ae44b457eb485217d",
			expectedBranch:  "main",
		},
		{
			name:            "draft release skips tag lookup and falls back to target commitish",
			targetCommitish: "d3b4cc39a9a3aebe37223eca795d57e74eb79bbd",
			releaseID:       431849690,
			tagName:         "v0.4.1",
			tagStatus:       http.StatusInternalServerError,
			draft:           true,
			expectedCommit:  "d3b4cc39a9a3aebe37223eca795d57e74eb79bbd",
			expectedBranch:  "",
		},
		{
			name:            "published release with missing tag falls back on 422",
			targetCommitish: "main",
			releaseID:       431849692,
			tagName:         "v0.4.3",
			tagStatus:       http.StatusUnprocessableEntity,
			expectedCommit:  branchTip,
			expectedBranch:  "main",
		},
		{
			name:               "tag lookup failure is reported",
			targetCommitish:    "main",
			releaseID:          431849691,
			tagName:            "v0.4.2",
			tagStatus:          http.StatusInternalServerError,
			expectedErrContain: "failed to get commit SHA for tag",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case fmt.Sprintf("/repos/mindersec/minder/releases/%d", tt.releaseID):
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprintf(w, `{"id":%d,"tag_name":%q,"target_commitish":%q,"draft":%t}`,
						tt.releaseID, tt.tagName, tt.targetCommitish, tt.draft)
				case "/repos/mindersec/minder/branches/main":
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprintf(w, `{"name":"main","commit":{"sha":%q}}`, branchTip)
				case fmt.Sprintf("/repos/mindersec/minder/commits/tags/%s", tt.tagName):
					w.Header().Set("Content-Type", "text/plain")
					w.WriteHeader(tt.tagStatus)
					if tt.tagStatus == http.StatusOK {
						_, _ = w.Write([]byte(tt.tagCommit + "\n"))
					}
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(server.Close)

			client := go_github.NewClient(server.Client())
			baseURL, err := url.Parse(server.URL + "/")
			require.NoError(t, err)
			client.BaseURL = baseURL

			props := properties.NewProperties(map[string]any{
				properties.PropertyUpstreamID: tt.releaseID,
				ReleasePropertyOwner:          "mindersec",
				ReleasePropertyRepo:           "minder",
			})
			got, err := getReleaseWrapper(context.Background(), client, false, props)
			if tt.expectedErrContain != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.expectedErrContain)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.expectedCommit, got[properties.ReleaseCommitSHA])
			assert.Equal(t, tt.expectedBranch, got[properties.ReleasePropertyBranch])
			assert.Equal(t, tt.tagName, got[properties.ReleasePropertyTag])
		})
	}
}
