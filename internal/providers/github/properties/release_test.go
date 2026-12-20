// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package properties

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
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

const (
	releaseTestOwner = "mindersec"
	releaseTestRepo  = "minder"
	// The v0.4.0 tag and the main tip from the report in issue 7622.
	// They differ, which is the bug: the branch moved after publish.
	releaseTagSHA  = "70f5f9ca2c0ae43966df920ae44b457eb485217d"
	releaseTipSHA  = "d3b4cc39a9a3aebe37223eca795d57e74eb79bbd"
	releaseFullSHA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

func TestGetReleaseWrapperCommitSHA(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		releaseID    int64
		tag          string
		commitish    string
		draft        bool
		tagStatus    int
		tagBody      string
		branchStatus int
		branchName   string
		branchSHA    string
		// extraCommits are refs other than tags/<tag>. A bare tag name
		// mapped to the branch tip fails the test if the lookup drops
		// the tags/ prefix.
		extraCommits map[string]commitReply
		wantCommit   string
		wantBranch   string
		wantErr      string
		wantPath     string
		forbidPath   string
		noBranchCall bool
	}{
		{
			name:       "published release uses the tagged commit",
			releaseID:  431849689,
			tag:        "v0.4.0",
			commitish:  "main",
			tagStatus:  http.StatusOK,
			tagBody:    releaseTagSHA,
			branchName: "main",
			branchSHA:  releaseTipSHA,
			extraCommits: map[string]commitReply{
				"v0.4.0": {status: http.StatusOK, body: releaseTipSHA},
			},
			wantCommit: releaseTagSHA,
			wantBranch: "main",
			wantPath:   "/repos/mindersec/minder/commits/tags/v0.4.0",
			forbidPath: "/repos/mindersec/minder/commits/v0.4.0",
		},
		{
			name:       "tag and branch of the same name stay distinct",
			releaseID:  431849689,
			tag:        "v1.0",
			commitish:  "v1.0",
			tagStatus:  http.StatusOK,
			tagBody:    releaseTagSHA,
			branchName: "v1.0",
			branchSHA:  releaseTipSHA,
			extraCommits: map[string]commitReply{
				"v1.0": {status: http.StatusOK, body: releaseTipSHA},
			},
			wantCommit: releaseTagSHA,
			wantBranch: "v1.0",
			wantPath:   "/repos/mindersec/minder/commits/tags/v1.0",
			forbidPath: "/repos/mindersec/minder/commits/v1.0",
		},
		{
			name:       "draft cut from an existing tag uses that tag",
			releaseID:  431849689,
			tag:        "v0.4.0",
			commitish:  "main",
			draft:      true,
			tagStatus:  http.StatusOK,
			tagBody:    releaseTagSHA,
			branchName: "main",
			branchSHA:  releaseTipSHA,
			extraCommits: map[string]commitReply{
				"v0.4.0": {status: http.StatusOK, body: releaseTipSHA},
			},
			wantCommit: releaseTagSHA,
			wantBranch: "main",
			wantPath:   "/repos/mindersec/minder/commits/tags/v0.4.0",
		},
		{
			name:       "missing tag is a 422 and falls back to the branch tip",
			releaseID:  431849690,
			tag:        "v0.4.1",
			commitish:  "main",
			tagStatus:  http.StatusUnprocessableEntity,
			branchName: "main",
			branchSHA:  releaseTipSHA,
			wantCommit: releaseTipSHA,
			wantBranch: "main",
			wantPath:   "/repos/mindersec/minder/commits/tags/v0.4.1",
		},
		{
			name:       "missing tag reported as 404 falls back the same way",
			releaseID:  431849690,
			tag:        "v0.4.1",
			commitish:  "main",
			tagStatus:  http.StatusNotFound,
			branchName: "main",
			branchSHA:  releaseTipSHA,
			wantCommit: releaseTipSHA,
			wantBranch: "main",
		},
		{
			name:         "missing tag with a SHA commitish resolves that SHA",
			releaseID:    431849690,
			tag:          "v0.4.1",
			commitish:    releaseFullSHA,
			tagStatus:    http.StatusUnprocessableEntity,
			branchStatus: http.StatusNotFound,
			extraCommits: map[string]commitReply{
				releaseFullSHA: {status: http.StatusOK, body: releaseFullSHA},
			},
			wantCommit: releaseFullSHA,
			wantBranch: "",
		},
		{
			name:         "full SHA is kept when the commit lookup misses",
			releaseID:    431849690,
			tag:          "v0.4.1",
			commitish:    strings.ToUpper(releaseFullSHA),
			tagStatus:    http.StatusUnprocessableEntity,
			branchStatus: http.StatusNotFound,
			extraCommits: map[string]commitReply{
				strings.ToUpper(releaseFullSHA): {status: http.StatusUnprocessableEntity},
			},
			wantCommit: releaseFullSHA,
			wantBranch: "",
		},
		{
			name:         "deleted branch name is not stored as a commit",
			releaseID:    431849690,
			tag:          "v0.4.1",
			commitish:    "old-branch",
			tagStatus:    http.StatusUnprocessableEntity,
			branchStatus: http.StatusNotFound,
			extraCommits: map[string]commitReply{
				"old-branch": {status: http.StatusUnprocessableEntity},
			},
			wantCommit: "",
			wantBranch: "",
		},
		{
			name:         "short SHA that does not resolve is not stored",
			releaseID:    431849690,
			tag:          "v0.4.1",
			commitish:    "70f5f9ca",
			tagStatus:    http.StatusUnprocessableEntity,
			branchStatus: http.StatusNotFound,
			extraCommits: map[string]commitReply{
				"70f5f9ca": {status: http.StatusUnprocessableEntity},
			},
			wantCommit: "",
			wantBranch: "",
		},
		{
			name:         "short SHA commitish is expanded",
			releaseID:    431849690,
			tag:          "v0.4.1",
			commitish:    "70f5f9ca",
			tagStatus:    http.StatusUnprocessableEntity,
			branchStatus: http.StatusNotFound,
			extraCommits: map[string]commitReply{
				"70f5f9ca": {status: http.StatusOK, body: releaseTagSHA},
			},
			wantCommit: releaseTagSHA,
			wantBranch: "",
		},
		{
			name:         "tag commit stands when the commitish lookup fails",
			releaseID:    431849689,
			tag:          "v0.4.0",
			commitish:    releaseFullSHA,
			tagStatus:    http.StatusOK,
			tagBody:      releaseTagSHA,
			branchStatus: http.StatusNotFound,
			extraCommits: map[string]commitReply{
				releaseFullSHA: {status: http.StatusInternalServerError, body: `{"message":"boom"}`},
			},
			wantCommit: releaseTagSHA,
			wantBranch: "",
		},
		{
			name:         "commitish lookup failure is returned when the tag is missing",
			releaseID:    431849690,
			tag:          "v0.4.1",
			commitish:    "70f5f9ca",
			tagStatus:    http.StatusUnprocessableEntity,
			branchStatus: http.StatusNotFound,
			extraCommits: map[string]commitReply{
				"70f5f9ca": {status: http.StatusInternalServerError, body: `{"message":"boom"}`},
			},
			wantErr: `failed to resolve commit "70f5f9ca"`,
		},
		{
			name:       "tag lookup failure is returned",
			releaseID:  431849691,
			tag:        "v0.4.2",
			commitish:  "main",
			tagStatus:  http.StatusInternalServerError,
			branchName: "main",
			branchSHA:  releaseTipSHA,
			wantErr:    `failed to get commit SHA for tag "v0.4.2"`,
		},
		{
			name:         "branch lookup failure is returned",
			releaseID:    431849691,
			tag:          "v0.4.0",
			commitish:    "main",
			tagStatus:    http.StatusOK,
			tagBody:      releaseTagSHA,
			branchStatus: http.StatusInternalServerError,
			wantErr:      "failed to fetch branch",
		},
		{
			name:       "newline around the tag sha is trimmed",
			releaseID:  431849689,
			tag:        "v0.4.0",
			commitish:  "main",
			tagStatus:  http.StatusOK,
			tagBody:    "\n" + releaseTagSHA + "\n",
			branchName: "main",
			branchSHA:  releaseTipSHA,
			wantCommit: releaseTagSHA,
			wantBranch: "main",
		},
		{
			name:         "empty target_commitish still uses the tag",
			releaseID:    431849689,
			tag:          "v0.4.0",
			commitish:    "",
			tagStatus:    http.StatusOK,
			tagBody:      releaseTagSHA,
			wantCommit:   releaseTagSHA,
			wantBranch:   "",
			noBranchCall: true,
		},
		{
			name:       "tag lookup that returns a non-sha is an error",
			releaseID:  431849689,
			tag:        "v0.4.0",
			commitish:  "main",
			tagStatus:  http.StatusOK,
			tagBody:    "not-a-sha",
			branchName: "main",
			branchSHA:  releaseTipSHA,
			wantErr:    "commit lookup for",
		},
		{
			name:       "slash in the tag name stays in the ref",
			releaseID:  431849689,
			tag:        "release/1.0",
			commitish:  "main",
			tagStatus:  http.StatusOK,
			tagBody:    releaseTagSHA,
			branchName: "main",
			branchSHA:  releaseTipSHA,
			wantCommit: releaseTagSHA,
			wantBranch: "main",
			wantPath:   "/repos/mindersec/minder/commits/tags/release/1.0",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var seen []string
			client := githubTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seen = append(seen, r.URL.EscapedPath())
				writeReleaseFixture(w, r, tt.releaseID, tt.tag, tt.commitish, tt.draft,
					tt.tagStatus, tt.tagBody, tt.branchStatus, tt.branchName, tt.branchSHA, tt.extraCommits)
			}))

			props := properties.NewProperties(map[string]any{
				properties.PropertyUpstreamID: tt.releaseID,
				ReleasePropertyOwner:          releaseTestOwner,
				ReleasePropertyRepo:           releaseTestRepo,
			})
			got, err := getReleaseWrapper(context.Background(), client, false, props)
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				assert.Nil(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantCommit, got[properties.ReleaseCommitSHA])
			assert.Equal(t, tt.wantBranch, got[properties.ReleasePropertyBranch])
			assert.Equal(t, tt.tag, got[properties.ReleasePropertyTag])
			assert.Equal(t, releaseTestOwner, got[ReleasePropertyOwner])
			assert.Equal(t, releaseTestRepo, got[ReleasePropertyRepo])
			assert.Equal(t, getReleaseNameFromParams(releaseTestOwner, releaseTestRepo, tt.tag), got[properties.PropertyName])
			assert.Equal(t, properties.NumericalValueToUpstreamID(tt.releaseID), got[properties.PropertyUpstreamID])
			if tt.wantPath != "" {
				assert.Contains(t, seen, tt.wantPath)
			}
			if tt.forbidPath != "" {
				assert.NotContains(t, seen, tt.forbidPath)
			}
			if tt.noBranchCall {
				for _, path := range seen {
					assert.NotContains(t, path, "/branches/")
				}
			}
		})
	}
}

type commitReply struct {
	status int
	body   string
}

func githubTestClient(t *testing.T, handler http.Handler) *go_github.Client {
	t.Helper()

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	client := go_github.NewClient(server.Client())
	baseURL, err := url.Parse(server.URL + "/")
	require.NoError(t, err)
	client.BaseURL = baseURL
	return client
}

func writeReleaseFixture(
	w http.ResponseWriter,
	r *http.Request,
	releaseID int64,
	tag string,
	commitish string,
	draft bool,
	tagStatus int,
	tagBody string,
	branchStatus int,
	branchName string,
	branchSHA string,
	extra map[string]commitReply,
) {
	prefix := fmt.Sprintf("/repos/%s/%s", releaseTestOwner, releaseTestRepo)
	switch {
	case r.URL.Path == fmt.Sprintf("%s/releases/%d", prefix, releaseID):
		draftJSON := ""
		if draft {
			draftJSON = `,"draft":true`
		}
		writeBody(w, http.StatusOK, "application/json",
			fmt.Sprintf(`{"id":%d,"tag_name":%q,"target_commitish":%q%s}`, releaseID, tag, commitish, draftJSON))
	case strings.HasPrefix(r.URL.Path, prefix+"/branches/"):
		writeBranchFixture(w, r, prefix, commitish, branchStatus, branchName, branchSHA)
	case strings.HasPrefix(r.URL.Path, prefix+"/commits/"):
		ref := strings.TrimPrefix(r.URL.Path, prefix+"/commits/")
		if ref == "tags/"+tag {
			writeCommitReply(w, tagStatus, tagBody)
			return
		}
		reply, ok := extra[ref]
		if !ok {
			writeCommitReply(w, http.StatusUnprocessableEntity, "")
			return
		}
		writeCommitReply(w, reply.status, reply.body)
	default:
		http.NotFound(w, r)
	}
}

func writeBranchFixture(
	w http.ResponseWriter,
	r *http.Request,
	prefix string,
	commitish string,
	branchStatus int,
	branchName string,
	branchSHA string,
) {
	requested := strings.TrimPrefix(r.URL.Path, prefix+"/branches/")
	if requested != commitish || branchStatus == http.StatusNotFound {
		http.NotFound(w, r)
		return
	}
	if branchStatus != 0 && branchStatus != http.StatusOK {
		writeBody(w, branchStatus, "application/json", `{"message":"branch lookup failed"}`)
		return
	}
	name := branchName
	if name == "" {
		name = commitish
	}
	writeBody(w, http.StatusOK, "application/json",
		fmt.Sprintf(`{"name":%q,"commit":{"sha":%q}}`, name, branchSHA))
}

func writeCommitReply(w http.ResponseWriter, status int, body string) {
	if status == 0 {
		status = http.StatusOK
	}
	if status == http.StatusOK {
		writeBody(w, status, "application/vnd.github.v3.sha", body)
		return
	}
	if body == "" {
		body = `{"message":"No commit found for SHA"}`
	}
	writeBody(w, status, "application/json", body)
}

func writeBody(w http.ResponseWriter, status int, contentType string, body string) {
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}
