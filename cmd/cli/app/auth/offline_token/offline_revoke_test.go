// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package offline_token_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mindersec/minder/cmd/cli/app"
	_ "github.com/mindersec/minder/cmd/cli/app/auth/offline_token"
	"github.com/mindersec/minder/internal/util/cli"
)

func runOfflineTokenCmd(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	rootCmd := app.RootCmd
	cli.ResetEntireTree(rootCmd)
	viper.Reset()

	stdoutBuf := new(bytes.Buffer)
	stderrBuf := new(bytes.Buffer)
	rootCmd.SetOut(stdoutBuf)
	rootCmd.SetErr(stderrBuf)
	rootCmd.SetArgs(args)

	err := rootCmd.Execute()
	return stdoutBuf.String(), stderrBuf.String(), err
}

func setupOfflineTokenEnv(t *testing.T, issuerURL string) string {
	t.Helper()
	tempDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tempDir)

	minderDir := filepath.Join(tempDir, "minder")
	err := os.MkdirAll(minderDir, 0o700)
	require.NoError(t, err)

	configYAML := fmt.Sprintf(`grpc_server:
  host: api.example.com
  port: 443
identity:
  cli:
    issuer_url: %s
    realm: test-realm
    client_id: test-client
`, issuerURL)

	err = os.WriteFile(filepath.Join(minderDir, "config.yaml"), []byte(configYAML), 0o600)
	require.NoError(t, err)

	return tempDir
}

// newIdPServer starts a fake identity provider whose issuer is <server>/realms/test-realm.
// It serves the OIDC discovery document, without the keys named in omit, and passes
// every other request to next. Endpoints follow Keycloak's layout so the handlers
// in these tests match what a real deployment returns.
func newIdPServer(t *testing.T, next http.HandlerFunc, omit ...string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	var srv *httptest.Server
	mux.HandleFunc("/realms/test-realm/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		issuer := srv.URL + "/realms/test-realm"
		doc := map[string]any{
			"issuer":                 issuer,
			"authorization_endpoint": issuer + "/protocol/openid-connect/auth",
			"token_endpoint":         issuer + "/protocol/openid-connect/token",
			"revocation_endpoint":    issuer + "/protocol/openid-connect/revoke",
			"jwks_uri":               issuer + "/protocol/openid-connect/certs",
		}
		for _, key := range omit {
			delete(doc, key)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(doc)
	})
	mux.HandleFunc("/", next)
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

//nolint:paralleltest // Cannot run in parallel because it modifies global env and viper state
func TestOfflineRevokeCommand(t *testing.T) {
	t.Run("fails when both --file and --token flags are specified", func(t *testing.T) {
		setupOfflineTokenEnv(t, "https://auth.example.com")

		_, _, err := runOfflineTokenCmd(t, "auth", "offline-token", "revoke", "--file", "dummy.token", "--token", "abc-123")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "none of the others can be")
	})

	t.Run("fails when token file does not exist", func(t *testing.T) {
		setupOfflineTokenEnv(t, "https://auth.example.com")

		_, _, err := runOfflineTokenCmd(t, "auth", "offline-token", "revoke", "--file", "nonexistent-token-file.txt")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "error reading file")
	})

	t.Run("successfully revokes token supplied via --token flag", func(t *testing.T) {
		var receivedToken, receivedClientId, receivedHint string
		server := newIdPServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/realms/test-realm/protocol/openid-connect/revoke" && r.Method == http.MethodPost {
				_ = r.ParseForm()
				receivedToken = r.FormValue("token")
				receivedClientId = r.FormValue("client_id")
				receivedHint = r.FormValue("token_type_hint")
				w.WriteHeader(http.StatusOK)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))

		setupOfflineTokenEnv(t, server.URL)

		stdout, stderr, err := runOfflineTokenCmd(t, "auth", "offline-token", "revoke", "--token", "direct-secret-token")
		require.NoError(t, err)
		assert.Empty(t, stdout)
		assert.Contains(t, stderr, "Token revoked")
		assert.Equal(t, "direct-secret-token", receivedToken)
		assert.Equal(t, "test-client", receivedClientId)
		assert.Equal(t, "refresh_token", receivedHint)
	})

	t.Run("successfully revokes token supplied via --file flag", func(t *testing.T) {
		var receivedToken string
		server := newIdPServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/realms/test-realm/protocol/openid-connect/revoke" {
				_ = r.ParseForm()
				receivedToken = r.FormValue("token")
				w.WriteHeader(http.StatusOK)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))

		tempDir := setupOfflineTokenEnv(t, server.URL)
		tokenFilePath := filepath.Join(tempDir, "sample.token")
		err := os.WriteFile(tokenFilePath, []byte("file-secret-token"), 0o600)
		require.NoError(t, err)

		stdout, stderr, err := runOfflineTokenCmd(t, "auth", "offline-token", "revoke", "--file", tokenFilePath)
		require.NoError(t, err)
		assert.Empty(t, stdout)
		assert.Contains(t, stderr, "Token revoked")
		assert.Equal(t, "file-secret-token", receivedToken)
	})

	t.Run("successfully revokes token supplied via MINDER_OFFLINE_TOKEN environment variable", func(t *testing.T) {
		var receivedToken string
		server := newIdPServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/realms/test-realm/protocol/openid-connect/revoke" {
				_ = r.ParseForm()
				receivedToken = r.FormValue("token")
				w.WriteHeader(http.StatusOK)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}))

		setupOfflineTokenEnv(t, server.URL)
		t.Setenv("MINDER_OFFLINE_TOKEN", "env-secret-token")

		stdout, stderr, err := runOfflineTokenCmd(t, "auth", "offline-token", "revoke")
		require.NoError(t, err)
		assert.Empty(t, stdout)
		assert.Contains(t, stderr, "Token revoked")
		assert.Equal(t, "env-secret-token", receivedToken)
	})

	t.Run("returns error when issuer URL is malformed", func(t *testing.T) {
		setupOfflineTokenEnv(t, "http://[::1]:namedport")

		_, _, err := runOfflineTokenCmd(t, "auth", "offline-token", "revoke", "--token", "any-token")
		var urlErr *url.Error
		require.ErrorAs(t, err, &urlErr)
	})

	t.Run("fails when the identity provider rejects the revocation", func(t *testing.T) {
		server := newIdPServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
		}))

		setupOfflineTokenEnv(t, server.URL)

		_, stderr, err := runOfflineTokenCmd(t, "auth", "offline-token", "revoke", "--token", "rejected-token")
		require.ErrorIs(t, err, cli.ErrTokenRevocationRejected)
		assert.NotContains(t, stderr, "Token revoked")
	})

	t.Run("fails when discovery has no revocation_endpoint", func(t *testing.T) {
		var called atomic.Bool
		server := newIdPServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			called.Store(true)
			w.WriteHeader(http.StatusOK)
		}), "revocation_endpoint")

		setupOfflineTokenEnv(t, server.URL)

		_, _, err := runOfflineTokenCmd(t, "auth", "offline-token", "revoke", "--token", "any-token")
		require.ErrorIs(t, err, cli.ErrMissingOIDCEndpoint)
		assert.False(t, called.Load(), "no request should reach a guessed revocation path")
	})

	t.Run("rejects unexpected positional arguments", func(t *testing.T) {
		_, _, err := runOfflineTokenCmd(t, "auth", "offline-token", "revoke", "unexpected-arg")
		require.Error(t, err)
		assert.Contains(t, err.Error(), `unknown command "unexpected-arg" for "minder auth offline-token revoke"`)
	})
}
