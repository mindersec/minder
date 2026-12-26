// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mindersec/minder/pkg/config"
)

func TestIdentityConfig_DiscoverOIDCEndpoints(t *testing.T) {
	t.Parallel()

	// Mock OIDC discovery server
	testServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/realms/stacklok/.well-known/openid-configuration" {
			w.Header().Set("Content-Type", "application/json")
			resp := map[string]interface{}{
				"issuer":         "https://public.example.com/realms/stacklok",
				"jwks_uri":       "https://public.example.com/realms/stacklok/keys",
				"token_endpoint": "https://public.example.com/realms/stacklok/token",
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer testServer.Close()

	cfg := &IdentityConfig{
		IssuerUrl:    testServer.URL,
		IssuerClaim:  "https://public.example.com/realms/stacklok",
		Realm:        "stacklok",
		ClientId:     "client-id",
		ClientSecret: "client-secret",
	}

	oidcCfg, err := cfg.DiscoverOIDCEndpoints(context.Background())
	require.NoError(t, err)
	assert.NotNil(t, oidcCfg)

	assert.Equal(t, "https://public.example.com/realms/stacklok", oidcCfg.Issuer)
	assert.Equal(t, "http://"+testServer.Listener.Addr().String()+"/realms/stacklok/keys", oidcCfg.JWKSURI.String())
}

func TestIdentityConfig_DiscoverOIDCEndpoints_InvalidURL(t *testing.T) {
	t.Parallel()

	cfg := &IdentityConfig{
		IssuerUrl: "http://invalid-url-that-does-not-exist-12345.com",
	}

	oidcCfg, err := cfg.DiscoverOIDCEndpoints(context.Background())
	assert.Error(t, err)
	assert.Nil(t, oidcCfg)
}

func TestIdentityConfig_DiscoverOIDCEndpoints_RealmPath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		identityType string
		realm        string
		wantPath     string
	}{
		{name: "keycloak uses the realm", identityType: IdentityTypeKeycloak, realm: "stacklok", wantPath: "/realms/stacklok"},
		{name: "empty type uses the realm", realm: "stacklok", wantPath: "/realms/stacklok"},
		{name: "keycloak without a realm", identityType: IdentityTypeKeycloak},
		{name: "other types ignore the realm", identityType: "other", realm: "stacklok"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			const publicURL = "https://public.example.com"
			mux := http.NewServeMux()
			mux.HandleFunc("GET "+tt.wantPath+"/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"issuer":   publicURL + tt.wantPath,
					"jwks_uri": publicURL + tt.wantPath + "/keys",
				})
			})
			srv := httptest.NewServer(mux)
			t.Cleanup(srv.Close)

			cfg := &IdentityConfig{
				Type:        tt.identityType,
				IssuerUrl:   srv.URL,
				IssuerClaim: publicURL + tt.wantPath,
				Realm:       tt.realm,
			}
			oidcCfg, err := cfg.DiscoverOIDCEndpoints(context.Background())
			require.NoError(t, err)
			require.Equal(t, publicURL+tt.wantPath, oidcCfg.Issuer)
			require.Equal(t, srv.URL+tt.wantPath+"/keys", oidcCfg.JWKSURI.String())
		})
	}
}

func TestIdentityConfig_TypeDefault(t *testing.T) {
	t.Parallel()

	v := viper.New()
	SetViperDefaults(v)
	cfg, err := config.ReadConfigFromViper[Config](v)
	require.NoError(t, err)
	require.Equal(t, IdentityTypeKeycloak, cfg.Identity.Server.Type)

	v.Set("identity.server.type", "other")
	cfg, err = config.ReadConfigFromViper[Config](v)
	require.NoError(t, err)
	require.Equal(t, "other", cfg.Identity.Server.GetType())
}
