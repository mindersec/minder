// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package selectors

import (
	"testing"

	"github.com/stretchr/testify/require"

	internalpb "github.com/mindersec/minder/internal/proto"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/profiles/models"
)

// The example from docs/docs/how-to/profile_selectors.md ("Generic entity selectors").
func TestGenericReleaseSelectorFromDocs(t *testing.T) {
	t.Parallel()
	env := NewEnv()

	// What the profile service runs when a profile is created/updated.
	require.NoError(t, env.CheckSelector(&minderv1.Profile_Selector{
		Entity:   "release",
		Selector: "generic.name == 'stacklok/minder/v1.0.0'",
	}))

	se := &internalpb.SelectorEntity{
		EntityType: minderv1.Entity_ENTITY_RELEASE,
		Name:       "stacklok/minder/v1.0.0",
		Entity: &internalpb.SelectorEntity_Generic{
			Generic: &internalpb.SelectorGeneric{Name: "stacklok/minder/v1.0.0"},
		},
	}
	sels, err := env.NewSelectionFromProfile(se.EntityType, []models.ProfileSelector{
		{Entity: minderv1.Entity_ENTITY_RELEASE, Selector: "generic.name == 'stacklok/minder/v1.0.0'"},
	})
	require.NoError(t, err)
	selected, _, err := sels.Select(se)
	require.NoError(t, err)
	require.True(t, selected)
}

// A selector with no entity applies to all entities; it must not error on releases.
func TestEntitySelectorOnRelease(t *testing.T) {
	t.Parallel()
	env := NewEnv()
	se := &internalpb.SelectorEntity{
		EntityType: minderv1.Entity_ENTITY_RELEASE,
		Name:       "stacklok/minder/v1.0.0",
		Entity: &internalpb.SelectorEntity_Generic{
			Generic: &internalpb.SelectorGeneric{Name: "stacklok/minder/v1.0.0"},
		},
	}
	sels, err := env.NewSelectionFromProfile(se.EntityType, []models.ProfileSelector{
		{Selector: "entity.name != 'other'"},
	})
	require.NoError(t, err)
	selected, _, err := sels.Select(se)
	require.NoError(t, err)
	require.True(t, selected)
}
