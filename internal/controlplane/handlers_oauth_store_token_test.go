// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package controlplane

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/oauth2"

	mockdb "github.com/mindersec/minder/database/mock"
	"github.com/mindersec/minder/internal/crypto"
	mockcrypto "github.com/mindersec/minder/internal/crypto/mock"
	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/engine/engcontext"
	"github.com/mindersec/minder/internal/providers/credentials"
	mockmanager "github.com/mindersec/minder/internal/providers/manager/mock"
	mockprov "github.com/mindersec/minder/internal/providers/mock"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	provv1 "github.com/mindersec/minder/pkg/providers/v1"
)

func TestStoreProviderTokenWrapsGitHubPAT(t *testing.T) {
	t.Parallel()

	projectID := uuid.New()
	const token = "ghp_exampletoken"

	ctrl := gomock.NewController(t)
	store := mockdb.NewMockStore(ctrl)
	providerStore := mockprov.NewMockProviderStore(ctrl)
	authManager := mockmanager.NewMockAuthManager(ctrl)
	cryptoEngine := mockcrypto.NewMockEngine(ctrl)

	providerStore.EXPECT().
		GetByNameInSpecificProject(gomock.Any(), projectID, "github").
		Return(&db.Provider{
			Name:      "github",
			Class:     db.ProviderClassGithub,
			AuthFlows: []db.AuthorizationFlow{db.AuthorizationFlowUserInput},
		}, nil)

	authManager.EXPECT().
		ValidateCredentials(gomock.Any(), db.ProviderClassGithub, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ db.ProviderClass, cred provv1.Credential, _ ...interface{}) error {
			_, ok := cred.(provv1.OAuth2TokenCredential)
			require.True(t, ok, "GitHub PAT must be validated as an OAuth2 token credential, got %T", cred)
			oauthCred, ok := cred.(*credentials.OAuth2TokenCredential)
			require.True(t, ok)
			got, err := oauthCred.GetAsOAuth2TokenSource().Token()
			require.NoError(t, err)
			require.Equal(t, token, got.AccessToken)
			return nil
		})

	cryptoEngine.EXPECT().
		EncryptOAuthToken(gomock.Any()).
		DoAndReturn(func(tok *oauth2.Token) (crypto.EncryptedData, error) {
			require.Equal(t, token, tok.AccessToken)
			return crypto.EncryptedData{EncodedData: "encrypted"}, nil
		})

	store.EXPECT().
		UpsertAccessToken(gomock.Any(), gomock.Any()).
		Return(db.ProviderAccessToken{}, nil)

	s := &Server{
		store:               store,
		providerStore:       providerStore,
		providerAuthManager: authManager,
		cryptoEngine:        cryptoEngine,
	}

	ctx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
		Project:  engcontext.Project{ID: projectID},
		Provider: engcontext.Provider{Name: "github"},
	})

	_, err := s.StoreProviderToken(ctx, &pb.StoreProviderTokenRequest{
		AccessToken: token,
	})
	require.NoError(t, err)
}

func TestStoreProviderTokenKeepsRawTokenForQuay(t *testing.T) {
	t.Parallel()

	projectID := uuid.New()
	const token = "quay-robot-token"

	ctrl := gomock.NewController(t)
	store := mockdb.NewMockStore(ctrl)
	providerStore := mockprov.NewMockProviderStore(ctrl)
	authManager := mockmanager.NewMockAuthManager(ctrl)
	cryptoEngine := mockcrypto.NewMockEngine(ctrl)

	providerStore.EXPECT().
		GetByNameInSpecificProject(gomock.Any(), projectID, "quay").
		Return(&db.Provider{
			Name:      "quay",
			Class:     db.ProviderClassQuay,
			AuthFlows: []db.AuthorizationFlow{db.AuthorizationFlowUserInput},
		}, nil)

	authManager.EXPECT().
		ValidateCredentials(gomock.Any(), db.ProviderClassQuay, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ db.ProviderClass, cred provv1.Credential, _ ...interface{}) error {
			got, ok := cred.(string)
			require.True(t, ok, "Quay token must stay a raw string, got %T", cred)
			require.Equal(t, token, got)
			return nil
		})

	cryptoEngine.EXPECT().
		EncryptOAuthToken(gomock.Any()).
		Return(crypto.EncryptedData{EncodedData: "encrypted"}, nil)

	store.EXPECT().
		UpsertAccessToken(gomock.Any(), gomock.Any()).
		Return(db.ProviderAccessToken{}, nil)

	s := &Server{
		store:               store,
		providerStore:       providerStore,
		providerAuthManager: authManager,
		cryptoEngine:        cryptoEngine,
	}

	ctx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
		Project:  engcontext.Project{ID: projectID},
		Provider: engcontext.Provider{Name: "quay"},
	})

	_, err := s.StoreProviderToken(ctx, &pb.StoreProviderTokenRequest{
		AccessToken: token,
	})
	require.NoError(t, err)
}
