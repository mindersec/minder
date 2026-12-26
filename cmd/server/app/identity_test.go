// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"

	"github.com/mindersec/minder/internal/auth/keycloak"
	serverconfig "github.com/mindersec/minder/pkg/config/server"
)

// newFakeKeycloak serves the two endpoints that the Keycloak provider calls
// when it is created. A client secret other than "secret" is rejected.
func newFakeKeycloak(t *testing.T) string {
	t.Helper()

	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	issuer := srv.URL + "/realms/stacklok"
	writeJSON := func(w http.ResponseWriter, body map[string]any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	}
	mux.HandleFunc("GET /realms/stacklok/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"issuer": issuer, "jwks_uri": issuer + "/keys"})
	})
	mux.HandleFunc("POST /realms/stacklok/protocol/openid-connect/token", func(w http.ResponseWriter, r *http.Request) {
		if _, secret, _ := r.BasicAuth(); secret != "secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		writeJSON(w, map[string]any{"access_token": "token", "token_type": "Bearer", "expires_in": 60})
	})
	return srv.URL
}

func TestNewIdentityManager(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		identityType string
		clientSecret string
		checkErr     func(*testing.T, error)
	}{
		{name: "keycloak", identityType: "keycloak", clientSecret: "secret"},
		{name: "empty type uses keycloak", clientSecret: "secret"},
		{
			name:         "keycloak error is wrapped",
			identityType: "keycloak",
			clientSecret: "wrong",
			checkErr: func(t *testing.T, err error) {
				t.Helper()
				var retrieveErr *oauth2.RetrieveError
				require.ErrorAs(t, err, &retrieveErr)
			},
		},
		{
			name:         "unknown type",
			identityType: "okta",
			clientSecret: "secret",
			checkErr: func(t *testing.T, err error) {
				t.Helper()
				require.ErrorIs(t, err, errUnsupportedIdentityType)
				require.ErrorContains(t, err, `"okta"`)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			issuerURL := newFakeKeycloak(t)
			mgr, err := newIdentityManager(serverconfig.IdentityConfig{
				Type:         tt.identityType,
				IssuerUrl:    issuerURL,
				IssuerClaim:  issuerURL + "/realms/stacklok",
				Realm:        "stacklok",
				ClientId:     "minder-server",
				ClientSecret: tt.clientSecret,
			})
			if tt.checkErr != nil {
				require.Nil(t, mgr)
				tt.checkErr(t, err)
				return
			}

			require.NoError(t, err)
			require.IsType(t, &keycloak.KeyCloak{}, mgr)
			require.Empty(t, mgr.String())
			gotURL := mgr.URL()
			require.Equal(t, issuerURL+"/realms/stacklok", gotURL.String())
		})
	}
}
