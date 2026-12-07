// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package providers

import (
	"bytes"
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/oauth2"

	mockdb "github.com/mindersec/minder/database/mock"
	mockcrypto "github.com/mindersec/minder/internal/crypto/mock"
	"github.com/mindersec/minder/internal/db"
)

func TestGetCredentialForProviderWarnsOnEmptyDecryptedToken(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	mockStore := mockdb.NewMockStore(ctrl)
	mockCrypto := mockcrypto.NewMockEngine(ctrl)

	prov := db.Provider{
		Name:      "github",
		ProjectID: uuid.New(),
	}

	mockStore.EXPECT().
		GetAccessTokenByProjectID(gomock.Any(), db.GetAccessTokenByProjectIDParams{
			Provider:  prov.Name,
			ProjectID: prov.ProjectID,
		}).
		Return(db.ProviderAccessToken{
			Provider: prov.Name,
			EncryptedAccessToken: pqtype.NullRawMessage{
				RawMessage: []byte(`{"Algorithm":"aes-256-gcm","EncodedData":"ZGF0YQ==","KeyVersion":""}`),
				Valid:      true,
			},
		}, nil)
	mockCrypto.EXPECT().DecryptOAuthToken(gomock.Any()).Return(oauth2.Token{}, nil)

	var logs bytes.Buffer
	ctx := zerolog.New(&logs).WithContext(context.Background())

	cred, err := getCredentialForProvider(ctx, prov, mockCrypto, mockStore, nil)
	require.NoError(t, err)
	require.NotNil(t, cred)
	assert.Contains(t, logs.String(), `"level":"warn"`)
	assert.Contains(t, logs.String(), "stored access token decrypted to an empty string")
	assert.Contains(t, logs.String(), prov.ProjectID.String())
}
