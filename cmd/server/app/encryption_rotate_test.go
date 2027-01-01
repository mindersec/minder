// SPDX-FileCopyrightText: Copyright 2027 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/oauth2"

	"github.com/mindersec/minder/internal/crypto"
	"github.com/mindersec/minder/internal/db"
	dbf "github.com/mindersec/minder/internal/db/fixtures"
	serverconfig "github.com/mindersec/minder/pkg/config/server"
)

func TestRotateSecretsRotatesAllTokens(t *testing.T) {
	t.Parallel()

	keyDir := t.TempDir()
	for _, name := range []string{"old-key", "new-key"} {
		key := make([]byte, 32)
		_, err := rand.Read(key)
		require.NoError(t, err)
		encoded := []byte(base64.StdEncoding.EncodeToString(key))
		require.NoError(t, os.WriteFile(filepath.Join(keyDir, name), encoded, 0600))
	}
	configWithKeys := func(defaultKey, fallbackKey string) *serverconfig.Config {
		return &serverconfig.Config{
			Crypto: serverconfig.CryptoConfig{
				KeyStore: serverconfig.KeyStoreConfig{
					Type:  "local",
					Local: serverconfig.LocalKeyStoreConfig{KeyDir: keyDir},
				},
				Default:  serverconfig.DefaultCrypto{KeyID: defaultKey},
				Fallback: serverconfig.FallbackCrypto{KeyID: fallbackKey},
			},
		}
	}

	oldEngine, err := crypto.NewEngineFromConfig(configWithKeys("old-key", ""))
	require.NoError(t, err)

	// More tokens than fit in a single batch.
	tokens := make([]db.ProviderAccessToken, 2*batchSize+batchSize/2)
	for i := range tokens {
		encrypted, err := oldEngine.EncryptOAuthToken(&oauth2.Token{AccessToken: fmt.Sprintf("token-%d", i)})
		require.NoError(t, err)
		serialized, err := encrypted.Serialize()
		require.NoError(t, err)
		tokens[i] = db.ProviderAccessToken{
			ID:                   int32(i + 1),
			EncryptedAccessToken: pqtype.NullRawMessage{RawMessage: serialized, Valid: true},
		}
	}

	// needsRotation mirrors the WHERE clause of ListTokensToMigrate.
	needsRotation := func(token db.ProviderAccessToken, arg db.ListTokensToMigrateParams) bool {
		if !token.EncryptedAccessToken.Valid {
			return true
		}
		data, err := crypto.DeserializeEncryptedData(token.EncryptedAccessToken.RawMessage)
		require.NoError(t, err)
		return string(data.Algorithm) != arg.DefaultAlgorithm || data.KeyVersion != arg.DefaultKeyVersion
	}

	ctrl := gomock.NewController(t)
	store := dbf.NewDBMock(
		withTransactionStuff(),
		func(mock dbf.DBMock) {
			mock.EXPECT().
				ListTokensToMigrate(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, arg db.ListTokensToMigrateParams) ([]db.ProviderAccessToken, error) {
					var matching []db.ProviderAccessToken
					for _, token := range tokens {
						if needsRotation(token, arg) {
							matching = append(matching, token)
						}
					}
					start := min(int(arg.BatchOffset), len(matching))
					end := min(start+int(arg.BatchSize), len(matching))
					return matching[start:end], nil
				}).
				AnyTimes()
			mock.EXPECT().
				UpdateEncryptedSecret(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, arg db.UpdateEncryptedSecretParams) error {
					tokens[arg.ID-1].EncryptedAccessToken = pqtype.NullRawMessage{RawMessage: arg.Secret, Valid: true}
					return nil
				}).
				AnyTimes()
		},
	)(ctrl)

	cmd := &cobra.Command{}
	cmd.Flags().Bool("yes", true, "")
	cmd.SetOut(io.Discard)

	rotated, err := rotateSecrets(context.Background(), cmd, store, configWithKeys("new-key", "old-key"))
	require.NoError(t, err)
	require.Equal(t, int64(len(tokens)), rotated)

	// Every token must be readable once the old key is gone.
	newEngine, err := crypto.NewEngineFromConfig(configWithKeys("new-key", ""))
	require.NoError(t, err)
	for i, token := range tokens {
		data, err := crypto.DeserializeEncryptedData(token.EncryptedAccessToken.RawMessage)
		require.NoError(t, err)
		require.Equal(t, "new-key", data.KeyVersion, "token %d was not rotated", token.ID)
		decrypted, err := newEngine.DecryptOAuthToken(data)
		require.NoError(t, err)
		require.Equal(t, fmt.Sprintf("token-%d", i), decrypted.AccessToken)
	}
}
