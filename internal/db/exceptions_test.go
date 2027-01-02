// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package db

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestHasActiveException(t *testing.T) {
	t.Parallel()

	org := createRandomOrganization(t)
	project := createRandomProject(t, org.ID)
	provider := createRandomProvider(t, project.ID)
	repository := createRandomRepository(t, project.ID, provider)
	ctx := t.Context()

	createParams := CreateExceptionParams{
		ProjectID:   project.ID,
		EntityID:    repository.ID,
		ProfileName: "Security",
		RuleName:    "Archive-Check",
		ExpiresAt:   time.Now().Add(time.Hour),
	}
	exception, err := testQueries.CreateException(ctx, createParams)
	require.NoError(t, err)

	params := HasActiveExceptionParams{
		ProjectID:   project.ID,
		EntityID:    repository.ID,
		ProfileName: "Security",
		RuleName:    "Archive-Check",
	}
	tests := []struct {
		name   string
		params HasActiveExceptionParams
		want   bool
	}{
		{name: "exact match", params: params, want: true},
		{
			name: "case-insensitive match",
			params: HasActiveExceptionParams{
				ProjectID: project.ID, EntityID: repository.ID, ProfileName: "security", RuleName: "archive-check",
			},
			want: true,
		},
		{
			name: "different project",
			params: HasActiveExceptionParams{
				ProjectID: uuid.New(), EntityID: repository.ID, ProfileName: "Security", RuleName: "Archive-Check",
			},
		},
		{
			name: "different entity",
			params: HasActiveExceptionParams{
				ProjectID: project.ID, EntityID: uuid.New(), ProfileName: "Security", RuleName: "Archive-Check",
			},
		},
		{
			name: "different profile",
			params: HasActiveExceptionParams{
				ProjectID: project.ID, EntityID: repository.ID, ProfileName: "Other", RuleName: "Archive-Check",
			},
		},
		{
			name: "different rule",
			params: HasActiveExceptionParams{
				ProjectID: project.ID, EntityID: repository.ID, ProfileName: "Security", RuleName: "Other",
			},
		},
	}
	for _, tt := range tests {
		active, err := testQueries.HasActiveException(ctx, tt.params)
		require.NoError(t, err, tt.name)
		require.Equal(t, tt.want, active, tt.name)
	}

	// An expired exception may still be stored, but must never suppress remediation.
	createParams.ExpiresAt = time.Now().Add(-time.Hour)
	_, err = testQueries.CreateException(ctx, createParams)
	require.NoError(t, err)
	active, err := testQueries.HasActiveException(ctx, params)
	require.NoError(t, err)
	require.False(t, active)

	// Revoking an active exception must also remove the match.
	createParams.ExpiresAt = time.Now().Add(time.Hour)
	_, err = testQueries.CreateException(ctx, createParams)
	require.NoError(t, err)
	_, err = testQueries.DeleteException(ctx, DeleteExceptionParams{ID: exception.ID, ProjectID: project.ID})
	require.NoError(t, err)
	active, err = testQueries.HasActiveException(ctx, params)
	require.NoError(t, err)
	require.False(t, active)
}
