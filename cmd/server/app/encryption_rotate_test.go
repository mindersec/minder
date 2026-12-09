// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/oauth2"

	mockdb "github.com/mindersec/minder/database/mock"
	"github.com/mindersec/minder/internal/crypto"
	"github.com/mindersec/minder/internal/crypto/algorithms"
	"github.com/mindersec/minder/internal/db"
	serverconfig "github.com/mindersec/minder/pkg/config/server"
)

func newTestCryptoEngine(t *testing.T, defaultKey, fallbackKey string) (crypto.Engine, serverconfig.CryptoConfig) {
	t.Helper()
	keyDir := filepath.Join("..", "..", "..", "internal", "crypto", "testdata")
	cryptoCfg := serverconfig.CryptoConfig{
		KeyStore: serverconfig.KeyStoreConfig{Type: "local", Local: serverconfig.LocalKeyStoreConfig{KeyDir: keyDir}},
		Default:  serverconfig.DefaultCrypto{KeyID: defaultKey},
		Fallback: serverconfig.FallbackCrypto{KeyID: fallbackKey},
	}
	eng, err := crypto.NewEngineFromConfig(&serverconfig.Config{Crypto: cryptoCfg})
	require.NoError(t, err)
	return eng, cryptoCfg
}

func mockTokensToMigrate(t *testing.T, params any, secrets ...crypto.EncryptedData) *mockdb.MockStore {
	t.Helper()
	rows := make([]db.ProviderAccessToken, len(secrets))
	for i, s := range secrets {
		raw, err := s.Serialize()
		require.NoError(t, err)
		msg := pqtype.NullRawMessage{RawMessage: raw, Valid: true}
		rows[i] = db.ProviderAccessToken{ID: int32(i + 1), EncryptedAccessToken: msg}
	}
	store := mockdb.NewMockStore(gomock.NewController(t))
	store.EXPECT().ListTokensToMigrate(gomock.Any(), params).Return(rows, nil)
	return store
}

func TestRunRotationBatch(t *testing.T) {
	t.Parallel()
	oldEngine, _ := newTestCryptoEngine(t, "test_encryption_key", "")
	rotatingEngine, rotatingCfg := newTestCryptoEngine(t, "test_encryption_key2", "test_encryption_key")
	newOnlyEngine, _ := newTestCryptoEngine(t, "test_encryption_key2", "")

	t.Run("rotates OAuth2 token and BasicAuth payloads losslessly", func(t *testing.T) {
		t.Parallel()
		origOAuth := oauth2.Token{AccessToken: "gho_access_123", TokenType: "Bearer", RefreshToken: "ghr_refresh_456"}
		encOAuth, err := oldEngine.EncryptOAuthToken(&origOAuth)
		require.NoError(t, err)
		origBasic := crypto.BasicAuth{Username: "acme-bot", Password: "dckr_pat_secret_789"}
		encBasic, err := oldEngine.EncryptBasicAuth(&origBasic)
		require.NoError(t, err)

		expectedParams := db.ListTokensToMigrateParams{
			DefaultAlgorithm: string(crypto.DefaultAlgorithm), DefaultKeyVersion: "test_encryption_key2", BatchSize: batchSize,
		}
		store := mockTokensToMigrate(t, expectedParams, encOAuth, encBasic)
		updated := make(map[int32]json.RawMessage, 2)
		store.EXPECT().UpdateEncryptedSecret(gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, arg db.UpdateEncryptedSecretParams) error {
				updated[arg.ID] = arg.Secret
				return nil
			}).Times(2)

		rotated, err := runRotationBatch(context.Background(), 0, store, rotatingEngine, &rotatingCfg)
		require.NoError(t, err)
		assert.Equal(t, int64(2), rotated)

		unwrap := func(id int32) crypto.EncryptedData {
			d, err := crypto.DeserializeEncryptedData(updated[id])
			require.NoError(t, err)
			assert.Equal(t, "test_encryption_key2", d.KeyVersion)
			return d
		}
		gotOAuth, err := newOnlyEngine.DecryptOAuthToken(unwrap(1))
		require.NoError(t, err)
		assert.Equal(t, origOAuth, gotOAuth)
		gotBasic, err := newOnlyEngine.DecryptBasicAuth(unwrap(2))
		require.NoError(t, err)
		assert.Equal(t, origBasic, gotBasic)
	})

	t.Run("rejects decrypted payload that is not a JSON object", func(t *testing.T) {
		t.Parallel()
		for _, payload := range []string{"not-valid-json", "null", `["array"]`, "42"} {
			nonObject, err := oldEngine.EncryptString(payload)
			require.NoError(t, err)
			store := mockTokensToMigrate(t, gomock.Any(), nonObject)
			_, err = runRotationBatch(context.Background(), 0, store, rotatingEngine, &rotatingCfg)
			require.ErrorIs(t, err, errInvalidSecretJSON, payload)
		}
	})

	t.Run("returns ErrDecrypt when decryption fails", func(t *testing.T) {
		t.Parallel()
		corrupt := crypto.EncryptedData{
			Algorithm: algorithms.Aes256Gcm, EncodedData: "abcdef0123456789", KeyVersion: "test_encryption_key",
		}
		store := mockTokensToMigrate(t, gomock.Any(), corrupt)
		_, err := runRotationBatch(context.Background(), 0, store, rotatingEngine, &rotatingCfg)
		require.ErrorIs(t, err, crypto.ErrDecrypt)
	})
}
