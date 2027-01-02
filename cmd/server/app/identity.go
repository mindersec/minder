// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"fmt"

	"github.com/mindersec/minder/internal/auth"
	"github.com/mindersec/minder/internal/auth/keycloak"
	serverconfig "github.com/mindersec/minder/pkg/config/server"
)

// errUnsupportedIdentityType is returned when identity.server.type names an
// identity provider that Minder does not implement.
var errUnsupportedIdentityType = errors.New("unsupported identity.server.type")

// newIdentityManager creates the identity provider selected by identity.server.type.
// It is registered under the empty name, which makes it the default provider.
func newIdentityManager(cfg serverconfig.IdentityConfig) (auth.IdentityManager, error) {
	switch idType := cfg.GetType(); idType {
	case serverconfig.IdentityTypeKeycloak:
		kc, err := keycloak.NewKeyCloak("", cfg)
		if err != nil {
			return nil, fmt.Errorf("unable to create keycloak identity provider: %w", err)
		}
		return kc, nil
	default:
		return nil, fmt.Errorf("%w: %q", errUnsupportedIdentityType, idType)
	}
}
