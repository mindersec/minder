// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package controlplane

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	mockdb "github.com/mindersec/minder/database/mock"
	"github.com/mindersec/minder/internal/api"
	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/db/embedded"
	"github.com/mindersec/minder/internal/engine/engcontext"
	entmodels "github.com/mindersec/minder/internal/entities/models"
	propsvc "github.com/mindersec/minder/internal/entities/properties/service"
	mockpropssvc "github.com/mindersec/minder/internal/entities/properties/service/mock"
	"github.com/mindersec/minder/internal/providers"
	ghprops "github.com/mindersec/minder/internal/providers/github/properties"
	mockmanager "github.com/mindersec/minder/internal/providers/manager/mock"
	mockproviders "github.com/mindersec/minder/internal/providers/mock"
	"github.com/mindersec/minder/internal/util"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/entities/properties"
)

func TestListArtifacts_StoredProperties(t *testing.T) {
	t.Parallel()

	store, cleanup, err := embedded.GetFakeStore()
	if cleanup != nil {
		t.Cleanup(cleanup)
	}
	require.NoError(t, err)
	project, err := store.CreateProject(t.Context(), db.CreateProjectParams{
		Name:     "artifact-list",
		Metadata: json.RawMessage(`{}`),
	})
	require.NoError(t, err)
	provider, err := store.CreateProvider(t.Context(), db.CreateProviderParams{
		Name:       "github",
		ProjectID:  project.ID,
		Class:      db.ProviderClassGithub,
		Implements: []db.ProviderType{db.ProviderTypeGithub},
		AuthFlows:  []db.AuthorizationFlow{db.AuthorizationFlowUserInput},
		Definition: json.RawMessage(`{}`),
	})
	require.NoError(t, err)
	ctx := engcontext.WithEntityContext(t.Context(), &engcontext.EntityContext{
		Project:  engcontext.Project{ID: project.ID},
		Provider: engcontext.Provider{Name: provider.Name},
	})

	props := propsvc.NewPropertiesService(store)
	createArtifact := func(name string, values map[string]any) db.EntityInstance {
		t.Helper()
		ent, err := store.CreateEntity(ctx, db.CreateEntityParams{
			Name:       name,
			EntityType: db.EntitiesArtifact,
			ProjectID:  project.ID,
			ProviderID: provider.ID,
		})
		require.NoError(t, err)
		if values != nil {
			require.NoError(t, props.SaveAllProperties(ctx, ent.ID, properties.NewProperties(values), nil))
		}
		return ent
	}
	complete := createArtifact("acme/app-server", map[string]any{
		properties.PropertyUpstreamID:      "123",
		ghprops.ArtifactPropertyName:       "app-server",
		ghprops.ArtifactPropertyOwner:      "acme",
		ghprops.ArtifactPropertyType:       "container",
		ghprops.ArtifactPropertyVisibility: "private",
		ghprops.ArtifactPropertyRepoName:   "app",
		ghprops.ArtifactPropertyCreatedAt:  "2025-06-01T00:00:00Z",
	})
	missingDate := createArtifact("acme/no-date", map[string]any{properties.PropertyUpstreamID: "456"})
	empty := createArtifact("acme/empty", nil)

	ctrl := gomock.NewController(t)
	prov := newGitHub()(ctrl)
	prov.EXPECT().PropertiesToProtoMessage(pb.Entity_ENTITY_ARTIFACTS, gomock.Any()).
		DoAndReturn(func(_ pb.Entity, p *properties.Properties) (*pb.Artifact, error) {
			return ghprops.ArtifactV1FromProperties(p)
		}).AnyTimes()
	mgr := mockmanager.NewMockProviderManager(ctrl)
	mgr.EXPECT().InstantiateFromID(ctx, provider.ID).Return(prov, nil)

	server := &Server{store: store, providerStore: providers.NewProviderStore(store), providerManager: mgr}
	resp, err := server.ListArtifacts(ctx, &pb.ListArtifactsRequest{})
	require.NoError(t, err)
	require.Len(t, resp.Results, 3)
	byID := make(map[string]*pb.Artifact)
	for _, artifact := range resp.Results {
		byID[artifact.ArtifactPk] = artifact
		assert.Equal(t, project.ID.String(), artifact.Context.GetProject())
		assert.Equal(t, provider.Name, artifact.Context.GetProvider())
	}
	for _, ent := range []db.EntityInstance{missingDate, empty} {
		got := byID[ent.ID.String()]
		require.NotNil(t, got)
		assert.Equal(t, ent.Name, got.Name)
		assert.Equal(t, ent.CreatedAt.UTC(), got.CreatedAt.AsTime())
	}

	got := byID[complete.ID.String()]
	require.NotNil(t, got)
	assert.Equal(t, "acme/app-server", got.Name)
	assert.Equal(t, "acme", got.Owner)
	assert.Equal(t, "container", got.Type)
	assert.Equal(t, "private", got.Visibility)
	assert.Equal(t, "app", got.Repository)
	assert.Equal(t, time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC), got.CreatedAt.AsTime())
}

func TestListArtifacts_EntityFallback(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		properties  string
		providerErr error
		wrongType   bool
	}{
		{name: "provider unavailable", properties: `{}`, providerErr: sql.ErrNoRows},
		{name: "unknown property version", properties: `{"name":{"version":"v2","value":"app"}}`},
		{name: "unexpected provider result", properties: `{}`, wrongType: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			store := mockdb.NewMockStore(ctrl)
			ent := db.GetEntitiesWithPropsRow{
				ID:         uuid.New(),
				ProviderID: uuid.New(),
				ProjectID:  uuid.New(),
				Name:       "acme/app",
				CreatedAt:  time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
				Properties: json.RawMessage(tc.properties),
			}
			ctx := engcontext.WithEntityContext(t.Context(), &engcontext.EntityContext{
				Project:  engcontext.Project{ID: ent.ProjectID},
				Provider: engcontext.Provider{Name: "github"},
			})
			ps := mockproviders.NewMockProviderStore(ctrl)
			ps.EXPECT().GetByName(ctx, ent.ProjectID, "github").Return(&db.Provider{ID: ent.ProviderID, Name: "github"}, nil)
			store.EXPECT().GetEntitiesWithProps(ctx, gomock.Any()).Return([]db.GetEntitiesWithPropsRow{ent}, nil)
			mgr := mockmanager.NewMockProviderManager(ctrl)
			if tc.providerErr != nil {
				mgr.EXPECT().InstantiateFromID(ctx, ent.ProviderID).Return(nil, tc.providerErr)
			} else {
				prov := newGitHub()(ctrl)
				mgr.EXPECT().InstantiateFromID(ctx, ent.ProviderID).Return(prov, nil)
				if tc.wrongType {
					prov.EXPECT().PropertiesToProtoMessage(pb.Entity_ENTITY_ARTIFACTS, gomock.Any()).
						Return(&pb.Repository{}, nil)
				}
			}

			server := &Server{store: store, providerStore: ps, providerManager: mgr}
			resp, err := server.ListArtifacts(ctx, &pb.ListArtifactsRequest{})
			require.NoError(t, err)
			require.Len(t, resp.Results, 1)
			got := resp.Results[0]
			assert.Equal(t, ent.ID.String(), got.ArtifactPk)
			assert.Equal(t, ent.Name, got.Name)
			assert.Equal(t, ent.ProjectID.String(), got.Context.GetProject())
			assert.Equal(t, "github", got.Context.GetProvider())
			assert.Equal(t, ent.CreatedAt, got.CreatedAt.AsTime())
		})
	}
}

func TestListArtifacts_RepoFilter(t *testing.T) {
	t.Parallel()

	projectID := uuid.New()
	providerID := uuid.New()
	providerName := "github"

	repoAID := uuid.New()
	repoBID := uuid.New()
	registeredAt := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	artifactFromRepoA := db.GetEntitiesWithPropsRow{
		ID:         uuid.New(),
		EntityType: db.EntitiesArtifact,
		Name:       "artifact-a",
		ProjectID:  projectID,
		ProviderID: providerID,
		Properties: json.RawMessage(`{}`),
		CreatedAt:  registeredAt,
		OriginatedFrom: uuid.NullUUID{
			UUID:  repoAID,
			Valid: true,
		},
	}
	artifactFromRepoB := db.GetEntitiesWithPropsRow{
		ID:         uuid.New(),
		EntityType: db.EntitiesArtifact,
		Name:       "artifact-b",
		ProjectID:  projectID,
		ProviderID: providerID,
		Properties: json.RawMessage(`{}`),
		CreatedAt:  registeredAt,
		OriginatedFrom: uuid.NullUUID{
			UUID:  repoBID,
			Valid: true,
		},
	}
	artifactNoRepo := db.GetEntitiesWithPropsRow{
		ID:             uuid.New(),
		EntityType:     db.EntitiesArtifact,
		Name:           "artifact-no-repo",
		ProjectID:      projectID,
		ProviderID:     providerID,
		Properties:     json.RawMessage(`{}`),
		CreatedAt:      registeredAt,
		OriginatedFrom: uuid.NullUUID{Valid: false},
	}

	allArtifacts := []db.GetEntitiesWithPropsRow{artifactFromRepoA, artifactFromRepoB, artifactNoRepo}

	tests := []struct {
		name          string
		from          string
		setupMocks    func(store *mockdb.MockStore)
		wantArtifacts []string
	}{
		{
			name:          "no filter returns all artifacts",
			from:          "",
			wantArtifacts: []string{"artifact-a", "artifact-b", "artifact-no-repo"},
		},
		{
			name: "filter by repo-a returns only artifact-a",
			from: "repository=repo-a",
			setupMocks: func(store *mockdb.MockStore) {
				store.EXPECT().GetEntityByName(gomock.Any(), db.GetEntityByNameParams{
					ProjectID:  projectID,
					EntityType: db.EntitiesRepository,
					Name:       "repo-a",
					ProviderID: providerID,
				}).Return(db.EntityInstance{ID: repoAID}, nil)
			},
			wantArtifacts: []string{"artifact-a"},
		},
		{
			name: "filter by unknown repo returns empty list",
			from: "repository=repo-unknown",
			setupMocks: func(store *mockdb.MockStore) {
				store.EXPECT().GetEntityByName(gomock.Any(), db.GetEntityByNameParams{
					ProjectID:  projectID,
					EntityType: db.EntitiesRepository,
					Name:       "repo-unknown",
					ProviderID: providerID,
				}).Return(db.EntityInstance{}, sql.ErrNoRows)
			},
			wantArtifacts: []string{},
		},
		{
			name: "filter by repo-a,repo-b returns both artifacts",
			from: "repository=repo-a,repo-b",
			setupMocks: func(store *mockdb.MockStore) {
				store.EXPECT().GetEntityByName(gomock.Any(), db.GetEntityByNameParams{
					ProjectID:  projectID,
					EntityType: db.EntitiesRepository,
					Name:       "repo-a",
					ProviderID: providerID,
				}).Return(db.EntityInstance{ID: repoAID}, nil)
				store.EXPECT().GetEntityByName(gomock.Any(), db.GetEntityByNameParams{
					ProjectID:  projectID,
					EntityType: db.EntitiesRepository,
					Name:       "repo-b",
					ProviderID: providerID,
				}).Return(db.EntityInstance{ID: repoBID}, nil)
			},
			wantArtifacts: []string{"artifact-a", "artifact-b"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			store := mockdb.NewMockStore(ctrl)
			ps := mockproviders.NewMockProviderStore(ctrl)
			ps.EXPECT().GetByName(gomock.Any(), projectID, providerName).
				Return(&db.Provider{ID: providerID, Name: providerName}, nil)
			store.EXPECT().GetEntitiesWithProps(gomock.Any(), db.GetEntitiesWithPropsParams{
				EntityType: db.NullEntities{Entities: db.EntitiesArtifact, Valid: true},
				ProviderID: providerID,
				Projects:   []uuid.UUID{projectID},
				Limit:      math.MaxInt64,
			}).Return(slices.Clone(allArtifacts), nil)
			if tc.setupMocks != nil {
				tc.setupMocks(store)
			}

			mgr := mockmanager.NewMockProviderManager(ctrl)
			if len(tc.wantArtifacts) > 0 {
				prov := newGitHub()(ctrl)
				mgr.EXPECT().InstantiateFromID(gomock.Any(), providerID).Return(prov, nil)
				prov.EXPECT().PropertiesToProtoMessage(pb.Entity_ENTITY_ARTIFACTS, gomock.Any()).
					DoAndReturn(func(pb.Entity, *properties.Properties) (*pb.Artifact, error) {
						return &pb.Artifact{}, nil
					}).Times(len(tc.wantArtifacts))
			}
			server := &Server{store: store, providerStore: ps, providerManager: mgr}

			ctx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
				Project:  engcontext.Project{ID: projectID},
				Provider: engcontext.Provider{Name: providerName},
			})

			resp, err := server.ListArtifacts(ctx, &pb.ListArtifactsRequest{From: tc.from})
			require.NoError(t, err)

			var names []string
			for _, a := range resp.Results {
				names = append(names, a.Name)
				assert.Equal(t, registeredAt, a.CreatedAt.AsTime())
			}
			if tc.wantArtifacts == nil {
				tc.wantArtifacts = []string{}
			}
			if len(tc.wantArtifacts) == 0 {
				assert.Empty(t, names)
			} else {
				assert.ElementsMatch(t, tc.wantArtifacts, names)
			}
		})
	}
}

func TestGetArtifactByName(t *testing.T) {
	t.Parallel()

	projectID := uuid.New()
	providerID := uuid.New()
	artifactID := uuid.New()
	providerName := "github"

	baseCtx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
		Project:  engcontext.Project{ID: projectID},
		Provider: engcontext.Provider{Name: providerName},
	})

	validProvider := &db.Provider{ID: providerID, Name: providerName, Class: db.ProviderClassGithub}
	dockerhubProvider := &db.Provider{ID: providerID, Name: providerName, Class: db.ProviderClassDockerhub}
	classProvider := func(class db.ProviderClass) *db.Provider {
		return &db.Provider{ID: providerID, Name: providerName, Class: class}
	}

	makeEWP := func(repoFullName string) *entmodels.EntityWithProperties {
		propsObj := properties.NewProperties(map[string]any{
			ghprops.ArtifactPropertyRepo: repoFullName,
		})
		return entmodels.NewEntityWithPropertiesFromInstance(
			entmodels.EntityInstance{
				ID:        artifactID,
				Type:      pb.Entity_ENTITY_ARTIFACTS,
				ProjectID: projectID,
			}, propsObj)
	}

	type setupFn func(*mockdb.MockStore, *mockproviders.MockProviderStore, *mockpropssvc.MockPropertiesService)

	// providerOnly expects only the provider lookup, for names rejected after it.
	providerOnly := func(provider *db.Provider) setupFn {
		return func(_ *mockdb.MockStore, ps *mockproviders.MockProviderStore, _ *mockpropssvc.MockPropertiesService) {
			ps.EXPECT().GetByName(gomock.Any(), projectID, providerName).Return(provider, nil)
		}
	}

	// registryFound expects an artifact stored under exactly lookupName for a
	// container registry provider.
	registryFound := func(provider *db.Provider, lookupName string) setupFn {
		return func(store *mockdb.MockStore, ps *mockproviders.MockProviderStore, props *mockpropssvc.MockPropertiesService) {
			ps.EXPECT().GetByName(gomock.Any(), projectID, providerName).Return(provider, nil)
			store.EXPECT().GetTypedEntitiesByPropertyV1(
				gomock.Any(), db.EntitiesArtifact, properties.PropertyName, lookupName,
				db.GetTypedEntitiesOptions{ProjectID: projectID, ProviderID: providerID},
			).Return([]db.EntityInstance{{ID: artifactID}}, nil)
			props.EXPECT().EntityWithPropertiesByID(gomock.Any(), artifactID, projectID, gomock.Any()).Return(makeEWP(""), nil)
			props.EXPECT().RetrieveAllPropertiesForEntity(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
			props.EXPECT().EntityWithPropertiesAsProto(gomock.Any(), gomock.Any(), gomock.Any()).
				Return(&pb.Artifact{ArtifactPk: "myimage@sha256:abc"}, nil)
		}
	}

	tests := []struct {
		name        string
		artifactRef string
		setupMocks  setupFn
		wantCode    codes.Code
		// wantNiceStatus is the user-visible error the client sees.
		wantNiceStatus *util.NiceStatus
	}{
		{
			name:        "invalid name — too few parts",
			artifactRef: "myorg/myartifact",
			setupMocks:  providerOnly(validProvider),
			wantCode:    codes.InvalidArgument,
		},
		{
			name:        "github provider rejects a 1-part name",
			artifactRef: "alpine:latest",
			setupMocks:  providerOnly(validProvider),
			wantCode:    codes.InvalidArgument,
		},
		{
			name:        "dockerhub — repo:tag name is looked up as given",
			artifactRef: "alpine:latest",
			setupMocks:  registryFound(dockerhubProvider, "alpine:latest"),
			wantCode:    codes.OK,
		},
		{
			name:        "dockerhub — tagless name is looked up as given",
			artifactRef: "alpine",
			setupMocks:  registryFound(dockerhubProvider, "alpine"),
			wantCode:    codes.OK,
		},
		{
			name:        "dockerhub — tag with a dot",
			artifactRef: "myimage:v1.2",
			setupMocks:  registryFound(dockerhubProvider, "myimage:v1.2"),
			wantCode:    codes.OK,
		},
		{
			name:        "dockerhub — slashes are not parsed as owner/repo",
			artifactRef: "myorg/myrepo/myartifact",
			setupMocks: func(store *mockdb.MockStore, ps *mockproviders.MockProviderStore, _ *mockpropssvc.MockPropertiesService) {
				ps.EXPECT().GetByName(gomock.Any(), projectID, providerName).Return(dockerhubProvider, nil)
				store.EXPECT().GetTypedEntitiesByPropertyV1(
					gomock.Any(), db.EntitiesArtifact, properties.PropertyName, "myorg/myrepo/myartifact",
					db.GetTypedEntitiesOptions{ProjectID: projectID, ProviderID: providerID},
				).Return(nil, nil)
			},
			wantCode: codes.NotFound,
		},
		{
			name:        "dockerhub — empty name",
			artifactRef: "",
			setupMocks:  providerOnly(dockerhubProvider),
			wantCode:    codes.InvalidArgument,
		},
		{
			name:        "quay — repo:tag name is looked up as given",
			artifactRef: "alpine:latest",
			setupMocks:  registryFound(classProvider(db.ProviderClassQuay), "alpine:latest"),
			wantCode:    codes.OK,
		},
		{
			name:        "gitlab — lookup by name is not supported",
			artifactRef: "alpine:latest",
			setupMocks:  providerOnly(classProvider(db.ProviderClassGitlab)),
			wantCode:    codes.InvalidArgument,
		},
		{
			name:        "ghcr — lookup by name is not supported",
			artifactRef: "myorg/myrepo/myartifact",
			setupMocks:  providerOnly(classProvider(db.ProviderClassGhcr)),
			wantCode:    codes.InvalidArgument,
		},
		{
			name:        "unknown provider class — lookup by name is not supported",
			artifactRef: "alpine:latest",
			setupMocks:  providerOnly(classProvider("some-future-class")),
			wantCode:    codes.InvalidArgument,
		},
		{
			name:        "provider not found",
			artifactRef: "myorg/myrepo/myartifact",
			setupMocks: func(_ *mockdb.MockStore, ps *mockproviders.MockProviderStore, _ *mockpropssvc.MockPropertiesService) {
				ps.EXPECT().GetByName(gomock.Any(), projectID, providerName).Return(nil, providers.ErrProviderNotFoundBy{Name: providerName})
			},
			wantCode:       codes.NotFound,
			wantNiceStatus: util.UserVisibleError(codes.NotFound, "provider not found"),
		},
		{
			name:        "ambiguous provider returns InvalidArgument",
			artifactRef: "myorg/myrepo/myartifact",
			setupMocks: func(_ *mockdb.MockStore, ps *mockproviders.MockProviderStore, _ *mockpropssvc.MockPropertiesService) {
				ps.EXPECT().GetByName(gomock.Any(), projectID, providerName).
					Return(nil, util.UserVisibleError(codes.InvalidArgument, "cannot infer provider, there are 2 providers available"))
			},
			wantCode:       codes.InvalidArgument,
			wantNiceStatus: util.UserVisibleError(codes.InvalidArgument, "cannot infer provider, there are 2 providers available"),
		},
		{
			name:        "artifact not found in DB",
			artifactRef: "myorg/myrepo/myartifact",
			setupMocks: func(store *mockdb.MockStore, ps *mockproviders.MockProviderStore, _ *mockpropssvc.MockPropertiesService) {
				ps.EXPECT().GetByName(gomock.Any(), projectID, providerName).Return(validProvider, nil)
				store.EXPECT().GetTypedEntitiesByPropertyV1(
					gomock.Any(), db.EntitiesArtifact, properties.PropertyName, "myorg/myartifact",
					db.GetTypedEntitiesOptions{ProjectID: projectID, ProviderID: providerID},
				).Return(nil, nil)
			},
			wantCode:       codes.NotFound,
			wantNiceStatus: util.UserVisibleError(codes.NotFound, "artifact not found"),
		},
		{
			name:        "repo mismatch — wrong repo in name",
			artifactRef: "myorg/wrong-repo/myartifact",
			setupMocks: func(store *mockdb.MockStore, ps *mockproviders.MockProviderStore, props *mockpropssvc.MockPropertiesService) {
				ps.EXPECT().GetByName(gomock.Any(), projectID, providerName).Return(validProvider, nil)
				store.EXPECT().GetTypedEntitiesByPropertyV1(
					gomock.Any(), db.EntitiesArtifact, properties.PropertyName, "myorg/myartifact",
					db.GetTypedEntitiesOptions{ProjectID: projectID, ProviderID: providerID},
				).Return([]db.EntityInstance{{ID: artifactID}}, nil)
				props.EXPECT().EntityWithPropertiesByID(gomock.Any(), artifactID, projectID, gomock.Any()).
					Return(makeEWP("myorg/real-repo"), nil)
			},
			wantCode:       codes.NotFound,
			wantNiceStatus: util.UserVisibleError(codes.NotFound, "artifact not found"),
		},
		{
			name:        "success — owner and repo match",
			artifactRef: "myorg/myrepo/myartifact",
			setupMocks: func(store *mockdb.MockStore, ps *mockproviders.MockProviderStore, props *mockpropssvc.MockPropertiesService) {
				ps.EXPECT().GetByName(gomock.Any(), projectID, providerName).Return(validProvider, nil)
				store.EXPECT().GetTypedEntitiesByPropertyV1(
					gomock.Any(), db.EntitiesArtifact, properties.PropertyName, "myorg/myartifact",
					db.GetTypedEntitiesOptions{ProjectID: projectID, ProviderID: providerID},
				).Return([]db.EntityInstance{{ID: artifactID}}, nil)
				ewp := makeEWP("myorg/myrepo")
				props.EXPECT().EntityWithPropertiesByID(gomock.Any(), artifactID, projectID, gomock.Any()).Return(ewp, nil)
				props.EXPECT().RetrieveAllPropertiesForEntity(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
				props.EXPECT().EntityWithPropertiesAsProto(gomock.Any(), gomock.Any(), gomock.Any()).
					Return(&pb.Artifact{ArtifactPk: "12345"}, nil)
			},
			wantCode: codes.OK,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			mockStore := mockdb.NewMockStore(ctrl)
			mockProvStore := mockproviders.NewMockProviderStore(ctrl)
			mockProps := mockpropssvc.NewMockPropertiesService(ctrl)

			tt.setupMocks(mockStore, mockProvStore, mockProps)

			server := Server{
				store:         mockStore,
				providerStore: mockProvStore,
				props:         mockProps,
			}

			resp, err := server.GetArtifactByName(baseCtx, &pb.GetArtifactByNameRequest{
				Name: tt.artifactRef,
			})

			if tt.wantCode == codes.OK {
				require.NoError(t, err)
				require.NotNil(t, resp)
				require.Equal(t, artifactID.String(), resp.GetArtifact().GetArtifactPk())
			} else {
				require.Error(t, err)
				st, ok := status.FromError(err)
				require.True(t, ok)
				require.Equal(t, tt.wantCode, st.Code())
				if tt.wantNiceStatus != nil {
					require.Equal(t, tt.wantNiceStatus, err)
				}
			}
		})
	}
}

func TestGetArtifactById(t *testing.T) {
	t.Parallel()

	projectID := uuid.New()
	artifactID := uuid.New()

	ctx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
		Project: engcontext.Project{ID: projectID},
	})

	ctrl := gomock.NewController(t)
	mockProps := mockpropssvc.NewMockPropertiesService(ctrl)

	ewp := entmodels.NewEntityWithPropertiesFromInstance(
		entmodels.EntityInstance{
			ID:        artifactID,
			Type:      pb.Entity_ENTITY_ARTIFACTS,
			ProjectID: projectID,
		}, properties.NewProperties(map[string]any{}))
	mockProps.EXPECT().EntityWithPropertiesByID(gomock.Any(), artifactID, projectID, gomock.Any()).Return(ewp, nil)
	mockProps.EXPECT().RetrieveAllPropertiesForEntity(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil)
	mockProps.EXPECT().EntityWithPropertiesAsProto(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(&pb.Artifact{ArtifactPk: "myimage@sha256:abc"}, nil)

	server := Server{props: mockProps}

	resp, err := server.GetArtifactById(ctx, &pb.GetArtifactByIdRequest{Id: artifactID.String()})
	require.NoError(t, err)
	require.Equal(t, artifactID.String(), resp.GetArtifact().GetArtifactPk())
}

func TestGetArtifactByNameRequestValidation(t *testing.T) {
	t.Parallel()

	validator, err := api.NewValidator()
	require.NoError(t, err)

	tests := []struct {
		name    string
		valid   bool
		comment string
	}{
		{name: "alpine:latest", valid: true, comment: "dockerhub repo:tag"},
		{name: "myns/alpine:latest", valid: true, comment: "namespaced repo:tag"},
		{name: "myimage:v1.2", valid: true, comment: "tag with a dot"},
		{name: "alpine", valid: true, comment: "tagless"},
		{name: "myorg/myrepo/myartifact", valid: true, comment: "github owner/repo/name"},
		{name: "alpine latest", valid: false, comment: "spaces are still rejected"},
		{name: "alpine@sha256:abc", valid: false, comment: "digest references are still rejected"},
	}

	for _, tt := range tests {
		t.Run(tt.comment, func(t *testing.T) {
			t.Parallel()

			err := validator.Validate(&pb.GetArtifactByNameRequest{Name: tt.name})
			if tt.valid {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
			}
		})
	}
}

// TestListArtifacts_ErrorsSeenByClient checks the code and message a client
// receives, after the sanitizing interceptor, for each way ListArtifacts can fail.
func TestListArtifacts_ErrorsSeenByClient(t *testing.T) {
	t.Parallel()

	const providerName = "github"
	projectID := uuid.New()

	tests := []struct {
		name        string
		from        string
		setup       func(ps *mockproviders.MockProviderStore)
		wantCode    codes.Code
		wantMessage string
	}{
		{
			name:        "filter without a source",
			from:        "badfilter",
			wantCode:    codes.InvalidArgument,
			wantMessage: "invalid filter, use format: <source>=<filter>",
		},
		{
			name:        "unsupported filter source",
			from:        "tag=v1",
			wantCode:    codes.InvalidArgument,
			wantMessage: "invalid filter source, only repository is supported",
		},
		{
			name: "unknown provider",
			setup: func(ps *mockproviders.MockProviderStore) {
				ps.EXPECT().GetByName(gomock.Any(), projectID, providerName).
					Return(nil, providers.ErrProviderNotFoundBy{Name: "name", Trait: providerName})
			},
			wantCode:    codes.NotFound,
			wantMessage: "provider not found",
		},
		{
			name: "store error stays sanitized",
			setup: func(ps *mockproviders.MockProviderStore) {
				ps.EXPECT().GetByName(gomock.Any(), projectID, providerName).Return(nil, errors.New("connection reset"))
			},
			wantCode:    codes.Internal,
			wantMessage: util.GetNiceStatus(codes.Internal).Details,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			ps := mockproviders.NewMockProviderStore(ctrl)
			if tt.setup != nil {
				tt.setup(ps)
			}
			s := &Server{store: mockdb.NewMockStore(ctrl), providerStore: ps}
			ctx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
				Project:  engcontext.Project{ID: projectID},
				Provider: engcontext.Provider{Name: providerName},
			})

			_, err := util.SanitizingInterceptor()(ctx, &pb.ListArtifactsRequest{From: tt.from}, &grpc.UnaryServerInfo{},
				func(ctx context.Context, req any) (any, error) {
					return s.ListArtifacts(ctx, req.(*pb.ListArtifactsRequest))
				})
			require.Error(t, err)
			st := status.Convert(err)
			assert.Equal(t, tt.wantCode, st.Code())
			assert.Equal(t, tt.wantMessage, st.Message())
		})
	}
}

// TestListArtifacts_EmptyProviderName checks that without --provider the
// provider store picks the provider, and the response names that provider.
func TestListArtifacts_EmptyProviderName(t *testing.T) {
	t.Parallel()

	projectID, providerID := uuid.New(), uuid.New()
	ctrl := gomock.NewController(t)
	store := mockdb.NewMockStore(ctrl)
	ps := mockproviders.NewMockProviderStore(ctrl)
	ps.EXPECT().GetByName(gomock.Any(), projectID, "").Return(&db.Provider{ID: providerID, Name: "github-app"}, nil)
	store.EXPECT().GetEntitiesWithProps(gomock.Any(), db.GetEntitiesWithPropsParams{
		EntityType: db.NullEntities{Entities: db.EntitiesArtifact, Valid: true},
		ProviderID: providerID,
		Projects:   []uuid.UUID{projectID},
		Limit:      math.MaxInt64,
	}).Return([]db.GetEntitiesWithPropsRow{{
		ID: uuid.New(), EntityType: db.EntitiesArtifact, Name: "acme/app", ProjectID: projectID, ProviderID: providerID,
		Properties: json.RawMessage(`{}`),
	}}, nil)
	prov := newGitHub()(ctrl)
	prov.EXPECT().PropertiesToProtoMessage(pb.Entity_ENTITY_ARTIFACTS, gomock.Any()).Return(&pb.Artifact{}, nil)
	mgr := mockmanager.NewMockProviderManager(ctrl)
	mgr.EXPECT().InstantiateFromID(gomock.Any(), providerID).Return(prov, nil)

	s := &Server{store: store, providerStore: ps, providerManager: mgr}
	ctx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
		Project: engcontext.Project{ID: projectID},
	})
	resp, err := s.ListArtifacts(ctx, &pb.ListArtifactsRequest{})
	require.NoError(t, err)
	require.Len(t, resp.GetResults(), 1)
	assert.Equal(t, "github-app", resp.GetResults()[0].GetContext().GetProvider())
}
