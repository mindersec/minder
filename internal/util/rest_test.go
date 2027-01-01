// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package util

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestApplyRESTHeaders(t *testing.T) {
	t.Parallel()

	req := &http.Request{}
	require.NoError(t, ApplyRESTHeaders(req, []string{"X-Example:\tfirst:second "}))
	assert.Equal(t, "first:second", req.Header.Get("X-Example"))

	req.Header.Set("Authorization", "Bearer provider")
	for _, line := range []string{
		"missing colon", "bad name: value", "Accept: value\r\nX-Other: value",
		"authorization: secret", "PROXY-AUTHORIZATION: secret", "Private-Token: secret",
		"Host: example.org", "Content-Length: 1", "Transfer-Encoding: chunked",
	} {
		err := ApplyRESTHeaders(req, []string{"X-Example: replacement", line})
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "secret")
		assert.Equal(t, "Bearer provider", req.Header.Get("Authorization"))
		assert.Equal(t, "first:second", req.Header.Get("X-Example"))
	}
}

func TestGenerateCurlCommand(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		method     string
		apiBaseURL string
		endpoint   string
		body       string
		wantError  bool
		wantString string
	}{
		{
			name:       "valid curl command standard",
			method:     "POST",
			apiBaseURL: "https://api.github.com",
			endpoint:   "/repos/mindersec/minder/issues",
			body:       `{"title":"test"}`,
			wantError:  false,
			wantString: `curl -L -X POST \
 -H "Accept: application/vnd.github+json" \
 -H "Authorization: Bearer $TOKEN" \
 -H "X-GitHub-Api-Version: 2022-11-28" \
 https://api.github.com/repos/mindersec/minder/issues \
 -d '{"title":"test"}'`,
		},
		{
			name:       "escape single quotes",
			method:     "POST",
			apiBaseURL: "https://api.github.com",
			endpoint:   "/repos/mindersec/minder/issues",
			body:       `{"text": "can't do this; rm -rf *"}`,
			wantError:  false,
			wantString: `curl -L -X POST \
 -H "Accept: application/vnd.github+json" \
 -H "Authorization: Bearer $TOKEN" \
 -H "X-GitHub-Api-Version: 2022-11-28" \
 https://api.github.com/repos/mindersec/minder/issues \
 -d '{"text": "can'"'"'t do this; rm -rf *"}'`,
		},
		{
			name:       "branch name with semicolons",
			method:     "PUT",
			apiBaseURL: "https://api.github.com",
			endpoint:   "repos/o/r/branches/a;id;b/protection",
			body:       `{}`,
			wantString: `curl -L -X PUT \
 -H "Accept: application/vnd.github+json" \
 -H "Authorization: Bearer $TOKEN" \
 -H "X-GitHub-Api-Version: 2022-11-28" \
 'https://api.github.com/repos/o/r/branches/a;id;b/protection' \
 -d '{}'`,
		},
		{
			name:       "branch name with command substitution",
			method:     "PUT",
			apiBaseURL: "https://api.github.com",
			endpoint:   "repos/o/r/branches/x$(id)/protection",
			body:       `{}`,
			wantString: `curl -L -X PUT \
 -H "Accept: application/vnd.github+json" \
 -H "Authorization: Bearer $TOKEN" \
 -H "X-GitHub-Api-Version: 2022-11-28" \
 'https://api.github.com/repos/o/r/branches/x$(id)/protection' \
 -d '{}'`,
		},
		{
			name:       "branch name with a single quote",
			method:     "PUT",
			apiBaseURL: "https://api.github.com",
			endpoint:   "repos/o/r/branches/it's;id/protection",
			body:       `{}`,
			wantString: `curl -L -X PUT \
 -H "Accept: application/vnd.github+json" \
 -H "Authorization: Bearer $TOKEN" \
 -H "X-GitHub-Api-Version: 2022-11-28" \
 'https://api.github.com/repos/o/r/branches/it'"'"'s;id/protection' \
 -d '{}'`,
		},
		{
			name:       "method with shell characters",
			method:     "PATCH;id",
			apiBaseURL: "https://api.github.com",
			endpoint:   "repos/o/r",
			body:       `{}`,
			wantString: `curl -L -X 'PATCH;id' \
 -H "Accept: application/vnd.github+json" \
 -H "Authorization: Bearer $TOKEN" \
 -H "X-GitHub-Api-Version: 2022-11-28" \
 https://api.github.com/repos/o/r \
 -d '{}'`,
		},
		{
			name:       "empty method",
			method:     "",
			apiBaseURL: "https://api.github.com",
			wantError:  true,
		},
		{
			name:       "empty api base url",
			method:     "GET",
			apiBaseURL: "",
			wantError:  true,
		},
		{
			name:       "preserve query string and escaped path segment",
			method:     "PATCH",
			apiBaseURL: "https://api.github.com/",
			endpoint:   "repos/mindersec/minder/branches/feature%2Fx/protection?enforce=true",
			body:       `{"enforce_admins":true}`,
			wantError:  false,
			wantString: `curl -L -X PATCH \
 -H "Accept: application/vnd.github+json" \
 -H "Authorization: Bearer $TOKEN" \
 -H "X-GitHub-Api-Version: 2022-11-28" \
 'https://api.github.com/repos/mindersec/minder/branches/feature%2Fx/protection?enforce=true' \
 -d '{"enforce_admins":true}'`,
		},
		{
			name:       "invalid url format",
			method:     "GET",
			apiBaseURL: "http://[::1]:namedport", // invalid port
			wantError:  true,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := GenerateCurlCommand(context.Background(), tt.method, tt.apiBaseURL, tt.endpoint, tt.body)
			if tt.wantError {
				require.Error(t, err)
				return
			}

			require.NoError(t, err)
			assert.Equal(t, tt.wantString, got)
		})
	}
}

func TestGenerateCurlCommandFromRequest(t *testing.T) {
	t.Parallel()

	t.Run("preserves query string, escaped branch path, and trims encoder newline", func(t *testing.T) {
		t.Parallel()

		req, err := http.NewRequest(
			http.MethodPut,
			"https://api.github.com/repos/mindersec/minder/branches/feature%2Fx/protection?enforce=true&mode=strict",
			strings.NewReader("{\"check\":\"a&b\"}\n"),
		)
		require.NoError(t, err)
		req.Header.Set("Accept", "application/vnd.github.luke-cage-preview+json")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		req.Header.Set("User-Agent", "go-github/v63")

		got, err := GenerateCurlCommandFromRequest(context.Background(), req)
		require.NoError(t, err)

		want := `curl -L -X PUT \
 -H 'Accept: application/vnd.github.luke-cage-preview+json' \
 -H "Authorization: Bearer $TOKEN" \
 -H 'Content-Type: application/json' \
 -H 'X-Github-Api-Version: 2022-11-28' \
 'https://api.github.com/repos/mindersec/minder/branches/feature%2Fx/protection?enforce=true&mode=strict' \
 -d '{"check":"a&b"}'`
		assert.Equal(t, want, got)

		// Verify req.Body was restored for downstream callers (e.g. plan recorders).
		restored, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		assert.Equal(t, "{\"check\":\"a&b\"}\n", string(restored))
	})

	t.Run("redacts provider auth secret and omits GitHub headers for GitLab", func(t *testing.T) {
		t.Parallel()

		req, err := http.NewRequest(
			http.MethodPost,
			"https://gitlab.example.com/api/v4/projects/42/protected_branches?name=main",
			bytes.NewBufferString(`{"push_access_level":40}`),
		)
		require.NoError(t, err)
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer glpat-super-secret-token")

		got, err := GenerateCurlCommandFromRequest(context.Background(), req)
		require.NoError(t, err)

		assert.NotContains(t, got, "glpat-super-secret-token")
		assert.NotContains(t, got, "X-Github-Api-Version")
		assert.NotContains(t, got, "vnd.github")
		assert.Contains(t, got, `-H "Authorization: Bearer $TOKEN"`)
		assert.Contains(t, got, `-H 'Accept: application/json'`)
		assert.Contains(t, got, "'https://gitlab.example.com/api/v4/projects/42/protected_branches?name=main'")
	})

	t.Run("redacts all non-allowlisted headers including unknown credential headers", func(t *testing.T) {
		t.Parallel()

		req, err := http.NewRequest(http.MethodPost, "https://example.com/api", strings.NewReader(`{}`))
		require.NoError(t, err)
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Authorization", "Basic dXNlcjpzZWNyZXQ=")
		req.Header.Set("Private-Token", "secret-private-token")
		req.Header.Set("X-Api-Key", "secret-api-key")
		req.Header.Set("Cookie", "session=secret-cookie")
		req.Header.Set("Proxy-Authorization", "Basic proxy-secret")
		req.Header.Set("X-Provider-Auth", "secret-unknown-header")

		got, err := GenerateCurlCommandFromRequest(context.Background(), req)
		require.NoError(t, err)

		for _, leaked := range []string{
			"dXNlcjpzZWNyZXQ=", "secret-private-token", "secret-api-key",
			"secret-cookie", "proxy-secret", "secret-unknown-header",
		} {
			assert.NotContains(t, got, leaked)
		}
		assert.Contains(t, got, `-H 'Accept: application/json'`)
		assert.Contains(t, got, `-H "Authorization: Basic $TOKEN"`)
		assert.Contains(t, got, `-H 'Private-Token: <REDACTED>'`)
		assert.Contains(t, got, `-H 'X-Api-Key: <REDACTED>'`)
		assert.Contains(t, got, `-H 'Cookie: <REDACTED>'`)
		assert.Contains(t, got, `-H 'Proxy-Authorization: <REDACTED>'`)
		assert.Contains(t, got, `-H 'X-Provider-Auth: <REDACTED>'`)
	})

	t.Run("redacts unknown authorization schemes", func(t *testing.T) {
		t.Parallel()

		req, err := http.NewRequest(http.MethodGet, "https://example.com/api", nil)
		require.NoError(t, err)
		req.Header.Set("Authorization", "CustomScheme top-secret")

		got, err := GenerateCurlCommandFromRequest(context.Background(), req)
		require.NoError(t, err)
		assert.NotContains(t, got, "CustomScheme")
		assert.NotContains(t, got, "top-secret")
		assert.Contains(t, got, `-H "Authorization: $TOKEN"`)
	})

	t.Run("escapes single quotes in url, allowlisted headers, and body", func(t *testing.T) {
		t.Parallel()

		req, err := http.NewRequest(
			http.MethodPatch,
			"https://api.example.com/items?q=o'reilly",
			strings.NewReader(`{"msg":"can't"}`),
		)
		require.NoError(t, err)
		req.Header.Set("Accept", "application/vnd.o'reilly+json; $HOME")

		got, err := GenerateCurlCommandFromRequest(context.Background(), req)
		require.NoError(t, err)

		assert.Contains(t, got, `-H 'Accept: application/vnd.o'"'"'reilly+json; $HOME'`)
		assert.Contains(t, got, `'https://api.example.com/items?q=o'"'"'reilly'`)
		assert.Contains(t, got, `-d '{"msg":"can'"'"'t"}'`)
	})

	t.Run("omits -d when request has no body", func(t *testing.T) {
		t.Parallel()

		req, err := http.NewRequest(http.MethodDelete, "https://api.github.com/repos/o/r/hooks/1", nil)
		require.NoError(t, err)

		got, err := GenerateCurlCommandFromRequest(context.Background(), req)
		require.NoError(t, err)
		assert.NotContains(t, got, " -d ")
	})

	t.Run("rejects invalid inputs, canceled context, and oversized requests", func(t *testing.T) {
		t.Parallel()

		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()

		validReq, err := http.NewRequest(http.MethodGet, "https://api.github.com/repos/o/r", nil)
		require.NoError(t, err)
		_, err = GenerateCurlCommandFromRequest(canceledCtx, validReq)
		require.Error(t, err)

		_, err = GenerateCurlCommandFromRequest(context.Background(), nil)
		require.Error(t, err)

		badMethodReq := &http.Request{Method: "GET; rm -rf /", URL: &url.URL{Scheme: "https", Host: "api.github.com"}}
		_, err = GenerateCurlCommandFromRequest(context.Background(), badMethodReq)
		require.Error(t, err)

		emptyURLReq := &http.Request{Method: http.MethodGet}
		_, err = GenerateCurlCommandFromRequest(context.Background(), emptyURLReq)
		require.Error(t, err)

		relativeURLReq, err := http.NewRequest(http.MethodGet, "/api/v1/repos", nil)
		require.NoError(t, err)
		_, err = GenerateCurlCommandFromRequest(context.Background(), relativeURLReq)
		require.ErrorContains(t, err, "must be absolute")

		errBodyReq, err := http.NewRequest(
			http.MethodPost,
			"https://api.github.com/repos/o/r",
			io.MultiReader(strings.NewReader("partial"), iotest.ErrReader(errors.New("boom"))),
		)
		require.NoError(t, err)
		_, err = GenerateCurlCommandFromRequest(context.Background(), errBodyReq)
		require.ErrorContains(t, err, "failed to read request body")
		restoredPartial, readErr := io.ReadAll(errBodyReq.Body)
		require.NoError(t, readErr)
		assert.Equal(t, "partial", string(restoredPartial))

		oversizedBodyReq, err := http.NewRequest(
			http.MethodPost,
			"https://api.github.com/repos/o/r",
			strings.NewReader(strings.Repeat("a", CurlCmdMaxSize+1)),
		)
		require.NoError(t, err)
		_, err = GenerateCurlCommandFromRequest(context.Background(), oversizedBodyReq)
		require.Error(t, err)
	})
}
