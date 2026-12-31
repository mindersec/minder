// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package rule_type

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	gogithub "github.com/google/go-github/v94/github"
	"github.com/stretchr/testify/require"

	provifv1 "github.com/mindersec/minder/pkg/providers/v1"
)

func TestGetProviderGitHubTokenIdentity(t *testing.T) {
	t.Parallel()

	const token = "test-token"

	tests := []struct {
		name        string
		apiStatus   int
		emailStatus int
		wantName    string
		wantLogin   string
		wantEmail   string
		wantErrType any
	}{
		{
			name:        "personal token acts as its owner",
			apiStatus:   http.StatusOK,
			emailStatus: http.StatusOK,
			wantName:    "Octo Cat",
			wantLogin:   "octocat",
			wantEmail:   "octocat@example.com",
		},
		{
			name:        "fine-grained personal token falls back when user emails returns 403",
			apiStatus:   http.StatusOK,
			emailStatus: http.StatusForbidden,
			wantName:    "Octo Cat",
			wantLogin:   "octocat",
			wantEmail:   "1+octocat@users.noreply.github.com",
		},
		{
			name:        "invalid token returns the API error",
			apiStatus:   http.StatusUnauthorized,
			emailStatus: http.StatusUnauthorized,
			wantErrType: new(*gogithub.ErrorResponse),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// Fake GitHub API: answers only when the request carries the token
			respond := func(w http.ResponseWriter, r *http.Request, status int, body string) {
				w.Header().Set("Content-Type", "application/json")
				if tt.apiStatus != http.StatusOK || r.Header.Get("Authorization") != "Bearer "+token {
					w.WriteHeader(http.StatusUnauthorized)
					_, _ = w.Write([]byte(`{"message": "Bad credentials"}`))
					return
				}
				if status != http.StatusOK {
					w.WriteHeader(status)
					_, _ = w.Write([]byte(`{"message": "Resource not accessible by personal access token"}`))
					return
				}
				_, _ = w.Write([]byte(body))
			}
			mux := http.NewServeMux()
			mux.HandleFunc("GET /user", func(w http.ResponseWriter, r *http.Request) {
				respond(w, r, tt.apiStatus, `{"id": 1, "login": "octocat", "name": "Octo Cat"}`)
			})
			mux.HandleFunc("GET /user/emails", func(w http.ResponseWriter, r *http.Request) {
				respond(w, r, tt.emailStatus, `[{"email": "other@example.com", "primary": false},
					{"email": "octocat@example.com", "primary": true}]`)
			})
			srv := httptest.NewServer(mux)
			t.Cleanup(srv.Close)

			cfgFile := filepath.Join(t.TempDir(), "provider.yaml")
			require.NoError(t, os.WriteFile(cfgFile, []byte("github:\n  endpoint: "+srv.URL+"/\n"), 0600))

			ctx := context.Background()
			p, err := getProvider(ctx, "github", token, cfgFile)
			require.NoError(t, err)
			gh, err := provifv1.As[provifv1.GitHub](p)
			require.NoError(t, err)

			name, nameErr := gh.GetName(ctx)
			login, loginErr := gh.GetLogin(ctx)
			email, emailErr := gh.GetPrimaryEmail(ctx)

			if tt.wantErrType != nil {
				require.ErrorAs(t, nameErr, tt.wantErrType)
				require.ErrorAs(t, loginErr, tt.wantErrType)
				require.ErrorAs(t, emailErr, tt.wantErrType)
				return
			}
			require.NoError(t, nameErr)
			require.NoError(t, loginErr)
			require.NoError(t, emailErr)
			require.Equal(t, tt.wantName, name)
			require.Equal(t, tt.wantLogin, login)
			require.Equal(t, tt.wantEmail, email)
		})
	}
}
