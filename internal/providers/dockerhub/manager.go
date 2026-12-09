// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package dockerhub

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/rs/zerolog"

	"github.com/mindersec/minder/internal/crypto"
	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/providers/credentials"
	"github.com/mindersec/minder/internal/providers/gitlab/webhooksecret"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	serverconfig "github.com/mindersec/minder/pkg/config/server"
	v1 "github.com/mindersec/minder/pkg/providers/v1"
)

type providerClassManager struct {
	store    db.Store
	crypteng crypto.Engine

	currentWebhookSecret   string
	previousWebhookSecrets []string
}

// NewDockerHubProviderClassManager creates a new provider class manager for the dockerhub provider.
// cfg is optional: without a webhook secret, no webhook token is valid.
func NewDockerHubProviderClassManager(
	ctx context.Context,
	crypteng crypto.Engine,
	store db.Store,
	cfg *serverconfig.DockerHubConfig,
) (*providerClassManager, error) {
	m := &providerClassManager{
		store:    store,
		crypteng: crypteng,
	}
	if cfg == nil {
		return m, nil
	}

	whSecret, err := cfg.GetWebhookSecret()
	if err != nil {
		return nil, fmt.Errorf("error getting webhook secret: %w", err)
	}
	m.currentWebhookSecret = whSecret

	if cfg.PreviousWebhookSecretFile != "" {
		previousSecrets, err := cfg.GetPreviousWebhookSecrets()
		if err != nil {
			zerolog.Ctx(ctx).Error().Err(err).Msg("previous secrets not loaded")
		}
		m.previousWebhookSecrets = previousSecrets
	}

	return m, nil
}

// webhookToken returns the token that authenticates push webhooks for the
// given provider. It is derived from the current webhook secret.
func (m *providerClassManager) webhookToken(providerID uuid.UUID) (string, error) {
	return webhooksecret.New(m.currentWebhookSecret, providerID.String())
}

// validWebhookToken reports whether token authenticates push webhooks for
// the given provider, under the current or any previous webhook secret.
func (m *providerClassManager) validWebhookToken(providerID uuid.UUID, token string) bool {
	if webhooksecret.Verify(m.currentWebhookSecret, providerID.String(), token) {
		return true
	}
	for _, prev := range m.previousWebhookSecrets {
		if webhooksecret.Verify(prev, providerID.String(), token) {
			return true
		}
	}
	return false
}

// GetSupportedClasses implements the ProviderClassManager interface
func (*providerClassManager) GetSupportedClasses() []db.ProviderClass {
	return []db.ProviderClass{db.ProviderClassDockerhub}
}

func (g *providerClassManager) GetProviderClassInfo(class db.ProviderClass) (*minderv1.ProviderClassInfo, error) {
	if !slices.Contains(g.GetSupportedClasses(), class) {
		return nil, fmt.Errorf("provider does not implement %s", class)
	}

	return ClassInfo(), nil
}

// Build implements the ProviderClassManager interface
func (g *providerClassManager) Build(ctx context.Context, config *db.Provider) (v1.Provider, error) {
	class := config.Class
	// This should be validated by the caller, but let's check anyway
	if !slices.Contains(g.GetSupportedClasses(), class) {
		return nil, fmt.Errorf("provider does not implement github")
	}

	if config.Version != v1.V1 {
		return nil, fmt.Errorf("provider version not supported")
	}

	creds, err := g.getProviderCredentials(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("unable to fetch credentials")
	}

	cfg, err := ParseV1Config(config.Definition)
	if err != nil {
		return nil, fmt.Errorf("error parsing github app config: %w", err)
	}

	cli, err := New(
		creds,
		cfg,
	)
	if err != nil {
		return nil, fmt.Errorf("error creating github app client: %w", err)
	}
	return cli, nil
}

// Delete implements the ProviderClassManager interface
// TODO: Implement this
func (*providerClassManager) Delete(_ context.Context, _ *db.Provider) error {
	return nil
}

func (m *providerClassManager) getProviderCredentials(
	ctx context.Context,
	prov *db.Provider,
) (v1.Credential, error) {
	encToken, err := m.store.GetAccessTokenByProjectID(ctx,
		db.GetAccessTokenByProjectIDParams{Provider: prov.Name, ProjectID: prov.ProjectID})
	if err != nil {
		return nil, fmt.Errorf("error getting credential: %w", err)
	}

	// TODO: get rid of this once we migrate all secrets to use the new structure
	var encryptedData crypto.EncryptedData
	if encToken.EncryptedAccessToken.Valid {
		encryptedData, err = crypto.DeserializeEncryptedData(encToken.EncryptedAccessToken.RawMessage)
		if err != nil {
			return nil, err
		}
	} else if encToken.EncryptedToken.Valid {
		encryptedData = crypto.NewBackwardsCompatibleEncryptedData(encToken.EncryptedToken.String)
	} else {
		return nil, fmt.Errorf("no secret found for provider %s", encToken.Provider)
	}

	basicAuth, err := m.crypteng.DecryptBasicAuth(encryptedData)
	if err != nil {
		return nil, fmt.Errorf("error decrypting credential: %w", err)
	}
	if basicAuth.Username != "" && basicAuth.Password != "" {
		return credentials.NewBasicAuthCredential(basicAuth.Username, basicAuth.Password), nil
	}

	decryptedToken, err := m.crypteng.DecryptOAuthToken(encryptedData)
	if err != nil {
		return nil, fmt.Errorf("error decrypting access token: %w", err)
	}
	if decryptedToken.AccessToken == "" {
		return nil, fmt.Errorf("no valid credential found for provider %s", encToken.Provider)
	}

	return credentials.NewOAuth2TokenCredential(decryptedToken.AccessToken), nil
}

func (m *providerClassManager) MarshallConfig(
	_ context.Context, class db.ProviderClass, config json.RawMessage,
) (json.RawMessage, error) {
	if !slices.Contains(m.GetSupportedClasses(), class) {
		return nil, fmt.Errorf("provider does not implement %s", string(class))
	}

	return MarshalV1Config(config)
}
