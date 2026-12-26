// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package clients contains github client logic
package clients

import (
	"fmt"
	"net/http"
	"os"

	gogithub "github.com/google/go-github/v94/github"
	"github.com/motemen/go-loghttp"
	"github.com/rs/zerolog"

	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/providers/github"
	"github.com/mindersec/minder/internal/providers/telemetry"
	provifv1 "github.com/mindersec/minder/pkg/providers/v1"
)

//go:generate go run go.uber.org/mock/mockgen -package mock_$GOPACKAGE -destination=./mock/$GOFILE -source=./$GOFILE

// I don't particularly love having a factory which returns two types of thing,
// even if they are closely related. I think this can be cleaned up, but I
// think the right time to do it is when we get rid of the Github-specific
// provider trait.

// GitHubClientFactory creates instances of the GitHub API client
type GitHubClientFactory interface {
	// BuildOAuthClient creates an instance of the GitHub Client and the OAuthDelegate
	// `baseURL` should be set to the empty string if there is no need to
	// override the default GitHub URL
	BuildOAuthClient(
		baseURL string,
		credential provifv1.GitHubCredential,
		owner string,
	) (*gogithub.Client, github.Delegate, error)
	// BuildAppClient creates an instance of the GitHub Client and the AppDelegate
	// `baseURL` should be set to the empty string if there is no need to
	// override the default GitHub URL
	BuildAppClient(
		baseURL string,
		credential provifv1.GitHubCredential,
		appName string,
		userID int64,
		isOrg bool,
	) (*gogithub.Client, github.Delegate, error)
}

type githubClientFactory struct {
	metrics telemetry.HttpClientMetrics
}

// NewGitHubClientFactory creates a new instance of GitHubClientFactory
func NewGitHubClientFactory(metrics telemetry.HttpClientMetrics) GitHubClientFactory {
	return &githubClientFactory{metrics: metrics}
}

func (g *githubClientFactory) BuildOAuthClient(
	baseURL string,
	credential provifv1.GitHubCredential,
	owner string,
) (*gogithub.Client, github.Delegate, error) {
	ghClient, err := g.buildClient(baseURL, credential)
	if err != nil {
		return nil, nil, err
	}
	return ghClient, NewOAuthDelegate(ghClient, credential, owner), nil
}

func (g *githubClientFactory) BuildAppClient(
	baseURL string,
	credential provifv1.GitHubCredential,
	appName string,
	userID int64,
	isOrg bool,
) (*gogithub.Client, github.Delegate, error) {
	ghClient, err := g.buildClient(baseURL, credential)
	if err != nil {
		return nil, nil, err
	}
	delegate := NewAppDelegate(
		ghClient,
		credential,
		appName,
		userID,
		isOrg,
	)
	return ghClient, delegate, nil
}

func (g *githubClientFactory) buildClient(
	baseURL string,
	credential provifv1.GitHubCredential,
) (*gogithub.Client, error) {
	baseTransport := http.DefaultClient.Transport
	if baseTransport == nil {
		baseTransport = http.DefaultTransport
	}

	transport, err := g.metrics.NewDurationRoundTripper(baseTransport, db.ProviderTypeGithub)
	if err != nil {
		return nil, fmt.Errorf("error creating duration round tripper: %w", err)
	}

	// If $MINDER_LOG_GITHUB_REQUESTS is set, wrap the transport in a logger
	// to record all calls and responses to from GitHub:
	if os.Getenv("MINDER_LOG_GITHUB_REQUESTS") != "" {
		transport = &loghttp.Transport{
			Transport: transport,
			LogRequest: func(req *http.Request) {
				zerolog.Ctx(req.Context()).Debug().
					Str("type", "REQ").
					Str("method", req.Method).
					Msg(req.URL.String())
			},
			LogResponse: func(resp *http.Response) {
				zerolog.Ctx(resp.Request.Context()).Debug().
					Str("type", "RESP").
					Str("method", resp.Request.Method).
					Str("status", fmt.Sprintf("%d", resp.StatusCode)).
					Str("rate-limit", fmt.Sprintf("%s/%s",
						resp.Request.Header.Get("x-ratelimit-used"),
						resp.Request.Header.Get("x-ratelimit-remaining"),
					)).
					Msg(resp.Request.URL.String())

			},
		}
	}

	opts := []gogithub.ClientOptionsFunc{
		gogithub.WithTransport(transport),
		gogithub.WithTokenSource(credential.GetAsOAuth2TokenSource()),
	}
	if baseURL != "" {
		opts = append(opts, gogithub.WithURLs(&baseURL, nil))
	}

	return gogithub.NewClient(opts...)
}
