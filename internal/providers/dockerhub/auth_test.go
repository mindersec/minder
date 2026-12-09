// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package dockerhub

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mindersec/minder/internal/providers/credentials"
	"github.com/mindersec/minder/internal/providers/manager"
)

func TestNewOAuthConfig(t *testing.T) {
	t.Parallel()

	pcm := &providerClassManager{}

	// DockerHub only supports the user-input (token) flow, so the OAuth2
	// authorization code flow is unsupported, not silently misconfigured.
	cfg, err := pcm.NewOAuthConfig(DockerHub, true)
	require.Error(t, err)
	assert.Nil(t, cfg)
}

func TestValidateCredentials(t *testing.T) {
	t.Parallel()

	pcm := &providerClassManager{}

	t.Run("valid token string", func(t *testing.T) {
		t.Parallel()
		err := pcm.ValidateCredentials(context.Background(), "a-valid-token", &manager.CredentialVerifyParams{})
		assert.NoError(t, err)
	})

	t.Run("empty token string", func(t *testing.T) {
		t.Parallel()
		err := pcm.ValidateCredentials(context.Background(), "", &manager.CredentialVerifyParams{})
		assert.Error(t, err)
	})

	t.Run("oauth2 token credential", func(t *testing.T) {
		t.Parallel()
		err := pcm.ValidateCredentials(
			context.Background(), credentials.NewOAuth2TokenCredential("a-valid-token"), &manager.CredentialVerifyParams{},
		)
		assert.NoError(t, err)
	})

	for _, tc := range []struct {
		name, user, pass string
		wantErr          bool
	}{
		{"valid basic auth credential", "acme-bot", "a-valid-password", false},
		{"basic auth credential with empty username", "", "a-valid-password", true},
		{"basic auth credential with empty password", "acme-bot", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cred := credentials.NewBasicAuthCredential(tc.user, tc.pass)
			err := pcm.ValidateCredentials(context.Background(), cred, &manager.CredentialVerifyParams{})
			assert.Equal(t, tc.wantErr, err != nil)
		})
	}

	t.Run("unsupported credential type", func(t *testing.T) {
		t.Parallel()
		err := pcm.ValidateCredentials(context.Background(), 42, &manager.CredentialVerifyParams{})
		assert.Error(t, err)
	})
}
