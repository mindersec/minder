// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package controlplane

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	mockdb "github.com/mindersec/minder/database/mock"
	"github.com/mindersec/minder/internal/auth"
	"github.com/mindersec/minder/internal/authz/mock"
	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/engine/engcontext"
	"github.com/mindersec/minder/internal/projects"
	minder "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

func TestListProjects(t *testing.T) {
	t.Parallel()

	user := &auth.Identity{
		UserID: "testuser",
	}

	authzClient := &mock.SimpleClient{
		Allowed: []uuid.UUID{uuid.New()},
	}

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockStore := mockdb.NewMockStore(ctrl)
	mockStore.EXPECT().GetUserBySubject(gomock.Any(), user.String()).Return(db.User{ID: 1}, nil)
	mockStore.EXPECT().GetProjectByID(gomock.Any(), authzClient.Allowed[0]).Return(
		db.Project{ID: authzClient.Allowed[0]}, nil)

	server := Server{
		store:       mockStore,
		authzClient: authzClient,
	}

	ctx := context.Background()
	ctx = auth.WithIdentityContext(ctx, user)

	resp, err := server.ListProjects(ctx, &minder.ListProjectsRequest{})
	assert.NoError(t, err)

	assert.Len(t, resp.Projects, 1)
	assert.Equal(t, authzClient.Allowed[0].String(), resp.Projects[0].ProjectId)
}

func TestListProjectsUsesStoredDisplayName(t *testing.T) {
	t.Parallel()

	user := &auth.Identity{UserID: "testuser"}
	projectID := uuid.New()
	authzClient := &mock.SimpleClient{Allowed: []uuid.UUID{projectID}}

	ctrl := gomock.NewController(t)
	mockStore := mockdb.NewMockStore(ctrl)
	mockStore.EXPECT().GetUserBySubject(gomock.Any(), user.String()).Return(db.User{ID: 1}, nil)
	mockStore.EXPECT().GetProjectByID(gomock.Any(), projectID).Return(db.Project{
		ID:       projectID,
		Name:     "project-slug",
		Metadata: mustProjectMetadata(t, "Shown name", "Shown description", "legacy"),
	}, nil)

	ctx := auth.WithIdentityContext(context.Background(), user)
	resp, err := (&Server{store: mockStore, authzClient: authzClient}).ListProjects(ctx, &minder.ListProjectsRequest{})
	require.NoError(t, err)
	require.Len(t, resp.Projects, 1)
	assert.Equal(t, "project-slug", resp.Projects[0].GetName())
	assert.Equal(t, "Shown name", resp.Projects[0].GetDisplayName())
	assert.Equal(t, "Shown description", resp.Projects[0].GetDescription())
}

func TestListProjectsWithOneDeletedWhileIterating(t *testing.T) {
	t.Parallel()

	user := &auth.Identity{
		UserID: "testuser",
	}

	authzClient := &mock.SimpleClient{
		Allowed: []uuid.UUID{uuid.New(), uuid.New(), uuid.New()},
	}

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockStore := mockdb.NewMockStore(ctrl)
	mockStore.EXPECT().GetUserBySubject(gomock.Any(), user.String()).Return(db.User{ID: 1}, nil)
	mockStore.EXPECT().GetProjectByID(gomock.Any(), authzClient.Allowed[0]).Return(
		db.Project{ID: authzClient.Allowed[0]}, nil)
	mockStore.EXPECT().GetProjectByID(gomock.Any(), authzClient.Allowed[1]).Return(
		db.Project{}, sql.ErrNoRows)
	mockStore.EXPECT().GetProjectByID(gomock.Any(), authzClient.Allowed[2]).Return(
		db.Project{ID: authzClient.Allowed[2]}, nil)

	server := Server{
		store:       mockStore,
		authzClient: authzClient,
	}

	ctx := context.Background()
	ctx = auth.WithIdentityContext(ctx, user)

	resp, err := server.ListProjects(ctx, &minder.ListProjectsRequest{})
	assert.NoError(t, err)

	assert.Len(t, resp.Projects, 2)
	assert.Equal(t, authzClient.Allowed[0].String(), resp.Projects[0].ProjectId)
	assert.Equal(t, authzClient.Allowed[2].String(), resp.Projects[1].ProjectId)
}

func TestListChildProjectsRecursiveOmitsQueriedProject(t *testing.T) {
	t.Parallel()

	rootID := uuid.New()
	childID := uuid.New()
	grandchildID := uuid.New()
	childCreated := time.Date(2024, 3, 1, 12, 0, 0, 0, time.UTC)
	childUpdated := time.Date(2024, 4, 2, 8, 30, 0, 0, time.UTC)
	grandchildCreated := time.Date(2024, 5, 3, 9, 0, 0, 0, time.UTC)
	grandchildUpdated := time.Date(2024, 6, 4, 10, 15, 0, 0, time.UTC)

	// The queried project is not first. Filtering has to match the id.
	rows := []db.GetChildrenProjectsRow{
		{
			ID:        childID,
			Name:      "child-slug",
			Metadata:  mustProjectMetadata(t, "Child", "child public", "legacy child"),
			CreatedAt: childCreated,
			UpdatedAt: childUpdated,
		},
		{
			ID:        rootID,
			Name:      "root-slug",
			Metadata:  mustProjectMetadata(t, "Root", "root public", ""),
			CreatedAt: time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC),
			UpdatedAt: time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC),
		},
		{
			ID:        grandchildID,
			Name:      "grandchild-slug",
			Metadata:  mustProjectMetadata(t, "", "grandchild public", ""),
			CreatedAt: grandchildCreated,
			UpdatedAt: grandchildUpdated,
		},
	}

	ctrl := gomock.NewController(t)
	mockStore := mockdb.NewMockStore(ctrl)
	mockStore.EXPECT().GetChildrenProjects(gomock.Any(), rootID).Return(rows, nil)

	resp, err := (&Server{store: mockStore}).ListChildProjects(
		projectContext(rootID),
		&minder.ListChildProjectsRequest{Recursive: true},
	)
	require.NoError(t, err)
	require.Len(t, resp.Projects, 2)

	assert.Equal(t, childID.String(), resp.Projects[0].GetProjectId())
	assert.Equal(t, "child-slug", resp.Projects[0].GetName())
	assert.Equal(t, "Child", resp.Projects[0].GetDisplayName())
	assert.Equal(t, "child public", resp.Projects[0].GetDescription())
	assert.True(t, childCreated.Equal(resp.Projects[0].GetCreatedAt().AsTime()))
	assert.True(t, childUpdated.Equal(resp.Projects[0].GetUpdatedAt().AsTime()))

	assert.Equal(t, grandchildID.String(), resp.Projects[1].GetProjectId())
	assert.Equal(t, "grandchild-slug", resp.Projects[1].GetName())
	assert.Equal(t, "grandchild-slug", resp.Projects[1].GetDisplayName())
	assert.Equal(t, "grandchild public", resp.Projects[1].GetDescription())
	assert.True(t, grandchildCreated.Equal(resp.Projects[1].GetCreatedAt().AsTime()))
	assert.True(t, grandchildUpdated.Equal(resp.Projects[1].GetUpdatedAt().AsTime()))
}

func TestListChildProjectsRecursiveWithNoDescendants(t *testing.T) {
	t.Parallel()

	rootID := uuid.New()
	ctrl := gomock.NewController(t)
	mockStore := mockdb.NewMockStore(ctrl)
	mockStore.EXPECT().GetChildrenProjects(gomock.Any(), rootID).Return([]db.GetChildrenProjectsRow{
		{ID: rootID, Name: "root-slug", Metadata: json.RawMessage(`{}`)},
	}, nil)

	resp, err := (&Server{store: mockStore}).ListChildProjects(
		projectContext(rootID),
		&minder.ListChildProjectsRequest{Recursive: true},
	)
	require.NoError(t, err)
	assert.Empty(t, resp.Projects)
}

func TestListChildProjectsImmediateChildrenUseMetadata(t *testing.T) {
	t.Parallel()

	rootID := uuid.New()
	childID := uuid.New()
	created := time.Date(2024, 7, 1, 1, 2, 3, 0, time.UTC)
	updated := time.Date(2024, 7, 2, 4, 5, 6, 0, time.UTC)

	ctrl := gomock.NewController(t)
	mockStore := mockdb.NewMockStore(ctrl)
	mockStore.EXPECT().GetImmediateChildrenProjects(gomock.Any(), rootID).Return([]db.Project{
		{
			ID:        childID,
			Name:      "child-slug",
			Metadata:  mustProjectMetadata(t, "Immediate", "immediate public", "legacy"),
			CreatedAt: created,
			UpdatedAt: updated,
		},
	}, nil)

	resp, err := (&Server{store: mockStore}).ListChildProjects(
		projectContext(rootID),
		&minder.ListChildProjectsRequest{},
	)
	require.NoError(t, err)
	require.Len(t, resp.Projects, 1)
	assert.Equal(t, childID.String(), resp.Projects[0].GetProjectId())
	assert.Equal(t, "child-slug", resp.Projects[0].GetName())
	assert.Equal(t, "Immediate", resp.Projects[0].GetDisplayName())
	assert.Equal(t, "immediate public", resp.Projects[0].GetDescription())
	assert.True(t, created.Equal(resp.Projects[0].GetCreatedAt().AsTime()))
	assert.True(t, updated.Equal(resp.Projects[0].GetUpdatedAt().AsTime()))
}

func TestListChildProjectsInvalidMetadataFallsBackToName(t *testing.T) {
	t.Parallel()

	rootID := uuid.New()
	childID := uuid.New()

	ctrl := gomock.NewController(t)
	mockStore := mockdb.NewMockStore(ctrl)
	mockStore.EXPECT().GetImmediateChildrenProjects(gomock.Any(), rootID).Return([]db.Project{
		{ID: childID, Name: "child-slug", Metadata: json.RawMessage(`{`)},
	}, nil)

	resp, err := (&Server{store: mockStore}).ListChildProjects(
		projectContext(rootID),
		&minder.ListChildProjectsRequest{},
	)
	require.NoError(t, err)
	require.Len(t, resp.Projects, 1)
	assert.Equal(t, "child-slug", resp.Projects[0].GetName())
	assert.Equal(t, "child-slug", resp.Projects[0].GetDisplayName())
	assert.Empty(t, resp.Projects[0].GetDescription())
}

func TestListChildProjectsStoreError(t *testing.T) {
	t.Parallel()

	rootID := uuid.New()
	ctrl := gomock.NewController(t)
	mockStore := mockdb.NewMockStore(ctrl)
	mockStore.EXPECT().GetChildrenProjects(gomock.Any(), rootID).
		Return(nil, errors.New("connection reset"))

	resp, err := (&Server{store: mockStore}).ListChildProjects(
		projectContext(rootID),
		&minder.ListChildProjectsRequest{Recursive: true},
	)
	require.Error(t, err)
	assert.Nil(t, resp)
	assert.Equal(t, codes.Internal, status.Code(err))
}

func projectContext(projectID uuid.UUID) context.Context {
	return engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
		Project: engcontext.Project{ID: projectID},
	})
}

func mustProjectMetadata(t *testing.T, displayName, publicDescription, legacyDescription string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(projects.Metadata{
		Description: legacyDescription,
		Public: projects.PublicMetadataV1{
			DisplayName: displayName,
			Description: publicDescription,
		},
	})
	require.NoError(t, err)
	return raw
}
