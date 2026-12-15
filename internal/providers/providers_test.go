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

func helperGenerateEncryptedData() crypto.EncryptedData {
	return crypto.EncryptedData{
		Algorithm:   algorithms.Aes256Gcm,
		EncodedData: "dnS6VFiMYrfnbeP6eixmBw==",
		KeyVersion:  "",
	}
}

func helperSerializeEncryptedData(t *testing.T, data crypto.EncryptedData) pqtype.NullRawMessage {
	t.Helper()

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
		legacyToken  = "legacy-encrypted-token-string"
		corruptToken = "corrupted-ciphertext"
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

	sampleEncData := helperGenerateEncryptedData()
	dbErr := errors.New("connection pool exhausted")
	decryptErr := errors.New("aesgcm: message authentication failed")
	installationErr := errors.New("database connection refused")

	expectTokenQuery := func(store *mockdb.MockStore, prov db.Provider, ret db.ProviderAccessToken, err error) {
		store.EXPECT().
			GetAccessTokenByProjectID(gomock.Any(), db.GetAccessTokenByProjectIDParams{
				Provider:  prov.Name,
				ProjectID: prov.ProjectID,
			}).
			Return(ret, err)
	}

	expectInstallationQuery := func(store *mockdb.MockStore, prov db.Provider, ret db.ProviderGithubAppInstallation, err error) {
		store.EXPECT().
			GetInstallationIDByProviderID(gomock.Any(), uuid.NullUUID{
				UUID:  prov.ID,
				Valid: true,
			}).
			Return(ret, err)
	}

	testCases := []struct {
		name            string
		setup           func(t *testing.T, store *mockdb.MockStore, cryptoEngine *mockcrypto.MockEngine, prov *db.Provider, provCfg *serverconfig.ProviderConfig)
		wantState       string
		wantErr         error
		wantErrContains string
		// nilConfig passes a nil provider config instead of provCfg.
		nilConfig bool
	}{
		{
			name: "returns not applicable when provider auth flows is only AuthorizationFlowNone",
			setup: func(_ *testing.T, _ *mockdb.MockStore, _ *mockcrypto.MockEngine, prov *db.Provider, _ *serverconfig.ProviderConfig) {
				prov.AuthFlows = []db.AuthorizationFlow{db.AuthorizationFlowNone}
			},
			wantState: provinfv1.CredentialStateNotApplicable,
		},
		{
			name: "returns state set when encrypted access token is decrypted successfully",
			setup: func(t *testing.T, store *mockdb.MockStore, cryptoEngine *mockcrypto.MockEngine, prov *db.Provider, _ *serverconfig.ProviderConfig) {
				t.Helper()
				expectTokenQuery(store, *prov, db.ProviderAccessToken{
					Provider:             prov.Name,
					EncryptedAccessToken: helperSerializeEncryptedData(t, sampleEncData),
					// Populate legacy column too so the test pins that EncryptedAccessToken takes precedence.
					EncryptedToken: sql.NullString{Valid: true, String: legacyToken},
				}, nil)
				cryptoEngine.EXPECT().
					DecryptOAuthToken(sampleEncData).
					Return(oauth2.Token{AccessToken: sampleToken}, nil)
			},
			wantState: provinfv1.CredentialStateSet,
		},
		{
			name: "returns state set using backwards-compatible encrypted token",
			setup: func(_ *testing.T, store *mockdb.MockStore, cryptoEngine *mockcrypto.MockEngine, prov *db.Provider, _ *serverconfig.ProviderConfig) {
				expectTokenQuery(store, *prov, db.ProviderAccessToken{
					Provider:       prov.Name,
					EncryptedToken: sql.NullString{Valid: true, String: legacyToken},
				}, nil)
				cryptoEngine.EXPECT().
					DecryptOAuthToken(crypto.NewBackwardsCompatibleEncryptedData(legacyToken)).
					Return(oauth2.Token{AccessToken: sampleToken}, nil)
			},
			wantState: provinfv1.CredentialStateSet,
		},
		{
			name: "returns state unset and error when access token query fails with database error",
			setup: func(_ *testing.T, store *mockdb.MockStore, _ *mockcrypto.MockEngine, prov *db.Provider, _ *serverconfig.ProviderConfig) {
				expectTokenQuery(store, *prov, db.ProviderAccessToken{}, dbErr)
			},
			wantState:       provinfv1.CredentialStateUnset,
			wantErr:         dbErr,
			wantErrContains: "error getting credential",
		},
		{
			name: "returns state unset and error when deserializing encrypted data fails",
			setup: func(_ *testing.T, store *mockdb.MockStore, _ *mockcrypto.MockEngine, prov *db.Provider, _ *serverconfig.ProviderConfig) {
				expectTokenQuery(store, *prov, db.ProviderAccessToken{
					Provider: prov.Name,
					EncryptedAccessToken: pqtype.NullRawMessage{
						Valid:      true,
						RawMessage: json.RawMessage(`invalid-json-payload`),
					},
				}, nil)
			},
			wantState:       provinfv1.CredentialStateUnset,
			wantErrContains: "unable to deserialize data",
		},
		{
			name: "returns state unset and error when no secret found in row",
			setup: func(_ *testing.T, store *mockdb.MockStore, _ *mockcrypto.MockEngine, prov *db.Provider, _ *serverconfig.ProviderConfig) {
				// Neither EncryptedAccessToken nor EncryptedToken is valid.
				expectTokenQuery(store, *prov, db.ProviderAccessToken{Provider: prov.Name}, nil)
			},
			wantState:       provinfv1.CredentialStateUnset,
			wantErrContains: "no secret found for provider",
		},
		{
			name: "returns state unset and error when token decryption fails",
			setup: func(_ *testing.T, store *mockdb.MockStore, cryptoEngine *mockcrypto.MockEngine, prov *db.Provider, _ *serverconfig.ProviderConfig) {
				expectTokenQuery(store, *prov, db.ProviderAccessToken{
					Provider:       prov.Name,
					EncryptedToken: sql.NullString{Valid: true, String: corruptToken},
				}, nil)
				cryptoEngine.EXPECT().
					DecryptOAuthToken(crypto.NewBackwardsCompatibleEncryptedData(corruptToken)).
					Return(oauth2.Token{}, decryptErr)
			},
			wantState:       provinfv1.CredentialStateUnset,
			wantErr:         decryptErr,
			wantErrContains: "error decrypting access token",
		},
		{
			name: "returns state unset with no error when neither access token nor installation ID exists",
			setup: func(_ *testing.T, store *mockdb.MockStore, _ *mockcrypto.MockEngine, prov *db.Provider, _ *serverconfig.ProviderConfig) {
				expectTokenQuery(store, *prov, db.ProviderAccessToken{}, sql.ErrNoRows)
				expectInstallationQuery(store, *prov, db.ProviderGithubAppInstallation{}, sql.ErrNoRows)
			},
			wantState: provinfv1.CredentialStateUnset,
		},
		{
			name: "returns state unset and error when installation query fails with db error",
			setup: func(_ *testing.T, store *mockdb.MockStore, _ *mockcrypto.MockEngine, prov *db.Provider, _ *serverconfig.ProviderConfig) {
				expectTokenQuery(store, *prov, db.ProviderAccessToken{}, sql.ErrNoRows)
				expectInstallationQuery(store, *prov, db.ProviderGithubAppInstallation{}, installationErr)
			},
			wantState:       provinfv1.CredentialStateUnset,
			wantErr:         installationErr,
			wantErrContains: "error getting installation ID",
		},
		{
			name: "returns state unset and error when app config definition parsing fails",
			setup: func(_ *testing.T, store *mockdb.MockStore, _ *mockcrypto.MockEngine, prov *db.Provider, _ *serverconfig.ProviderConfig) {
				prov.Definition = json.RawMessage(`{invalid-json`)
				expectTokenQuery(store, *prov, db.ProviderAccessToken{}, sql.ErrNoRows)
				expectInstallationQuery(store, *prov, db.ProviderGithubAppInstallation{AppInstallationID: 12345}, nil)
			},
			wantState:       provinfv1.CredentialStateUnset,
			wantErrContains: "error parsing github app config",
		},
		{
			// A server can run without a GitHub App while installation rows
			// remain, e.g. after its app config was removed.
			name: "returns state unset and error when provider config has no github-app section",
			setup: func(_ *testing.T, store *mockdb.MockStore, _ *mockcrypto.MockEngine, prov *db.Provider, _ *serverconfig.ProviderConfig) {
				prov.Definition = validGithubAppDefinition
				expectTokenQuery(store, *prov, db.ProviderAccessToken{}, sql.ErrNoRows)
				expectInstallationQuery(store, *prov, db.ProviderGithubAppInstallation{AppInstallationID: 67890}, nil)
			},
			wantState:       provinfv1.CredentialStateUnset,
			wantErrContains: "missing GitHub App configuration",
		},
		{
			// What a real server loads without a github-app section: viper
			// defaults make GitHubApp non-nil with a zero AppID.
			name: "returns state unset and error when github-app config is empty",
			setup: func(_ *testing.T, store *mockdb.MockStore, _ *mockcrypto.MockEngine, prov *db.Provider, provCfg *serverconfig.ProviderConfig) {
				prov.Definition = validGithubAppDefinition
				provCfg.GitHubApp = &serverconfig.GitHubAppConfig{}
				expectTokenQuery(store, *prov, db.ProviderAccessToken{}, sql.ErrNoRows)
				expectInstallationQuery(store, *prov, db.ProviderGithubAppInstallation{AppInstallationID: 67890}, nil)
			},
			wantState:       provinfv1.CredentialStateUnset,
			wantErrContains: "missing GitHub App configuration",
		},
		{
			name:      "returns state unset and error when provider config is nil",
			nilConfig: true,
			setup: func(_ *testing.T, store *mockdb.MockStore, _ *mockcrypto.MockEngine, prov *db.Provider, _ *serverconfig.ProviderConfig) {
				prov.Definition = validGithubAppDefinition
				expectTokenQuery(store, *prov, db.ProviderAccessToken{}, sql.ErrNoRows)
				expectInstallationQuery(store, *prov, db.ProviderGithubAppInstallation{AppInstallationID: 67890}, nil)
			},
			wantState:       provinfv1.CredentialStateUnset,
			wantErrContains: "missing GitHub App configuration",
		},
		{
			name: "returns state unset and error when private key file is unreadable",
			setup: func(_ *testing.T, store *mockdb.MockStore, _ *mockcrypto.MockEngine, prov *db.Provider, provCfg *serverconfig.ProviderConfig) {
				prov.Definition = validGithubAppDefinition
				provCfg.GitHubApp = &serverconfig.GitHubAppConfig{
					AppName:    "minder-app",
					AppID:      10001,
					PrivateKey: "/non/existent/path/private-key.pem",
				}
				expectTokenQuery(store, *prov, db.ProviderAccessToken{}, sql.ErrNoRows)
				expectInstallationQuery(store, *prov, db.ProviderGithubAppInstallation{AppInstallationID: 67890}, nil)
			},
			wantState:       provinfv1.CredentialStateUnset,
			wantErrContains: "error reading private key",
		},
		{
			name: "returns state set when installation token credential is successfully constructed",
			setup: func(t *testing.T, store *mockdb.MockStore, _ *mockcrypto.MockEngine, prov *db.Provider, provCfg *serverconfig.ProviderConfig) {
				t.Helper()
				prov.Definition = validGithubAppDefinition
				provCfg.GitHubApp = &serverconfig.GitHubAppConfig{
					AppName:    "minder-app",
					AppID:      10001,
					PrivateKey: helperCreateTestPrivateKeyFile(t),
				}
				expectTokenQuery(store, *prov, db.ProviderAccessToken{}, sql.ErrNoRows)
				expectInstallationQuery(store, *prov, db.ProviderGithubAppInstallation{AppInstallationID: 67890}, nil)
			},
			wantState: provinfv1.CredentialStateSet,
		},
	}

	for _, tc := range testCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			store := mockdb.NewMockStore(ctrl)
			cryptoEngine := mockcrypto.NewMockEngine(ctrl)

			prov := baseProvider
			provCfg := &serverconfig.ProviderConfig{}
			if tc.setup != nil {
				tc.setup(t, store, cryptoEngine, &prov, provCfg)
			}
			if tc.nilConfig {
				provCfg = nil
			}

			state, err := providers.GetCredentialStateForProvider(
				context.Background(),
				prov,
				store,
				cryptoEngine,
				provCfg,
			)

			if tc.wantErr != nil || tc.wantErrContains != "" {
				require.Error(t, err)
				if tc.wantErr != nil {
					require.ErrorIs(t, err, tc.wantErr)
				}
				if tc.wantErrContains != "" {
					require.ErrorContains(t, err, tc.wantErrContains)
				}
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tc.wantState, state)
		})
	}
}
