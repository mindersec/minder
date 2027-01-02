// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package reconcilers

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	df "github.com/mindersec/minder/database/mock/fixtures"
	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/db/embedded"
	entityMessage "github.com/mindersec/minder/internal/entities/handlers/message"
	stubeventer "github.com/mindersec/minder/internal/events/stubs"
	"github.com/mindersec/minder/pkg/eventer/constants"
)

var (
	testReconcileProjectID = uuid.New()
)

func Test_handleProfileInitEvent(t *testing.T) {
	t.Parallel()

	scenarios := []struct {
		name         string
		setupDbMocks func() df.MockStoreBuilder
		numPublish   int
		expectedErr  bool
	}{
		{
			name: "valid event",
			setupDbMocks: func() df.MockStoreBuilder {
				retEnts := []db.EntityInstance{
					{
						EntityType: db.EntitiesArtifact,
						ID:         uuid.New(),
					},
					{
						EntityType: db.EntitiesPullRequest,
						ID:         uuid.New(),
					},
					{
						EntityType: db.EntitiesRepository,
						ID:         uuid.New(),
					},
				}
				return df.NewMockStore(
					df.WithSuccessfulGetChildrenProjects(testReconcileProjectID,
						[]db.GetChildrenProjectsRow{{ID: testReconcileProjectID}}),
					df.WithSuccessfulGetEntitiesByProjectHierarchy(retEnts, []uuid.UUID{testReconcileProjectID}),
				)
			},
			expectedErr: false,
			numPublish:  3,
		},
		{
			name: "error getting child projects",
			setupDbMocks: func() df.MockStoreBuilder {
				return df.NewMockStore(
					df.WithFailedGetChildrenProjects(sql.ErrConnDone),
				)
			},
			expectedErr: true,
			numPublish:  0,
		},
		{
			name: "error getting entities",
			setupDbMocks: func() df.MockStoreBuilder {
				return df.NewMockStore(
					df.WithSuccessfulGetChildrenProjects(testReconcileProjectID,
						[]db.GetChildrenProjectsRow{{ID: testReconcileProjectID}}),
					df.WithFailedGetEntitiesByProjectHierarchy(sql.ErrNoRows),
				)
			},
			expectedErr: true,
			numPublish:  0,
		},
	}

	for _, scenario := range scenarios {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			msg, err := NewProfileInitMessage(testReconcileProjectID)
			require.NoError(t, err)
			require.NotNil(t, msg)

			stubEventer := &stubeventer.StubEventer{}
			mockStore := scenario.setupDbMocks()(ctrl)

			reconciler, err := NewReconciler(mockStore, stubEventer, nil, nil, nil, nil)
			require.NoError(t, err)
			require.NotNil(t, reconciler)

			err = reconciler.handleProfileInitEvent(msg)
			if scenario.expectedErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}

			require.Equal(t, scenario.numPublish, len(stubEventer.Sent))
			if scenario.numPublish > 0 {
				require.Contains(t, stubEventer.Topics, constants.TopicQueueRefreshEntityByIDAndEvaluate)
			}
		})
	}
}

func Test_handleProfileInitEvent_SubProjects(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	store, cancel, err := embedded.GetFakeStore()
	if cancel != nil {
		t.Cleanup(cancel)
	}
	require.NoError(t, err)

	createProject := func(name string, parent uuid.NullUUID) uuid.UUID {
		project, err := store.CreateProject(ctx, db.CreateProjectParams{
			Name:     name,
			ParentID: parent,
			Metadata: json.RawMessage(`{}`),
		})
		require.NoError(t, err)
		return project.ID
	}
	parentID := createProject("parent", uuid.NullUUID{})
	childID := createProject("child", uuid.NullUUID{UUID: parentID, Valid: true})
	otherID := createProject("other", uuid.NullUUID{})

	createRepo := func(name string, projectID uuid.UUID) uuid.UUID {
		provider, err := store.CreateProvider(ctx, db.CreateProviderParams{
			Name:       "github",
			ProjectID:  projectID,
			Class:      db.ProviderClassGithub,
			Implements: []db.ProviderType{db.ProviderTypeGithub},
			AuthFlows:  []db.AuthorizationFlow{db.AuthorizationFlowUserInput},
			Definition: json.RawMessage(`{}`),
		})
		require.NoError(t, err)
		repo, err := store.CreateEntity(ctx, db.CreateEntityParams{
			EntityType: db.EntitiesRepository,
			Name:       name,
			ProjectID:  projectID,
			ProviderID: provider.ID,
		})
		require.NoError(t, err)
		return repo.ID
	}
	parentRepo := createRepo("org/parent", parentID)
	childRepo := createRepo("org/child", childID)
	otherRepo := createRepo("org/other", otherID)

	tests := []struct {
		name      string
		projectID uuid.UUID
		// expected maps each published entity to the project ID in its message
		expected map[uuid.UUID]uuid.UUID
	}{
		{
			name:      "parent profile evaluates sub-project entities",
			projectID: parentID,
			expected:  map[uuid.UUID]uuid.UUID{parentRepo: parentID, childRepo: childID},
		},
		{
			name:      "sub-project profile does not evaluate parent entities",
			projectID: childID,
			expected:  map[uuid.UUID]uuid.UUID{childRepo: childID},
		},
		{
			name:      "unrelated project",
			projectID: otherID,
			expected:  map[uuid.UUID]uuid.UUID{otherRepo: otherID},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			stubEventer := &stubeventer.StubEventer{}
			reconciler, err := NewReconciler(store, stubEventer, nil, nil, nil, nil)
			require.NoError(t, err)

			msg, err := NewProfileInitMessage(tt.projectID)
			require.NoError(t, err)
			require.NoError(t, reconciler.handleProfileInitEvent(msg))

			require.Len(t, stubEventer.Sent, len(tt.expected))
			published := map[uuid.UUID]uuid.UUID{}
			for _, sent := range stubEventer.Sent {
				entMsg, err := entityMessage.ToEntityRefreshAndDo(sent)
				require.NoError(t, err)
				published[entMsg.Entity.EntityID] = entMsg.ProjectID
			}
			require.Equal(t, tt.expected, published)
		})
	}
}
