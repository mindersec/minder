// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package clients

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	gogithub "github.com/google/go-github/v94/github"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mindersec/minder/internal/providers/credentials"
	"github.com/mindersec/minder/internal/providers/github"
	"github.com/mindersec/minder/internal/providers/telemetry"
	provifv1 "github.com/mindersec/minder/pkg/providers/v1"
)

func TestGitHubClientFactoryUsesCustomAPIURL(t *testing.T) {
	t.Parallel()
	const token = "github-token"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v3/users/minder", r.URL.Path)
		assert.Equal(t, "Bearer "+token, r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"login":"minder","id":1}`))
	}))
	defer server.Close()

	baseURL := server.URL + "/api/v3/"
	client, _, err := NewGitHubClientFactory(telemetry.NewNoopMetrics()).BuildOAuthClient(
		baseURL,
		credentials.NewGitHubTokenCredential(token),
		"",
	)
	require.NoError(t, err)

	_, _, err = client.Users.Get(context.Background(), "minder")
	require.NoError(t, err)
}

// testClientFactory builds GitHub clients like the real factory, but on the
// test server's own transport instead of http.DefaultTransport. Every
// httptest.Server.Close() closes http.DefaultTransport's idle connections, so
// parallel tests sharing it can break each other's requests.
type testClientFactory struct {
	transport http.RoundTripper
}

// newTestClientFactory returns a GitHubClientFactory for clients of srv.
func newTestClientFactory(srv *httptest.Server) GitHubClientFactory {
	return &testClientFactory{transport: srv.Client().Transport}
}

func (f *testClientFactory) BuildOAuthClient(
	baseURL string,
	credential provifv1.GitHubCredential,
	owner string,
) (*gogithub.Client, github.Delegate, error) {
	ghClient, err := f.buildClient(baseURL, credential)
	if err != nil {
		return nil, nil, err
	}
	return ghClient, NewOAuthDelegate(ghClient, credential, owner), nil
}

func (f *testClientFactory) BuildAppClient(
	baseURL string,
	credential provifv1.GitHubCredential,
	appName string,
	userID int64,
	isOrg bool,
) (*gogithub.Client, github.Delegate, error) {
	ghClient, err := f.buildClient(baseURL, credential)
	if err != nil {
		return nil, nil, err
	}
	return ghClient, NewAppDelegate(ghClient, credential, appName, userID, isOrg), nil
}

func (f *testClientFactory) buildClient(
	baseURL string,
	credential provifv1.GitHubCredential,
) (*gogithub.Client, error) {
	opts := []gogithub.ClientOptionsFunc{
		gogithub.WithTransport(f.transport),
		gogithub.WithTokenSource(credential.GetAsOAuth2TokenSource()),
	}
	if baseURL != "" {
		opts = append(opts, gogithub.WithURLs(&baseURL, nil))
	}
	return gogithub.NewClient(opts...)
}
