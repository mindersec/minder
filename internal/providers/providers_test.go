// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package providers_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"errors"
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
	"github.com/mindersec/minder/internal/crypto/algorithms"
	mockcrypto "github.com/mindersec/minder/internal/crypto/mock"
	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/providers"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	serverconfig "github.com/mindersec/minder/pkg/config/server"
	provinfv1 "github.com/mindersec/minder/pkg/providers/v1"
)

func TestErrProviderInvalidConfig(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name     string
		details  string
		expected string
	}{
		{
			name:     "standard error details",
			details:  "missing required endpoint",
			expected: "invalid provider configuration: missing required endpoint",
		},
		{
			name:     "empty error details",
			details:  "",
			expected: "invalid provider configuration: ",
		},
		{
			name:     "special characters and formatting",
			details:  "auth_type 'oauth' is not supported; see docs",
			expected: "invalid provider configuration: auth_type 'oauth' is not supported; see docs",
		},
	}

	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			err := providers.NewErrProviderInvalidConfig(tc.details)
			assert.Equal(t, tc.details, err.Details)
			assert.Equal(t, tc.expected, err.Error())

			// Ensure it satisfies the error interface
			var errInterface error = err
			assert.Equal(t, tc.expected, errInterface.Error())
		})
	}
}

func TestDBToPBType(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name     string
		input    db.ProviderType
		expected minderv1.ProviderType
		ok       bool
	}{
		{
			name:     "git provider",
			input:    db.ProviderTypeGit,
			expected: minderv1.ProviderType_PROVIDER_TYPE_GIT,
			ok:       true,
		},
		{
			name:     "github provider",
			input:    db.ProviderTypeGithub,
			expected: minderv1.ProviderType_PROVIDER_TYPE_GITHUB,
			ok:       true,
		},
		{
			name:     "rest provider",
			input:    db.ProviderTypeRest,
			expected: minderv1.ProviderType_PROVIDER_TYPE_REST,
			ok:       true,
		},
		{
			name:     "repo lister provider",
			input:    db.ProviderTypeRepoLister,
			expected: minderv1.ProviderType_PROVIDER_TYPE_REPO_LISTER,
			ok:       true,
		},
		{
			name:     "oci provider",
			input:    db.ProviderTypeOci,
			expected: minderv1.ProviderType_PROVIDER_TYPE_OCI,
			ok:       true,
		},
		{
			name:     "image lister provider",
			input:    db.ProviderTypeImageLister,
			expected: minderv1.ProviderType_PROVIDER_TYPE_IMAGE_LISTER,
			ok:       true,
		},
		{
			name:     "gitlab provider",
			input:    db.ProviderTypeGitlab,
			expected: minderv1.ProviderType_PROVIDER_TYPE_GITLAB,
			ok:       true,
		},
		{
			name:     "unknown / empty provider",
			input:    db.ProviderType(""),
			expected: minderv1.ProviderType_PROVIDER_TYPE_UNSPECIFIED,
			ok:       false,
		},
		{
			name:     "unrecognized arbitrary string",
			input:    db.ProviderType("bitbucket_enterprise"),
			expected: minderv1.ProviderType_PROVIDER_TYPE_UNSPECIFIED,
			ok:       false,
		},
	}

	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			res, ok := providers.DBToPBType(tc.input)
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.expected, res)
		})
	}
}

func TestPBToDBType(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name     string
		input    minderv1.ProviderType
		expected db.ProviderType
		ok       bool
	}{
		{
			name:     "git provider",
			input:    minderv1.ProviderType_PROVIDER_TYPE_GIT,
			expected: db.ProviderTypeGit,
			ok:       true,
		},
		{
			name:     "github provider",
			input:    minderv1.ProviderType_PROVIDER_TYPE_GITHUB,
			expected: db.ProviderTypeGithub,
			ok:       true,
		},
		{
			name:     "rest provider",
			input:    minderv1.ProviderType_PROVIDER_TYPE_REST,
			expected: db.ProviderTypeRest,
			ok:       true,
		},
		{
			name:     "repo lister provider",
			input:    minderv1.ProviderType_PROVIDER_TYPE_REPO_LISTER,
			expected: db.ProviderTypeRepoLister,
			ok:       true,
		},
		{
			name:     "oci provider",
			input:    minderv1.ProviderType_PROVIDER_TYPE_OCI,
			expected: db.ProviderTypeOci,
			ok:       true,
		},
		{
			name:     "image lister provider",
			input:    minderv1.ProviderType_PROVIDER_TYPE_IMAGE_LISTER,
			expected: db.ProviderTypeImageLister,
			ok:       true,
		},
		{
			name:     "gitlab provider",
			input:    minderv1.ProviderType_PROVIDER_TYPE_GITLAB,
			expected: db.ProviderTypeGitlab,
			ok:       true,
		},
		{
			name:     "unspecified provider",
			input:    minderv1.ProviderType_PROVIDER_TYPE_UNSPECIFIED,
			expected: db.ProviderType(""),
			ok:       false,
		},
		{
			name:     "out of bounds / invalid enum",
			input:    minderv1.ProviderType(9999),
			expected: db.ProviderType(""),
			ok:       false,
		},
	}

	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			res, ok := providers.PBToDBType(tc.input)
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.expected, res)
		})
	}
}

func TestDBToPBAuthFlow(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name     string
		input    db.AuthorizationFlow
		expected minderv1.AuthorizationFlow
		ok       bool
	}{
		{
			name:     "none flow",
			input:    db.AuthorizationFlowNone,
			expected: minderv1.AuthorizationFlow_AUTHORIZATION_FLOW_NONE,
			ok:       true,
		},
		{
			name:     "user input flow",
			input:    db.AuthorizationFlowUserInput,
			expected: minderv1.AuthorizationFlow_AUTHORIZATION_FLOW_USER_INPUT,
			ok:       true,
		},
		{
			name:     "oauth2 code flow",
			input:    db.AuthorizationFlowOauth2AuthorizationCodeFlow,
			expected: minderv1.AuthorizationFlow_AUTHORIZATION_FLOW_OAUTH2_AUTHORIZATION_CODE_FLOW,
			ok:       true,
		},
		{
			name:     "github app flow",
			input:    db.AuthorizationFlowGithubAppFlow,
			expected: minderv1.AuthorizationFlow_AUTHORIZATION_FLOW_GITHUB_APP_FLOW,
			ok:       true,
		},
		{
			name:     "empty flow",
			input:    db.AuthorizationFlow(""),
			expected: minderv1.AuthorizationFlow_AUTHORIZATION_FLOW_UNSPECIFIED,
			ok:       false,
		},
		{
			name:     "unrecognized arbitrary flow",
			input:    db.AuthorizationFlow("saml2_bearer"),
			expected: minderv1.AuthorizationFlow_AUTHORIZATION_FLOW_UNSPECIFIED,
			ok:       false,
		},
	}

	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			res, ok := providers.DBToPBAuthFlow(tc.input)
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.expected, res)
		})
	}
}

func TestPBToDBAuthFlow(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name     string
		input    minderv1.AuthorizationFlow
		expected db.AuthorizationFlow
		ok       bool
	}{
		{
			name:     "none flow",
			input:    minderv1.AuthorizationFlow_AUTHORIZATION_FLOW_NONE,
			expected: db.AuthorizationFlowNone,
			ok:       true,
		},
		{
			name:     "user input flow",
			input:    minderv1.AuthorizationFlow_AUTHORIZATION_FLOW_USER_INPUT,
			expected: db.AuthorizationFlowUserInput,
			ok:       true,
		},
		{
			name:     "oauth2 code flow",
			input:    minderv1.AuthorizationFlow_AUTHORIZATION_FLOW_OAUTH2_AUTHORIZATION_CODE_FLOW,
			expected: db.AuthorizationFlowOauth2AuthorizationCodeFlow,
			ok:       true,
		},
		{
			name:     "github app flow",
			input:    minderv1.AuthorizationFlow_AUTHORIZATION_FLOW_GITHUB_APP_FLOW,
			expected: db.AuthorizationFlowGithubAppFlow,
			ok:       true,
		},
		{
			name:     "unspecified flow",
			input:    minderv1.AuthorizationFlow_AUTHORIZATION_FLOW_UNSPECIFIED,
			expected: db.AuthorizationFlow(""),
			ok:       false,
		},
		{
			name:     "out of bounds / invalid enum",
			input:    minderv1.AuthorizationFlow(9999),
			expected: db.AuthorizationFlow(""),
			ok:       false,
		},
	}

	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			res, ok := providers.PBToDBAuthFlow(tc.input)
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.expected, res)
		})
	}
}

func TestPBProviderTypesToDB(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name          string
		input         []minderv1.ProviderType
		expected      []db.ProviderType
		expectErr     bool
		errorContains string
	}{
		{
			name:     "empty slice returns empty slice",
			input:    []minderv1.ProviderType{},
			expected: []db.ProviderType{},
		},
		{
			name: "all valid provider types map cleanly",
			input: []minderv1.ProviderType{
				minderv1.ProviderType_PROVIDER_TYPE_GIT,
				minderv1.ProviderType_PROVIDER_TYPE_GITHUB,
				minderv1.ProviderType_PROVIDER_TYPE_REST,
				minderv1.ProviderType_PROVIDER_TYPE_REPO_LISTER,
				minderv1.ProviderType_PROVIDER_TYPE_OCI,
				minderv1.ProviderType_PROVIDER_TYPE_IMAGE_LISTER,
				minderv1.ProviderType_PROVIDER_TYPE_GITLAB,
			},
			expected: []db.ProviderType{
				db.ProviderTypeGit,
				db.ProviderTypeGithub,
				db.ProviderTypeRest,
				db.ProviderTypeRepoLister,
				db.ProviderTypeOci,
				db.ProviderTypeImageLister,
				db.ProviderTypeGitlab,
			},
		},
		{
			name: "unsupported provider type returns error",
			input: []minderv1.ProviderType{
				minderv1.ProviderType_PROVIDER_TYPE_GITHUB,
				minderv1.ProviderType_PROVIDER_TYPE_UNSPECIFIED,
			},
			expectErr:     true,
			errorContains: "unsupported provider type",
		},
		{
			name: "invalid enum value returns error",
			input: []minderv1.ProviderType{
				minderv1.ProviderType(888),
			},
			expectErr:     true,
			errorContains: "unsupported provider type",
		},
	}

	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			res, err := providers.PBProviderTypesToDB(tc.input)
			if tc.expectErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.errorContains)
				assert.Nil(t, res)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tc.expected, res)
			}
		})
	}
}

func TestPBAuthFlowsToDB(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name          string
		input         []minderv1.AuthorizationFlow
		expected      []db.AuthorizationFlow
		expectErr     bool
		errorContains string
	}{
		{
			name:     "empty slice returns empty slice",
			input:    []minderv1.AuthorizationFlow{},
			expected: []db.AuthorizationFlow{},
		},
		{
			name: "all valid auth flows map cleanly",
			input: []minderv1.AuthorizationFlow{
				minderv1.AuthorizationFlow_AUTHORIZATION_FLOW_NONE,
				minderv1.AuthorizationFlow_AUTHORIZATION_FLOW_USER_INPUT,
				minderv1.AuthorizationFlow_AUTHORIZATION_FLOW_OAUTH2_AUTHORIZATION_CODE_FLOW,
				minderv1.AuthorizationFlow_AUTHORIZATION_FLOW_GITHUB_APP_FLOW,
			},
			expected: []db.AuthorizationFlow{
				db.AuthorizationFlowNone,
				db.AuthorizationFlowUserInput,
				db.AuthorizationFlowOauth2AuthorizationCodeFlow,
				db.AuthorizationFlowGithubAppFlow,
			},
		},
		{
			name: "unspecified auth flow returns error",
			input: []minderv1.AuthorizationFlow{
				minderv1.AuthorizationFlow_AUTHORIZATION_FLOW_USER_INPUT,
				minderv1.AuthorizationFlow_AUTHORIZATION_FLOW_UNSPECIFIED,
			},
			expectErr:     true,
			errorContains: "unsupported authorization flow",
		},
		{
			name: "invalid enum value returns error",
			input: []minderv1.AuthorizationFlow{
				minderv1.AuthorizationFlow(999),
			},
			expectErr:     true,
			errorContains: "unsupported authorization flow",
		},
	}

	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			res, err := providers.PBAuthFlowsToDB(tc.input)
			if tc.expectErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.errorContains)
				assert.Nil(t, res)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tc.expected, res)
			}
		})
	}
}

func helperGenerateEncryptedToken(t *testing.T) pqtype.NullRawMessage {
	t.Helper()

	data := crypto.EncryptedData{
		Algorithm:   algorithms.Aes256Gcm,
		EncodedData: "dnS6VFiMYrfnbeP6eixmBw==",
		KeyVersion:  "",
	}

	serialized, err := data.Serialize()
	require.NoError(t, err)

	return pqtype.NullRawMessage{
		RawMessage: serialized,
		Valid:      true,
	}
}

func helperCreateTestPrivateKeyFile(t *testing.T) string {
	t.Helper()

	tempDir := t.TempDir()
	filePath := filepath.Join(tempDir, "test-pvtkey.pem")

	pvtKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	f, err := os.Create(filePath)
	require.NoError(t, err)
	defer func() {
		_ = f.Close()
	}()

	err = pem.Encode(f, &pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(pvtKey),
	})
	require.NoError(t, err)

	return filePath
}

func TestGetCredentialStateForProvider(t *testing.T) {
	t.Parallel()

	const (
		providerName = "test-provider"
		sampleToken  = "ghp_valid_oauth_access_token_12345"
	)

	projectID := uuid.New()
	providerID := uuid.New()

	baseProvider := db.Provider{
		ID:        providerID,
		Name:      providerName,
		ProjectID: projectID,
		AuthFlows: []db.AuthorizationFlow{db.AuthorizationFlowUserInput},
	}

	validGithubAppDefinition := json.RawMessage(`{
		"github-app": {
			"endpoint": "https://api.github.com"
		}
	}`)

	t.Run("returns not applicable when provider auth flows is only AuthorizationFlowNone", func(t *testing.T) {
		t.Parallel()

		ctrl := gomock.NewController(t)
		store := mockdb.NewMockStore(ctrl)
		cryptoEngine := mockcrypto.NewMockEngine(ctrl)

		prov := baseProvider
		prov.AuthFlows = []db.AuthorizationFlow{db.AuthorizationFlowNone}

		state, err := providers.GetCredentialStateForProvider(
			context.Background(),
			prov,
			store,
			cryptoEngine,
			&serverconfig.ProviderConfig{},
		)

		require.NoError(t, err)
		assert.Equal(t, provinfv1.CredentialStateNotApplicable, state)
	})

	t.Run("returns state set when encrypted access token is decrypted successfully", func(t *testing.T) {
		t.Parallel()

		ctrl := gomock.NewController(t)
		store := mockdb.NewMockStore(ctrl)
		cryptoEngine := mockcrypto.NewMockEngine(ctrl)

		prov := baseProvider

		store.EXPECT().
			GetAccessTokenByProjectID(gomock.Any(), db.GetAccessTokenByProjectIDParams{
				Provider:  prov.Name,
				ProjectID: prov.ProjectID,
			}).
			Return(db.ProviderAccessToken{
				Provider:             prov.Name,
				EncryptedAccessToken: helperGenerateEncryptedToken(t),
			}, nil)

		cryptoEngine.EXPECT().
			DecryptOAuthToken(gomock.Any()).
			Return(oauth2.Token{
				AccessToken: sampleToken,
			}, nil)

		state, err := providers.GetCredentialStateForProvider(
			context.Background(),
			prov,
			store,
			cryptoEngine,
			&serverconfig.ProviderConfig{},
		)

		require.NoError(t, err)
		assert.Equal(t, provinfv1.CredentialStateSet, state)
	})

	t.Run("returns state set using backwards-compatible encrypted token", func(t *testing.T) {
		t.Parallel()

		ctrl := gomock.NewController(t)
		store := mockdb.NewMockStore(ctrl)
		cryptoEngine := mockcrypto.NewMockEngine(ctrl)

		prov := baseProvider

		store.EXPECT().
			GetAccessTokenByProjectID(gomock.Any(), db.GetAccessTokenByProjectIDParams{
				Provider:  prov.Name,
				ProjectID: prov.ProjectID,
			}).
			Return(db.ProviderAccessToken{
				Provider: prov.Name,
				EncryptedToken: sql.NullString{
					Valid:  true,
					String: "legacy-encrypted-token-string",
				},
			}, nil)

		cryptoEngine.EXPECT().
			DecryptOAuthToken(gomock.Any()).
			Return(oauth2.Token{
				AccessToken: sampleToken,
			}, nil)

		state, err := providers.GetCredentialStateForProvider(
			context.Background(),
			prov,
			store,
			cryptoEngine,
			&serverconfig.ProviderConfig{},
		)

		require.NoError(t, err)
		assert.Equal(t, provinfv1.CredentialStateSet, state)
	})

	t.Run("returns state unset and error when access token query fails with database error", func(t *testing.T) {
		t.Parallel()

		ctrl := gomock.NewController(t)
		store := mockdb.NewMockStore(ctrl)
		cryptoEngine := mockcrypto.NewMockEngine(ctrl)

		prov := baseProvider
		dbErr := errors.New("connection pool exhausted")

		store.EXPECT().
			GetAccessTokenByProjectID(gomock.Any(), db.GetAccessTokenByProjectIDParams{
				Provider:  prov.Name,
				ProjectID: prov.ProjectID,
			}).
			Return(db.ProviderAccessToken{}, dbErr)

		state, err := providers.GetCredentialStateForProvider(
			context.Background(),
			prov,
			store,
			cryptoEngine,
			&serverconfig.ProviderConfig{},
		)

		require.Error(t, err)
		assert.ErrorIs(t, err, dbErr)
		assert.Equal(t, provinfv1.CredentialStateUnset, state)
	})

	t.Run("returns state unset and error when deserializing encrypted data fails", func(t *testing.T) {
		t.Parallel()

		ctrl := gomock.NewController(t)
		store := mockdb.NewMockStore(ctrl)
		cryptoEngine := mockcrypto.NewMockEngine(ctrl)

		prov := baseProvider

		store.EXPECT().
			GetAccessTokenByProjectID(gomock.Any(), db.GetAccessTokenByProjectIDParams{
				Provider:  prov.Name,
				ProjectID: prov.ProjectID,
			}).
			Return(db.ProviderAccessToken{
				Provider: prov.Name,
				EncryptedAccessToken: pqtype.NullRawMessage{
					Valid:      true,
					RawMessage: json.RawMessage(`invalid-json-payload`),
				},
			}, nil)

		state, err := providers.GetCredentialStateForProvider(
			context.Background(),
			prov,
			store,
			cryptoEngine,
			&serverconfig.ProviderConfig{},
		)

		require.Error(t, err)
		assert.Equal(t, provinfv1.CredentialStateUnset, state)
	})

	t.Run("returns state unset and error when no secret found in row", func(t *testing.T) {
		t.Parallel()

		ctrl := gomock.NewController(t)
		store := mockdb.NewMockStore(ctrl)
		cryptoEngine := mockcrypto.NewMockEngine(ctrl)

		prov := baseProvider

		store.EXPECT().
			GetAccessTokenByProjectID(gomock.Any(), db.GetAccessTokenByProjectIDParams{
				Provider:  prov.Name,
				ProjectID: prov.ProjectID,
			}).
			Return(db.ProviderAccessToken{
				Provider: prov.Name,
				// Neither EncryptedAccessToken nor EncryptedToken is valid
			}, nil)

		state, err := providers.GetCredentialStateForProvider(
			context.Background(),
			prov,
			store,
			cryptoEngine,
			&serverconfig.ProviderConfig{},
		)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "no secret found for provider")
		assert.Equal(t, provinfv1.CredentialStateUnset, state)
	})

	t.Run("returns state unset and error when token decryption fails", func(t *testing.T) {
		t.Parallel()

		ctrl := gomock.NewController(t)
		store := mockdb.NewMockStore(ctrl)
		cryptoEngine := mockcrypto.NewMockEngine(ctrl)

		prov := baseProvider
		decryptErr := errors.New("aesgcm: message authentication failed")

		store.EXPECT().
			GetAccessTokenByProjectID(gomock.Any(), db.GetAccessTokenByProjectIDParams{
				Provider:  prov.Name,
				ProjectID: prov.ProjectID,
			}).
			Return(db.ProviderAccessToken{
				Provider: prov.Name,
				EncryptedToken: sql.NullString{
					Valid:  true,
					String: "corrupted-ciphertext",
				},
			}, nil)

		cryptoEngine.EXPECT().
			DecryptOAuthToken(gomock.Any()).
			Return(oauth2.Token{}, decryptErr)

		state, err := providers.GetCredentialStateForProvider(
			context.Background(),
			prov,
			store,
			cryptoEngine,
			&serverconfig.ProviderConfig{},
		)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "error decrypting access token")
		assert.Equal(t, provinfv1.CredentialStateUnset, state)
	})

	t.Run("returns state unset with no error when neither access token nor installation ID exists", func(t *testing.T) {
		t.Parallel()

		ctrl := gomock.NewController(t)
		store := mockdb.NewMockStore(ctrl)
		cryptoEngine := mockcrypto.NewMockEngine(ctrl)

		prov := baseProvider

		store.EXPECT().
			GetAccessTokenByProjectID(gomock.Any(), db.GetAccessTokenByProjectIDParams{
				Provider:  prov.Name,
				ProjectID: prov.ProjectID,
			}).
			Return(db.ProviderAccessToken{}, sql.ErrNoRows)

		store.EXPECT().
			GetInstallationIDByProviderID(gomock.Any(), uuid.NullUUID{
				UUID:  prov.ID,
				Valid: true,
			}).
			Return(db.ProviderGithubAppInstallation{}, sql.ErrNoRows)

		state, err := providers.GetCredentialStateForProvider(
			context.Background(),
			prov,
			store,
			cryptoEngine,
			&serverconfig.ProviderConfig{},
		)

		require.NoError(t, err)
		assert.Equal(t, provinfv1.CredentialStateUnset, state)
	})

	t.Run("returns state unset and error when installation query fails with db error", func(t *testing.T) {
		t.Parallel()

		ctrl := gomock.NewController(t)
		store := mockdb.NewMockStore(ctrl)
		cryptoEngine := mockcrypto.NewMockEngine(ctrl)

		prov := baseProvider
		installationErr := errors.New("database connection refused")

		store.EXPECT().
			GetAccessTokenByProjectID(gomock.Any(), db.GetAccessTokenByProjectIDParams{
				Provider:  prov.Name,
				ProjectID: prov.ProjectID,
			}).
			Return(db.ProviderAccessToken{}, sql.ErrNoRows)

		store.EXPECT().
			GetInstallationIDByProviderID(gomock.Any(), uuid.NullUUID{
				UUID:  prov.ID,
				Valid: true,
			}).
			Return(db.ProviderGithubAppInstallation{}, installationErr)

		state, err := providers.GetCredentialStateForProvider(
			context.Background(),
			prov,
			store,
			cryptoEngine,
			&serverconfig.ProviderConfig{},
		)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "error getting installation ID")
		assert.Equal(t, provinfv1.CredentialStateUnset, state)
	})

	t.Run("returns state unset and error when app config definition parsing fails", func(t *testing.T) {
		t.Parallel()

		ctrl := gomock.NewController(t)
		store := mockdb.NewMockStore(ctrl)
		cryptoEngine := mockcrypto.NewMockEngine(ctrl)

		prov := baseProvider
		prov.Definition = json.RawMessage(`{invalid-json`)

		store.EXPECT().
			GetAccessTokenByProjectID(gomock.Any(), db.GetAccessTokenByProjectIDParams{
				Provider:  prov.Name,
				ProjectID: prov.ProjectID,
			}).
			Return(db.ProviderAccessToken{}, sql.ErrNoRows)

		store.EXPECT().
			GetInstallationIDByProviderID(gomock.Any(), uuid.NullUUID{
				UUID:  prov.ID,
				Valid: true,
			}).
			Return(db.ProviderGithubAppInstallation{
				AppInstallationID: 12345,
			}, nil)

		state, err := providers.GetCredentialStateForProvider(
			context.Background(),
			prov,
			store,
			cryptoEngine,
			&serverconfig.ProviderConfig{},
		)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "error parsing github app config")
		assert.Equal(t, provinfv1.CredentialStateUnset, state)
	})

	t.Run("returns state unset and error when private key file is unreadable", func(t *testing.T) {
		t.Parallel()

		ctrl := gomock.NewController(t)
		store := mockdb.NewMockStore(ctrl)
		cryptoEngine := mockcrypto.NewMockEngine(ctrl)

		prov := baseProvider
		prov.Definition = validGithubAppDefinition

		store.EXPECT().
			GetAccessTokenByProjectID(gomock.Any(), db.GetAccessTokenByProjectIDParams{
				Provider:  prov.Name,
				ProjectID: prov.ProjectID,
			}).
			Return(db.ProviderAccessToken{}, sql.ErrNoRows)

		store.EXPECT().
			GetInstallationIDByProviderID(gomock.Any(), uuid.NullUUID{
				UUID:  prov.ID,
				Valid: true,
			}).
			Return(db.ProviderGithubAppInstallation{
				AppInstallationID: 67890,
			}, nil)

		provCfg := &serverconfig.ProviderConfig{
			GitHubApp: &serverconfig.GitHubAppConfig{
				AppName:    "minder-app",
				AppID:      10001,
				PrivateKey: "/non/existent/path/private-key.pem",
			},
		}

		state, err := providers.GetCredentialStateForProvider(
			context.Background(),
			prov,
			store,
			cryptoEngine,
			provCfg,
		)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "error reading private key")
		assert.Equal(t, provinfv1.CredentialStateUnset, state)
	})

	t.Run("returns state set when installation token credential is successfully constructed", func(t *testing.T) {
		t.Parallel()

		ctrl := gomock.NewController(t)
		store := mockdb.NewMockStore(ctrl)
		cryptoEngine := mockcrypto.NewMockEngine(ctrl)

		prov := baseProvider
		prov.Definition = validGithubAppDefinition

		store.EXPECT().
			GetAccessTokenByProjectID(gomock.Any(), db.GetAccessTokenByProjectIDParams{
				Provider:  prov.Name,
				ProjectID: prov.ProjectID,
			}).
			Return(db.ProviderAccessToken{}, sql.ErrNoRows)

		store.EXPECT().
			GetInstallationIDByProviderID(gomock.Any(), uuid.NullUUID{
				UUID:  prov.ID,
				Valid: true,
			}).
			Return(db.ProviderGithubAppInstallation{
				AppInstallationID: 67890,
			}, nil)

		keyFile := helperCreateTestPrivateKeyFile(t)
		provCfg := &serverconfig.ProviderConfig{
			GitHubApp: &serverconfig.GitHubAppConfig{
				AppName:    "minder-app",
				AppID:      10001,
				PrivateKey: keyFile,
			},
		}

		state, err := providers.GetCredentialStateForProvider(
			context.Background(),
			prov,
			store,
			cryptoEngine,
			provCfg,
		)

		require.NoError(t, err)
		assert.Equal(t, provinfv1.CredentialStateSet, state)
	})
}
