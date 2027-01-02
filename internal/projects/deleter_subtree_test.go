// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package projects_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	mockdb "github.com/mindersec/minder/database/mock"
	"github.com/mindersec/minder/internal/authz"
	"github.com/mindersec/minder/internal/authz/mock"
	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/projects"
	mockmanager "github.com/mindersec/minder/internal/providers/manager/mock"
)

// Deleting a project also deletes its sub-projects (DeleteProject is a
// recursive DELETE). Every project of the subtree gets the same cleanup as the
// deleted project: its providers are deleted through the provider manager, so
// their entity webhooks are removed, and its role assignments are deleted.
// Sub-projects are cleaned up before the projects above them.
func TestDeleteProjectCleansUpSubProjects(t *testing.T) {
	t.Parallel()

	// proj
	// ├── child
	// │   └── grandchild
	// └── sibling
	parent := uuid.New()
	proj := uuid.New()
	child := uuid.New()
	grandchild := uuid.New()
	sibling := uuid.New()
	under := func(p uuid.UUID) uuid.NullUUID { return uuid.NullUUID{UUID: p, Valid: true} }

	providerOf := map[uuid.UUID]uuid.UUID{
		proj:       uuid.New(),
		child:      uuid.New(),
		grandchild: uuid.New(),
		sibling:    uuid.New(),
	}
	projectOf := map[uuid.UUID]uuid.UUID{}
	for p, prov := range providerOf {
		projectOf[prov] = p
	}

	authzClient := &mock.SimpleClient{
		Adoptions: map[uuid.UUID]uuid.UUID{
			proj:       parent,
			child:      proj,
			grandchild: child,
			sibling:    proj,
		},
	}
	ctx := context.Background()
	for _, p := range []uuid.UUID{proj, child, grandchild, sibling} {
		require.NoError(t, authzClient.Write(ctx, "admin-of-"+p.String(), authz.RoleAdmin, p))
	}
	require.NoError(t, authzClient.Write(ctx, "parent-admin", authz.RoleAdmin, parent))

	ctrl := gomock.NewController(t)
	mockStore := mockdb.NewMockStore(ctrl)
	mockStore.EXPECT().GetProjectByID(gomock.Any(), proj).
		Return(db.Project{ID: proj, ParentID: under(parent)}, nil)
	// GetChildrenProjects returns the project itself and its descendants, level by level
	mockStore.EXPECT().GetChildrenProjects(gomock.Any(), proj).Return([]db.GetChildrenProjectsRow{
		{ID: proj, ParentID: under(parent)},
		{ID: child, ParentID: under(proj)},
		{ID: sibling, ParentID: under(proj)},
		{ID: grandchild, ParentID: under(child)},
	}, nil)
	for p, prov := range providerOf {
		mockStore.EXPECT().ListProvidersByProjectID(gomock.Any(), []uuid.UUID{p}).
			Return([]db.Provider{{ID: prov, ProjectID: p}}, nil)
	}
	mockStore.EXPECT().CountProfilesByProjectID(gomock.Any(), proj).Return(int64(0), nil)
	mockStore.EXPECT().CountEntitiesByTypeAndProject(gomock.Any(), db.CountEntitiesByTypeAndProjectParams{
		EntityType: db.EntitiesRepository,
		ProjectID:  proj,
	}).Return(int64(0), nil)
	mockStore.EXPECT().GetEntitlementFeaturesByProjectID(gomock.Any(), proj).Return([]string{}, nil)
	mockStore.EXPECT().DeleteProject(gomock.Any(), proj).Return([]db.DeleteProjectRow{
		{ID: proj, ParentID: under(parent)},
		{ID: child, ParentID: under(proj)},
		{ID: sibling, ParentID: under(proj)},
		{ID: grandchild, ParentID: under(child)},
	}, nil)

	var deleted []uuid.UUID
	mockProviderManager := mockmanager.NewMockProviderManager(ctrl)
	mockProviderManager.EXPECT().DeleteByID(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, id, projectID uuid.UUID) error {
			assert.Equal(t, projectOf[id], projectID, "provider deleted with the wrong project")
			deleted = append(deleted, id)
			return nil
		}).Times(len(providerOf))

	err := projects.NewProjectDeleter(authzClient, mockProviderManager).DeleteProject(ctx, proj, mockStore)
	require.NoError(t, err)

	name := map[uuid.UUID]string{proj: "proj", child: "child", grandchild: "grandchild", sibling: "sibling"}
	var deletedFor []string
	for _, id := range deleted {
		deletedFor = append(deletedFor, name[projectOf[id]])
	}
	var withAssignments []string
	for _, p := range []uuid.UUID{proj, child, grandchild, sibling} {
		if len(authzClient.Assignments[p]) > 0 {
			withAssignments = append(withAssignments, name[p])
		}
	}
	t.Logf("providers deleted through the provider manager, by project: %v", deletedFor)
	t.Logf("deleted projects that still have role assignments: %v", withAssignments)

	// every provider of the subtree was deleted through the provider manager,
	// sub-projects before the projects above them
	assert.ElementsMatch(t, []string{"proj", "child", "grandchild", "sibling"}, deletedFor)
	before := func(a, b string) bool {
		return slices.Index(deletedFor, a) != -1 && slices.Index(deletedFor, a) < slices.Index(deletedFor, b)
	}
	assert.True(t, before("grandchild", "child"), "grandchild's provider must be deleted before child's")
	assert.True(t, before("child", "proj"), "child's provider must be deleted before proj's")
	assert.True(t, before("sibling", "proj"), "sibling's provider must be deleted before proj's")

	// no role assignments are left on any deleted project; the parent keeps its own
	assert.Empty(t, withAssignments)
	assert.Len(t, authzClient.Assignments[parent], 1)

	// every deleted project is orphaned from its parent
	assert.Equal(t, int32(4), authzClient.OrphanCalls.Load())
	assert.Empty(t, authzClient.Adoptions)
}

// If the subtree can't be read, nothing is cleaned up or deleted, so the
// sub-projects are not left without their cleanup.
func TestDeleteProjectStopsWhenSubProjectsCannotBeListed(t *testing.T) {
	t.Parallel()

	proj := uuid.New()
	authzClient := &mock.SimpleClient{}
	ctx := context.Background()
	require.NoError(t, authzClient.Write(ctx, "admin", authz.RoleAdmin, proj))

	ctrl := gomock.NewController(t)
	mockStore := mockdb.NewMockStore(ctrl)
	mockStore.EXPECT().GetProjectByID(gomock.Any(), proj).Return(db.Project{ID: proj}, nil)
	mockStore.EXPECT().GetChildrenProjects(gomock.Any(), proj).Return(nil, errors.New("connection reset"))
	// no ListProvidersByProjectID, DeleteProject or provider manager calls are expected
	mockProviderManager := mockmanager.NewMockProviderManager(ctrl)

	err := projects.NewProjectDeleter(authzClient, mockProviderManager).DeleteProject(ctx, proj, mockStore)
	require.ErrorContains(t, err, "connection reset")
	assert.Len(t, authzClient.Assignments[proj], 1)
}
