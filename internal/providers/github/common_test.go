// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package github

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-github/v94/github"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/oauth2"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mindersec/minder/internal/db"
	mock_github "github.com/mindersec/minder/internal/providers/github/mock"
	"github.com/mindersec/minder/internal/providers/oci"
	mock_ratecache "github.com/mindersec/minder/internal/providers/ratecache/mock"
	"github.com/mindersec/minder/internal/verifier/sigstore/container"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	config "github.com/mindersec/minder/pkg/config/server"
	engerrors "github.com/mindersec/minder/pkg/engine/errors"
	provifv1 "github.com/mindersec/minder/pkg/providers/v1"
)

type testGitHub struct {
	t        *testing.T
	gh       *GitHub
	delegate *mock_github.MockDelegate
	cache    *mock_ratecache.MockRestClientCache
	client   *github.Client
}

func newTestGitHubClient(t *testing.T, httpClient *http.Client, baseURL string) *github.Client {
	t.Helper()
	options := make([]github.ClientOptionsFunc, 0, 3)
	if httpClient != nil {
		if httpClient.Transport != nil {
			options = append(options, github.WithTransport(httpClient.Transport))
		}
		if httpClient.Timeout != 0 {
			options = append(options, github.WithTimeout(httpClient.Timeout))
		}
	}
	if baseURL != "" {
		options = append(options, github.WithURLs(&baseURL, nil))
	}
	client, err := github.NewClient(options...)
	require.NoError(t, err)
	return client
}

func setupTest(t *testing.T) *testGitHub {
	t.Helper()
	ctrl := gomock.NewController(t)
	delegate := mock_github.NewMockDelegate(ctrl)
	cache := mock_ratecache.NewMockRestClientCache(ctrl)

	ts := oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "dummy-token"})
	tc := oauth2.NewClient(context.Background(), ts)
	client := newTestGitHubClient(t, tc, "")

	gh := &GitHub{
		client:   client,
		cache:    cache,
		delegate: delegate,
	}

	return &testGitHub{
		t:        t,
		gh:       gh,
		delegate: delegate,
		cache:    cache,
		client:   client,
	}
}

func TestWaitForRateLimitReset(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		inputErr    error
		setupMocks  func(*testGitHub)
		wantErr     bool
		expectedErr error
	}{
		{
			name: "primary rate limit error with reset time under max wait",
			inputErr: &github.RateLimitError{
				Rate: github.Rate{
					Remaining: 0,
					Reset:     github.Timestamp{Time: time.Now().Add(100 * time.Millisecond)},
				},
				Response: &http.Response{
					Request: &http.Request{
						Method: "GET",
						URL:    &url.URL{Path: "/test"},
					},
				},
			},
			setupMocks: func(th *testGitHub) {
				th.delegate.EXPECT().GetCredential().Return(&mockCredential{}).AnyTimes()
				th.delegate.EXPECT().GetOwner().Return("test-owner").AnyTimes()
				th.cache.EXPECT().Set(
					"test-owner",
					gomock.Any(),
					db.ProviderTypeGithub,
					th.gh,
				).Return()
			},
			wantErr: false,
		},
		{
			name: "primary rate limit error with reset time over max wait",
			inputErr: &github.RateLimitError{
				Rate: github.Rate{
					Remaining: 0,
					Reset:     github.Timestamp{Time: time.Now().Add(10 * time.Minute)},
				},
				Response: &http.Response{
					Request: &http.Request{
						Method: "GET",
						URL:    &url.URL{Path: "/test"},
					},
				},
			},
			setupMocks: func(th *testGitHub) {
				th.delegate.EXPECT().GetCredential().Return(&mockCredential{}).AnyTimes()
				th.delegate.EXPECT().GetOwner().Return("test-owner").AnyTimes()
				th.cache.EXPECT().Set(
					"test-owner",
					gomock.Any(),
					db.ProviderTypeGithub,
					th.gh,
				).Return()
			},
			wantErr:     true,
			expectedErr: &engerrors.RateLimitError{Base: &github.RateLimitError{}},
		},
		{
			name: "abuse rate limit error with retry after under max wait",
			inputErr: &github.AbuseRateLimitError{
				RetryAfter: func() *time.Duration {
					d := 100 * time.Millisecond
					return &d
				}(),
				Response: &http.Response{
					Request: &http.Request{
						Method: "GET",
						URL:    &url.URL{Path: "/test"},
					},
				},
			},
			setupMocks: func(th *testGitHub) {
				th.delegate.EXPECT().GetCredential().Return(&mockCredential{}).AnyTimes()
				th.delegate.EXPECT().GetOwner().Return("test-owner").AnyTimes()
				th.cache.EXPECT().Set(
					"test-owner",
					gomock.Any(),
					db.ProviderTypeGithub,
					th.gh,
				).Return()
			},
			wantErr: false,
		},
		{
			name:       "non-rate limit error",
			inputErr:   errors.New("random error"),
			setupMocks: func(_ *testGitHub) {},
			wantErr:    false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			th := setupTest(t)
			tt.setupMocks(th)

			ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
			defer cancel()

			err := th.gh.waitForRateLimitReset(ctx, tt.inputErr)

			if tt.wantErr {
				require.Error(t, err)
				if tt.expectedErr != nil {
					assert.IsType(t, tt.expectedErr, err)
				}
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestPerformWithRetry(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		operation  func() (string, error)
		wantErr    bool
		wantResult string
	}{
		{
			name: "successful operation",
			operation: func() (string, error) {
				return "success", nil
			},
			wantErr:    false,
			wantResult: "success",
		},
		{
			name: "permanent error",
			operation: func() (string, error) {
				return "", errors.New("permanent error")
			},
			wantErr: true,
		},
		{
			name: "rate limit error then success",
			operation: func() (string, error) {
				return "", &github.RateLimitError{
					Rate: github.Rate{
						Remaining: 0,
						Reset:     github.Timestamp{Time: time.Now().Add(1 * time.Second)},
					},
				}
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			result, err := performWithRetry(context.Background(), tt.operation)

			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.wantResult, result)
			}
		})
	}
}

type mockCredential struct {
	provifv1.GitHubCredential
}

func (*mockCredential) GetCacheKey() string {
	return "mock-cache-key"
}

func (*mockCredential) GetAsContainerAuthenticator(owner string) authn.Authenticator {
	return &authn.Basic{
		Username: owner,
		Password: "mock-token",
	}
}

func TestListPackagesByRepository(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name           string
		owner          string
		artifactType   string
		repositoryId   int64
		pageNumber     int
		itemsPerPage   int
		setupMocks     func(*testGitHub)
		expectedResult []*github.Package
		expectedError  error
	}{
		{
			name:         "successful listing with single page",
			owner:        "test-owner",
			artifactType: "container",
			repositoryId: 123,
			pageNumber:   1,
			itemsPerPage: 100,
			setupMocks: func(th *testGitHub) {
				ctrl := gomock.NewController(t)
				mockDelegate := mock_github.NewMockDelegate(ctrl)
				mockDelegate.EXPECT().IsOrg().Return(true)
				th.gh.delegate = mockDelegate

				client := &http.Client{
					Transport: &mockTransport{
						response: &http.Response{
							StatusCode: http.StatusOK,
							Body: io.NopCloser(strings.NewReader(`[
								{
									"id": 1,
									"name": "package1",
									"repository": {
										"id": 123
									}
								}
							]`)),
							Header: make(http.Header),
						},
					},
				}

				ghClient := newTestGitHubClient(t, client, "")
				th.gh.packageListingClient = ghClient
				th.gh.client = ghClient
			},
			expectedResult: []*github.Package{
				{
					ID:         new(int64(1)),
					Name:       new("package1"),
					Repository: &github.Repository{ID: new(int64(123))},
				},
			},
		},
		{
			name:         "no package listing client available",
			owner:        "test-owner",
			artifactType: "container",
			repositoryId: 123,
			pageNumber:   1,
			itemsPerPage: 100,
			setupMocks: func(th *testGitHub) {
				ctrl := gomock.NewController(t)
				mockDelegate := mock_github.NewMockDelegate(ctrl)
				th.gh.delegate = mockDelegate

				th.gh.packageListingClient = nil
				th.gh.client = nil
			},
			expectedError: ErrNoPackageListingClient,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			th := setupTest(t)
			tt.setupMocks(th)

			result, err := th.gh.ListPackagesByRepository(
				context.Background(),
				tt.owner,
				tt.artifactType,
				tt.repositoryId,
				tt.pageNumber,
				tt.itemsPerPage,
			)

			if tt.expectedError != nil {
				assert.Error(t, err)
				assert.Equal(t, tt.expectedError, err)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.expectedResult, result)
			}
		})
	}
}

func TestGetPackageVersions(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		owner          string
		packageType    string
		packageName    string
		setupMocks     func(*testGitHub)
		expectedResult []*github.PackageVersion
		expectedError  error
	}{
		{
			name:        "successful version listing with single page",
			owner:       "test-owner",
			packageType: "container",
			packageName: "test-package",
			setupMocks: func(th *testGitHub) {
				ctrl := gomock.NewController(t)
				mockDelegate := mock_github.NewMockDelegate(ctrl)
				mockDelegate.EXPECT().IsOrg().Return(true)
				th.gh.delegate = mockDelegate

				client := &http.Client{
					Transport: &mockTransport{
						response: &http.Response{
							StatusCode: http.StatusOK,
							Body: io.NopCloser(strings.NewReader(`[
								{
									"id": 1,
									"name": "1.0.0"
								}
							]`)),
							Header: make(http.Header),
						},
					},
				}
				ghClient := newTestGitHubClient(t, client, "")
				th.gh.client = ghClient
			},
			expectedResult: []*github.PackageVersion{
				{
					ID:   new(int64(1)),
					Name: new("1.0.0"),
				},
			},
		},
		{
			name:        "successful version listing with multiple versions",
			owner:       "test-owner",
			packageType: "container",
			packageName: "test-package",
			setupMocks: func(th *testGitHub) {
				ctrl := gomock.NewController(t)
				mockDelegate := mock_github.NewMockDelegate(ctrl)
				mockDelegate.EXPECT().IsOrg().Return(true)
				th.gh.delegate = mockDelegate

				client := &http.Client{
					Transport: &mockTransport{
						response: &http.Response{
							StatusCode: http.StatusOK,
							Body: io.NopCloser(strings.NewReader(`[
								{
									"id": 1,
									"name": "1.0.0"
								},
								{
									"id": 2,
									"name": "1.1.0"
								},
								{
									"id": 3,
									"name": "2.0.0"
								}
							]`)),
							Header: make(http.Header),
						},
					},
				}
				ghClient := newTestGitHubClient(t, client, "")
				th.gh.client = ghClient
			},
			expectedResult: []*github.PackageVersion{
				{
					ID:   new(int64(1)),
					Name: new("1.0.0"),
				},
				{
					ID:   new(int64(2)),
					Name: new("1.1.0"),
				},
				{
					ID:   new(int64(3)),
					Name: new("2.0.0"),
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			th := setupTest(t)
			tt.setupMocks(th)

			result, err := th.gh.getPackageVersions(
				context.Background(),
				tt.owner,
				tt.packageType,
				tt.packageName,
			)

			if tt.expectedError != nil {
				assert.Error(t, err)
				assert.Equal(t, tt.expectedError.Error(), err.Error())
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.expectedResult, result)
			}
		})
	}
}

func TestGetPackageVersionsEscapesUserNameOnce(t *testing.T) {
	t.Parallel()

	var paths []string
	transport := &pathRecordingTransport{
		responses: []*http.Response{
			{
				StatusCode: http.StatusOK,
				Body: io.NopCloser(strings.NewReader(`[
					{
						"id": 1,
						"name": "1.0.0"
					}
				]`)),
				Header: http.Header{
					"Link": []string{`<https://api.github.com/users/test-owner/packages/container/foo%2Fbar/versions?page=2>; rel="next"`},
				},
			},
			{
				StatusCode: http.StatusOK,
				Body: io.NopCloser(strings.NewReader(`[
					{
						"id": 2,
						"name": "2.0.0"
					}
				]`)),
				Header: make(http.Header),
			},
		},
		paths: &paths,
	}

	th := setupTest(t)
	th.delegate.EXPECT().IsOrg().Return(false).AnyTimes()
	th.gh.client = newTestGitHubClient(t, &http.Client{Transport: transport}, "")

	result, err := th.gh.getPackageVersions(context.Background(), "test-owner", "container", "foo/bar")
	require.NoError(t, err)
	require.Len(t, result, 2)
	require.Equal(t, new(int64(1)), result[0].ID)
	require.Equal(t, new(int64(2)), result[1].ID)

	require.Len(t, paths, 2)
	require.Contains(t, paths[0], "/foo%2Fbar/versions")
	require.Contains(t, paths[1], "/foo%2Fbar/versions")
	require.NotContains(t, paths[1], "%252F")
}

func TestGetArtifactVersions(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		owner          string
		artifactType   string
		artifactName   string
		pageNumber     int32
		itemsPerPage   int32
		setupMocks     func(*testGitHub)
		expectedResult []*minderv1.ArtifactVersion
		expectedError  error
	}{
		{
			name:         "successful fetch",
			owner:        "test-owner",
			artifactType: "container",
			artifactName: "test-package",
			pageNumber:   1,
			itemsPerPage: 100,
			setupMocks: func(th *testGitHub) {
				ctrl := gomock.NewController(t)
				mockDelegate := mock_github.NewMockDelegate(ctrl)
				mockDelegate.EXPECT().IsOrg().Return(true)
				th.gh.delegate = mockDelegate

				client := &http.Client{
					Transport: &mockTransport{
						response: &http.Response{
							StatusCode: http.StatusOK,
							Body: io.NopCloser(strings.NewReader(`[
								{
									"id": 123,
									"name": "1",
									"created_at": "2023-01-01T00:00:00Z",
									"metadata": {
										"container": {
											"tags": ["latest"]
										}
									}
								}
							]`)),
							Header: make(http.Header),
						},
					},
				}

				ghClient := newTestGitHubClient(t, client, "")
				th.gh.client = ghClient
			},
			expectedResult: []*minderv1.ArtifactVersion{
				{
					VersionId: 0,
					Tags:      []string{"latest"},
					Sha:       "1",
					CreatedAt: timestamppb.New(time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC)),
				},
			},
			expectedError: nil,
		},
		{
			name:         "server error",
			owner:        "test-owner",
			artifactType: "container",
			artifactName: "test-package",
			pageNumber:   1,
			itemsPerPage: 100,
			setupMocks: func(th *testGitHub) {
				th.delegate.EXPECT().IsOrg().Return(true).AnyTimes()

				client := &http.Client{
					Transport: &mockTransport{
						response: &http.Response{
							StatusCode: http.StatusUnauthorized,
							Body:       io.NopCloser(strings.NewReader(`{"message": "Bad credentials"}`)),
						},
					},
				}

				ghClient := newTestGitHubClient(t, client, "")
				th.gh.packageListingClient = ghClient
			},
			expectedResult: nil,
			expectedError:  errors.New("error retrieving artifact versions: GET https://api.github.com/orgs/test-owner/packages/container/test-package/versions?package_type=container&page=1&per_page=100&state=active: 401 Bad credentials []"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			th := setupTest(t)
			tt.setupMocks(th)

			result, err := th.gh.GetArtifactVersions(
				context.Background(),
				&minderv1.Artifact{
					Owner: tt.owner,
					Type:  tt.artifactType,
					Name:  tt.artifactName,
				},
				&testFilter{
					pageNumber:   tt.pageNumber,
					itemsPerPage: tt.itemsPerPage,
				},
			)

			if tt.expectedError != nil {
				assert.Error(t, err)
				assert.Equal(t, tt.expectedError.Error(), err.Error())
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.expectedResult, result)
			}
		})
	}
}

type testFilter struct {
	pageNumber   int32
	itemsPerPage int32
}

func (f *testFilter) GetPageNumber() int32   { return f.pageNumber }
func (f *testFilter) GetItemsPerPage() int32 { return f.itemsPerPage }
func (f *testFilter) IsSkippable(_ time.Time, _ []string) error {
	_ = f
	return nil
}

type mockTransport struct {
	response *http.Response
}

func (t *mockTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return t.response, nil
}

type pathRecordingTransport struct {
	responses []*http.Response
	current   int
	paths     *[]string
}

func (t *pathRecordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.paths != nil {
		*t.paths = append(*t.paths, req.URL.EscapedPath())
	}
	if t.current >= len(t.responses) {
		return nil, errors.New("no more responses")
	}
	resp := t.responses[t.current]
	t.current++
	return resp, nil
}

// mockTransportError simulates a network-level failure where the HTTP client
// returns an error with a nil *http.Response (e.g., DNS failure, TCP timeout).
type mockTransportError struct {
	err error
}

func (t *mockTransportError) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, t.err
}

func TestIsMinderHook(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		hook         *github.Hook
		hostURL      string
		wantIsMinder bool
		wantErr      bool
	}{
		{
			name: "valid minder hook",
			hook: &github.Hook{
				Config: &github.HookConfig{
					URL: new("https://minder.example.com/webhook"),
				},
			},
			hostURL:      "minder.example.com",
			wantIsMinder: true,
			wantErr:      false,
		},
		{
			name: "non-minder hook",
			hook: &github.Hook{
				Config: &github.HookConfig{
					URL: new("https://other-service.com/webhook"),
				},
			},
			hostURL:      "minder.example.com",
			wantIsMinder: false,
			wantErr:      false,
		},
		{
			name: "empty hook config",
			hook: &github.Hook{
				Config: &github.HookConfig{},
			},
			hostURL:      "minder.example.com",
			wantIsMinder: false,
			wantErr:      true,
		},
		{
			name: "invalid URL in hook config",
			hook: &github.Hook{
				Config: &github.HookConfig{
					URL: new("://invalid-url"),
				},
			},
			hostURL:      "minder.example.com",
			wantIsMinder: false,
			wantErr:      true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			isMinder, err := IsMinderHook(tt.hook, tt.hostURL)

			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.wantIsMinder, isMinder)
			}
		})
	}
}

func TestCreateHook(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		owner       string
		repo        string
		hook        *github.Hook
		setupMocks  func(*testGitHub)
		wantHook    *github.Hook
		wantErr     bool
		expectedErr error
	}{
		{
			name:  "successful hook creation",
			owner: "test-owner",
			repo:  "test-repo",
			hook: &github.Hook{
				Config: &github.HookConfig{
					URL:         new("https://minder.example.com/webhook"),
					ContentType: new("json"),
				},
				Events: []string{"push", "pull_request"},
				Active: new(true),
			},
			setupMocks: func(th *testGitHub) {
				client := &http.Client{
					Transport: &mockTransport{
						response: &http.Response{
							StatusCode: http.StatusCreated,
							Body: io.NopCloser(strings.NewReader(`{
								"id": 1,
								"url": "https://api.github.com/repos/test-owner/test-repo/hooks/1",
								"config": {
									"url": "https://minder.example.com/webhook",
									"content_type": "json"
								},
								"events": ["push", "pull_request"],
								"active": true
							}`)),
							Header: make(http.Header),
						},
					},
				}
				ghClient := newTestGitHubClient(t, client, "")
				th.gh.client = ghClient
			},
			wantHook: &github.Hook{
				ID:  new(int64(1)),
				URL: new("https://api.github.com/repos/test-owner/test-repo/hooks/1"),
				Config: &github.HookConfig{
					URL:         new("https://minder.example.com/webhook"),
					ContentType: new("json"),
				},
				Events: []string{"push", "pull_request"},
				Active: new(true),
			},
			wantErr: false,
		},
		{
			name:  "unauthorized error",
			owner: "test-owner",
			repo:  "test-repo",
			hook: &github.Hook{
				Config: &github.HookConfig{
					URL: new("https://minder.example.com/webhook"),
				},
			},
			setupMocks: func(th *testGitHub) {
				client := &http.Client{
					Transport: &mockTransport{
						response: &http.Response{
							StatusCode: http.StatusUnauthorized,
							Body:       io.NopCloser(strings.NewReader(`{"message": "Bad credentials"}`)),
							Header:     make(http.Header),
						},
					},
				}
				ghClient := newTestGitHubClient(t, client, "")
				th.gh.client = ghClient
			},
			wantErr: true,
			expectedErr: &github.ErrorResponse{
				Response: &http.Response{
					StatusCode: http.StatusUnauthorized,
				},
				Message: "Bad credentials",
			},
		},
		{
			name:  "repository not found",
			owner: "test-owner",
			repo:  "test-repo",
			hook: &github.Hook{
				Config: &github.HookConfig{
					URL: new("https://minder.example.com/webhook"),
				},
			},
			setupMocks: func(th *testGitHub) {
				client := &http.Client{
					Transport: &mockTransport{
						response: &http.Response{
							StatusCode: http.StatusNotFound,
							Body:       io.NopCloser(strings.NewReader(`{"message": "Not Found"}`)),
							Header:     make(http.Header),
						},
					},
				}
				ghClient := newTestGitHubClient(t, client, "")
				th.gh.client = ghClient
			},
			wantErr: true,
			expectedErr: &github.ErrorResponse{
				Response: &http.Response{
					StatusCode: http.StatusNotFound,
				},
				Message: "Not Found",
			},
		},
		{
			name:  "rate limit exceeded",
			owner: "test-owner",
			repo:  "test-repo",
			hook: &github.Hook{
				Config: &github.HookConfig{
					URL: new("https://minder.example.com/webhook"),
				},
			},
			setupMocks: func(th *testGitHub) {
				headers := make(http.Header)
				headers.Set("X-RateLimit-Limit", "60")
				headers.Set("X-RateLimit-Remaining", "0")
				headers.Set("X-RateLimit-Reset", fmt.Sprint(time.Now().Add(1*time.Hour).Unix()))
				headers.Set("Content-Type", "application/json; charset=utf-8")

				client := &http.Client{
					Transport: &mockTransport{
						response: &http.Response{
							StatusCode: http.StatusForbidden,
							Body: io.NopCloser(strings.NewReader(`{
								"message": "API rate limit exceeded for xxx.xxx.xxx.xxx",
								"documentation_url": "https://docs.github.com/rest/overview/resources-in-the-rest-api#rate-limiting"
							}`)),
							Header: headers,
							Request: &http.Request{
								Method: "GET",
								URL: &url.URL{
									Scheme: "https",
									Host:   "api.github.com",
									Path:   "/repos/test-owner/test-repo/hooks",
								},
							},
						},
					},
				}
				ghClient := newTestGitHubClient(t, client, "")
				th.gh.client = ghClient

				th.delegate.EXPECT().GetCredential().Return(&mockCredential{}).AnyTimes()
				th.delegate.EXPECT().GetOwner().Return("test-owner").AnyTimes()
				th.cache.EXPECT().Set(
					"test-owner",
					gomock.Any(),
					db.ProviderTypeGithub,
					th.gh,
				).AnyTimes()
			},
			wantErr:     true,
			expectedErr: &engerrors.RateLimitError{Base: &github.RateLimitError{}},
		},
		{
			name:  "rate limit error then success",
			owner: "test-owner",
			repo:  "test-repo",
			hook: &github.Hook{
				Config: &github.HookConfig{
					URL:         new("https://minder.example.com/webhook"),
					ContentType: new("json"),
				},
				Events: []string{"push", "pull_request"},
				Active: new(true),
			},
			setupMocks: func(th *testGitHub) {
				var calls int
				followUp := &http.Response{
					StatusCode: http.StatusCreated,
					Body: io.NopCloser(strings.NewReader(`{
						"id": 1,
						"url": "https://api.github.com/repos/test-owner/test-repo/hooks/1",
						"config": {
							"url": "https://minder.example.com/webhook",
							"content_type": "json"
						},
						"events": ["push", "pull_request"],
						"active": true
					}`)),
					Header: make(http.Header),
				}
				th.gh.client = newPrimaryRateLimitClient(
					th, http.MethodPost, "/repos/test-owner/test-repo/hooks", 100*time.Millisecond, followUp, &calls,
				)
			},
			wantHook: &github.Hook{
				ID:  new(int64(1)),
				URL: new("https://api.github.com/repos/test-owner/test-repo/hooks/1"),
				Config: &github.HookConfig{
					URL:         new("https://minder.example.com/webhook"),
					ContentType: new("json"),
				},
				Events: []string{"push", "pull_request"},
				Active: new(true),
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			th := setupTest(t)
			tt.setupMocks(th)

			hook, err := th.gh.CreateHook(context.Background(), tt.owner, tt.repo, tt.hook)

			if tt.wantErr {
				assert.Error(t, err)
				if tt.expectedErr != nil {
					assert.IsType(t, tt.expectedErr, err)

					var ghErr *github.ErrorResponse
					if errors.As(err, &ghErr) {
						var expectedErr *github.ErrorResponse
						errors.As(tt.expectedErr, &expectedErr)
						assert.Equal(t, expectedErr.Message, ghErr.Message)
						assert.Equal(t, expectedErr.Response.StatusCode, ghErr.Response.StatusCode)
					}

					var rateLimitErr *github.RateLimitError
					if errors.As(err, &rateLimitErr) {
						// For rate limit errors, we just check the type match
						// since the specific rate limit details may vary
						var rateLimitError *github.RateLimitError
						ok := errors.As(tt.expectedErr, &rateLimitError)
						assert.True(t, ok)
					}
				}
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.wantHook, hook)
			}
		})
	}
}

func TestCanHandleOwner(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		provider db.Provider
		owner    string
		want     bool
	}{
		{
			name: "github app provider with matching owner",
			provider: db.Provider{
				Name:  "github-app-test-owner",
				Class: db.ProviderClassGithubApp,
			},
			owner: "test-owner",
			want:  true,
		},
		{
			name: "github app provider with non-matching owner",
			provider: db.Provider{
				Name:  "github-app-different-owner",
				Class: db.ProviderClassGithubApp,
			},
			owner: "test-owner",
			want:  false,
		},
		{
			name: "github provider class",
			provider: db.Provider{
				Name:  "any-name",
				Class: db.ProviderClassGithub,
			},
			owner: "test-owner",
			want:  true,
		},
		{
			name: "non-github provider class",
			provider: db.Provider{
				Name:  "any-name",
				Class: "other-provider",
			},
			owner: "test-owner",
			want:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := CanHandleOwner(context.Background(), tt.provider, tt.owner)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestNewFallbackTokenClient(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		appConfig config.ProviderConfig
		wantNil   bool
	}{
		{
			name: "valid fallback token",
			appConfig: config.ProviderConfig{
				GitHubApp: &config.GitHubAppConfig{
					FallbackToken: "valid-token",
				},
			},
			wantNil: false,
		},
		{
			name: "empty fallback token",
			appConfig: config.ProviderConfig{
				GitHubApp: &config.GitHubAppConfig{
					FallbackToken: "",
				},
			},
			wantNil: true,
		},
		{
			name: "nil github app config",
			appConfig: config.ProviderConfig{
				GitHubApp: nil,
			},
			wantNil: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			client, err := NewFallbackTokenClient(tt.appConfig)
			require.NoError(t, err)
			if tt.wantNil {
				assert.Nil(t, client)
			} else {
				assert.NotNil(t, client)
			}
		})
	}
}

func TestStartCheckRun(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		owner       string
		repo        string
		opts        *github.CreateCheckRunRequest
		setupMocks  func(*testGitHub)
		wantErr     bool
		expectedErr error
	}{
		{
			name:  "successful check run creation",
			owner: "test-owner",
			repo:  "test-repo",
			opts: &github.CreateCheckRunRequest{
				Name:      "test-check",
				HeadSHA:   "abc123",
				Status:    new("in_progress"),
				StartedAt: &github.Timestamp{Time: time.Now()},
			},
			setupMocks: func(th *testGitHub) {
				client := &http.Client{
					Transport: &mockTransport{
						response: &http.Response{
							StatusCode: http.StatusCreated,
							Body: io.NopCloser(strings.NewReader(`{
								"id": 1,
								"name": "test-check",
								"head_sha": "abc123",
								"status": "in_progress"
							}`)),
							Header: make(http.Header),
						},
					},
				}
				ghClient := newTestGitHubClient(t, client, "")
				th.gh.client = ghClient
			},
			wantErr: false,
		},
		{
			name:  "missing check permissions",
			owner: "test-owner",
			repo:  "test-repo",
			opts: &github.CreateCheckRunRequest{
				Name:    "test-check",
				HeadSHA: "abc123",
			},
			setupMocks: func(th *testGitHub) {
				client := &http.Client{
					Transport: &mockTransport{
						response: &http.Response{
							StatusCode: http.StatusForbidden,
							Body:       io.NopCloser(strings.NewReader(`{"message": "Resource not accessible by integration"}`)),
							Header:     make(http.Header),
						},
					},
				}
				ghClient := newTestGitHubClient(t, client, "")
				th.gh.client = ghClient
			},
			wantErr:     true,
			expectedErr: ErroNoCheckPermissions,
		},
		{
			name:  "nil response on network error",
			owner: "test-owner",
			repo:  "test-repo",
			opts: &github.CreateCheckRunRequest{
				Name:    "test-check",
				HeadSHA: "abc123",
			},
			setupMocks: func(th *testGitHub) {
				client := &http.Client{
					Transport: &mockTransportError{
						err: errors.New("connection refused"),
					},
				}
				ghClient := newTestGitHubClient(t, client, "")
				th.gh.client = ghClient
			},
			wantErr: true,
		},
		{
			name:  "non-403 error returns actual error",
			owner: "test-owner",
			repo:  "test-repo",
			opts: &github.CreateCheckRunRequest{
				Name:    "test-check",
				HeadSHA: "abc123",
			},
			setupMocks: func(th *testGitHub) {
				client := &http.Client{
					Transport: &mockTransport{
						response: &http.Response{
							StatusCode: http.StatusInternalServerError,
							Body:       io.NopCloser(strings.NewReader(`{"message": "Internal Server Error"}`)),
							Header:     make(http.Header),
						},
					},
				}
				ghClient := newTestGitHubClient(t, client, "")
				th.gh.client = ghClient
			},
			wantErr: true,
		},
		{
			name:  "rate limit error then success",
			owner: "test-owner",
			repo:  "test-repo",
			opts: &github.CreateCheckRunRequest{
				Name:    "test-check",
				HeadSHA: "abc123",
			},
			setupMocks: func(th *testGitHub) {
				var calls int
				followUp := &http.Response{
					StatusCode: http.StatusCreated,
					Body: io.NopCloser(strings.NewReader(`{
						"id": 1,
						"name": "test-check",
						"head_sha": "abc123"
					}`)),
					Header: make(http.Header),
				}
				th.gh.client = newPrimaryRateLimitClient(
					th, http.MethodPost, "/repos/test-owner/test-repo/check-runs", 100*time.Millisecond, followUp, &calls,
				)
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			th := setupTest(t)
			tt.setupMocks(th)

			run, err := th.gh.StartCheckRun(context.Background(), tt.owner, tt.repo, tt.opts)

			if tt.wantErr {
				assert.Error(t, err)
				if tt.expectedErr != nil {
					assert.Equal(t, tt.expectedErr, err)
				}
			} else {
				assert.NoError(t, err)
				assert.NotNil(t, run)
				assert.Equal(t, tt.opts.Name, run.GetName())
				assert.Equal(t, tt.opts.HeadSHA, run.GetHeadSHA())
			}
		})
	}
}

func TestUpdateCheckRun(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		owner       string
		repo        string
		checkRunID  int64
		opts        *github.UpdateCheckRunRequest
		setupMocks  func(*testGitHub)
		wantErr     bool
		expectedErr error
	}{
		{
			name:       "successful check run update",
			owner:      "test-owner",
			repo:       "test-repo",
			checkRunID: 1,
			opts: &github.UpdateCheckRunRequest{
				Name:       new("test-check"),
				Status:     new("completed"),
				Conclusion: new("success"),
			},
			setupMocks: func(th *testGitHub) {
				client := &http.Client{
					Transport: &mockTransport{
						response: &http.Response{
							StatusCode: http.StatusOK,
							Body: io.NopCloser(strings.NewReader(`{
								"id": 1,
								"name": "test-check",
								"status": "completed",
								"conclusion": "success"
							}`)),
							Header: make(http.Header),
						},
					},
				}
				ghClient := newTestGitHubClient(t, client, "")
				th.gh.client = ghClient
			},
			wantErr: false,
		},
		{
			name:       "missing check permissions",
			owner:      "test-owner",
			repo:       "test-repo",
			checkRunID: 1,
			opts: &github.UpdateCheckRunRequest{
				Name:   new("test-check"),
				Status: new("completed"),
			},
			setupMocks: func(th *testGitHub) {
				client := &http.Client{
					Transport: &mockTransport{
						response: &http.Response{
							StatusCode: http.StatusForbidden,
							Body:       io.NopCloser(strings.NewReader(`{"message": "Resource not accessible by integration"}`)),
							Header:     make(http.Header),
						},
					},
				}
				ghClient := newTestGitHubClient(t, client, "")
				th.gh.client = ghClient
			},
			wantErr:     true,
			expectedErr: ErroNoCheckPermissions,
		},
		{
			name:       "nil response on network error",
			owner:      "test-owner",
			repo:       "test-repo",
			checkRunID: 1,
			opts: &github.UpdateCheckRunRequest{
				Name:   new("test-check"),
				Status: new("completed"),
			},
			setupMocks: func(th *testGitHub) {
				client := &http.Client{
					Transport: &mockTransportError{
						err: errors.New("connection refused"),
					},
				}
				ghClient := newTestGitHubClient(t, client, "")
				th.gh.client = ghClient
			},
			wantErr: true,
		},
		{
			name:       "rate limit error then success",
			owner:      "test-owner",
			repo:       "test-repo",
			checkRunID: 1,
			opts: &github.UpdateCheckRunRequest{
				Name:       new("test-check"),
				Status:     new("completed"),
				Conclusion: new("success"),
			},
			setupMocks: func(th *testGitHub) {
				var calls int
				followUp := &http.Response{
					StatusCode: http.StatusOK,
					Body: io.NopCloser(strings.NewReader(`{
						"id": 1,
						"name": "test-check",
						"status": "completed",
						"conclusion": "success"
					}`)),
					Header: make(http.Header),
				}
				th.gh.client = newPrimaryRateLimitClient(
					th, http.MethodPatch, "/repos/test-owner/test-repo/check-runs/1", 100*time.Millisecond, followUp, &calls,
				)
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			th := setupTest(t)
			tt.setupMocks(th)

			run, err := th.gh.UpdateCheckRun(context.Background(), tt.owner, tt.repo, tt.checkRunID, tt.opts)

			if tt.wantErr {
				assert.Error(t, err)
				if tt.expectedErr != nil {
					assert.Equal(t, tt.expectedErr, err)
				}
			} else {
				assert.NoError(t, err)
				assert.NotNil(t, run)
				assert.Equal(t, *tt.opts.Name, run.GetName())
				assert.Equal(t, *tt.opts.Status, run.GetStatus())
				assert.Equal(t, *tt.opts.Conclusion, run.GetConclusion())
			}
		})
	}
}

func TestListFiles(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		owner    string
		repo     string
		prNumber int
		perPage  int

		pageNumber    int
		setupMocks    func(*testGitHub)
		wantFiles     []*github.CommitFile
		wantResponse  *github.Response
		wantErr       bool
		expectedError error
	}{
		{
			name:       "successful listing with single file",
			owner:      "test-owner",
			repo:       "test-repo",
			prNumber:   123,
			perPage:    30,
			pageNumber: 1,
			setupMocks: func(th *testGitHub) {
				client := &http.Client{
					Transport: &mockTransport{
						response: &http.Response{
							StatusCode: http.StatusOK,
							Body: io.NopCloser(strings.NewReader(`[
								{
									"sha": "abc123",
									"filename": "test.go",
									"status": "modified",
									"additions": 10,
									"deletions": 5,
									"changes": 15
								}
							]`)),
							Header: make(http.Header),
						},
					},
				}
				ghClient := newTestGitHubClient(t, client, "")
				th.gh.client = ghClient
			},
			wantFiles: []*github.CommitFile{
				{
					SHA:       new("abc123"),
					Filename:  new("test.go"),
					Status:    new("modified"),
					Additions: new(10),
					Deletions: new(5),
					Changes:   new(15),
				},
			},
			wantErr: false,
		},
		{
			name:       "rate limit error then success",
			owner:      "test-owner",
			repo:       "test-repo",
			prNumber:   123,
			perPage:    30,
			pageNumber: 1,
			setupMocks: func(th *testGitHub) {
				rateLimitHeaders := make(http.Header)
				rateLimitHeaders.Set("X-RateLimit-Remaining", "0")
				rateLimitHeaders.Set("X-RateLimit-Reset", fmt.Sprint(time.Now().Add(100*time.Millisecond).Unix()))

				th.delegate.EXPECT().GetCredential().Return(&mockCredential{}).AnyTimes()
				th.delegate.EXPECT().GetOwner().Return("test-owner").AnyTimes()
				th.cache.EXPECT().Set(
					"test-owner",
					gomock.Any(),
					db.ProviderTypeGithub,
					th.gh,
				).AnyTimes()

				responses := []*http.Response{
					{
						StatusCode: http.StatusForbidden,
						Body: io.NopCloser(strings.NewReader(`{
							"message": "API rate limit exceeded",
							"documentation_url": "https://docs.github.com/rest/overview/resources-in-the-rest-api#rate-limiting"
						}`)),
						Header:  rateLimitHeaders,
						Request: &http.Request{Method: "GET", URL: &url.URL{Path: "/test"}},
					},
					{
						StatusCode: http.StatusOK,
						Body: io.NopCloser(strings.NewReader(`[
							{
								"sha": "abc123",
								"filename": "test.go",
								"status": "modified",
								"additions": 10,
								"deletions": 5,
								"changes": 15
							}
						]`)),
						Header: make(http.Header),
					},
				}

				var currentResponse int
				client := &http.Client{
					Transport: &mockTransportSequence{
						responses: responses,
						current:   &currentResponse,
					},
				}
				ghClient := newTestGitHubClient(t, client, "")
				th.gh.client = ghClient
			},
			wantFiles: []*github.CommitFile{
				{
					SHA:       new("abc123"),
					Filename:  new("test.go"),
					Status:    new("modified"),
					Additions: new(10),
					Deletions: new(5),
					Changes:   new(15),
				},
			},
			wantErr: false,
		},
		{
			name:       "permanent error",
			owner:      "test-owner",
			repo:       "test-repo",
			prNumber:   123,
			perPage:    30,
			pageNumber: 1,
			setupMocks: func(th *testGitHub) {
				client := &http.Client{
					Transport: &mockTransport{
						response: &http.Response{
							StatusCode: http.StatusNotFound,
							Body:       io.NopCloser(strings.NewReader(`{"message": "Not Found"}`)),
							Header:     make(http.Header),
						},
					},
				}
				ghClient := newTestGitHubClient(t, client, "")
				th.gh.client = ghClient
			},
			wantErr:       true,
			expectedError: &github.ErrorResponse{Response: &http.Response{StatusCode: http.StatusNotFound}, Message: "Not Found"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			th := setupTest(t)
			tt.setupMocks(th)

			files, resp, err := th.gh.ListFiles(
				context.Background(),
				tt.owner,
				tt.repo,
				tt.prNumber,
				tt.perPage,
				tt.pageNumber,
			)

			if tt.wantErr {
				assert.Error(t, err)
				if tt.expectedError != nil {
					var ghErr *github.ErrorResponse
					if errors.As(err, &ghErr) {
						expectedGHErr := tt.expectedError.(*github.ErrorResponse)
						assert.Equal(t, expectedGHErr.Response.StatusCode, ghErr.Response.StatusCode)
						assert.Equal(t, expectedGHErr.Message, ghErr.Message)
					}
				}
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.wantFiles, files)
				if tt.wantResponse != nil {
					assert.Equal(t, tt.wantResponse, resp)
				}
			}
		})
	}
}

type mockTransportSequence struct {
	responses []*http.Response
	current   *int
}

func (t *mockTransportSequence) RoundTrip(*http.Request) (*http.Response, error) {
	if *t.current >= len(t.responses) {
		return nil, errors.New("no more responses")
	}
	resp := t.responses[*t.current]
	*t.current++
	return resp, nil
}

func TestListAllRepositories(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		setupMocks    func(*testGitHub)
		expectedRepos []*minderv1.Repository
		expectedError error
	}{
		{
			name: "successful repository listing",
			setupMocks: func(th *testGitHub) {
				expectedRepos := []*minderv1.Repository{
					{
						Name:     "repo1",
						Owner:    "test-owner",
						CloneUrl: "https://github.com/test-owner/repo1.git",
					},
					{
						Name:     "repo2",
						Owner:    "test-owner",
						CloneUrl: "https://github.com/test-owner/repo2.git",
					},
				}
				th.delegate.EXPECT().ListAllRepositories(gomock.Any()).Return(expectedRepos, nil)
			},
			expectedRepos: []*minderv1.Repository{
				{
					Name:     "repo1",
					Owner:    "test-owner",
					CloneUrl: "https://github.com/test-owner/repo1.git",
				},
				{
					Name:     "repo2",
					Owner:    "test-owner",
					CloneUrl: "https://github.com/test-owner/repo2.git",
				},
			},
			expectedError: nil,
		},
		{
			name: "error listing repositories",
			setupMocks: func(th *testGitHub) {
				th.delegate.EXPECT().ListAllRepositories(gomock.Any()).
					Return(nil, errors.New("failed to list repositories"))
			},
			expectedRepos: nil,
			expectedError: errors.New("failed to list repositories"),
		},
		{
			name: "empty repository list",
			setupMocks: func(th *testGitHub) {
				th.delegate.EXPECT().ListAllRepositories(gomock.Any()).
					Return([]*minderv1.Repository{}, nil)
			},
			expectedRepos: []*minderv1.Repository{},
			expectedError: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			th := setupTest(t)
			tt.setupMocks(th)

			repos, err := th.gh.ListAllRepositories(context.Background())

			if tt.expectedError != nil {
				assert.Error(t, err)
				assert.Equal(t, tt.expectedError.Error(), err.Error())
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.expectedRepos, repos)
			}
		})
	}
}

func TestCreateSecurityAdvisory(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		owner         string
		repo          string
		severity      string
		summary       string
		description   string
		vulns         []*github.AdvisoryVulnerability
		setupMocks    func(*testGitHub)
		expectedID    string
		expectedError error
	}{
		{
			name:        "successful advisory creation",
			owner:       "test-owner",
			repo:        "test-repo",
			severity:    "critical",
			summary:     "Test vulnerability",
			description: "Test vulnerability description",
			vulns: []*github.AdvisoryVulnerability{
				{
					Package: &github.VulnerabilityPackage{
						Name:      new("test-package"),
						Ecosystem: new("npm"),
					},
				},
			},
			setupMocks: func(th *testGitHub) {
				client := &http.Client{
					Transport: &mockTransport{
						response: &http.Response{
							StatusCode: http.StatusCreated,
							Body: io.NopCloser(strings.NewReader(`{
								"ghsa_id": "GHSA-test-1234"
							}`)),
							Header: make(http.Header),
						},
					},
				}
				ghClient := newTestGitHubClient(t, client, "")
				th.gh.client = ghClient
			},
			expectedID:    "GHSA-test-1234",
			expectedError: nil,
		},
		{
			name:        "server error",
			owner:       "test-owner",
			repo:        "test-repo",
			severity:    "high",
			summary:     "Test vulnerability",
			description: "Test vulnerability description",
			vulns:       []*github.AdvisoryVulnerability{},
			setupMocks: func(th *testGitHub) {
				client := &http.Client{
					Transport: &mockTransport{
						response: &http.Response{
							StatusCode: http.StatusInternalServerError,
							Body:       io.NopCloser(strings.NewReader(`{"message": "Internal Server Error"}`)),
							Header:     make(http.Header),
						},
					},
				}
				ghClient := newTestGitHubClient(t, client, "")
				th.gh.client = ghClient
			},
			expectedID:    "",
			expectedError: fmt.Errorf("500 Internal Server Error []"),
		},
		{
			name:        "unauthorized error",
			owner:       "test-owner",
			repo:        "test-repo",
			severity:    "medium",
			summary:     "Test vulnerability",
			description: "Test vulnerability description",
			vulns:       []*github.AdvisoryVulnerability{},
			setupMocks: func(th *testGitHub) {
				client := &http.Client{
					Transport: &mockTransport{
						response: &http.Response{
							StatusCode: http.StatusUnauthorized,
							Body:       io.NopCloser(strings.NewReader(`{"message": "Bad credentials"}`)),
							Header:     make(http.Header),
						},
					},
				}
				ghClient := newTestGitHubClient(t, client, "")
				th.gh.client = ghClient
			},
			expectedID:    "",
			expectedError: &github.ErrorResponse{Response: &http.Response{StatusCode: http.StatusUnauthorized}, Message: "Bad credentials"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			th := setupTest(t)
			tt.setupMocks(th)

			id, err := th.gh.CreateSecurityAdvisory(
				context.Background(),
				tt.owner,
				tt.repo,
				tt.severity,
				tt.summary,
				tt.description,
				tt.vulns,
			)

			if tt.expectedError != nil {
				assert.Error(t, err)
				assert.Equal(t, tt.expectedError.Error(), err.Error())
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.expectedID, id)
			}
		})
	}
}

func TestGetRegistry(t *testing.T) {
	t.Parallel()

	th := setupTest(t)
	assert.Equal(t, container.GHCRRegistry, th.gh.GetRegistry())
}

// TestGHCRAuthByProviderClass checks that only an OAuth/PAT-backed provider
// (class "github") sends its token to GHCR. GHCR doesn't accept GitHub App
// installation tokens, so an App-backed provider stays anonymous on every path:
// registry calls, GetAuthenticator, and the verifier's GetContainerAuthenticator.
func TestGHCRAuthByProviderClass(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name         string
		class        db.ProviderClass
		wantRegistry authn.Authenticator
		wantAuth     authn.Authenticator
		wantVerifier authn.Authenticator
	}{
		{
			name:         "OAuth/PAT provider sends its token",
			class:        db.ProviderClassGithub,
			wantRegistry: &authn.Basic{Username: "test-owner", Password: "mock-token"},
			wantAuth:     &authn.Basic{Username: "test-owner", Password: "mock-token"},
			wantVerifier: &authn.Basic{Username: "image-owner", Password: "mock-token"},
		},
		{
			name:         "App provider stays anonymous",
			class:        db.ProviderClassGithubApp,
			wantRegistry: nil,
			wantAuth:     authn.Anonymous,
			wantVerifier: authn.Anonymous,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			delegate := mock_github.NewMockDelegate(ctrl)
			delegate.EXPECT().GetOwner().Return("test-owner").AnyTimes()
			delegate.EXPECT().GetCredential().Return(&mockCredential{}).AnyTimes()

			client := newTestGitHubClient(t, nil, "")
			gh := NewGitHub(client, client, nil, delegate, tt.class, nil, nil, nil)

			// Compare against an OCI client built the way NewGitHub should
			// build it; assert.Equal deep-compares the unexported registry
			// authenticator without needing an exported accessor.
			var wantOpts []oci.Option
			if tt.wantRegistry != nil {
				wantOpts = append(wantOpts, oci.WithRegistryAuthenticator(tt.wantRegistry))
			}
			wantOCI := oci.New(&mockCredential{}, container.GHCRRegistry,
				fmt.Sprintf("%s/%s", container.GHCRRegistry, gh.ghcrwrap.Namespace()), wantOpts...)
			assert.Equal(t, wantOCI, gh.ghcrOCI, "registry calls")

			auth, err := gh.GetAuthenticator()
			require.NoError(t, err)
			assert.Equal(t, tt.wantAuth, auth, "GetAuthenticator")

			assert.Equal(t, tt.wantVerifier, gh.GetContainerAuthenticator("image-owner"), "GetContainerAuthenticator")
		})
	}
}

func TestOCIDelegation(t *testing.T) {
	t.Parallel()

	th := setupTest(t)
	th.gh.ghcrOCI = oci.New(&mockCredential{}, container.GHCRRegistry, container.GHCRRegistry+"/test-owner")

	const invalidImage = "Not A Valid Image Name!!"
	const invalidDigest = "not-a-valid-digest"

	tests := []struct {
		name string
		call func() error
	}{
		{
			name: "GetDigest",
			call: func() error {
				_, err := th.gh.GetDigest(context.Background(), invalidImage, "latest")
				return err
			},
		},
		{
			name: "GetReferrer",
			call: func() error {
				_, err := th.gh.GetReferrer(context.Background(), invalidImage, "latest", "application/vnd.test")
				return err
			},
		},
		{
			name: "GetManifest",
			call: func() error {
				_, err := th.gh.GetManifest(context.Background(), invalidImage, "latest")
				return err
			},
		},
		{
			name: "GetRawManifest",
			call: func() error {
				_, err := th.gh.GetRawManifest(context.Background(), invalidImage, invalidDigest)
				return err
			},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Error(t, tt.call())
		})
	}
}

func TestCloseSecurityAdvisory(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		owner         string
		repo          string
		id            string
		setupMocks    func(*testGitHub)
		expectedError error
		expectedIs    error
	}{
		{
			name:  "successful advisory closure",
			owner: "test-owner",
			repo:  "test-repo",
			id:    "GHSA-test-1234",
			setupMocks: func(th *testGitHub) {
				client := &http.Client{
					Transport: &mockTransport{
						response: &http.Response{
							StatusCode: http.StatusOK,
							Body:       io.NopCloser(strings.NewReader(`{}`)),
							Header:     make(http.Header),
						},
					},
				}
				ghClient := newTestGitHubClient(t, client, "")
				th.gh.client = ghClient
			},
			expectedError: nil,
		},
		{
			name:  "not_found_error",
			owner: "test-owner",
			repo:  "test-repo",
			id:    "GHSA-invalid",
			setupMocks: func(th *testGitHub) {
				client := &http.Client{
					Transport: &mockTransport{
						response: &http.Response{
							StatusCode: http.StatusNotFound,
							Body:       io.NopCloser(strings.NewReader(`{"message": "Not Found"}`)),
							Header:     make(http.Header),
						},
					},
				}
				ghClient := newTestGitHubClient(t, client, "")
				th.gh.client = ghClient
			},
			expectedError: &github.ErrorResponse{
				Response: &http.Response{StatusCode: http.StatusNotFound},
				Message:  "Not Found",
			},
			expectedIs: engerrors.ErrNotFound,
		},
		{
			name:  "unauthorized_error",
			owner: "test-owner",
			repo:  "test-repo",
			id:    "GHSA-test-1234",
			setupMocks: func(th *testGitHub) {
				client := &http.Client{
					Transport: &mockTransport{
						response: &http.Response{
							StatusCode: http.StatusUnauthorized,
							Body:       io.NopCloser(strings.NewReader(`{"message": "Bad credentials"}`)),
							Header:     make(http.Header),
						},
					},
				}
				ghClient := newTestGitHubClient(t, client, "")
				th.gh.client = ghClient
			},
			expectedError: &github.ErrorResponse{
				Response: &http.Response{StatusCode: http.StatusUnauthorized},
				Message:  "Bad credentials",
			},
			expectedIs: engerrors.ErrUnauthorized,
		},
		{
			name:  "server_error",
			owner: "test-owner",
			repo:  "test-repo",
			id:    "GHSA-test-1234",
			setupMocks: func(th *testGitHub) {
				client := &http.Client{
					Transport: &mockTransport{
						response: &http.Response{
							StatusCode: http.StatusInternalServerError,
							Body:       io.NopCloser(strings.NewReader(`{"message": "Internal Server Error"}`)),
							Header:     make(http.Header),
						},
					},
				}
				ghClient := newTestGitHubClient(t, client, "")
				th.gh.client = ghClient
			},
			expectedError: &github.ErrorResponse{
				Response: &http.Response{StatusCode: http.StatusInternalServerError},
				Message:  "Internal Server Error",
			},
			expectedIs: engerrors.ErrServerError,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			th := setupTest(t)
			tt.setupMocks(th)

			err := th.gh.CloseSecurityAdvisory(
				context.Background(),
				tt.owner,

				tt.repo,
				tt.id,
			)

			if tt.expectedError != nil {
				assert.Error(t, err)
				assert.ErrorIs(t, err, tt.expectedIs)
				var ghErr *github.ErrorResponse
				if errors.As(err, &ghErr) {
					expectedGHErr := tt.expectedError.(*github.ErrorResponse)
					assert.Equal(t, expectedGHErr.Message, ghErr.Message)
					assert.Equal(t, expectedGHErr.Response.StatusCode, ghErr.Response.StatusCode)
				}
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// recordedRequest captures the essentials of an outgoing API request.
type recordedRequest struct {
	method string
	path   string
	body   string
}

// recordingTransport serves queued responses and records the requests
// made to it, erroring on any request beyond the queued responses.
type recordingTransport struct {
	requests  []recordedRequest
	responses []*http.Response
	next      int
}

func (t *recordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var body string
	if req.Body != nil {
		raw, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		body = string(raw)
	}
	t.requests = append(t.requests, recordedRequest{
		method: req.Method,
		path:   req.URL.Path,
		body:   body,
	})
	if t.next >= len(t.responses) {
		return nil, errors.New("unexpected request: no mocked response left")
	}
	resp := t.responses[t.next]
	t.next++
	return resp, nil
}

func closeIssueTestResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     make(http.Header),
	}
}

func TestCloseIssue(t *testing.T) {
	t.Parallel()

	const (
		owner    = "test-owner"
		repo     = "test-repo"
		number   = 42
		issueURL = "/repos/test-owner/test-repo/issues/42"
	)

	tests := []struct {
		name          string
		comment       string
		responses     []*http.Response
		wantRequests  []recordedRequest
		expectedError string
	}{
		{
			name:    "closes without commenting when comment is empty",
			comment: "",
			responses: []*http.Response{
				closeIssueTestResponse(http.StatusOK, `{"number": 42, "state": "closed"}`),
			},
			wantRequests: []recordedRequest{
				{method: http.MethodPatch, path: issueURL, body: `{"state":"closed"}` + "\n"},
			},
		},
		{
			name:    "posts comment before closing when comment is provided",
			comment: "fixed by policy",
			responses: []*http.Response{
				closeIssueTestResponse(http.StatusCreated, `{"body": "fixed by policy"}`),
				closeIssueTestResponse(http.StatusOK, `{"number": 42, "state": "closed"}`),
			},
			wantRequests: []recordedRequest{
				{method: http.MethodPost, path: issueURL + "/comments", body: `{"body":"fixed by policy"}` + "\n"},
				{method: http.MethodPatch, path: issueURL, body: `{"state":"closed"}` + "\n"},
			},
		},
		{
			name:    "comment failure prevents the issue from being closed",
			comment: "fixed by policy",
			responses: []*http.Response{
				closeIssueTestResponse(http.StatusInternalServerError, `{"message": "Internal Server Error"}`),
			},
			wantRequests: []recordedRequest{
				{method: http.MethodPost, path: issueURL + "/comments", body: `{"body":"fixed by policy"}` + "\n"},
			},
			expectedError: "failed to add comment to issue 42",
		},
		{
			name:    "close issue edit api error returns error",
			comment: "",
			responses: []*http.Response{
				closeIssueTestResponse(http.StatusInternalServerError, `{"message": "Internal Server Error"}`),
			},
			wantRequests: []recordedRequest{
				{method: http.MethodPatch, path: issueURL, body: `{"state":"closed"}` + "\n"},
			},
			expectedError: "Internal Server Error",
		},
		{
			name:    "comment succeeded but close issue edit api error returns error",
			comment: "fixed by policy",
			responses: []*http.Response{
				closeIssueTestResponse(http.StatusCreated, `{"body": "fixed by policy"}`),
				closeIssueTestResponse(http.StatusInternalServerError, `{"message": "Internal Server Error"}`),
			},
			wantRequests: []recordedRequest{
				{method: http.MethodPost, path: issueURL + "/comments", body: `{"body":"fixed by policy"}` + "\n"},
				{method: http.MethodPatch, path: issueURL, body: `{"state":"closed"}` + "\n"},
			},
			expectedError: "Internal Server Error",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			th := setupTest(t)
			transport := &recordingTransport{responses: tt.responses}
			th.gh.client = newTestGitHubClient(t, &http.Client{Transport: transport}, "")

			issue, err := th.gh.CloseIssue(context.Background(), owner, repo, number, tt.comment)

			if tt.expectedError != "" {
				require.Error(t, err)
				assert.ErrorContains(t, err, tt.expectedError)
				assert.Nil(t, issue)
			} else {
				require.NoError(t, err)
				require.NotNil(t, issue)
				assert.Equal(t, "closed", issue.GetState())
			}

			assert.Equal(t, tt.wantRequests, transport.requests)
		})
	}
}

func TestClosePullRequest(t *testing.T) {
	t.Parallel()

	const (
		owner  = "test-owner"
		repo   = "test-repo"
		number = 101
		prURL  = "/repos/test-owner/test-repo/pulls/101"
	)

	tests := []struct {
		name          string
		responses     []*http.Response
		wantRequests  []recordedRequest
		expectedError string
	}{
		{
			name: "closes pull request successfully",
			responses: []*http.Response{
				closeIssueTestResponse(http.StatusOK, `{"number": 101, "state": "closed"}`),
			},
			wantRequests: []recordedRequest{
				{method: http.MethodPatch, path: prURL, body: `{"state":"closed"}` + "\n"},
			},
		},
		{
			name: "close pull request edit api error returns error",
			responses: []*http.Response{
				closeIssueTestResponse(http.StatusInternalServerError, `{"message": "Internal Server Error"}`),
			},
			wantRequests: []recordedRequest{
				{method: http.MethodPatch, path: prURL, body: `{"state":"closed"}` + "\n"},
			},
			expectedError: "Internal Server Error",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			th := setupTest(t)
			transport := &recordingTransport{responses: tt.responses}
			th.gh.client = newTestGitHubClient(t, &http.Client{Transport: transport}, "")

			pr, err := th.gh.ClosePullRequest(context.Background(), owner, repo, number)

			if tt.expectedError != "" {
				require.Error(t, err)
				assert.ErrorContains(t, err, tt.expectedError)
				assert.Nil(t, pr)
			} else {
				require.NoError(t, err)
				require.NotNil(t, pr)
				assert.Equal(t, "closed", pr.GetState())
			}

			assert.Equal(t, tt.wantRequests, transport.requests)
		})
	}
}

func statusErr(code int) error {
	return &github.ErrorResponse{Response: &http.Response{StatusCode: code, Request: &http.Request{}}}
}

// transportErr is what go-github returns when the request never got a response.
func transportErr(err error) error {
	return &url.Error{Op: "Patch", URL: "https://api.github.com/repos/o/r/issues/1", Err: err}
}

func TestShouldRetry(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		err      error
		attempts int
		want     bool
	}{
		{name: "nil", err: nil, want: false},
		{name: "502", err: statusErr(http.StatusBadGateway), want: true},
		{name: "500 wrapped", err: fmt.Errorf("closing: %w", statusErr(http.StatusInternalServerError)), want: true},
		{name: "422", err: statusErr(http.StatusUnprocessableEntity), want: false},
		{name: "403", err: statusErr(http.StatusForbidden), want: false},
		{name: "404", err: statusErr(http.StatusNotFound), want: false},
		{name: "429", err: statusErr(http.StatusTooManyRequests), want: true},
		{name: "rate limit", err: &github.RateLimitError{}, want: true},
		{name: "secondary rate limit", err: &github.AbuseRateLimitError{}, want: true},
		{name: "engine server error", err: fmt.Errorf("%w: boom", engerrors.ErrServerError), want: true},
		{name: "engine client error", err: fmt.Errorf("%w: boom", engerrors.ErrClientError), want: false},
		{name: "timeout", err: fmt.Errorf("closing: %w", context.DeadlineExceeded), want: true},
		{
			name: "transport timeout",
			err:  transportErr(&net.OpError{Op: "read", Net: "tcp", Err: os.ErrDeadlineExceeded}),
			want: true,
		},
		{
			name: "connection refused",
			err:  transportErr(&net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}),
			want: true,
		},
		{
			name: "connection reset",
			err:  transportErr(&net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("read", syscall.ECONNRESET)}),
			want: true,
		},
		{
			name: "invalid certificate",
			err:  transportErr(errors.New("tls: failed to verify certificate: x509: certificate signed by unknown authority")),
			want: false,
		},
		{
			name: "unknown host",
			err:  transportErr(&net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: "ghes.example.com", IsNotFound: true}}),
			want: false,
		},
		{
			name: "unsupported protocol scheme",
			err:  &url.Error{Op: "Patch", URL: "ftp://ghes.example.com", Err: errors.New(`unsupported protocol scheme "ftp"`)},
			want: false,
		},
		{name: "plain error", err: errors.New("something else"), want: false},
		{name: "502 before the last attempt", err: statusErr(http.StatusBadGateway), attempts: MaxCloseAttempts - 1, want: true},
		{name: "502 on the last attempt", err: statusErr(http.StatusBadGateway), attempts: MaxCloseAttempts, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, ShouldRetry(tt.err, tt.attempts))
		})
	}
}

func TestListIssueComments(t *testing.T) {
	t.Parallel()

	sorted := &github.IssueListCommentsOptions{
		Sort:      new("updated"),
		Direction: new("asc"),
	}

	tests := []struct {
		name     string
		opts     *github.IssueListCommentsOptions
		pages    int
		failPage int
		wantIDs  []int64
		wantErr  bool
	}{
		{name: "single page", opts: sorted, pages: 1, wantIDs: []int64{1}},
		{name: "reads every page", opts: sorted, pages: 3, wantIDs: []int64{1, 2, 3}},
		{name: "nil options", pages: 2, wantIDs: []int64{1, 2}},
		{
			name:    "starts at the requested page",
			opts:    &github.IssueListCommentsOptions{ListOptions: github.ListOptions{Page: 2}},
			pages:   3,
			wantIDs: []int64{2, 3},
		},
		{name: "error on a later page", opts: sorted, pages: 3, failPage: 2, wantErr: true},
		{name: "stops at the page limit", pages: 50, wantIDs: []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var srvURL string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "100", r.URL.Query().Get("per_page"))
				page := 1
				if p := r.URL.Query().Get("page"); p != "" {
					_, err := fmt.Sscan(p, &page)
					assert.NoError(t, err)
				}
				if page == tt.failPage {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				if page < tt.pages {
					w.Header().Set("Link", fmt.Sprintf(`<%s%s?page=%d>; rel="next"`, srvURL, r.URL.Path, page+1))
				}
				_, _ = fmt.Fprintf(w, `[{"id": %d}]`, page)
			}))
			t.Cleanup(srv.Close)
			srvURL = srv.URL

			client := newTestGitHubClient(t, nil, "")
			base, err := url.Parse(srv.URL + "/")
			require.NoError(t, err)
			client = newTestGitHubClient(t, nil, base.String())
			gh := &GitHub{client: client}

			var before github.IssueListCommentsOptions
			if tt.opts != nil {
				before = *tt.opts
			}

			comments, err := gh.ListIssueComments(context.Background(), "acme", "widgets", 7, tt.opts)

			if tt.opts != nil {
				assert.Equal(t, before, *tt.opts, "caller's options changed")
			}
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			var ids []int64
			for _, c := range comments {
				ids = append(ids, c.GetID())
			}
			assert.Equal(t, tt.wantIDs, ids)
		})
	}
}

func newRateLimitResponse(method, path string, headers http.Header, body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusForbidden,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     headers,
		Request: &http.Request{
			Method: method,
			URL: &url.URL{
				Scheme: "https",
				Host:   "api.github.com",
				Path:   path,
			},
		},
	}
}

func newPrimaryRateLimitResponse(method, path string, resetOffset time.Duration) *http.Response {
	headers := make(http.Header)
	headers.Set("X-RateLimit-Remaining", "0")
	headers.Set("X-RateLimit-Reset", fmt.Sprint(time.Now().Add(resetOffset).Unix()))
	return newRateLimitResponse(
		method,
		path,
		headers,
		`{"message":"API rate limit exceeded",`+
			`"documentation_url":"https://docs.github.com/rest/overview/resources-in-the-rest-api#rate-limiting"}`,
	)
}

func expectRateLimitMocks(th *testGitHub) {
	th.delegate.EXPECT().GetCredential().Return(&mockCredential{}).AnyTimes()
	th.delegate.EXPECT().GetOwner().Return("test-owner").AnyTimes()
	th.cache.EXPECT().Set(
		"test-owner",
		gomock.Any(),
		db.ProviderTypeGithub,
		th.gh,
	).AnyTimes()
}

func newPrimaryRateLimitClient(
	th *testGitHub,
	method string,
	path string,
	resetOffset time.Duration,
	followUp *http.Response,
	calls *int,
) *github.Client {
	expectRateLimitMocks(th)
	responses := []*http.Response{newPrimaryRateLimitResponse(method, path, resetOffset)}
	if followUp != nil {
		responses = append(responses, followUp)
	}
	return newTestGitHubClient(th.t, &http.Client{
		Transport: &mockTransportSequence{
			responses: responses,
			current:   calls,
		},
	}, "")
}

func TestDeleteHook(t *testing.T) {
	t.Parallel()

	hookPath := "/repos/test-owner/test-repo/hooks/1"
	tests := []struct {
		name      string
		setup     func(*testGitHub, *int)
		wantErr   bool
		checkErr  func(*testing.T, error)
		wantCalls int
	}{
		{
			name: "successful hook deletion",
			setup: func(th *testGitHub, calls *int) {
				th.gh.client = newTestGitHubClient(t, &http.Client{
					Transport: &mockTransportSequence{
						responses: []*http.Response{{StatusCode: http.StatusNoContent, Header: make(http.Header)}},
						current:   calls,
					},
				}, "")
			},
			wantCalls: 1,
		},
		{
			name: "not found is ignored without retry",
			setup: func(th *testGitHub, calls *int) {
				th.gh.client = newTestGitHubClient(t, &http.Client{
					Transport: &mockTransportSequence{
						responses: []*http.Response{{
							StatusCode: http.StatusNotFound,
							Body:       io.NopCloser(strings.NewReader(`{"message": "Not Found"}`)),
							Header:     make(http.Header),
						}},
						current: calls,
					},
				}, "")
			},
			wantCalls: 1,
		},
		{
			name: "forbidden non-rate-limit is ignored without retry",
			setup: func(th *testGitHub, calls *int) {
				th.gh.client = newTestGitHubClient(t, &http.Client{
					Transport: &mockTransportSequence{
						responses: []*http.Response{{
							StatusCode: http.StatusForbidden,
							Body:       io.NopCloser(strings.NewReader(`{"message": "Resource not accessible by integration"}`)),
							Header:     make(http.Header),
						}},
						current: calls,
					},
				}, "")
			},
			wantCalls: 1,
		},
		{
			name: "primary rate limit then success",
			setup: func(th *testGitHub, calls *int) {
				th.gh.client = newPrimaryRateLimitClient(
					th,
					http.MethodDelete,
					hookPath,
					100*time.Millisecond,
					&http.Response{StatusCode: http.StatusNoContent, Header: make(http.Header)},
					calls,
				)
			},
			wantCalls: 2,
		},
		{
			name: "abuse rate limit then success",
			setup: func(th *testGitHub, calls *int) {
				expectRateLimitMocks(th)
				headers := make(http.Header)
				headers.Set("Retry-After", "1")
				first := newRateLimitResponse(
					http.MethodDelete,
					hookPath,
					headers,
					`{"message":"You have exceeded a secondary rate limit",`+
						`"documentation_url":"https://docs.github.com/rest/overview/resources-in-the-rest-api#secondary-rate-limits"}`,
				)
				th.gh.client = newTestGitHubClient(t, &http.Client{
					Transport: &mockTransportSequence{
						responses: []*http.Response{
							first,
							{StatusCode: http.StatusNoContent, Header: make(http.Header)},
						},
						current: calls,
					},
				}, "")
			},
			wantCalls: 2,
		},
		{
			name: "rate limit exceeds max wait",
			setup: func(th *testGitHub, calls *int) {
				th.gh.client = newPrimaryRateLimitClient(th, http.MethodDelete, hookPath, time.Hour, nil, calls)
			},
			wantErr: true,
			checkErr: func(t *testing.T, err error) {
				t.Helper()
				var rlErr *engerrors.RateLimitError
				assert.ErrorAs(t, err, &rlErr)
			},
			wantCalls: 1,
		},
		{
			name: "rate limit exhausted after retry",
			setup: func(th *testGitHub, calls *int) {
				th.gh.client = newPrimaryRateLimitClient(
					th,
					http.MethodDelete,
					hookPath,
					100*time.Millisecond,
					newPrimaryRateLimitResponse(http.MethodDelete, hookPath, time.Hour),
					calls,
				)
			},
			wantErr: true,
			checkErr: func(t *testing.T, err error) {
				t.Helper()
				var ghRL *github.RateLimitError
				assert.ErrorAs(t, err, &ghRL)
			},
			wantCalls: 2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			th := setupTest(t)
			var calls int
			tt.setup(th, &calls)

			err := th.gh.DeleteHook(context.Background(), "test-owner", "test-repo", 1)
			assert.Equal(t, tt.wantCalls, calls)
			if tt.wantErr {
				require.Error(t, err)
				if tt.checkErr != nil {
					tt.checkErr(t, err)
				}
				return
			}
			assert.NoError(t, err)
		})
	}
}

func TestEditHook(t *testing.T) {
	t.Parallel()

	hookPath := "/repos/test-owner/test-repo/hooks/1"
	hookReq := &github.Hook{
		Config: &github.HookConfig{
			URL: new("https://minder.example.com/webhook"),
		},
	}
	okHook := func() *http.Response {
		return &http.Response{
			StatusCode: http.StatusOK,
			Body: io.NopCloser(strings.NewReader(`{
				"id": 1,
				"url": "https://api.github.com/repos/test-owner/test-repo/hooks/1"
			}`)),
			Header: make(http.Header),
		}
	}

	tests := []struct {
		name      string
		setup     func(*testGitHub, *int)
		wantErr   bool
		checkErr  func(*testing.T, error)
		wantID    int64
		wantCalls int
	}{
		{
			name: "successful hook edit",
			setup: func(th *testGitHub, calls *int) {
				th.gh.client = newTestGitHubClient(t, &http.Client{
					Transport: &mockTransportSequence{
						responses: []*http.Response{okHook()},
						current:   calls,
					},
				}, "")
			},
			wantID:    1,
			wantCalls: 1,
		},
		{
			name: "rate limit then success",
			setup: func(th *testGitHub, calls *int) {
				th.gh.client = newPrimaryRateLimitClient(th, http.MethodPatch, hookPath, 100*time.Millisecond, okHook(), calls)
			},
			wantID:    1,
			wantCalls: 2,
		},
		{
			name: "rate limit exceeds max wait",
			setup: func(th *testGitHub, calls *int) {
				th.gh.client = newPrimaryRateLimitClient(th, http.MethodPatch, hookPath, time.Hour, nil, calls)
			},
			wantErr: true,
			checkErr: func(t *testing.T, err error) {
				t.Helper()
				var rlErr *engerrors.RateLimitError
				assert.ErrorAs(t, err, &rlErr)
			},
			wantCalls: 1,
		},
		{
			name: "non-rate-limit error does not retry",
			setup: func(th *testGitHub, calls *int) {
				th.gh.client = newTestGitHubClient(t, &http.Client{
					Transport: &mockTransportSequence{
						responses: []*http.Response{{
							StatusCode: http.StatusInternalServerError,
							Body:       io.NopCloser(strings.NewReader(`{"message": "Internal Server Error"}`)),
							Header:     make(http.Header),
						}},
						current: calls,
					},
				}, "")
			},
			wantErr:   true,
			wantCalls: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			th := setupTest(t)
			var calls int
			tt.setup(th, &calls)

			hook, err := th.gh.EditHook(context.Background(), "test-owner", "test-repo", 1, hookReq)
			assert.Equal(t, tt.wantCalls, calls)
			if tt.wantErr {
				require.Error(t, err)
				if tt.checkErr != nil {
					tt.checkErr(t, err)
				}
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantID, hook.GetID())
		})
	}
}

func TestCheckRunRateLimitExceeded(t *testing.T) {
	t.Parallel()

	t.Run("StartCheckRun wait exceeds max", func(t *testing.T) {
		t.Parallel()

		th := setupTest(t)
		var calls int
		th.gh.client = newPrimaryRateLimitClient(th, http.MethodPost, "/repos/test-owner/test-repo/check-runs", time.Hour, nil, &calls)

		_, err := th.gh.StartCheckRun(context.Background(), "test-owner", "test-repo", &github.CreateCheckRunRequest{
			Name:    "test-check",
			HeadSHA: "abc123",
		})
		assert.Equal(t, 1, calls)
		var rlErr *engerrors.RateLimitError
		assert.ErrorAs(t, err, &rlErr)
	})

	t.Run("UpdateCheckRun wait exceeds max", func(t *testing.T) {
		t.Parallel()

		th := setupTest(t)
		var calls int
		th.gh.client = newPrimaryRateLimitClient(
			th, http.MethodPatch, "/repos/test-owner/test-repo/check-runs/1", time.Hour, nil, &calls,
		)

		_, err := th.gh.UpdateCheckRun(context.Background(), "test-owner", "test-repo", 1, &github.UpdateCheckRunRequest{
			Name:   new("test-check"),
			Status: new("completed"),
		})
		assert.Equal(t, 1, calls)
		var rlErr *engerrors.RateLimitError
		assert.ErrorAs(t, err, &rlErr)
	})
}
