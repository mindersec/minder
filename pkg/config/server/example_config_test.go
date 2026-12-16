// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"path/filepath"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mindersec/minder/pkg/config"
	"github.com/mindersec/minder/pkg/config/server"
)

// TestExampleConfigGitHubAppCredentials loads config/server-config.yaml.example the way
// the server does, with the GitHub App credentials filled in where the self-hosting guide
// says to put them. FallbackOAuthClientConfigValues reads the global viper, so this test
// uses it too and does not run in parallel.
//
//nolint:paralleltest // Cannot run in parallel because it swaps global Viper state
func TestExampleConfigGitHubAppCredentials(t *testing.T) {
	tests := []struct {
		name   string
		legacy map[string]string
		want   server.OAuthClientConfig
	}{{
		name: "values under provider.github-app are used",
		want: server.OAuthClientConfig{
			ClientID:     "my-client-id",
			ClientSecret: "my-client-secret",
			RedirectURI:  "http://localhost:8080/api/v1/auth/callback/github-app/app",
		},
	}, {
		name: "a legacy top-level github-app section still overrides them",
		legacy: map[string]string{
			"github-app.client_id":     "legacy-client-id",
			"github-app.client_secret": "legacy-client-secret",
			"github-app.redirect_uri":  "https://minder.example.com/api/v1/auth/callback/github-app/app",
		},
		want: server.OAuthClientConfig{
			ClientID:     "legacy-client-id",
			ClientSecret: "legacy-client-secret",
			RedirectURI:  "https://minder.example.com/api/v1/auth/callback/github-app/app",
		},
	}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			v := viper.GetViper()
			server.SetViperDefaults(v)
			v.SetConfigType("yaml")
			v.SetConfigFile(filepath.Join("..", "..", "..", "config", "server-config.yaml.example"))
			require.NoError(t, v.ReadInConfig())
			v.Set("provider.github-app.client_id", "my-client-id")
			v.Set("provider.github-app.client_secret", "my-client-secret")
			for key, value := range tt.legacy {
				v.Set(key, value)
			}

			cfg, err := config.ReadConfigFromViper[server.Config](v)
			require.NoError(t, err)
			server.FallbackOAuthClientConfigValues("github-app", &cfg.Provider.GitHubApp.OAuthClientConfig)

			got := cfg.Provider.GitHubApp.OAuthClientConfig
			assert.Equal(t, tt.want.ClientID, got.ClientID, "client_id")
			assert.Equal(t, tt.want.ClientSecret, got.ClientSecret, "client_secret")
			assert.Equal(t, tt.want.RedirectURI, got.RedirectURI, "redirect_uri")
		})
	}
}
