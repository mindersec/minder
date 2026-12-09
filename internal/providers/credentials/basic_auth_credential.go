// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"net/http"

	"github.com/google/go-containerregistry/pkg/authn"

	provifv1 "github.com/mindersec/minder/pkg/providers/v1"
)

// BasicAuthCredential is a credential that stores a username and password
// (or password-equivalent token) for Basic authentication.
type BasicAuthCredential struct {
	username string
	password string
}

var _ provifv1.BasicAuthCredential = (*BasicAuthCredential)(nil)

// NewBasicAuthCredential creates a new BasicAuthCredential from the username and password.
func NewBasicAuthCredential(username, password string) *BasicAuthCredential {
	return &BasicAuthCredential{
		username: username,
		password: password,
	}
}

// Username returns the username used for login.
func (c *BasicAuthCredential) Username() string {
	return c.username
}

// Password returns the password or token used for login.
func (c *BasicAuthCredential) Password() string {
	return c.password
}

// SetAuthorizationHeader sets the HTTP Basic authorization header on the request.
func (c *BasicAuthCredential) SetAuthorizationHeader(req *http.Request) {
	req.SetBasicAuth(c.username, c.password)
}

// GetAsContainerAuthenticator returns the credential as a container registry authenticator.
func (c *BasicAuthCredential) GetAsContainerAuthenticator() authn.Authenticator {
	return &authn.Basic{
		Username: c.username,
		Password: c.password,
	}
}
