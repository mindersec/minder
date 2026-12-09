// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package dockerhub

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/oauth2"

	mockdb "github.com/mindersec/minder/database/mock"
	"github.com/mindersec/minder/internal/crypto"
	"github.com/mindersec/minder/internal/db"
	serverconfig "github.com/mindersec/minder/pkg/config/server"
	provifv1 "github.com/mindersec/minder/pkg/providers/v1"
)

func TestNewDockerHubProviderClassManagerWebhookSecrets(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	secretFile := filepath.Join(dir, "secret")
	require.NoError(t, os.WriteFile(secretFile, []byte("from-file"), 0o600))
	previousFile := filepath.Join(dir, "previous")
	require.NoError(t, os.WriteFile(previousFile, []byte("old-1\nold-2\n"), 0o600))

	tests := []struct {
		name         string
		cfg          *serverconfig.DockerHubConfig
		wantCurrent  string
		wantPrevious []string
		wantErr      bool
	}{
		{
			name: "no config",
		},
		{
			name: "inline secret",
			cfg: &serverconfig.DockerHubConfig{
				WebhookSecrets: serverconfig.WebhookSecrets{WebhookSecret: "inline"},
			},
			wantCurrent: "inline",
		},
		{
			name: "secret file and previous secrets",
			cfg: &serverconfig.DockerHubConfig{
				WebhookSecrets: serverconfig.WebhookSecrets{
					WebhookSecretFile:         secretFile,
					PreviousWebhookSecretFile: previousFile,
				},
			},
			wantCurrent:  "from-file",
			wantPrevious: []string{"old-1", "old-2"},
		},
		{
			name: "unreadable previous secrets file is not fatal",
			cfg: &serverconfig.DockerHubConfig{
				WebhookSecrets: serverconfig.WebhookSecrets{
					WebhookSecret:             "inline",
					PreviousWebhookSecretFile: filepath.Join(dir, "missing"),
				},
			},
			wantCurrent: "inline",
		},
		{
			name: "unreadable secret file",
			cfg: &serverconfig.DockerHubConfig{
				WebhookSecrets: serverconfig.WebhookSecrets{WebhookSecretFile: filepath.Join(dir, "missing")},
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			m, err := NewDockerHubProviderClassManager(context.Background(), nil, nil, tt.cfg)
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantCurrent, m.currentWebhookSecret)
			assert.Equal(t, tt.wantPrevious, m.previousWebhookSecrets)
		})
	}
}

func TestWebhookToken(t *testing.T) {
	t.Parallel()

	providerID := uuid.New()
	otherProviderID := uuid.New()

	m, err := NewDockerHubProviderClassManager(context.Background(), nil, nil, &serverconfig.DockerHubConfig{
		WebhookSecrets: serverconfig.WebhookSecrets{WebhookSecret: "current"},
	})
	require.NoError(t, err)

	token, err := m.webhookToken(providerID)
	require.NoError(t, err)
	assert.Len(t, token, 128, "expected a hex-encoded SHA-512 digest")

	again, err := m.webhookToken(providerID)
	require.NoError(t, err)
	assert.Equal(t, token, again, "the token for a provider should be stable")

	assert.True(t, m.validWebhookToken(providerID, token))
	assert.False(t, m.validWebhookToken(otherProviderID, token), "a token is only valid for its own provider")
	assert.False(t, m.validWebhookToken(providerID, ""))
	assert.False(t, m.validWebhookToken(providerID, token[:len(token)-1]))
}

func TestWebhookTokenRotation(t *testing.T) {
	t.Parallel()

	providerID := uuid.New()

	oldManager, err := NewDockerHubProviderClassManager(context.Background(), nil, nil, &serverconfig.DockerHubConfig{
		WebhookSecrets: serverconfig.WebhookSecrets{WebhookSecret: "old"},
	})
	require.NoError(t, err)
	oldToken, err := oldManager.webhookToken(providerID)
	require.NoError(t, err)

	m := &providerClassManager{
		currentWebhookSecret:   "new",
		previousWebhookSecrets: []string{"older", "old"},
	}

	newToken, err := m.webhookToken(providerID)
	require.NoError(t, err)
	assert.NotEqual(t, oldToken, newToken, "rotating the secret should change the token")

	assert.True(t, m.validWebhookToken(providerID, newToken), "token under the current secret")
	assert.True(t, m.validWebhookToken(providerID, oldToken), "token under a previous secret")

	retired := &providerClassManager{currentWebhookSecret: "new"}
	assert.False(t, retired.validWebhookToken(providerID, oldToken),
		"a token is rejected once its secret is no longer listed as previous")
}

func TestWebhookTokenWithoutSecret(t *testing.T) {
	t.Parallel()

	providerID := uuid.New()

	m, err := NewDockerHubProviderClassManager(context.Background(), nil, nil, nil)
	require.NoError(t, err)

	_, err = m.webhookToken(providerID)
	require.Error(t, err, "no token can be issued without a webhook secret")

	configured, err := NewDockerHubProviderClassManager(context.Background(), nil, nil, &serverconfig.DockerHubConfig{
		WebhookSecrets: serverconfig.WebhookSecrets{WebhookSecret: "current"},
	})
	require.NoError(t, err)
	token, err := configured.webhookToken(providerID)
	require.NoError(t, err)

	assert.False(t, m.validWebhookToken(providerID, token), "no token is valid without a webhook secret")
	assert.False(t, m.validWebhookToken(providerID, ""))
}

func newTestCryptoEngine(t *testing.T) crypto.Engine {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "test-key"), []byte("0123456789abcdef0123456789abcdef"), 0o600))
	eng, err := crypto.NewEngineFromConfig(&serverconfig.Config{
		Crypto: serverconfig.CryptoConfig{
			KeyStore: serverconfig.KeyStoreConfig{Type: "local", Local: serverconfig.LocalKeyStoreConfig{KeyDir: dir}},
			Default:  serverconfig.DefaultCrypto{KeyID: "test-key"},
		},
	})
	require.NoError(t, err)
	return eng
}

func TestGetProviderCredentials(t *testing.T) {
	t.Parallel()

	eng := newTestCryptoEngine(t)
	prov := &db.Provider{Name: "dockerhub-prov", ProjectID: uuid.New()}
	toRow := func(data crypto.EncryptedData, err error) db.ProviderAccessToken {
		require.NoError(t, err)
		raw, err := data.Serialize()
		require.NoError(t, err)
		msg := pqtype.NullRawMessage{RawMessage: raw, Valid: true}
		return db.ProviderAccessToken{Provider: prov.Name, EncryptedAccessToken: msg}
	}

	tests := []struct {
		name      string
		row       db.ProviderAccessToken
		dbErr     error
		wantErr   bool
		wantErrIs error
		check     func(t *testing.T, cred provifv1.Credential)
	}{
		{
			name: "basic auth secret",
			row:  toRow(eng.EncryptBasicAuth(&crypto.BasicAuth{Username: "acme-bot", Password: "secret-password"})),
			check: func(t *testing.T, cred provifv1.Credential) {
				t.Helper()
				basic, ok := cred.(provifv1.BasicAuthCredential)
				require.True(t, ok, "expected BasicAuthCredential, got %T", cred)
				assert.Equal(t, "acme-bot", basic.Username())
				assert.Equal(t, "secret-password", basic.Password())
			},
		},
		{
			name: "legacy oauth2 token",
			row:  toRow(eng.EncryptOAuthToken(&oauth2.Token{AccessToken: "dckr_pat_legacy"})),
			check: func(t *testing.T, cred provifv1.Credential) {
				t.Helper()
				oauthCred, ok := cred.(provifv1.OAuth2TokenCredential)
				require.True(t, ok, "expected OAuth2TokenCredential, got %T", cred)
				tok, err := oauthCred.GetAsOAuth2TokenSource().Token()
				require.NoError(t, err)
				assert.Equal(t, "dckr_pat_legacy", tok.AccessToken)
			},
		},
		{name: "empty JSON secret", row: toRow(eng.EncryptString(`{}`)), wantErr: true},
		{
			name: "partial basic auth without password", wantErr: true,
			row: toRow(eng.EncryptBasicAuth(&crypto.BasicAuth{Username: "acme-bot"})),
		},
		{name: "missing row wraps sql.ErrNoRows", dbErr: sql.ErrNoRows, wantErr: true, wantErrIs: sql.ErrNoRows},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			store := mockdb.NewMockStore(gomock.NewController(t))
			store.EXPECT().GetAccessTokenByProjectID(gomock.Any(), db.GetAccessTokenByProjectIDParams{
				Provider: prov.Name, ProjectID: prov.ProjectID,
			}).Return(tt.row, tt.dbErr)

			m, err := NewDockerHubProviderClassManager(context.Background(), eng, store, nil)
			require.NoError(t, err)
			cred, err := m.getProviderCredentials(context.Background(), prov)
			if tt.wantErr {
				require.Error(t, err)
				if tt.wantErrIs != nil {
					assert.ErrorIs(t, err, tt.wantErrIs)
				}
				assert.Nil(t, cred)
				return
			}
			require.NoError(t, err)
			tt.check(t, cred)
		})
	}
}
