// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package quay

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	mockdb "github.com/mindersec/minder/database/mock"
	"github.com/mindersec/minder/internal/db"
)

func TestGetProviderCredentialsReturnsDBError(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	store := mockdb.NewMockStore(ctrl)
	projectID := uuid.New()
	dbErr := errors.New("connection reset")

	store.EXPECT().
		GetAccessTokenByProjectID(gomock.Any(), db.GetAccessTokenByProjectIDParams{
			Provider:  "quay",
			ProjectID: projectID,
		}).
		Return(db.ProviderAccessToken{}, dbErr)

	mgr := &providerClassManager{store: store}
	_, err := mgr.getProviderCredentials(t.Context(), &db.Provider{
		Name:      "quay",
		ProjectID: projectID,
	})
	require.ErrorIs(t, err, dbErr)
	assert.Contains(t, err.Error(), "error getting credential")
}
