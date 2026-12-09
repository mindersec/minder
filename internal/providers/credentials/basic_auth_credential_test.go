// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"net/http"
	"testing"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBasicAuthCredential(t *testing.T) {
	t.Parallel()

	const username, password = "acme-bot", "dckr_pat_secret:value"
	cred := NewBasicAuthCredential(username, password)
	require.NotNil(t, cred)
	assert.Equal(t, username, cred.Username())
	assert.Equal(t, password, cred.Password())

	req, err := http.NewRequest(http.MethodGet, "https://example.com", nil)
	require.NoError(t, err)
	cred.SetAuthorizationHeader(req)
	gotUser, gotPass, ok := req.BasicAuth()
	require.True(t, ok)
	assert.Equal(t, username, gotUser)
	assert.Equal(t, password, gotPass)
	assert.Equal(t, &authn.Basic{Username: username, Password: password}, cred.GetAsContainerAuthenticator())
}
