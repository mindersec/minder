// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zitadel/oidc/v3/pkg/oidc"
)

func TestDiscoverOIDCConfig(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		// issuerPath is appended to the test server URL to form the issuer the
		// CLI asks for. The discovery document is served below that path.
		issuerPath string
		// docIssuerPath, when set, replaces issuerPath in the issuer reported by
		// the discovery document.
		docIssuerPath string
		status        int
		rawBody       string
		unreachable   bool
		wantTokenPath string
		wantErrIs     error
	}{
		{
			name:          "keycloak style issuer with realm path",
			issuerPath:    "/realms/stacklok",
			wantTokenPath: "/realms/stacklok/protocol/openid-connect/token",
		},
		{
			name:          "issuer without realm path",
			issuerPath:    "",
			wantTokenPath: "/protocol/openid-connect/token",
		},
		{
			name:          "issuer in document does not match requested issuer",
			issuerPath:    "/realms/stacklok",
			docIssuerPath: "/realms/other",
			wantErrIs:     oidc.ErrIssuerInvalid,
		},
		{
			name:       "server error",
			issuerPath: "/realms/stacklok",
			status:     http.StatusInternalServerError,
			wantErrIs:  oidc.ErrDiscoveryFailed,
		},
		{
			name:       "invalid JSON body",
			issuerPath: "/realms/stacklok",
			rawBody:    "{not-json",
			wantErrIs:  oidc.ErrDiscoveryFailed,
		},
		{
			name:        "unreachable issuer",
			unreachable: true,
			wantErrIs:   oidc.ErrDiscoveryFailed,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != tc.issuerPath+"/.well-known/openid-configuration" {
					http.NotFound(w, r)
					return
				}
				if tc.status != 0 {
					http.Error(w, "error", tc.status)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if tc.rawBody != "" {
					_, _ = w.Write([]byte(tc.rawBody))
					return
				}
				issuer := srv.URL + tc.issuerPath
				if tc.docIssuerPath != "" {
					issuer = srv.URL + tc.docIssuerPath
				}
				_ = json.NewEncoder(w).Encode(discoveryDoc(issuer, true))
			}))
			issuerURL := srv.URL + tc.issuerPath
			if tc.unreachable {
				// Close the server first so the address refuses connections.
				srv.Close()
			} else {
				t.Cleanup(srv.Close)
			}

			disc, err := DiscoverOIDCConfig(context.Background(), issuerURL, srv.Client())
			if tc.wantErrIs != nil {
				require.ErrorIs(t, err, tc.wantErrIs)
				return
			}
			require.NoError(t, err)
			require.Equal(t, srv.URL+tc.wantTokenPath, disc.TokenEndpoint)
		})
	}
}

func TestRevokeToken(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		includeRevoke bool
		revokeStatus  int
		wantRevoked   bool
		wantErrIs     error
	}{
		{
			name:          "posts token to discovered revocation_endpoint",
			includeRevoke: true,
			revokeStatus:  http.StatusOK,
			wantRevoked:   true,
		},
		{
			name:          "missing revocation_endpoint",
			includeRevoke: false,
			wantErrIs:     ErrMissingOIDCEndpoint,
		},
		{
			name:          "revocation endpoint rejects the request",
			includeRevoke: true,
			revokeStatus:  http.StatusBadRequest,
			wantRevoked:   true,
			wantErrIs:     ErrTokenRevocationRejected,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var (
				mu      sync.Mutex
				revoked bool
				method  string
				form    url.Values
			)
			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/issuer/.well-known/openid-configuration":
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(discoveryDoc(srv.URL+"/issuer", tc.includeRevoke))
				case "/custom/revoke":
					// Record the request; assertions run on the test goroutine.
					_ = r.ParseForm()
					mu.Lock()
					revoked, method, form = true, r.Method, r.PostForm
					mu.Unlock()
					w.WriteHeader(tc.revokeStatus)
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(srv.Close)

			err := RevokeToken(context.Background(), "tok-123", srv.URL+"/issuer", "minder-cli", "refresh_token")

			mu.Lock()
			defer mu.Unlock()
			require.Equal(t, tc.wantRevoked, revoked)
			if tc.wantErrIs != nil {
				require.ErrorIs(t, err, tc.wantErrIs)
				return
			}
			require.NoError(t, err)
			require.Equal(t, http.MethodPost, method)
			require.Equal(t, "tok-123", form.Get("token"))
			require.Equal(t, "minder-cli", form.Get("client_id"))
			require.Equal(t, "refresh_token", form.Get("token_type_hint"))
		})
	}
}

// discoveryDoc returns a minimal OIDC discovery document. Endpoints use Keycloak's
// layout under the issuer, except the revocation endpoint, which deliberately lives
// elsewhere so tests prove it is read from discovery rather than built from a path.
func discoveryDoc(issuer string, includeRevoke bool) map[string]any {
	doc := map[string]any{
		"issuer":                 issuer,
		"authorization_endpoint": issuer + "/protocol/openid-connect/auth",
		"token_endpoint":         issuer + "/protocol/openid-connect/token",
		"end_session_endpoint":   issuer + "/protocol/openid-connect/logout",
		"jwks_uri":               issuer + "/protocol/openid-connect/certs",
	}
	if includeRevoke {
		if u, err := url.Parse(issuer); err == nil {
			u.Path = "/custom/revoke"
			doc["revocation_endpoint"] = u.String()
		}
	}
	return doc
}

func TestNewOIDCHTTPClientHasTimeout(t *testing.T) {
	t.Parallel()

	// Requests to the identity provider must be bounded so a hanging provider
	// cannot hang the CLI.
	require.Equal(t, oidcHTTPTimeout, newOIDCHTTPClient().Timeout)
	require.Positive(t, oidcHTTPTimeout)
}
