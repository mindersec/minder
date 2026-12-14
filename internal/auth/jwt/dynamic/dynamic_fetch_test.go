// SPDX-FileCopyrightText: Copyright 2025 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package dynamic provides the logic for reading and validating JWT tokens
// using a JWKS URL from the token's `iss` claim.
package dynamic

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lestrrat-go/jwx/v3/jwa"
	"github.com/lestrrat-go/jwx/v3/jwk"
	"github.com/lestrrat-go/jwx/v3/jwt"
	"github.com/lestrrat-go/jwx/v3/jwt/openid"
	"github.com/stretchr/testify/require"
)

func TestValidator_ParseAndValidate(t *testing.T) {
	t.Parallel()

	keyGen := rand.New(rand.NewSource(12345))
	key, err := rsa.GenerateKey(keyGen, 2048)
	require.NoError(t, err)
	jwkKey, err := jwk.Import(key)
	require.NoError(t, err)
	require.NoError(t, jwkKey.Set(jwk.KeyIDKey, "test"))
	require.NoError(t, jwkKey.Set(jwk.AlgorithmKey, jwa.RS256().String()))
	require.NoError(t, jwkKey.Set(jwk.KeyUsageKey, "sig"))
	pubKey, err := jwkKey.PublicKey()
	require.NoError(t, err)

	keySet := jwk.NewSet()
	require.NoError(t, keySet.AddKey(pubKey))
	keySetJSON, err := json.Marshal(keySet)
	require.NoError(t, err)

	mux := http.NewServeMux()
	mux.HandleFunc("/certs", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(keySetJSON)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	// We need to add this to the mux after server start, because it includes the server.URL
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{
		"issuer":"%[1]s",
		"jwks_uri":"%[1]s/certs",
		"scopes_supported":["openid","email","profile"],
		"claims_supported":["sub","email","iss","aud","iat","exp"]
		}`, server.URL)
	})
	mux.HandleFunc("/other/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{
		"issuer":"%[1]s/other",
		"jwks_uri":"%[1]s/certs",
		"scopes_supported":["openid","email","profile"],
		"claims_supported":["sub","email","iss","aud","iat","exp"]
		}`, server.URL)
	})
	mux.HandleFunc("/elsewhere/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{
		"issuer":"%[1]s/elsewhere",
		"jwks_uri":"%[1]s/non-existent",
		"scopes_supported":["openid","email","profile"],
		"claims_supported":["sub","email","iss","aud","iat","exp"]
		}`, server.URL)
	})

	tests := []struct {
		name     string
		issuers  []string
		getToken func(t *testing.T) (string, openid.Token)
		wantErr  string
	}{{
		name:    "valid token",
		issuers: []string{server.URL},
		getToken: func(t *testing.T) (string, openid.Token) {
			t.Helper()
			token, err := openid.NewBuilder().
				Issuer(server.URL).
				Subject("test").
				Audience([]string{"minder"}).
				Expiration(time.Now().Add(time.Minute)).
				IssuedAt(time.Now()).
				Build()
			require.NoError(t, err)
			signed, err := jwt.Sign(token, jwt.WithKey(jwa.RS256(), jwkKey))
			require.NoError(t, err)
			return string(signed), token
		},
	}, {
		name:    "valid token with base64url payload characters",
		issuers: []string{server.URL},
		getToken: func(t *testing.T) (string, openid.Token) {
			t.Helper()
			token, err := openid.NewBuilder().
				Issuer(server.URL).
				Subject("repo:org/app:ref:refs/heads/feat~~~???").
				Audience([]string{"minder"}).
				Expiration(time.Now().Add(time.Minute)).
				IssuedAt(time.Now()).
				Build()
			require.NoError(t, err)
			signed, err := jwt.Sign(token, jwt.WithKey(jwa.RS256(), jwkKey))
			require.NoError(t, err)
			parts := strings.Split(string(signed), ".")
			require.Len(t, parts, 3)
			require.Contains(t, parts[1], "-")
			require.Contains(t, parts[1], "_")
			return string(signed), token
		},
	}, {
		name:    "valid token, other issuer",
		issuers: []string{server.URL + "/other"},
		getToken: func(t *testing.T) (string, openid.Token) {
			t.Helper()
			token, err := openid.NewBuilder().
				Issuer(server.URL + "/other").
				Subject("test").
				Audience([]string{"minder"}).
				Expiration(time.Now().Add(time.Minute)).
				IssuedAt(time.Now()).
				Build()
			require.NoError(t, err)
			signed, err := jwt.Sign(token, jwt.WithKey(jwa.RS256(), jwkKey))
			require.NoError(t, err)
			return string(signed), token
		},
	}, {
		name:    "invalid signature",
		issuers: []string{server.URL},
		getToken: func(_ *testing.T) (string, openid.Token) {
			t.Helper()
			return "invalid", nil
		},
		wantErr: `failed to split compact JWT: jwsbb: invalid number of segments`,
	}, {
		name:    "expired jwt",
		issuers: []string{server.URL},
		getToken: func(_ *testing.T) (string, openid.Token) {
			t.Helper()
			token, err := openid.NewBuilder().
				Issuer(server.URL).
				Subject("test").
				Audience([]string{"minder"}).
				Expiration(time.Now().Add(-1 * time.Minute)).
				IssuedAt(time.Now().Add(-2 * time.Minute)).
				Build()
			require.NoError(t, err)
			signed, err := jwt.Sign(token, jwt.WithKey(jwa.RS256(), jwkKey))
			require.NoError(t, err)
			return string(signed), token
		},
		wantErr: `failed to parse JWT payload: jwt.Parse: failed to parse token: jwt.Validate: validation failed: "exp" not satisfied: token is expired`,
	}, {
		name:    "bad well-known URL",
		issuers: []string{server.URL, server.URL + "/elsewhere"},
		getToken: func(t *testing.T) (string, openid.Token) {
			t.Helper()
			token, err := openid.NewBuilder().
				Issuer(server.URL + "/elsewhere").
				Subject("test").
				Audience([]string{"minder"}).
				Expiration(time.Now().Add(time.Minute)).
				IssuedAt(time.Now()).
				Build()
			require.NoError(t, err)
			signed, err := jwt.Sign(token, jwt.WithKey(jwa.RS256(), jwkKey))
			require.NoError(t, err)
			return string(signed), token
		},
		wantErr: `failed to get JWK set: failed to register JWKS URL`,
	}, {
		name:    "bad issuer",
		issuers: []string{server.URL, server.URL + "/nothing"},
		getToken: func(t *testing.T) (string, openid.Token) {
			t.Helper()
			token, err := openid.NewBuilder().
				Issuer(server.URL + "/nothing").
				Subject("test").
				Audience([]string{"minder"}).
				Expiration(time.Now().Add(time.Minute)).
				IssuedAt(time.Now()).
				Build()
			require.NoError(t, err)
			signed, err := jwt.Sign(token, jwt.WithKey(jwa.RS256(), jwkKey))
			require.NoError(t, err)
			return string(signed), token
		},
		wantErr: `failed to fetch JWKS URL`,
	}, {
		name:    "prohibited issuer",
		issuers: []string{server.URL},
		getToken: func(t *testing.T) (string, openid.Token) {
			t.Helper()
			token, err := openid.NewBuilder().
				Issuer(server.URL + "/nothing").
				Subject("test").
				Audience([]string{"minder"}).
				Expiration(time.Now().Add(time.Minute)).
				IssuedAt(time.Now()).
				Build()
			require.NoError(t, err)
			signed, err := jwt.Sign(token, jwt.WithKey(jwa.RS256(), jwkKey))
			require.NoError(t, err)
			return string(signed), token
		},
		wantErr: `is not allowed`,
	}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			validator := NewDynamicValidator(ctx, "minder", tt.issuers)
			token, want := tt.getToken(t)

			got, err := validator.ParseAndValidate(string(token))
			if tt.wantErr != "" {
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("Validator.ParseAndValidate() did not return an error matching %q: %s", tt.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Errorf("Validator.ParseAndValidate() returned an error: %v", err)
			}
			if got == nil {
				t.Fatal("Validator.ParseAndValidate() unexpectedly nil")
			}
			if valueOnly(want.Subject()) != valueOnly(got.Subject()) {
				t.Errorf("Validator.ParseAndValidate() = %s, want %s", valueOnly(got.Subject()), valueOnly(want.Subject()))
			}
			if valueOnly(got.Issuer()) != valueOnly(want.Issuer()) {
				t.Errorf("Validator.ParseAndValidate() = %s, want %s", valueOnly(got.Issuer()), valueOnly(want.Issuer()))
			}
			if !slices.Equal(valueOnly(got.Audience()), valueOnly(want.Audience())) {
				t.Errorf("Validator.ParseAndValidate() = %v, want %v", valueOnly(got.Audience()), valueOnly(want.Audience()))
			}
		})
	}
}

func valueOnly[T any](val T, _ bool) T {
	return val
}

func TestGetJWKSUrlForOpenId_Hardening(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	mux.HandleFunc("/valid/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jwks_uri":%q}`, server.URL+"/certs")
	})
	mux.HandleFunc("/oversized/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jwks_uri":%q,"pad":%q}`, server.URL+"/certs", strings.Repeat("a", maxOpenIDConfigBytes+1))
	})
	mux.HandleFunc("/oversized-chunked/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if f, ok := w.(http.Flusher); ok {
			_, _ = w.Write([]byte(`{"jwks_uri":"https://example.com/certs","pad":"`))
			f.Flush()
		}
		_, _ = w.Write([]byte(strings.Repeat("a", maxOpenIDConfigBytes+1) + `"}`))
	})
	mux.HandleFunc("/empty-jwks/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"issuer":"https://example.com"}`))
	})
	mux.HandleFunc("/invalid-scheme/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jwks_uri":"file:///etc/passwd"}`))
	})

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	validator := NewDynamicValidator(ctx, "minder", []string{server.URL + "/invalid-scheme"})
	require.NotNil(t, validator)

	tests := []struct {
		name    string
		path    string
		want    string
		wantErr string
	}{{
		name: "valid discovery from http issuer",
		path: "/valid",
		want: server.URL + "/certs",
	}, {
		name:    "rejects oversized content-length discovery response",
		path:    "/oversized",
		wantErr: "exceeds maximum size",
	}, {
		name:    "rejects oversized chunked discovery response",
		path:    "/oversized-chunked",
		wantErr: "exceeds maximum size",
	}, {
		name:    "rejects missing jwks_uri",
		path:    "/empty-jwks",
		wantErr: "missing jwks_uri",
	}, {
		name:    "rejects non-http jwks_uri",
		path:    "/invalid-scheme",
		wantErr: "invalid jwks_uri",
	}}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := getJWKSUrlForOpenId(ctx, server.URL+tt.path)
			if tt.wantErr != "" {
				require.Error(t, err)
				require.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}

	t.Run("does not allowlist rejected jwks_uri", func(t *testing.T) {
		t.Parallel()

		_, err := validator.registerIssuer(ctx, server.URL+"/invalid-scheme")
		require.Error(t, err)
		require.False(t, validator.IsAllowed("file:///etc/passwd"))
	})
}

func TestValidateJWKSURI(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		issuer  string
		jwksURI string
		wantErr string
	}{{
		name:    "accepts https jwks_uri from https issuer",
		issuer:  "https://issuer.example.com",
		jwksURI: "https://issuer.example.com/.well-known/jwks.json",
	}, {
		name:    "rejects http jwks_uri from https issuer",
		issuer:  "https://issuer.example.com",
		jwksURI: "http://issuer.example.com/.well-known/jwks.json",
		wantErr: "invalid jwks_uri",
	}, {
		name:    "accepts http jwks_uri from http issuer",
		issuer:  "http://localhost:8081/realms/stacklok",
		jwksURI: "http://localhost:8081/realms/stacklok/protocol/openid-connect/certs",
	}, {
		name:    "accepts https jwks_uri from http issuer",
		issuer:  "http://localhost:8081/realms/stacklok",
		jwksURI: "https://issuer.example.com/certs",
	}, {
		name:    "rejects empty jwks_uri",
		issuer:  "https://issuer.example.com",
		jwksURI: "",
		wantErr: "missing jwks_uri",
	}, {
		name:    "rejects non-http scheme",
		issuer:  "https://issuer.example.com",
		jwksURI: "file:///etc/passwd",
		wantErr: "invalid jwks_uri",
	}, {
		name:    "rejects missing host",
		issuer:  "https://issuer.example.com",
		jwksURI: "https:///certs",
		wantErr: "invalid jwks_uri",
	}}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := validateJWKSURI(tt.issuer, tt.jwksURI)
			if tt.wantErr != "" {
				require.Error(t, err)
				require.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}
}
