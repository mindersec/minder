// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	mockdb "github.com/mindersec/minder/database/mock"
	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/db/embedded"
	"github.com/mindersec/minder/internal/engine/entities"
	"github.com/mindersec/minder/internal/entities/models"
	mock_github "github.com/mindersec/minder/internal/providers/github/mock"
	ghprop "github.com/mindersec/minder/internal/providers/github/properties"
	mock_manager "github.com/mindersec/minder/internal/providers/manager/mock"
	"github.com/mindersec/minder/internal/util/rand"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/entities/properties"
	provifv1 "github.com/mindersec/minder/pkg/providers/v1"
	mockv1 "github.com/mindersec/minder/pkg/providers/v1/mock"
)

type githubMockBuilder func(*gomock.Controller) *mock_github.MockGitHub

func newGithubMock(opts ...func(mock *mock_github.MockGitHub)) githubMockBuilder {
	return func(ctrl *gomock.Controller) *mock_github.MockGitHub {
		mock := mock_github.NewMockGitHub(ctrl)
		for _, opt := range opts {
			opt(mock)
		}
		return mock
	}
}

func withUpstreamRepoProperties(repoProperties map[string]any, entType minderv1.Entity) func(mock *mock_github.MockGitHub) {
	return func(mock *mock_github.MockGitHub) {
		props := properties.NewProperties(repoProperties)
		mock.EXPECT().
			FetchAllProperties(gomock.Any(), gomock.Any(), entType, gomock.Any()).
			Return(props, nil)
	}
}

func insertProperties(ctx context.Context, t *testing.T, store db.Store, entID uuid.UUID, props *properties.Properties) {
	t.Helper()

	for key, prop := range props.Iterate() {
		_, err := store.UpsertPropertyValueV1(ctx, db.UpsertPropertyValueV1Params{
			EntityID: entID,
			Key:      key,
			Value:    prop.RawValue(),
		})
		require.NoError(t, err)
	}
}

func insertPropertiesFromMap(ctx context.Context, t *testing.T, store db.Store, entID uuid.UUID, propMap map[string]any) {
	t.Helper()

	for key, val := range propMap {
		_, err := store.UpsertPropertyValueV1(ctx, db.UpsertPropertyValueV1Params{
			EntityID: entID,
			Key:      key,
			Value:    val,
		})
		require.NoError(t, err)
	}
}

type fetchParams struct {
	entType minderv1.Entity
	entName string

	providerID uuid.UUID
	projectID  uuid.UUID
}

type testCtx struct {
	testQueries       db.Store
	dbProj            db.Project
	ghAppProvider     db.Provider
	dockerHubProvider db.Provider
}

type failOnNthUpsertQuerier struct {
	db.ExtendQuerier
	failOnCall int
	callCount  int
	err        error
}

func (f *failOnNthUpsertQuerier) UpsertPropertyValueV1(
	ctx context.Context, params db.UpsertPropertyValueV1Params,
) (db.Property, error) {
	f.callCount++
	if f.callCount == f.failOnCall {
		return db.Property{}, f.err
	}

	return f.ExtendQuerier.UpsertPropertyValueV1(ctx, params)
}

type failOnNthUpsertStore struct {
	db.Store
	failOnCall int
	err        error
}

func (f *failOnNthUpsertStore) WithTransactionErr(fn func(db.ExtendQuerier) error) error {
	tx, err := f.BeginTransaction()
	if err != nil {
		return err
	}

	qtx := f.GetQuerierWithTransaction(tx)
	wrapped := &failOnNthUpsertQuerier{
		ExtendQuerier: qtx,
		failOnCall:    f.failOnCall,
		err:           f.err,
	}

	defer func() {
		_ = f.Rollback(tx)
	}()

	err = fn(wrapped)
	if err != nil {
		return err
	}

	return f.Commit(tx)
}

func createTestCtx(ctx context.Context, t *testing.T) testCtx {
	t.Helper()

	testQueries, td, err := embedded.GetFakeStore()
	require.NoError(t, err, "expected no error when creating embedded store")
	t.Cleanup(td)

	seed := time.Now().UnixNano()
	dbProj, err := testQueries.CreateProject(ctx, db.CreateProjectParams{
		Name:     rand.RandomName(seed),
		Metadata: []byte(`{}`),
	})
	require.NoError(t, err)

	ghAppProvider, err := testQueries.CreateProvider(context.Background(),
		db.CreateProviderParams{
			Name:       rand.RandomName(seed),
			ProjectID:  dbProj.ID,
			Class:      db.ProviderClassGithubApp,
			Implements: []db.ProviderType{db.ProviderTypeGithub, db.ProviderTypeGit},
			AuthFlows:  []db.AuthorizationFlow{db.AuthorizationFlowUserInput},
			Definition: json.RawMessage("{}"),
		})
	require.NoError(t, err)

	dockerHubProvider, err := testQueries.CreateProvider(context.Background(),
		db.CreateProviderParams{
			Name:       rand.RandomName(seed),
			ProjectID:  dbProj.ID,
			Class:      db.ProviderClassDockerhub,
			Implements: []db.ProviderType{db.ProviderTypeOci},
			AuthFlows:  []db.AuthorizationFlow{db.AuthorizationFlowOauth2AuthorizationCodeFlow},
			Definition: json.RawMessage("{}"),
		})
	require.NoError(t, err)

	return testCtx{
		testQueries:       testQueries,
		dbProj:            dbProj,
		ghAppProvider:     ghAppProvider,
		dockerHubProvider: dockerHubProvider,
	}
}

func TestPropertiesService_SaveProperty(t *testing.T) {
	t.Parallel()

	seed := time.Now().UnixNano()

	scenarios := []struct {
		name    string
		key     string
		val     any
		dbSetup func(t *testing.T, entityID uuid.UUID, store db.Store)
		checkFn func(t *testing.T, props *properties.Property)
	}{
		{
			name: "Save a new property",
			dbSetup: func(t *testing.T, entityID uuid.UUID, store db.Store) {
				t.Helper()

				propMap := map[string]any{
					properties.RepoPropertyIsPrivate: true,
					ghprop.RepoPropertyId:            123,
				}
				insertPropertiesFromMap(context.TODO(), t, store, entityID, propMap)
			},
			key: properties.RepoPropertyIsFork,
			val: true,
			checkFn: func(t *testing.T, props *properties.Property) {
				t.Helper()

				require.Equal(t, props.GetBool(), true)
			},
		},
		{
			name: "Update an existing property",
			dbSetup: func(t *testing.T, entityID uuid.UUID, store db.Store) {
				t.Helper()

				propMap := map[string]any{
					properties.RepoPropertyIsPrivate: true,
					ghprop.RepoPropertyId:            int64(123),
				}
				insertPropertiesFromMap(context.TODO(), t, store, entityID, propMap)
			},
			key: ghprop.RepoPropertyId,
			val: int64(456),
			checkFn: func(t *testing.T, props *properties.Property) {
				t.Helper()

				require.Equal(t, props.GetInt64(), int64(456))
			},
		},
		{
			name: "The property no longer exists",
			dbSetup: func(t *testing.T, entityID uuid.UUID, store db.Store) {
				t.Helper()

				propMap := map[string]any{
					properties.RepoPropertyIsPrivate: true,
					ghprop.RepoPropertyId:            123,
				}
				insertPropertiesFromMap(context.TODO(), t, store, entityID, propMap)
			},
			key: properties.RepoPropertyIsPrivate,
			val: nil,
			checkFn: func(t *testing.T, props *properties.Property) {
				t.Helper()

				require.Nil(t, props)
			},
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	tctx := createTestCtx(ctx, t)

	for _, tt := range scenarios {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			t.Cleanup(ctrl.Finish)

			ent, err := tctx.testQueries.CreateEntity(ctx, db.CreateEntityParams{
				EntityType: entities.EntityTypeToDB(minderv1.Entity_ENTITY_REPOSITORIES),
				Name:       rand.RandomName(seed),
				ProjectID:  tctx.dbProj.ID,
				ProviderID: tctx.ghAppProvider.ID,
			})

			require.NoError(t, err)
			propSvc := NewPropertiesService(tctx.testQueries)

			var prop *properties.Property
			if tt.val != nil {
				prop, err = properties.NewProperty(tt.val)
				require.NoError(t, err)
			}

			err = tctx.testQueries.WithTransactionErr(func(qtx db.ExtendQuerier) error {
				return propSvc.ReplaceProperty(ctx, ent.ID, tt.key, prop,
					CallBuilder().WithStoreOrTransaction(qtx))
			})
			require.NoError(t, err)

			dbProp, err := tctx.testQueries.GetProperty(ctx, db.GetPropertyParams{
				EntityID: ent.ID,
				Key:      tt.key,
			})
			if tt.val == nil {
				require.ErrorIs(t, err, sql.ErrNoRows)
				return
			}

			require.NoError(t, err)
			updatedProp, err := models.DbPropToModel(dbProp)
			require.NoError(t, err)
			tt.checkFn(t, updatedProp)
		})
	}
}

func TestPropertiesService_SaveAllProperties(t *testing.T) {
	t.Parallel()

	seed := time.Now().UnixNano()

	scenarios := []struct {
		name    string
		dbSetup func(t *testing.T, entityID uuid.UUID, store db.Store)
		props   map[string]any
		checkFn func(t *testing.T, props *properties.Properties)
	}{
		{
			name: "Replace all properties",
			dbSetup: func(t *testing.T, entityID uuid.UUID, store db.Store) {
				t.Helper()

				propMap := map[string]any{
					properties.RepoPropertyIsPrivate: true,
					ghprop.RepoPropertyId:            int64(123),
				}
				insertPropertiesFromMap(context.TODO(), t, store, entityID, propMap)
			},
			props: map[string]any{
				properties.RepoPropertyIsPrivate: false,
				ghprop.RepoPropertyId:            int64(456),
			},
			checkFn: func(t *testing.T, props *properties.Properties) {
				t.Helper()

				require.Equal(t, props.GetProperty(properties.RepoPropertyIsPrivate).GetBool(), false)
				require.Equal(t, props.GetProperty(ghprop.RepoPropertyId).GetInt64(), int64(456))
			},
		},
		{
			name: "One less property upstream",
			dbSetup: func(t *testing.T, entityID uuid.UUID, store db.Store) {
				t.Helper()

				propMap := map[string]any{
					properties.RepoPropertyIsPrivate: true,
					ghprop.RepoPropertyId:            int64(123),
				}
				insertPropertiesFromMap(context.TODO(), t, store, entityID, propMap)
			},
			props: map[string]any{
				ghprop.RepoPropertyId: int64(456),
			},
			checkFn: func(t *testing.T, props *properties.Properties) {
				t.Helper()

				require.Nil(t, props.GetProperty(properties.RepoPropertyIsPrivate))
				require.Equal(t, props.GetProperty(ghprop.RepoPropertyId).GetInt64(), int64(456))
			},
		},
		{
			name: "One more property upstream",
			dbSetup: func(t *testing.T, entityID uuid.UUID, store db.Store) {
				t.Helper()

				propMap := map[string]any{
					properties.RepoPropertyIsPrivate: true,
					ghprop.RepoPropertyId:            int64(123),
				}
				insertPropertiesFromMap(context.TODO(), t, store, entityID, propMap)
			},
			props: map[string]any{
				properties.RepoPropertyIsPrivate: false,
				properties.RepoPropertyIsFork:    true,
				ghprop.RepoPropertyId:            int64(456),
			},
			checkFn: func(t *testing.T, props *properties.Properties) {
				t.Helper()

				require.Equal(t, props.GetProperty(properties.RepoPropertyIsPrivate).GetBool(), false)
				require.Equal(t, props.GetProperty(properties.RepoPropertyIsFork).GetBool(), true)
				require.Equal(t, props.GetProperty(ghprop.RepoPropertyId).GetInt64(), int64(456))
			},
		},
		{
			name: "No properties upstream",
			dbSetup: func(t *testing.T, entityID uuid.UUID, store db.Store) {
				t.Helper()

				propMap := map[string]any{
					properties.RepoPropertyIsPrivate: true,
					ghprop.RepoPropertyId:            123,
				}
				insertPropertiesFromMap(context.TODO(), t, store, entityID, propMap)
			},
			props: map[string]any{},
			checkFn: func(t *testing.T, props *properties.Properties) {
				t.Helper()

				count := 0
				for range props.Iterate() {
					count++
				}
				require.Equal(t, count, 0)
			},
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	tctx := createTestCtx(ctx, t)

	for _, tt := range scenarios {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			t.Cleanup(ctrl.Finish)

			ent, err := tctx.testQueries.CreateEntity(ctx, db.CreateEntityParams{
				EntityType: entities.EntityTypeToDB(minderv1.Entity_ENTITY_REPOSITORIES),
				Name:       rand.RandomName(seed),
				ProjectID:  tctx.dbProj.ID,
				ProviderID: tctx.ghAppProvider.ID,
			})

			require.NoError(t, err)
			propSvc := NewPropertiesService(tctx.testQueries)

			props := properties.NewProperties(tt.props)

			err = tctx.testQueries.WithTransactionErr(func(qtx db.ExtendQuerier) error {
				return propSvc.ReplaceAllProperties(ctx, ent.ID, props,
					CallBuilder().WithStoreOrTransaction(qtx))
			})
			require.NoError(t, err)

			dbProps, err := tctx.testQueries.GetAllPropertiesForEntity(ctx, ent.ID)
			require.NoError(t, err)

			updatedProps, err := models.DbPropsToModel(dbProps)
			require.NoError(t, err)
			tt.checkFn(t, updatedProps)
		})
	}
}

func TestPropertiesService_EntityWithPropertiesByUpstreamHint(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	tctx := createTestCtx(ctx, t)

	scenarios := []struct {
		name          string
		entType       minderv1.Entity
		byPropMap     map[string]any
		upstreamID    string
		hint          ByUpstreamHint
		dbSetup       func(t *testing.T, store db.Store)
		expectedError error
		checkResult   func(t *testing.T, result *models.EntityWithProperties)
	}{
		{
			name:      "Entity not found",
			entType:   minderv1.Entity_ENTITY_REPOSITORIES,
			byPropMap: map[string]any{properties.PropertyUpstreamID: "456"},
			hint: ByUpstreamHint{
				ProviderImplements: db.NullProviderType{
					ProviderType: db.ProviderTypeGithub,
					Valid:        true,
				},
			},
			expectedError: ErrEntityNotFound,
		},
		{
			name:      "Multiple entities returned by ID with provider hint",
			entType:   minderv1.Entity_ENTITY_REPOSITORIES,
			byPropMap: map[string]any{properties.PropertyUpstreamID: "789"},
			hint: ByUpstreamHint{
				ProviderImplements: db.NullProviderType{
					ProviderType: db.ProviderTypeGithub,
					Valid:        true,
				},
			},
			dbSetup: func(t *testing.T, store db.Store) {
				t.Helper()
				for i := range 2 {
					ent, err := store.CreateEntity(ctx, db.CreateEntityParams{
						EntityType: entities.EntityTypeToDB(minderv1.Entity_ENTITY_REPOSITORIES),
						Name:       fmt.Sprintf("test-repo-%d", i),
						ProjectID:  tctx.dbProj.ID,
						ProviderID: tctx.ghAppProvider.ID,
					})
					require.NoError(t, err)

					propMap := map[string]any{
						properties.PropertyUpstreamID: "789",
						properties.PropertyName:       fmt.Sprintf("test-repo-%d", i),
					}
					insertPropertiesFromMap(ctx, t, store, ent.ID, propMap)
				}
			},
			expectedError: ErrEntityNotFound,
		},
		{
			name:    "Multiple pull requests with the same ID matched by name",
			entType: minderv1.Entity_ENTITY_PULL_REQUESTS,
			byPropMap: map[string]any{
				properties.PropertyUpstreamID: "1",
				properties.PropertyName:       "test-repo-2-with-pr/1",
			},
			hint: ByUpstreamHint{
				ProviderImplements: db.NullProviderType{
					ProviderType: db.ProviderTypeGithub,
					Valid:        true,
				},
			},
			dbSetup: func(t *testing.T, store db.Store) {
				t.Helper()

				repo1, err := store.CreateEntity(ctx, db.CreateEntityParams{
					EntityType: entities.EntityTypeToDB(minderv1.Entity_ENTITY_REPOSITORIES),
					Name:       "test-repo-1-with-pr",
					ProjectID:  tctx.dbProj.ID,
					ProviderID: tctx.ghAppProvider.ID,
				})
				require.NoError(t, err)

				repo2, err := store.CreateEntity(ctx, db.CreateEntityParams{
					EntityType: entities.EntityTypeToDB(minderv1.Entity_ENTITY_REPOSITORIES),
					Name:       "test-repo-2-with-pr",
					ProjectID:  tctx.dbProj.ID,
					ProviderID: tctx.ghAppProvider.ID,
				})
				require.NoError(t, err)

				repo1Pr, err := store.CreateEntity(ctx, db.CreateEntityParams{
					EntityType: entities.EntityTypeToDB(minderv1.Entity_ENTITY_PULL_REQUESTS),
					Name:       "test-repo-1-with-pr/1",
					ProjectID:  tctx.dbProj.ID,
					ProviderID: tctx.ghAppProvider.ID,
					OriginatedFrom: uuid.NullUUID{
						UUID: repo1.ID,
					},
				})
				require.NoError(t, err)

				insertPropertiesFromMap(ctx, t, store,
					repo1Pr.ID,
					map[string]any{
						properties.PropertyUpstreamID: "1",
						properties.PropertyName:       "test-repo-1-with-pr/1",
					},
				)

				repo2Pr, err := store.CreateEntity(ctx, db.CreateEntityParams{
					EntityType: entities.EntityTypeToDB(minderv1.Entity_ENTITY_PULL_REQUESTS),
					Name:       "test-repo-2-with-pr/1",
					ProjectID:  tctx.dbProj.ID,
					ProviderID: tctx.ghAppProvider.ID,
					OriginatedFrom: uuid.NullUUID{
						UUID: repo2.ID,
					},
				})
				require.NoError(t, err)

				insertPropertiesFromMap(ctx, t, store,
					repo2Pr.ID,
					map[string]any{
						properties.PropertyUpstreamID: "1",
						properties.PropertyName:       "test-repo-2-with-pr/1",
					},
				)
			},
			checkResult: func(t *testing.T, result *models.EntityWithProperties) {
				t.Helper()
				require.NotNil(t, result)
				require.Equal(t, "test-repo-2-with-pr/1", result.Entity.Name)
				require.Equal(t, "1", result.Properties.GetProperty(properties.PropertyUpstreamID).GetString())
				require.Equal(t, tctx.ghAppProvider.ID, result.Entity.ProviderID)
			},
		},
		{
			name:      "One of multiple entities matched by provider hint",
			entType:   minderv1.Entity_ENTITY_REPOSITORIES,
			byPropMap: map[string]any{properties.PropertyUpstreamID: "890"},
			hint: ByUpstreamHint{
				ProviderImplements: db.NullProviderType{
					ProviderType: db.ProviderTypeGithub,
					Valid:        true,
				},
			},
			dbSetup: func(t *testing.T, store db.Store) {
				t.Helper()
				providerIDs := []uuid.UUID{tctx.ghAppProvider.ID, tctx.dockerHubProvider.ID}
				for i, providerID := range providerIDs {
					ent, err := store.CreateEntity(ctx, db.CreateEntityParams{
						EntityType: entities.EntityTypeToDB(minderv1.Entity_ENTITY_REPOSITORIES),
						Name:       fmt.Sprintf("test-repo-implements-hint-%d", i),
						ProjectID:  tctx.dbProj.ID,
						ProviderID: providerID,
					})
					require.NoError(t, err)

					propMap := map[string]any{
						properties.PropertyUpstreamID: "890",
						properties.PropertyName:       fmt.Sprintf("test-repo-implements-hint-%d", i),
					}
					insertPropertiesFromMap(ctx, t, store, ent.ID, propMap)
				}
			},
			checkResult: func(t *testing.T, result *models.EntityWithProperties) {
				t.Helper()
				require.NotNil(t, result)
				require.Equal(t, "test-repo-implements-hint-0", result.Entity.Name)
				require.Equal(t, "890", result.Properties.GetProperty(properties.PropertyUpstreamID).GetString())
				require.Equal(t, tctx.ghAppProvider.ID, result.Entity.ProviderID)
			},
		},
		{
			name:      "Searching entity with provider hint for a nonexistent provider",
			entType:   minderv1.Entity_ENTITY_REPOSITORIES,
			byPropMap: map[string]any{properties.PropertyUpstreamID: "891"},
			hint: ByUpstreamHint{
				ProviderImplements: db.NullProviderType{
					ProviderType: db.ProviderTypeRest,
					Valid:        true,
				},
			},
			dbSetup: func(t *testing.T, store db.Store) {
				t.Helper()
				providerIDs := []uuid.UUID{tctx.ghAppProvider.ID, tctx.dockerHubProvider.ID}
				for i, providerID := range providerIDs {
					ent, err := store.CreateEntity(ctx, db.CreateEntityParams{
						EntityType: entities.EntityTypeToDB(minderv1.Entity_ENTITY_REPOSITORIES),
						Name:       fmt.Sprintf("test-repo-implements-hint-nomatch-%d", i),
						ProjectID:  tctx.dbProj.ID,
						ProviderID: providerID,
					})
					require.NoError(t, err)

					propMap := map[string]any{
						properties.PropertyUpstreamID: "891",
						properties.PropertyName:       fmt.Sprintf("test-repo-implements-hint-nomatch-%d", i),
					}
					insertPropertiesFromMap(ctx, t, store, ent.ID, propMap)
				}
			},
			expectedError: ErrEntityNotFound,
		},
	}

	for _, tt := range scenarios {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if tt.dbSetup != nil {
				tt.dbSetup(t, tctx.testQueries)
			}

			propSvc := NewPropertiesService(tctx.testQueries)

			byProps := properties.NewProperties(tt.byPropMap)

			result, err := propSvc.EntityWithPropertiesByUpstreamHint(ctx, tt.entType, byProps, tt.hint, nil)

			if tt.expectedError != nil {
				require.Error(t, err)
				require.ErrorIs(t, err, tt.expectedError)
			} else {
				require.NoError(t, err)
				tt.checkResult(t, result)
			}
		})
	}
}

func TestPropertiesService_RetrieveAllProperties(t *testing.T) {
	t.Parallel()

	seed := time.Now().UnixNano()

	scenarios := []struct {
		name        string
		dbSetup     func(t *testing.T, store db.Store, params fetchParams)
		githubSetup func(t *testing.T, params fetchParams) githubMockBuilder
		params      fetchParams
		lookupProps map[string]any
		expectErr   string
		checkResult func(t *testing.T, props *properties.Properties)
		opts        []propertiesServiceOption
	}{
		{
			name: "No cache, fetch from provider",
			dbSetup: func(_ *testing.T, _ db.Store, _ fetchParams) {
			},
			githubSetup: func(t *testing.T, params fetchParams) githubMockBuilder {
				t.Helper()

				propMap := map[string]any{
					properties.RepoPropertyIsPrivate: true,
					ghprop.RepoPropertyId:            int64(123),
				}
				return newGithubMock(
					withUpstreamRepoProperties(propMap, params.entType),
				)
			},
			params: fetchParams{
				entType: minderv1.Entity_ENTITY_REPOSITORIES,
				entName: rand.RandomName(seed),
			},
			lookupProps: map[string]any{
				properties.PropertyUpstreamID: "123",
				properties.PropertyName:       rand.RandomName(seed),
			},
			checkResult: func(t *testing.T, props *properties.Properties) {
				t.Helper()

				require.Equal(t, props.GetProperty(properties.RepoPropertyIsPrivate).GetBool(), true)
				require.Equal(t, props.GetProperty(ghprop.RepoPropertyId).GetInt64(), int64(123))
			},
		},
		{
			name: "Cache miss, fetch from provider",
			dbSetup: func(t *testing.T, store db.Store, params fetchParams) {
				t.Helper()

				ent, err := store.CreateEntity(context.TODO(), db.CreateEntityParams{
					EntityType: entities.EntityTypeToDB(params.entType),
					Name:       params.entName,
					ProjectID:  params.projectID,
					ProviderID: params.providerID,
				})
				require.NoError(t, err)

				// these are different than the returned properties in github setup which we also
				// check for
				oldPropMap := map[string]any{
					properties.RepoPropertyIsPrivate: true,
					ghprop.RepoPropertyId:            int64(1234),
				}
				insertPropertiesFromMap(context.TODO(), t, store, ent.ID, oldPropMap)
			},
			githubSetup: func(t *testing.T, params fetchParams) githubMockBuilder {
				t.Helper()

				propMap := map[string]any{
					properties.RepoPropertyIsPrivate: true,
					ghprop.RepoPropertyId:            int64(123),
				}
				return newGithubMock(
					withUpstreamRepoProperties(propMap, params.entType),
				)
			},
			params: fetchParams{
				entType: minderv1.Entity_ENTITY_REPOSITORIES,
				entName: rand.RandomName(seed),
			},
			lookupProps: map[string]any{
				properties.PropertyName: rand.RandomName(seed),
			},
			checkResult: func(t *testing.T, props *properties.Properties) {
				t.Helper()

				require.Equal(t, props.GetProperty(properties.RepoPropertyIsPrivate).GetBool(), true)
				require.Equal(t, props.GetProperty(ghprop.RepoPropertyId).GetInt64(), int64(123))
			},
			opts: []propertiesServiceOption{
				WithEntityTimeout(bypassCacheTimeout),
			},
		},
		{
			name: "Cache hit by name, fetch from cache",
			dbSetup: func(t *testing.T, store db.Store, params fetchParams) {
				t.Helper()

				ent, err := store.CreateEntity(context.TODO(), db.CreateEntityParams{
					EntityType: entities.EntityTypeToDB(params.entType),
					Name:       params.entName,
					ProjectID:  params.projectID,
					ProviderID: params.providerID,
				})
				require.NoError(t, err)

				propMap := map[string]any{
					properties.RepoPropertyIsPrivate: true,
					ghprop.RepoPropertyId:            int64(123),
				}
				props := properties.NewProperties(propMap)
				insertProperties(context.TODO(), t, store, ent.ID, props)
			},
			githubSetup: func(t *testing.T, _ fetchParams) githubMockBuilder {
				t.Helper()

				return newGithubMock()
			},
			params: fetchParams{
				entType: minderv1.Entity_ENTITY_REPOSITORIES,
				entName: "testorg/testrepo",
			},
			lookupProps: map[string]any{
				properties.PropertyName: "testorg/testrepo",
			},
			checkResult: func(t *testing.T, props *properties.Properties) {
				t.Helper()

				require.Equal(t, props.GetProperty(properties.RepoPropertyIsPrivate).GetBool(), true)
				require.Equal(t, props.GetProperty(ghprop.RepoPropertyId).GetInt64(), int64(123))
			},
		},
		{
			name: "Cache hit by upstream ID, fetch from cache",
			dbSetup: func(t *testing.T, store db.Store, params fetchParams) {
				t.Helper()

				ent, err := store.CreateEntity(context.TODO(), db.CreateEntityParams{
					EntityType: entities.EntityTypeToDB(params.entType),
					Name:       params.entName,
					ProjectID:  params.projectID,
					ProviderID: params.providerID,
				})
				require.NoError(t, err)

				propMap := map[string]any{
					properties.PropertyUpstreamID:    "456",
					properties.RepoPropertyIsPrivate: true,
					ghprop.RepoPropertyId:            int64(456),
				}
				props := properties.NewProperties(propMap)
				insertProperties(context.TODO(), t, store, ent.ID, props)
			},
			githubSetup: func(t *testing.T, _ fetchParams) githubMockBuilder {
				t.Helper()

				return newGithubMock()
			},
			params: fetchParams{
				entType: minderv1.Entity_ENTITY_REPOSITORIES,
				entName: "testorg/testrepo2",
			},
			lookupProps: map[string]any{
				// no name here, we're just looking up by upstream ID
				properties.PropertyUpstreamID: "456",
			},
			checkResult: func(t *testing.T, props *properties.Properties) {
				t.Helper()

				require.Equal(t, props.GetProperty(properties.RepoPropertyIsPrivate).GetBool(), true)
				require.Equal(t, props.GetProperty(ghprop.RepoPropertyId).GetInt64(), int64(456))
			},
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	tctx := createTestCtx(ctx, t)

	for _, tt := range scenarios {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			t.Cleanup(ctrl.Finish)

			tt.params.providerID = tctx.ghAppProvider.ID
			tt.params.projectID = tctx.dbProj.ID

			githubSetup := tt.githubSetup(t, tt.params)
			githubMock := githubSetup(ctrl)

			tt.dbSetup(t, tctx.testQueries, tt.params)

			propSvc := NewPropertiesService(tctx.testQueries, tt.opts...)

			getByProps := properties.NewProperties(tt.lookupProps)

			gotProps, err := propSvc.RetrieveAllProperties(
				ctx, githubMock, tctx.dbProj.ID, tctx.ghAppProvider.ID, getByProps, tt.params.entType,
				ReadBuilder().WithStoreOrTransaction(tctx.testQueries))

			if tt.expectErr != "" {
				require.Contains(t, err.Error(), tt.expectErr)
				return
			}

			require.NoError(t, err)
			tt.checkResult(t, gotProps)
		})
	}
}

func TestPropertiesService_EntityWithProperties(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	scenarios := []struct {
		name           string
		entityID       uuid.UUID
		entName        string
		dbEntBuilder   func(id uuid.UUID, entName string) db.EntityInstance
		dbPropsBuilder func(id uuid.UUID) []db.Property
		checkProps     func(t *testing.T, props *properties.Properties)
	}{
		{
			name:     "Entity with properties",
			entityID: uuid.New(),
			entName:  "myorg/the-props-are-different",
			dbEntBuilder: func(id uuid.UUID, entName string) db.EntityInstance {
				return db.EntityInstance{
					ID:   id,
					Name: entName,
				}
			},
			dbPropsBuilder: func(id uuid.UUID) []db.Property {
				return []db.Property{
					{
						EntityID: id,
						Key:      "name",
						Value:    []byte(`{"value": "myorg/bad-go", "version": "v1"}`),
					},
					{
						EntityID: id,
						Key:      "is_private",
						Value:    []byte(`{"value": false, "version": "v1"}`),
					},
				}
			},
			checkProps: func(t *testing.T, props *properties.Properties) {
				t.Helper()

				require.Equal(t, props.GetProperty("name").GetString(), "myorg/bad-go")
				require.Equal(t, props.GetProperty("is_private").GetBool(), false)
			},
		},
		{
			name:     "Entity without properties",
			entityID: uuid.New(),
			entName:  "myorg/noprops",
			dbEntBuilder: func(id uuid.UUID, entName string) db.EntityInstance {
				return db.EntityInstance{
					ID:   id,
					Name: entName,
				}
			},
			dbPropsBuilder: func(_ uuid.UUID) []db.Property {
				return []db.Property{}
			},
			checkProps: func(t *testing.T, props *properties.Properties) {
				t.Helper()

				require.Equal(t, props.GetProperty("name").GetString(), "myorg/noprops")
			},
		},
	}

	for _, tt := range scenarios {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			t.Cleanup(ctrl.Finish)

			mockDB := mockdb.NewMockStore(ctrl)

			mockDB.EXPECT().
				GetEntityByID(ctx, tt.entityID).
				Return(tt.dbEntBuilder(tt.entityID, tt.entName), nil)
			mockDB.EXPECT().
				GetAllPropertiesForEntity(ctx, tt.entityID).
				Return(tt.dbPropsBuilder(tt.entityID), nil)

			ps := NewPropertiesService(mockDB)
			result, err := ps.EntityWithPropertiesByID(ctx, tt.entityID, nil)
			require.NoError(t, err)
			require.NotNil(t, result)
			require.Equal(t, result.Entity.ID, tt.entityID)
			require.Equal(t, result.Entity.Name, tt.entName)
			tt.checkProps(t, result.Properties)
		})
	}
}

func TestPropertiesService_EntityWithProperties_WithCache(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	t.Run("Test caching", func(t *testing.T) {
		t.Parallel()

		mockDB := mockdb.NewMockStore(ctrl)

		entityID := uuid.New()
		entityName := "myorg/bad-go"

		entityRet := db.EntityInstance{
			ID:   entityID,
			Name: entityName,
		}
		propertyRet := []db.Property{
			{
				EntityID: entityID,
				Key:      "name",
				Value:    []byte(`{"value": "myorg/bad-go", "version": "v1"}`),
			},
			{
				EntityID: entityID,
				Key:      "is_private",
				Value:    []byte(`{"value": false, "version": "v1"}`),
			},
		}

		// we verify that the entity is only fetched once even though we call the service twice
		mockDB.EXPECT().
			GetEntityByID(ctx, entityID).
			Return(entityRet, nil).
			Times(1)
		mockDB.EXPECT().
			GetAllPropertiesForEntity(ctx, entityID).
			Return(propertyRet, nil).
			Times(1)

		ps := NewPropertiesService(mockDB)
		cps, err := WithEntityCache(ps, 100)
		require.NoError(t, err)

		t.Log("First call, no cache")
		result, err := cps.EntityWithPropertiesByID(ctx, entityID, nil)
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, result.Entity.ID, entityID)
		require.Equal(t, result.Entity.Name, entityName)
		require.Equal(t, result.Properties.GetProperty("name").GetString(), "myorg/bad-go")
		require.Equal(t, result.Properties.GetProperty("is_private").GetBool(), false)

		t.Log("Second call, cache hit")
		result, err = cps.EntityWithPropertiesByID(ctx, entityID, nil)
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, result.Entity.ID, entityID)
		require.Equal(t, result.Entity.Name, entityName)
		require.Equal(t, result.Properties.GetProperty("name").GetString(), "myorg/bad-go")
		require.Equal(t, result.Properties.GetProperty("is_private").GetBool(), false)
	})

	t.Run("Errors are propagated", func(t *testing.T) {
		t.Parallel()

		mockDB := mockdb.NewMockStore(ctrl)

		entityID := uuid.New()

		mockDB.EXPECT().
			GetEntityByID(ctx, entityID).
			Return(db.EntityInstance{}, ErrEntityNotFound).
			Times(1)

		ps := NewPropertiesService(mockDB)
		cps, err := WithEntityCache(ps, 100)
		require.NoError(t, err)

		result, err := cps.EntityWithPropertiesByID(ctx, entityID, nil)
		require.ErrorIs(t, err, ErrEntityNotFound)
		require.Nil(t, result)
	})

	t.Run("PropertyService is required", func(t *testing.T) {
		t.Parallel()

		_, err := WithEntityCache(nil, 100)
		require.Error(t, err)
	})
}

func TestPropertiesService_MultiPropertyWrites_EnsureTransaction(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	entityID := uuid.New()
	props := properties.NewProperties(map[string]any{
		"name":       "repo-1",
		"is_private": true,
	})

	scenarios := []struct {
		name                  string
		invoke                func(PropertiesService, context.Context, uuid.UUID, *properties.Properties, *CallOptions) error
		expectDeleteBeforePut bool
	}{
		{
			name: "replace all properties",
			invoke: func(ps PropertiesService, ctx context.Context, entityID uuid.UUID,
				props *properties.Properties, opts *CallOptions,
			) error {
				return ps.ReplaceAllProperties(ctx, entityID, props, opts)
			},
			expectDeleteBeforePut: true,
		},
		{
			name: "save all properties",
			invoke: func(ps PropertiesService, ctx context.Context, entityID uuid.UUID,
				props *properties.Properties, opts *CallOptions,
			) error {
				return ps.SaveAllProperties(ctx, entityID, props, opts)
			},
		},
	}

	for _, tt := range scenarios {
		tt := tt

		t.Run(tt.name+" starts a transaction when using store directly", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			t.Cleanup(ctrl.Finish)

			mockStore := mockdb.NewMockStore(ctrl)
			mockTxQuerier := mockdb.NewMockStore(ctrl)

			mockStore.EXPECT().
				WithTransactionErr(gomock.Any()).
				DoAndReturn(func(fn func(db.ExtendQuerier) error) error {
					return fn(mockTxQuerier)
				})
			if tt.expectDeleteBeforePut {
				mockTxQuerier.EXPECT().
					DeleteAllPropertiesForEntity(ctx, entityID).
					Return(nil)
			}
			mockTxQuerier.EXPECT().
				UpsertPropertyValueV1(ctx, gomock.Any()).
				Return(db.Property{}, nil).
				Times(2)

			ps := NewPropertiesService(mockStore)
			err := tt.invoke(ps, ctx, entityID, props, nil)
			require.NoError(t, err)
		})

		t.Run(tt.name+" reuses existing transaction querier", func(t *testing.T) {
			t.Parallel()

			tctx := createTestCtx(ctx, t)
			ent, err := tctx.testQueries.CreateEntity(ctx, db.CreateEntityParams{
				EntityType: entities.EntityTypeToDB(minderv1.Entity_ENTITY_REPOSITORIES),
				Name:       rand.RandomName(time.Now().UnixNano()),
				ProjectID:  tctx.dbProj.ID,
				ProviderID: tctx.ghAppProvider.ID,
			})
			require.NoError(t, err)

			tx, err := tctx.testQueries.BeginTransaction()
			require.NoError(t, err)
			t.Cleanup(func() {
				_ = tx.Rollback()
			})
			txQuerier := tctx.testQueries.GetQuerierWithTransaction(tx)

			ps := NewPropertiesService(tctx.testQueries)
			err = tt.invoke(ps, ctx, ent.ID, props,
				CallBuilder().WithStoreOrTransaction(txQuerier))
			require.NoError(t, err)

			stored, err := txQuerier.GetAllPropertiesForEntity(ctx, ent.ID)
			require.NoError(t, err)
			require.Len(t, stored, 2)
		})

		t.Run(tt.name+" returns transaction wrapper errors", func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			t.Cleanup(ctrl.Finish)

			mockStore := mockdb.NewMockStore(ctrl)
			expectedErr := errors.New("begin transaction failed")

			mockStore.EXPECT().
				WithTransactionErr(gomock.Any()).
				Return(expectedErr)

			ps := NewPropertiesService(mockStore)
			err := tt.invoke(ps, ctx, entityID, props, nil)
			require.ErrorIs(t, err, expectedErr)
		})
	}

	t.Run("replace all properties rolls back delete when an insert fails mid-replacement", func(t *testing.T) {
		t.Parallel()

		tctx := createTestCtx(ctx, t)
		ent, err := tctx.testQueries.CreateEntity(ctx, db.CreateEntityParams{
			EntityType: entities.EntityTypeToDB(minderv1.Entity_ENTITY_REPOSITORIES),
			Name:       rand.RandomName(time.Now().UnixNano()),
			ProjectID:  tctx.dbProj.ID,
			ProviderID: tctx.ghAppProvider.ID,
		})
		require.NoError(t, err)

		originalProps := map[string]any{
			"name":       "original-repo",
			"is_private": false,
		}
		insertPropertiesFromMap(ctx, t, tctx.testQueries, ent.ID, originalProps)

		ps := NewPropertiesService(&failOnNthUpsertStore{
			Store:      tctx.testQueries,
			failOnCall: 2,
			err:        errors.New("forced upsert failure"),
		})

		err = ps.ReplaceAllProperties(ctx, ent.ID, props, nil)
		require.ErrorContains(t, err, "forced upsert failure")

		stored, err := tctx.testQueries.GetAllPropertiesForEntity(ctx, ent.ID)
		require.NoError(t, err)

		restoredProps, err := models.DbPropsToModel(stored)
		require.NoError(t, err)
		require.Equal(t, "original-repo", restoredProps.GetProperty("name").GetString())
		require.False(t, restoredProps.GetProperty("is_private").GetBool())
	})
}

func TestPropertiesService_PropertiesFromJSON(t *testing.T) {
	t.Parallel()

	scenarios := []struct {
		name        string
		entity      db.EntityInstance
		input       json.RawMessage
		wantErr     error
		checkResult func(t *testing.T, result *models.EntityWithProperties)
	}{
		{
			name:   "happy path - all v1 wrappers",
			entity: db.EntityInstance{ID: uuid.Nil, Name: "myorg/myrepo"},
			input: json.RawMessage(`{
				"repo_name":  {"version": "v1", "value": "minder"},
				"is_private": {"version": "v1", "value": false}
			}`),
			checkResult: func(t *testing.T, result *models.EntityWithProperties) {
				t.Helper()
				require.Equal(t, "minder", result.Properties.GetProperty("repo_name").GetString())
				require.Equal(t, false, result.Properties.GetProperty("is_private").GetBool())
				require.Equal(t, "myorg/myrepo", result.Entity.Name)
			},
		},
		{
			name:   "bad version - one wrapper is v2",
			entity: db.EntityInstance{ID: uuid.Nil, Name: "myorg/myrepo"},
			input: json.RawMessage(`{
				"repo_name":  {"version": "v1", "value": "minder"},
				"is_private": {"version": "v2", "value": false}
			}`),
			wantErr: db.ErrBadPropVersion,
		},
		{
			name:    "invalid JSON",
			entity:  db.EntityInstance{ID: uuid.Nil, Name: "myorg/myrepo"},
			input:   json.RawMessage(`not-json`),
			wantErr: errors.New("error unmarshaling properties"),
		},
		{
			name:   "empty object",
			entity: db.EntityInstance{ID: uuid.Nil, Name: "myorg/myrepo"},
			input:  json.RawMessage(`{}`),
			checkResult: func(t *testing.T, result *models.EntityWithProperties) {
				t.Helper()
				count := 0
				for range result.Properties.Iterate() {
					count++
				}
				require.Equal(t, 0, count)
			},
		},
	}

	for _, tt := range scenarios {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			t.Cleanup(ctrl.Finish)

			ps := NewPropertiesService(mockdb.NewMockStore(ctrl))
			result, err := ps.PropertiesFromJSON(tt.entity, tt.input, nil)

			if tt.wantErr != nil {
				require.Error(t, err)
				require.ErrorContains(t, err, tt.wantErr.Error())
				require.Nil(t, result)
			} else {
				require.NoError(t, err)
				require.NotNil(t, result)
				if tt.checkResult != nil {
					tt.checkResult(t, result)
				}
			}
		})
	}
}

func TestPropertiesService_RetrieveAllProperties_UpstreamErrors(t *testing.T) {
	t.Parallel()

	upstreamOtherErr := errors.New("upstream 429")

	tests := []struct {
		name           string
		providerErr    error
		wantSvcErr     bool
		wantGone       bool
		wantProvNotFnd bool
		wantOtherErr   error
	}{
		{
			name:           "wrapped ErrEntityGone preserves gone and not-found signals",
			providerErr:    fmt.Errorf("artifact not found: %w", provifv1.ErrEntityGone),
			wantSvcErr:     true,
			wantGone:       true,
			wantProvNotFnd: true,
		},
		{
			name:           "plain ErrEntityNotFound maps to service ErrEntityNotFound without gone",
			providerErr:    provifv1.ErrEntityNotFound,
			wantSvcErr:     true,
			wantGone:       false,
			wantProvNotFnd: false,
		},
		{
			name:         "non-opt-in upstream error passes through unchanged",
			providerErr:  upstreamOtherErr,
			wantOtherErr: upstreamOtherErr,
		},
	}

	for _, tt := range tests {
		t.Run("RetrieveAllProperties/"+tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			mockStore := mockdb.NewMockStore(ctrl)
			mockProv := mockv1.NewMockProvider(ctrl)

			lookupProps := properties.NewProperties(map[string]any{})
			mockProv.EXPECT().
				FetchAllProperties(gomock.Any(), lookupProps, minderv1.Entity_ENTITY_ARTIFACTS, gomock.Nil()).
				Return(nil, tt.providerErr)

			ps := NewPropertiesService(mockStore)
			got, err := ps.RetrieveAllProperties(
				context.Background(), mockProv, uuid.New(), uuid.New(),
				lookupProps, minderv1.Entity_ENTITY_ARTIFACTS, nil,
			)

			require.Nil(t, got)
			require.Error(t, err)
			if tt.wantSvcErr {
				require.ErrorIs(t, err, ErrEntityNotFound)
			} else {
				require.NotErrorIs(t, err, ErrEntityNotFound)
			}
			if tt.wantGone {
				require.ErrorIs(t, err, provifv1.ErrEntityGone)
			} else {
				require.NotErrorIs(t, err, provifv1.ErrEntityGone)
			}
			if tt.wantProvNotFnd {
				require.ErrorIs(t, err, provifv1.ErrEntityNotFound)
			} else {
				require.NotErrorIs(t, err, provifv1.ErrEntityNotFound)
			}
			if tt.wantOtherErr != nil {
				require.ErrorIs(t, err, tt.wantOtherErr)
			}
		})

		t.Run("RetrieveAllPropertiesForEntity/"+tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			mockStore := mockdb.NewMockStore(ctrl)
			mockProvMgr := mock_manager.NewMockProviderManager(ctrl)
			mockProv := mockv1.NewMockProvider(ctrl)

			entID := uuid.New()
			provID := uuid.New()
			ewp := models.NewEntityWithProperties(db.EntityInstance{
				ID:         entID,
				EntityType: db.EntitiesArtifact,
				Name:       "library/alpine:3.20",
				ProviderID: provID,
				ProjectID:  uuid.New(),
			}, properties.NewProperties(map[string]any{properties.PropertyName: "library/alpine:3.20"}))

			mockProvMgr.EXPECT().
				InstantiateFromID(gomock.Any(), provID).
				Return(mockProv, nil)
			mockStore.EXPECT().
				GetAllPropertiesForEntity(gomock.Any(), entID).
				Return(nil, sql.ErrNoRows)
			mockProv.EXPECT().
				FetchAllProperties(gomock.Any(), ewp.Properties, minderv1.Entity_ENTITY_ARTIFACTS, gomock.Nil()).
				Return(nil, tt.providerErr)

			ps := NewPropertiesService(mockStore)
			err := ps.RetrieveAllPropertiesForEntity(context.Background(), ewp, mockProvMgr, nil)

			require.Error(t, err)
			if tt.wantSvcErr {
				require.ErrorIs(t, err, ErrEntityNotFound)
			} else {
				require.NotErrorIs(t, err, ErrEntityNotFound)
			}
			if tt.wantGone {
				require.ErrorIs(t, err, provifv1.ErrEntityGone)
			} else {
				require.NotErrorIs(t, err, provifv1.ErrEntityGone)
			}
			if tt.wantProvNotFnd {
				require.ErrorIs(t, err, provifv1.ErrEntityNotFound)
			} else {
				require.NotErrorIs(t, err, provifv1.ErrEntityNotFound)
			}
			if tt.wantOtherErr != nil {
				require.ErrorIs(t, err, tt.wantOtherErr)
			}
		})
	}
}
