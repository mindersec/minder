// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package providers_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	mockdb "github.com/mindersec/minder/database/mock"
	mockcrypto "github.com/mindersec/minder/internal/crypto/mock"
	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/providers"
	serverconfig "github.com/mindersec/minder/pkg/config/server"
	provinfv1 "github.com/mindersec/minder/pkg/providers/v1"
)

// A provider with a GitHub App installation, on a server whose provider config
// has no github-app section, must get an error rather than a nil dereference.
func TestGetCredentialStateForProviderWithoutGitHubAppConfig(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		provCfg *serverconfig.ProviderConfig
	}{
		{name: "no github-app section", provCfg: &serverconfig.ProviderConfig{}},
		{name: "no provider config", provCfg: nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			store := mockdb.NewMockStore(ctrl)
			prov := db.Provider{
				ID:         uuid.New(),
				Name:       "github-app",
				ProjectID:  uuid.New(),
				AuthFlows:  []db.AuthorizationFlow{db.AuthorizationFlowGithubAppFlow},
				Definition: json.RawMessage(`{"github-app": {"endpoint": "https://api.github.com"}}`),
			}

			store.EXPECT().
				GetAccessTokenByProjectID(gomock.Any(), db.GetAccessTokenByProjectIDParams{
					Provider:  prov.Name,
					ProjectID: prov.ProjectID,
				}).
				Return(db.ProviderAccessToken{}, sql.ErrNoRows)
			store.EXPECT().
				GetInstallationIDByProviderID(gomock.Any(), uuid.NullUUID{UUID: prov.ID, Valid: true}).
				Return(db.ProviderGithubAppInstallation{AppInstallationID: 12345}, nil)

			state, err := providers.GetCredentialStateForProvider(
				context.Background(), prov, store, mockcrypto.NewMockEngine(ctrl), tt.provCfg)

			require.ErrorContains(t, err, "missing GitHub App configuration")
			assert.Equal(t, provinfv1.CredentialStateUnset, state)
		})
	}
}
