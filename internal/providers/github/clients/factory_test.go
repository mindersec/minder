// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package clients

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"

	gogithub "github.com/google/go-github/v63/github"
	"golang.org/x/oauth2"

	"github.com/mindersec/minder/internal/providers/github"
	provifv1 "github.com/mindersec/minder/pkg/providers/v1"
)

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
	ghClient := gogithub.NewClient(&http.Client{
		Transport: &oauth2.Transport{
			Base:   f.transport,
			Source: credential.GetAsOAuth2TokenSource(),
		},
	})
	if baseURL != "" {
		parsedURL, err := url.Parse(baseURL)
		if err != nil {
			return nil, fmt.Errorf("error parsing URL: %w", err)
		}
		ghClient.BaseURL = parsedURL
	}
	return ghClient, nil
}
