// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package clients

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/google/go-github/v94/github"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/providers/credentials"
	github2 "github.com/mindersec/minder/internal/providers/github"
	"github.com/mindersec/minder/internal/providers/github/properties"
	"github.com/mindersec/minder/internal/providers/ratecache"
	provtelemetry "github.com/mindersec/minder/internal/providers/telemetry"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

func TestParseV1OAuthConfig(t *testing.T) {
	t.Parallel()

	scenarios := []struct {
		name     string
		config   json.RawMessage
		error    string
		ghEvalFn func(*minderv1.GitHubProviderConfig)
	}{
		{
			name:   "valid oauth config",
			config: json.RawMessage(`{ "github": { "endpoint": "https://custom.github.com" } }`),
			ghEvalFn: func(ghConfig *minderv1.GitHubProviderConfig) {
				assert.Equal(t, "https://custom.github.com", ghConfig.GetEndpoint())
			},
		},
		{
			name:   "missing required github key is merged with its default value",
			config: json.RawMessage(`{ "auto_registration": { "enabled": ["repository"] } }`),
			ghEvalFn: func(ghConfig *minderv1.GitHubProviderConfig) {
				assert.Equal(t, "https://api.github.com/", ghConfig.GetEndpoint())
			},
		},
		{
			name:   "valid empty provider config",
			config: json.RawMessage(`{ "github": {}}`),
			ghEvalFn: func(ghConfig *minderv1.GitHubProviderConfig) {
				assert.Equal(t, "https://api.github.com/", ghConfig.GetEndpoint())
			},
		},
		{
			name:   "valid empty config",
			config: json.RawMessage(`{ }`),
			ghEvalFn: func(ghConfig *minderv1.GitHubProviderConfig) {
				assert.Equal(t, "https://api.github.com/", ghConfig.GetEndpoint())
			},
		},
	}

	for _, scenario := range scenarios {
		gitHubConfig, err := ParseAndMergeV1OAuthConfig(scenario.config)
		if scenario.error != "" {
			assert.Error(t, err)
			assert.Contains(t, err.Error(), scenario.error)
		} else {
			assert.NoError(t, err)
			scenario.ghEvalFn(gitHubConfig)
		}
	}
}

func TestNewRestClient(t *testing.T) {
	t.Parallel()

	client, err := NewRestClient(
		&minderv1.GitHubProviderConfig{
			Endpoint: proto.String("https://api.github.com"),
		},
		nil,
		nil,
		nil,
		credentials.NewGitHubTokenCredential("token"),
		NewGitHubClientFactory(provtelemetry.NewNoopMetrics()),
		properties.NewPropertyFetcherFactory(),
		"",
	)

	assert.NoError(t, err)
	assert.NotNil(t, client)
}

func TestArtifactAPIEscapesOAuth(t *testing.T) {
	t.Parallel()

	// Reply with a JSON body, as GitHub does.
	tests := []struct {
		name        string
		testHandler http.HandlerFunc
		cliFn       func(cli *github2.GitHub)
		wantErr     bool
	}{
		{
			name: "GetPackageByName escapes the package name",
			testHandler: func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "/orgs/stacklok/packages/container/helm%2Fmediator", r.URL.RequestURI())
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{}`))
			},
			cliFn: func(cli *github2.GitHub) {
				_, err := cli.GetPackageByName(context.Background(), "stacklok", "container", "helm/mediator")
				assert.NoError(t, err)
			},
		},
		{
			name: "GetPackageVersionByID escapes the package name",
			testHandler: func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "/orgs/stacklok/packages/container/helm%2Fmediator/versions/123", r.URL.RequestURI())
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{}`))
			},
			cliFn: func(cli *github2.GitHub) {
				_, err := cli.GetPackageVersionById(context.Background(), "stacklok", "container", "helm/mediator", 123)
				assert.NoError(t, err)
			},
		},
	}

	for _, tt := range tests {

		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			testServer := httptest.NewServer(tt.testHandler)
			defer testServer.Close()

			client, err := NewRestClient(
				&minderv1.GitHubProviderConfig{Endpoint: proto.String(testServer.URL + "/")},
				nil,
				nil,
				nil,
				credentials.NewGitHubTokenCredential("token"),
				newTestClientFactory(testServer),
				properties.NewPropertyFetcherFactory(),
				"stacklok",
			)
			assert.NoError(t, err)
			assert.NotNil(t, client)

			tt.cliFn(client)
		})
	}

}

// A token without an owner is a user's, so package calls go to the user
// endpoints, which go-github doesn't escape.
func TestArtifactAPIEscapesOAuthUser(t *testing.T) {
	t.Parallel()

	testServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/user/packages/container/helm%2Fmediator", r.URL.RequestURI())
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer testServer.Close()

	client, err := NewRestClient(
		&minderv1.GitHubProviderConfig{Endpoint: proto.String(testServer.URL + "/")},
		nil,
		nil,
		nil,
		credentials.NewGitHubTokenCredential("token"),
		newTestClientFactory(testServer),
		properties.NewPropertyFetcherFactory(),
		"",
	)
	require.NoError(t, err)
	require.False(t, client.IsOrg())

	_, err = client.GetPackageByName(context.Background(), "", "container", "helm/mediator")
	assert.NoError(t, err)
}

func TestWaitForRateLimitResetOAuth(t *testing.T) {
	t.Parallel()

	token := "mockToken-2"

	reqCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reqCount++
		if reqCount == 1 {
			w.Header().Set("x-ratelimit-remaining", "0")
			w.Header().Set("x-ratelimit-reset", strconv.FormatInt(time.Now().Add(1*time.Second).Unix(), 10))
			w.WriteHeader(http.StatusForbidden)
		} else {
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer server.Close()

	client, err := NewRestClient(
		&minderv1.GitHubProviderConfig{Endpoint: proto.String(server.URL + "/")},
		nil,
		nil,
		ratecache.NewRestClientCache(context.Background()),
		credentials.NewGitHubTokenCredential(token),
		newTestClientFactory(server),
		properties.NewPropertyFetcherFactory(),
		"mockOwner",
	)
	require.NoError(t, err)

	_, err = client.CreateIssueComment(context.Background(), "mockOwner", "mockRepo", 1, "Test Comment")
	require.NoError(t, err)

	// Ensure that the second request was made after the rate limit reset
	expectedReq := 2
	assert.Equal(t, expectedReq, reqCount)
}

func TestConcurrentWaitForRateLimitResetOAuth(t *testing.T) {
	t.Parallel()

	restClientCache := ratecache.NewRestClientCache(context.Background())
	token := "mockToken-3"
	owner := "mockOwner-3"

	var reqCount int
	var mu sync.Mutex

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		reqCount++
		defer mu.Unlock()

		if reqCount == 1 {
			w.Header().Set("x-ratelimit-remaining", "0")
			// 50 minute reset time is more than max allowed wait time
			rateLimitResetTime := 50 * time.Minute
			w.Header().Set("x-ratelimit-reset", strconv.FormatInt(time.Now().Add(rateLimitResetTime).Unix(), 10))
			w.WriteHeader(http.StatusForbidden)
		} else {
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer server.Close()

	wg := sync.WaitGroup{}

	wg.Add(1)
	// Start a goroutine that will make a request to the server, rate limiting the gh client
	go func() {
		defer wg.Done()
		client, err := NewRestClient(
			&minderv1.GitHubProviderConfig{Endpoint: proto.String(server.URL + "/")},
			nil,
			nil,
			restClientCache,
			credentials.NewGitHubTokenCredential(token),
			newTestClientFactory(server),
			properties.NewPropertyFetcherFactory(),
			owner,
		)
		require.NoError(t, err)

		_, err = client.CreateIssueComment(context.Background(), owner, "mockRepo", 1, "Test Comment")
		var rateLimitErr *github.RateLimitError
		require.ErrorAs(t, err, &rateLimitErr)
	}()

	wg.Wait()

	ctx := context.Background()

	numGoroutines := 5
	for i := 0; i < numGoroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()

			client, ok := restClientCache.Get(owner, token, db.ProviderTypeGithub)
			require.True(t, ok)

			ghClient, ok := client.(*github2.GitHub)
			require.True(t, ok)

			_, err := ghClient.CreateIssueComment(ctx, owner, "mockRepo", 1, "Test Comment")
			var rateLimitErr *github.RateLimitError
			require.ErrorAs(t, err, &rateLimitErr)
		}()
	}

	wg.Wait()

	// We only want to see one request to the server, the rest should be rate limited and gh client
	// should return a made up response i.e. not a real http response by contacting the server
	expectedServerReq := 1
	assert.Equal(t, expectedServerReq, reqCount)
}

func TestGetPrimaryEmailFallback(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		emailsStatus   int
		emailsHeaders  map[string]string
		emailsBody     string
		userStatus     int
		userBody       string
		wantEmail      string
		wantErr        string
		wantUserCalled bool
	}{
		{
			name:           "uses primary email when available",
			emailsStatus:   http.StatusOK,
			emailsBody:     `[{"email":"other@example.com","primary":false},{"email":"primary@example.com","primary":true}]`,
			wantEmail:      "primary@example.com",
			wantUserCalled: false,
		},
		{
			name:           "falls back to public user email on 403",
			emailsStatus:   http.StatusForbidden,
			emailsBody:     `{"message":"Resource not accessible by personal access token"}`,
			userStatus:     http.StatusOK,
			userBody:       `{"id":42,"login":"octocat","email":"public@example.com"}`,
			wantEmail:      "public@example.com",
			wantUserCalled: true,
		},
		{
			name:           "falls back to GitHub noreply email on 403 when user email is private",
			emailsStatus:   http.StatusForbidden,
			emailsBody:     `{"message":"Resource not accessible by personal access token"}`,
			userStatus:     http.StatusOK,
			userBody:       `{"id":42,"login":"octocat"}`,
			wantEmail:      "42+octocat@users.noreply.github.com",
			wantUserCalled: true,
		},
		{
			name:           "falls back to noreply email on 404",
			emailsStatus:   http.StatusNotFound,
			emailsBody:     `{"message":"Not Found"}`,
			userStatus:     http.StatusOK,
			userBody:       `{"id":7,"login":"builder"}`,
			wantEmail:      "7+builder@users.noreply.github.com",
			wantUserCalled: true,
		},
		{
			name:           "falls back to noreply email when email list is empty",
			emailsStatus:   http.StatusOK,
			emailsBody:     `[]`,
			userStatus:     http.StatusOK,
			userBody:       `{"id":9,"login":"botuser"}`,
			wantEmail:      "9+botuser@users.noreply.github.com",
			wantUserCalled: true,
		},
		{
			name:           "does not fall back on rate limit 403",
			emailsStatus:   http.StatusForbidden,
			emailsHeaders:  map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": "1700000000"},
			emailsBody:     `{"message":"API rate limit exceeded"}`,
			wantErr:        "cannot get email",
			wantUserCalled: false,
		},
		{
			name:           "does not fall back on 401 unauthorized",
			emailsStatus:   http.StatusUnauthorized,
			emailsBody:     `{"message":"Bad credentials"}`,
			wantErr:        "cannot get email",
			wantUserCalled: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			userCalled := false
			mux := http.NewServeMux()
			mux.HandleFunc("GET /user/emails", func(w http.ResponseWriter, _ *http.Request) {
				for k, v := range tt.emailsHeaders {
					w.Header().Set(k, v)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tt.emailsStatus)
				_, _ = w.Write([]byte(tt.emailsBody))
			})
			mux.HandleFunc("GET /user", func(w http.ResponseWriter, _ *http.Request) {
				userCalled = true
				w.Header().Set("Content-Type", "application/json")
				status := tt.userStatus
				if status == 0 {
					status = http.StatusOK
				}
				w.WriteHeader(status)
				_, _ = w.Write([]byte(tt.userBody))
			})

			srv := httptest.NewServer(mux)
			t.Cleanup(srv.Close)

			client, err := NewRestClient(
				&minderv1.GitHubProviderConfig{Endpoint: proto.String(srv.URL + "/")},
				nil,
				nil,
				nil,
				credentials.NewGitHubTokenCredential("token"),
				newTestClientFactory(srv),
				properties.NewPropertyFetcherFactory(),
				"",
			)
			require.NoError(t, err)

			email, err := client.GetPrimaryEmail(context.Background())
			require.Equal(t, tt.wantUserCalled, userCalled)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.wantEmail, email)
		})
	}
}
