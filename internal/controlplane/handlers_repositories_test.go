// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package controlplane

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/testing/protocmp"
	"google.golang.org/protobuf/types/known/structpb"

	mockdb "github.com/mindersec/minder/database/mock"
	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/engine/engcontext"
	"github.com/mindersec/minder/internal/entities/models"
	propService "github.com/mindersec/minder/internal/entities/properties/service"
	"github.com/mindersec/minder/internal/providers"
	ghprovider "github.com/mindersec/minder/internal/providers/github/clients"
	mockgh "github.com/mindersec/minder/internal/providers/github/mock"
	ghprops "github.com/mindersec/minder/internal/providers/github/properties"
	"github.com/mindersec/minder/internal/providers/manager"
	mockmanager "github.com/mindersec/minder/internal/providers/manager/mock"
	reposvc "github.com/mindersec/minder/internal/repositories"
	mockrepo "github.com/mindersec/minder/internal/repositories/mock"
	rf "github.com/mindersec/minder/internal/repositories/mock/fixtures"
	"github.com/mindersec/minder/internal/util"
	"github.com/mindersec/minder/internal/util/cursor"
	"github.com/mindersec/minder/internal/util/ptr"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/config/server"
	"github.com/mindersec/minder/pkg/entities/properties"
	provinfv1 "github.com/mindersec/minder/pkg/providers/v1"
)

func TestServer_RegisterRepository(t *testing.T) {
	t.Parallel()

	scenarios := []struct {
		Name             string
		RepoOwner        string
		RepoName         string
		RepoServiceSetup repoMockBuilder
		ProviderFails    bool
		ExpectedError    string
	}{
		{
			Name:          "Repo creation fails when provider cannot be found",
			RepoOwner:     repoOwner,
			RepoName:      repoName,
			ProviderFails: true,
			ExpectedError: "cannot get provider",
		},
		{
			Name:          "Repo creation fails when repo name is missing",
			RepoOwner:     repoOwner,
			RepoName:      "",
			ExpectedError: "missing repository name",
		},
		{
			Name:      "Repo creation fails when repo does not exist in Github",
			RepoOwner: repoOwner,
			RepoName:  repoName,
			RepoServiceSetup: rf.NewRepoService(
				rf.WithFailedCreate(
					errDefault,
					projectID,
				)),
			ExpectedError: errDefault.Error(),
		},
		{
			Name:      "Repo creation fails repo is private, and private repos are not allowed",
			RepoOwner: repoOwner,
			RepoName:  repoName,
			RepoServiceSetup: rf.NewRepoService(rf.WithFailedCreate(
				reposvc.ErrPrivateRepoForbidden,
				projectID,
			)),
			ExpectedError: "private repositories are not allowed in this project",
		},
		{
			Name:      "Repo creation fails repo is archived, and archived repos are not allowed",
			RepoOwner: repoOwner,
			RepoName:  repoName,
			RepoServiceSetup: rf.NewRepoService(rf.WithFailedCreate(
				reposvc.ErrArchivedRepoForbidden,
				projectID,
			)),
			ExpectedError: "archived repositories cannot be registered",
		},
		{
			Name:      "Repo creation on unexpected error",
			RepoOwner: repoOwner,
			RepoName:  repoName,
			RepoServiceSetup: rf.NewRepoService(rf.WithFailedCreate(
				errDefault,
				projectID,
			)),
			ExpectedError: errDefault.Error(),
		},
		{
			Name:      "Repo creation is successful",
			RepoOwner: repoOwner,
			RepoName:  repoName,
			RepoServiceSetup: rf.NewRepoService(rf.WithSuccessfulCreate(
				projectID,
				creationResult,
			)),
		},
	}

	for _, scenario := range scenarios {
		t.Run(scenario.Name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			ctx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
				Provider: engcontext.Provider{Name: ghprovider.Github},
				Project:  engcontext.Project{ID: projectID},
			})

			server := createServer(
				ctrl,
				scenario.RepoServiceSetup,
				scenario.ProviderFails,
				nil,
			)

			req := &pb.RegisterRepositoryRequest{
				Repository: &pb.UpstreamRepositoryRef{
					Owner: scenario.RepoOwner,
					Name:  scenario.RepoName,
				},
			}
			res, err := server.RegisterRepository(ctx, req)
			if scenario.ExpectedError == "" {
				expectation := &pb.RegisterRepositoryResponse{
					Result: &pb.RegisterRepoResult{
						Repository: creationResult,
						Status: &pb.RegisterRepoResult_Status{
							Success: true,
						},
					},
				}
				require.NoError(t, err)
				require.Equal(t, res, expectation)
			} else {
				require.Nil(t, res)
				require.Contains(t, err.Error(), scenario.ExpectedError)
			}
		})
	}
}

func TestServer_RegisterRepository_EntityRefProvider(t *testing.T) {
	t.Parallel()

	githubProvider := db.Provider{ID: uuid.New(), Name: "github-app-example"}
	gitlabProvider := db.Provider{ID: uuid.New(), Name: "gitlab-example"}

	scenarios := []struct {
		Name             string
		ProviderName     string
		FoundProviders   []db.Provider
		ExpectedProvider string
		ExpectedCode     codes.Code
		ExpectedMessage  string
	}{
		{
			Name:             "uses the named provider when one is specified",
			ProviderName:     gitlabProvider.Name,
			FoundProviders:   []db.Provider{gitlabProvider},
			ExpectedProvider: gitlabProvider.Name,
		},
		{
			Name:             "infers the provider when only one can list repositories",
			FoundProviders:   []db.Provider{githubProvider},
			ExpectedProvider: githubProvider.Name,
		},
		{
			Name:           "fails when more than one provider can list repositories",
			FoundProviders: []db.Provider{githubProvider, gitlabProvider},
			ExpectedCode:   codes.InvalidArgument,
		},
		{
			Name:            "fails when no provider can list repositories",
			ExpectedCode:    codes.NotFound,
			ExpectedMessage: "provider not found with filters: trait: repo-lister",
		},
		{
			Name:            "fails when the named provider does not exist or cannot list repositories",
			ProviderName:    "no-such-provider",
			ExpectedCode:    codes.NotFound,
			ExpectedMessage: "provider not found with filters: name: no-such-provider, trait: repo-lister",
		},
	}

	for _, scenario := range scenarios {
		t.Run(scenario.Name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)

			store := mockdb.NewMockStore(ctrl)
			store.EXPECT().
				GetParentProjects(gomock.Any(), projectID).
				Return([]uuid.UUID{projectID}, nil)
			store.EXPECT().
				FindProviders(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, arg db.FindProvidersParams) ([]db.Provider, error) {
					// Only providers which can list repositories are
					// considered, whether or not a provider is named.
					require.Equal(t, db.NullProviderType{
						ProviderType: db.ProviderTypeRepoLister, Valid: true,
					}, arg.Trait)
					if scenario.ProviderName == "" {
						require.False(t, arg.Name.Valid)
					} else {
						require.Equal(t, scenario.ProviderName, arg.Name.String)
					}
					return scenario.FoundProviders, nil
				})

			repoSvc := mockrepo.NewMockRepositoryService(ctrl)
			if scenario.ExpectedProvider != "" {
				repoSvc.EXPECT().
					CreateRepository(gomock.Any(), gomock.Any(), projectID, gomock.Any()).
					DoAndReturn(func(_ context.Context, prov *db.Provider, _ uuid.UUID, _ *properties.Properties,
					) (*pb.Repository, error) {
						require.Equal(t, scenario.ExpectedProvider, prov.Name)
						return creationResult, nil
					})
			}

			srv := &Server{
				store:         store,
				repos:         repoSvc,
				providerStore: providers.NewProviderStore(store),
			}

			ctx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
				Provider: engcontext.Provider{Name: scenario.ProviderName},
				Project:  engcontext.Project{ID: projectID},
			})
			req := &pb.RegisterRepositoryRequest{
				Entity: &pb.UpstreamEntityRef{
					Type:       pb.Entity_ENTITY_REPOSITORIES,
					Properties: mustNewPBStruct(map[string]any{properties.PropertyName: repoOwnerAndName}),
				},
			}

			res, err := srv.RegisterRepository(ctx, req)
			if scenario.ExpectedCode != codes.OK {
				require.Nil(t, res)
				require.Equal(t, scenario.ExpectedCode, status.Code(err))
				if scenario.ExpectedMessage != "" {
					require.Contains(t, status.Convert(err).Message(), scenario.ExpectedMessage)
				}
				return
			}
			require.NoError(t, err)
			require.Equal(t, creationResult, res.GetResult().GetRepository())
		})
	}
}

func TestServer_ListRepositories(t *testing.T) {
	t.Parallel()

	scenarios := []struct {
		Name             string
		RepoServiceSetup repoMockBuilder
		ProviderSetup    func(ctrl *gomock.Controller, mgr *mockmanager.MockProviderManager)
		ProviderFails    bool
		ExpectedResults  []*pb.Repository
		ExpectedError    string
	}{
		{
			Name: "List repositories succeeds with multiple results",
			RepoServiceSetup: rf.NewRepoService(
				rf.WithSuccessfulListRepositories(
					simpleDbRepository(repoName, remoteRepoId),
					simpleDbRepository(repoName2, remoteRepoId2),
				),
			),
			ProviderSetup: func(ctrl *gomock.Controller, mgr *mockmanager.MockProviderManager) {
				prov := newGitHub(func(mock githubMock) {
					first := mock.EXPECT().PropertiesToProtoMessage(pb.Entity_ENTITY_REPOSITORIES, gomock.Any()).
						Return(&pb.Repository{
							Name:   repoName,
							RepoId: remoteRepoId,
							Properties: mustNewPBStruct(map[string]any{
								"github/repo_id": map[string]any{
									"minder.internal.type": "int64",
									"value":                strconv.FormatInt(remoteRepoId, 10),
								},
							}),
						}, nil)
					mock.EXPECT().PropertiesToProtoMessage(pb.Entity_ENTITY_REPOSITORIES, gomock.Any()).
						Return(&pb.Repository{
							Name:   repoName2,
							RepoId: remoteRepoId2,
							Properties: mustNewPBStruct(map[string]any{
								"github/repo_id": map[string]any{
									"minder.internal.type": "int64",
									"value":                strconv.FormatInt(remoteRepoId2, 10),
								},
							}),
						}, nil).After(first)

				})(ctrl)
				mgr.EXPECT().InstantiateFromID(gomock.Any(), uuid.Nil).Return(prov, nil).Times(2)
			},
			ExpectedResults: []*pb.Repository{
				{
					Name: repoName,
					Context: &pb.Context{
						Provider: &provider.Name,
						Project:  ptr.Ptr(projectID.String()),
					},
					RepoId: remoteRepoId,
					Properties: mustNewPBStruct(map[string]any{
						"github/repo_id": map[string]any{
							"minder.internal.type": "int64",
							"value":                strconv.FormatInt(remoteRepoId, 10),
						}}),
				},
				{
					Name: repoName2,
					Context: &pb.Context{
						Provider: &provider.Name,
						Project:  ptr.Ptr(projectID.String()),
					},
					RepoId: remoteRepoId2,
					Properties: mustNewPBStruct(map[string]any{
						"github/repo_id": map[string]any{
							"minder.internal.type": "int64",
							"value":                strconv.FormatInt(remoteRepoId2, 10),
						},
					}),
				},
			},
		},
		{
			Name:          "List repositories fails when provider cannot be found",
			ProviderFails: true,
			ExpectedError: "cannot retrieve providers",
		},
		{
			Name: "List repositories succeeds with empty results",
			RepoServiceSetup: rf.NewRepoService(
				rf.WithSuccessfulListRepositories(),
			),
			ExpectedResults: nil,
		},
		{
			Name: "List repositories fails when repo service returns error",
			RepoServiceSetup: rf.NewRepoService(
				rf.WithFailedListRepositories(errDefault),
			),
			ExpectedError: errDefault.Error(),
		},
	}

	for _, scenario := range scenarios {
		t.Run(scenario.Name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			ctx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
				Provider: engcontext.Provider{Name: ghprovider.Github},
				Project:  engcontext.Project{ID: projectID},
			})

			mgr := mockmanager.NewMockProviderManager(ctrl)
			if scenario.ProviderSetup != nil {
				scenario.ProviderSetup(ctrl, mgr)
			}

			server := createServer(
				ctrl,
				scenario.RepoServiceSetup,
				scenario.ProviderFails,
				mgr,
			)

			req := &pb.ListRepositoriesRequest{}
			res, err := server.ListRepositories(ctx, req)
			if scenario.ExpectedError == "" {
				require.NoError(t, err)
				require.NotNil(t, res)
				require.Len(t, res.Results, len(scenario.ExpectedResults))
				require.Empty(t, res.Cursor)

				diff := cmp.Diff(scenario.ExpectedResults, res.Results, protocmp.Transform())
				if diff != "" {
					t.Errorf("repository mismatch (-want +got):\n%s", diff)
				}
			} else {
				require.Nil(t, res)
				require.Contains(t, err.Error(), scenario.ExpectedError)
			}
		})
	}
}

func TestListRemoteRepositoriesPrivateAccess(t *testing.T) {
	t.Parallel()

	mixed := []*pb.Repository{&existingRepo, {Name: "private-one", IsPrivate: true}}
	private := []*pb.Repository{{Name: "private-two", IsPrivate: true}, {Name: "private-three", IsPrivate: true}}
	for _, tc := range []struct {
		name           string
		entitlementErr error
		first, second  []*pb.Repository
		firstErr       error
		wantFiltered   int32
		wantNames      []string
	}{
		{
			name:      "private repositories allowed",
			first:     mixed,
			second:    private,
			wantNames: []string{repoName, "private-one", "private-two", "private-three"},
		},
		{
			name:           "no entitlement but only public repositories",
			entitlementErr: sql.ErrNoRows,
			first:          []*pb.Repository{&existingRepo},
			second:         []*pb.Repository{&existingRepo2},
			wantNames:      []string{repoName, repoName2},
		},
		{
			name:           "private repositories filtered across providers",
			entitlementErr: sql.ErrNoRows,
			first:          mixed,
			second:         private,
			wantFiltered:   3,
			wantNames:      []string{repoName},
		},
		{
			name:           "only private repositories returned by the working provider",
			entitlementErr: sql.ErrNoRows,
			firstErr:       errDefault,
			second:         private,
			wantFiltered:   2,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			ctx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
				Project: engcontext.Project{ID: projectID},
			})
			first, second := newGitHub()(ctrl), newGitHub()(ctrl)
			first.EXPECT().ListAllRepositories(gomock.Any()).Return(tc.first, tc.firstErr)
			second.EXPECT().ListAllRepositories(gomock.Any()).Return(tc.second, nil)
			successfulProviders := 2
			if tc.firstErr != nil {
				successfulProviders--
			}
			mgr := mockmanager.NewMockProviderManager(ctrl)
			mgr.EXPECT().BulkInstantiateByTrait(gomock.Any(), projectID, db.ProviderTypeRepoLister, "").
				Return(map[uuid.UUID]manager.NameProviderTuple{
					uuid.New(): {Name: "first", Provider: first},
					uuid.New(): {Name: "second", Provider: second},
				}, []string{}, nil)
			store := mockdb.NewMockStore(ctrl)
			store.EXPECT().GetFeatureInProject(gomock.Any(), db.GetFeatureInProjectParams{
				ProjectID: projectID, Feature: "private_repositories_enabled",
			}).Return(json.RawMessage{}, tc.entitlementErr).Times(successfulProviders)
			repos := mockrepo.NewMockRepositoryService(ctrl)
			repos.EXPECT().ListRepositories(gomock.Any(), projectID, gomock.Any(), uuid.Nil, reposvc.RepoPageSize).
				Return(nil, uuid.Nil, nil).Times(successfulProviders)
			srv := &Server{store: store, repos: repos, cfg: &server.Config{}, providerManager: mgr}
			srv.cfg.Features.PrivateRepositoriesInfoURL = "https://example.org/access"
			res, err := srv.ListRemoteRepositoriesFromProvider(ctx, &pb.ListRemoteRepositoriesFromProviderRequest{
				Context: &pb.Context{Project: ptr.Ptr(projectID.String())},
			})
			require.NoError(t, err)
			require.Equal(t, tc.wantFiltered, res.FilteredPrivateRepositoryCount)
			require.Equal(t, srv.cfg.Features.PrivateRepositoriesInfoURL, res.PrivateRepositoriesInfoUrl)
			names := make([]string, 0, len(res.Results))
			for _, repo := range res.Results {
				names = append(names, repo.Name)
			}
			require.ElementsMatch(t, tc.wantNames, names)
			require.Len(t, res.Entities, len(tc.wantNames))
		})
	}
}

func TestServer_ListRemoteRepositoriesFromProvider(t *testing.T) {
	t.Parallel()

	scenarios := []struct {
		Name             string
		RepoServiceSetup repoMockBuilder
		GitHubSetup      githubMockBuilder
		ProviderFails    bool
		ExpectedResults  []*UpstreamRepoAndEntityRef
		ExpectedError    string
	}{
		{
			Name:          "List remote repositories fails when all providers error",
			GitHubSetup:   newGitHub(withFailedListAllRepositories(errDefault)),
			ExpectedError: "cannot list repositories for providers: [github]",
		},
		{
			Name:        "List remote repositories succeeds when all providers succeed",
			GitHubSetup: newGitHub(withSuccessfulListAllRepositories),
			RepoServiceSetup: rf.NewRepoService(
				rf.WithSuccessfulListRepositories(
					simpleDbRepository(repoName, remoteRepoId),
				),
			),
			ExpectedResults: []*UpstreamRepoAndEntityRef{
				simpleUpstreamRepositoryRef(repoName, remoteRepoId, true),
				simpleUpstreamRepositoryRef(repoName2, remoteRepoId2, false),
			},
		},
		{
			Name:        "List remote repositories fails when db fails",
			GitHubSetup: newGitHub(withSuccessfulListAllRepositories),
			RepoServiceSetup: rf.NewRepoService(
				rf.WithFailedListRepositories(errors.New("oops")),
			),
			ExpectedError: "cannot list repositories for providers: [github]",
		},
	}

	for _, scenario := range scenarios {
		t.Run(scenario.Name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			ctx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
				Project: engcontext.Project{ID: projectID},
			})

			prov := scenario.GitHubSetup(ctrl)
			mgr := mockmanager.NewMockProviderManager(ctrl)
			mgr.EXPECT().BulkInstantiateByTrait(
				gomock.Any(),
				gomock.Eq(projectID),
				gomock.Eq(db.ProviderTypeRepoLister),
				gomock.Eq(""),
			).Return(map[uuid.UUID]manager.NameProviderTuple{
				provider.ID: {
					Name:     provider.Name,
					Provider: prov,
				},
			}, []string{}, nil)

			server := createServer(
				ctrl,
				scenario.RepoServiceSetup,
				scenario.ProviderFails,
				mgr,
			)

			projectIDStr := projectID.String()
			req := &pb.ListRemoteRepositoriesFromProviderRequest{
				Context: &pb.Context{
					Project: &projectIDStr,
				},
			}
			res, err := server.ListRemoteRepositoriesFromProvider(ctx, req)
			if scenario.ExpectedError == "" {
				expectation := &pb.ListRemoteRepositoriesFromProviderResponse{}
				for _, repo := range scenario.ExpectedResults {
					expectation.Results = append(expectation.Results, repo.Repo)
					expectation.Entities = append(expectation.Entities, repo.Entity)
				}
				require.NoError(t, err)

				require.Len(t, res.Results, len(scenario.ExpectedResults))
				require.Len(t, res.Entities, len(scenario.ExpectedResults))

				require.Equal(t, expectation.Results, res.Results)
				// we can't compare the structs directly because the properties are not guaranteed to be in the same order
				// and the structpb wrapper converts some values as internal representations
				for i := range res.Entities {
					require.Equal(t, expectation.Entities[i].Entity.Type, res.Entities[i].Entity.Type)
					require.Equal(t, expectation.Entities[i].Registered, res.Entities[i].Registered)
				}
			} else {
				require.Nil(t, res)
				require.Contains(t, err.Error(), scenario.ExpectedError)
			}
		})
	}
}

// lump both deletion endpoints together since they are so similar
func TestServer_DeleteRepository(t *testing.T) {
	t.Parallel()

	scenarios := []struct {
		Name             string
		RepoName         string
		RepoID           string
		RepoServiceSetup repoMockBuilder
		ProviderFails    bool
		ExpectedError    string
		ExpectedCode     codes.Code
		// ExpectedNiceStatus is the user-visible error the client sees.
		ExpectedNiceStatus *util.NiceStatus
	}{
		{
			Name:          "delete by name fails when name is malformed",
			RepoName:      "I am not a repo name",
			ExpectedError: "invalid repository name",
		},
		{
			Name:          "delete by ID fails when ID is malformed",
			RepoID:        "I am not a UUID",
			ExpectedError: "invalid repository ID",
		},
		{
			Name:             "deletion fails when repo service returns error",
			RepoName:         repoOwnerAndName,
			RepoServiceSetup: rf.NewRepoService(rf.WithFailedDeleteByName(errDefault)),
			ExpectedError:    errDefault.Error(),
		},
		{
			Name:             "delete by ID fails when repo service returns error",
			RepoID:           repoID,
			RepoServiceSetup: rf.NewRepoService(rf.WithFailedDeleteByID(errDefault)),
			ExpectedError:    errDefault.Error(),
		},
		{
			Name:               "deletion fails when repo is not found",
			RepoName:           repoOwnerAndName,
			RepoServiceSetup:   rf.NewRepoService(rf.WithFailedDeleteByName(sql.ErrNoRows)),
			ExpectedError:      "repository not found",
			ExpectedNiceStatus: util.UserVisibleError(codes.NotFound, "repository not found"),
		},
		{
			Name:     "deletion fails when name matches repos in multiple providers",
			RepoName: repoOwnerAndName,
			RepoServiceSetup: rf.NewRepoService(
				rf.WithFailedDeleteByName(util.UserVisibleError(codes.InvalidArgument, "please specify a provider")),
			),
			ExpectedError: "please specify a provider",
			ExpectedCode:  codes.InvalidArgument,
		},
		{
			Name:   "delete by ID fails when repo is not found",
			RepoID: repoID,
			// The repository service wraps the properties service's ErrEntityNotFound.
			RepoServiceSetup:   rf.NewRepoService(rf.WithFailedDeleteByID(fmt.Errorf("error fetching repository: %w", propService.ErrEntityNotFound))),
			ExpectedError:      "repository not found",
			ExpectedNiceStatus: util.UserVisibleError(codes.NotFound, "repository not found"),
		},
		{
			Name:             "delete by name succeeds",
			RepoName:         repoOwnerAndName,
			RepoServiceSetup: rf.NewRepoService(rf.WithSuccessfulDeleteByName()),
		},
		{
			Name:             "delete by ID succeeds",
			RepoID:           repoID,
			RepoServiceSetup: rf.NewRepoService(rf.WithSuccessfulDeleteByID()),
		},
	}

	for _, scenario := range scenarios {
		t.Run(scenario.Name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			ctx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
				Provider: engcontext.Provider{Name: ghprovider.Github},
				Project:  engcontext.Project{ID: projectID},
			})

			server := createServer(
				ctrl,
				scenario.RepoServiceSetup,
				scenario.ProviderFails,
				nil,
			)

			var result string
			var resultError error
			var expectation string
			if scenario.RepoName != "" {
				req := &pb.DeleteRepositoryByNameRequest{
					Name: scenario.RepoName,
				}
				res, err := server.DeleteRepositoryByName(ctx, req)
				if res != nil {
					result = res.Name
					expectation = scenario.RepoName
				}
				resultError = err
			} else {
				req := &pb.DeleteRepositoryByIdRequest{
					RepositoryId: scenario.RepoID,
				}
				res, err := server.DeleteRepositoryById(ctx, req)
				if res != nil {
					result = res.RepositoryId
					expectation = scenario.RepoID
				}
				resultError = err
			}

			if scenario.ExpectedError == "" {
				require.NoError(t, resultError)
				require.Equal(t, result, expectation)
			} else {
				require.Empty(t, result)
				require.ErrorContains(t, resultError, scenario.ExpectedError)
				if scenario.ExpectedCode != codes.OK {
					require.Equal(t, scenario.ExpectedCode, status.Code(resultError))
				}
				if scenario.ExpectedNiceStatus != nil {
					require.Equal(t, scenario.ExpectedNiceStatus, resultError)
				}
			}
		})
	}
}

func TestServer_GetRepositoryById(t *testing.T) {
	t.Parallel()

	repoID := uuid.New().String()

	scenarios := []struct {
		Name               string
		RepoID             string
		RepoServiceSetup   repoMockBuilder
		ExpectedCode       codes.Code
		ExpectedNiceStatus *util.NiceStatus
	}{
		{
			Name:               "fails when the ID is malformed",
			RepoID:             "I am not a UUID",
			ExpectedCode:       codes.InvalidArgument,
			ExpectedNiceStatus: util.UserVisibleError(codes.InvalidArgument, "invalid repository ID"),
		},
		{
			Name:   "fails when the repository is not found",
			RepoID: repoID,
			// The repository service wraps the properties service's ErrEntityNotFound.
			RepoServiceSetup:   rf.NewRepoService(rf.WithFailedGetRepositoryById(fmt.Errorf("error fetching repository: %w", propService.ErrEntityNotFound))),
			ExpectedCode:       codes.NotFound,
			ExpectedNiceStatus: util.UserVisibleError(codes.NotFound, "repository not found"),
		},
		{
			Name:             "fails when the repository service returns another error",
			RepoID:           repoID,
			RepoServiceSetup: rf.NewRepoService(rf.WithFailedGetRepositoryById(errDefault)),
			ExpectedCode:     codes.Internal,
		},
	}

	for _, scenario := range scenarios {
		t.Run(scenario.Name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			ctx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
				Provider: engcontext.Provider{Name: ghprovider.Github},
				Project:  engcontext.Project{ID: uuid.New()},
			})

			setup := scenario.RepoServiceSetup
			if setup == nil {
				setup = rf.NewRepoService()
			}
			server := createServer(ctrl, setup, false, nil)

			res, err := server.GetRepositoryById(ctx, &pb.GetRepositoryByIdRequest{RepositoryId: scenario.RepoID})
			require.Nil(t, res)
			require.Equal(t, scenario.ExpectedCode, status.Code(err))
			if scenario.ExpectedNiceStatus != nil {
				require.Equal(t, scenario.ExpectedNiceStatus, err)
			}
		})
	}
}

type (
	repoServiceMock   = *mockrepo.MockRepositoryService
	repoMockBuilder   = func(*gomock.Controller) repoServiceMock
	githubMock        = *mockgh.MockGitHub
	githubMockBuilder = func(*gomock.Controller) githubMock
)

const (
	repoOwner              = "acme-corp"
	repoName               = "api-gateway"
	repoOwnerAndName       = "acme-corp/api-gateway"
	repoID                 = "3eb6d254-4163-460f-89f7-44e2ae916e71"
	remoteRepoId     int64 = 123456
	repoName2              = "another-repo"
	remoteRepoId2    int64 = 234567
)

var (
	projectID  = uuid.New()
	errDefault = errors.New("oh no")
	provider   = db.Provider{
		ID:         uuid.UUID{},
		Name:       ghprovider.Github,
		Implements: []db.ProviderType{db.ProviderTypeGithub, db.ProviderTypeRepoLister},
		Version:    provinfv1.V1,
	}
	creationResult = &pb.Repository{
		Owner: repoOwner,
		Name:  repoName,
	}
	existingRepo = pb.Repository{
		Owner:  repoOwner,
		Name:   repoName,
		RepoId: remoteRepoId,
		Properties: mustNewPBStruct(map[string]any{
			properties.PropertyUpstreamID: fmt.Sprintf("%d", remoteRepoId),
			ghprops.RepoPropertyId:        remoteRepoId,
			ghprops.RepoPropertyName:      repoName,
			ghprops.RepoPropertyOwner:     repoOwner,
		}),
	}
	existingRepo2 = pb.Repository{
		Owner:  repoOwner,
		Name:   repoName2,
		RepoId: 234567,
		Properties: mustNewPBStruct(map[string]any{
			properties.PropertyUpstreamID: "234567",
			ghprops.RepoPropertyId:        234567,
			ghprops.RepoPropertyName:      repoName2,
			ghprops.RepoPropertyOwner:     repoOwner,
		}),
	}
)

func mustNewPBStruct(m map[string]any) *structpb.Struct {
	s, err := structpb.NewStruct(m)
	if err != nil {
		panic(err)
	}
	return s
}

func simpleDbRepository(name string, id int64) *models.EntityWithProperties {
	//nolint:errcheck // this shouldn't fail
	props := properties.NewProperties(map[string]any{
		"repo_id":                     id,
		properties.PropertyUpstreamID: fmt.Sprintf("%d", id),
	})
	return models.NewEntityWithPropertiesFromInstance(models.EntityInstance{
		ID:   uuid.UUID{},
		Type: pb.Entity_ENTITY_REPOSITORIES,
		Name: name,
	}, props)
}

func simpleUpstreamRepositoryRef(name string, id int64, registered bool) *UpstreamRepoAndEntityRef {
	props := properties.NewProperties(map[string]any{
		properties.PropertyUpstreamID: fmt.Sprintf("%d", id),
		ghprops.RepoPropertyId:        id,
		ghprops.RepoPropertyName:      name,
		ghprops.RepoPropertyOwner:     repoOwner,
	})

	return &UpstreamRepoAndEntityRef{
		Repo: &pb.UpstreamRepositoryRef{
			Context: &pb.Context{
				Provider: &provider.Name,
				Project:  ptr.Ptr(projectID.String()),
			},
			Owner:      repoOwner,
			Name:       name,
			RepoId:     id,
			Registered: registered,
		},
		Entity: &pb.RegistrableUpstreamEntityRef{
			Entity: &pb.UpstreamEntityRef{
				Context: &pb.ContextV2{
					Provider:  provider.Name,
					ProjectId: projectID.String(),
				},
				Type:       pb.Entity_ENTITY_REPOSITORIES,
				Properties: props.ToProtoStruct(),
			},
			Registered: registered,
		},
	}
}

func newGitHub(opts ...func(mock githubMock)) githubMockBuilder {
	return func(ctrl *gomock.Controller) githubMock {
		mock := mockgh.NewMockGitHub(ctrl)
		for _, opt := range opts {
			opt(mock)
		}
		return mock
	}
}

func withSuccessfulListAllRepositories(mock githubMock) {
	mock.EXPECT().
		ListAllRepositories(gomock.Any()).
		Return([]*pb.Repository{&existingRepo, &existingRepo2}, nil)
}

func withFailedListAllRepositories(err error) func(githubMock) {
	return func(mock githubMock) {
		mock.EXPECT().
			ListAllRepositories(gomock.Any()).
			Return(nil, err)
	}
}

func createServer(
	ctrl *gomock.Controller,
	repoServiceSetup repoMockBuilder,
	providerFails bool,
	providerManager manager.ProviderManager,
) *Server {
	var svc reposvc.RepositoryService
	if repoServiceSetup != nil {
		svc = repoServiceSetup(ctrl)
	}

	store := mockdb.NewMockStore(ctrl)
	store.EXPECT().
		GetParentProjects(gomock.Any(), projectID).
		Return([]uuid.UUID{projectID}, nil).
		AnyTimes()
	store.EXPECT().
		GetFeatureInProject(gomock.Any(), gomock.Any()).
		Return(json.RawMessage{}, nil).
		AnyTimes()

	if providerFails {
		store.EXPECT().
			GetProviderByID(gomock.Any(), gomock.Any()).
			Return(db.Provider{}, errDefault).AnyTimes()
		store.EXPECT().
			FindProviders(gomock.Any(), gomock.Any()).
			Return([]db.Provider{}, errDefault).AnyTimes()
	} else {
		store.EXPECT().
			GetProviderByID(gomock.Any(), gomock.Any()).
			Return(provider, nil).AnyTimes()
		store.EXPECT().
			FindProviders(gomock.Any(), gomock.Any()).
			Return([]db.Provider{provider}, nil).AnyTimes()
		store.EXPECT().
			GetAccessTokenByProjectID(gomock.Any(), gomock.Any()).
			Return(db.ProviderAccessToken{
				EncryptedAccessToken: pqtype.NullRawMessage{
					Valid:      true,
					RawMessage: make(json.RawMessage, 16),
				},
			}, nil).AnyTimes()
	}

	return &Server{
		store:           store,
		repos:           svc,
		cfg:             &server.Config{},
		providerStore:   providers.NewProviderStore(store),
		providerManager: providerManager,
		props:           propService.NewPropertiesService(store),
	}
}

func TestServer_ListRepositories_AllProviders(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)

	githubProvider := db.Provider{ID: uuid.New(), Name: "github-app-example"}
	gitlabProvider := db.Provider{ID: uuid.New(), Name: "gitlab-example"}

	ghRepo1 := simpleDbRepository(repoName, remoteRepoId)
	ghRepo1.Entity.ProviderID = githubProvider.ID
	ghRepo2 := simpleDbRepository(repoName2, remoteRepoId2)
	ghRepo2.Entity.ProviderID = githubProvider.ID
	glRepo := simpleDbRepository(repoName, remoteRepoId2)
	glRepo.Entity.ProviderID = gitlabProvider.ID

	// With no provider in the request, the service is asked for
	// repositories from every provider (a nil provider ID).
	repoSvc := mockrepo.NewMockRepositoryService(ctrl)
	repoSvc.EXPECT().
		ListRepositories(gomock.Any(), projectID, uuid.Nil, uuid.Nil, gomock.Any()).
		Return([]*models.EntityWithProperties{ghRepo1, glRepo, ghRepo2}, uuid.Nil, nil)

	// Each provider is looked up once by ID to fill in the repository
	// context, and never by name.
	store := mockdb.NewMockStore(ctrl)
	store.EXPECT().FindProviders(gomock.Any(), gomock.Any()).Times(0)
	store.EXPECT().GetProviderByID(gomock.Any(), githubProvider.ID).Return(githubProvider, nil)
	store.EXPECT().GetProviderByID(gomock.Any(), gitlabProvider.ID).Return(gitlabProvider, nil)

	prov := newGitHub(func(mock githubMock) {
		mock.EXPECT().PropertiesToProtoMessage(pb.Entity_ENTITY_REPOSITORIES, gomock.Any()).
			DoAndReturn(func(_ pb.Entity, props *properties.Properties) (*pb.Repository, error) {
				return &pb.Repository{RepoId: props.GetProperty("repo_id").GetInt64()}, nil
			}).Times(3)
	})(ctrl)
	mgr := mockmanager.NewMockProviderManager(ctrl)
	mgr.EXPECT().InstantiateFromID(gomock.Any(), gomock.Any()).Return(prov, nil).Times(3)

	srv := &Server{
		store:           store,
		repos:           repoSvc,
		cfg:             &server.Config{},
		providerStore:   providers.NewProviderStore(store),
		providerManager: mgr,
		props:           propService.NewPropertiesService(store),
	}

	ctx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
		Project: engcontext.Project{ID: projectID},
	})

	res, err := srv.ListRepositories(ctx, &pb.ListRepositoriesRequest{})
	require.NoError(t, err)

	gotProviders := make([]string, 0, len(res.Results))
	for _, r := range res.Results {
		gotProviders = append(gotProviders, r.GetContext().GetProvider())
		require.Equal(t, projectID.String(), r.GetContext().GetProject())
	}
	require.Equal(t, []string{githubProvider.Name, gitlabProvider.Name, githubProvider.Name}, gotProviders)
}

func TestServer_ListRepositories_Pagination(t *testing.T) {
	t.Parallel()

	// Build exactly RepoPageSize repos. The service fetches limit+1 internally
	// and returns a non-nil cursor when a full page exists, so returning
	// exactly RepoPageSize results triggers cursor generation.
	pageSize := int64(reposvc.RepoPageSize)
	repos := make([]*models.EntityWithProperties, int(pageSize))
	for i := range repos {
		repos[i] = simpleDbRepository(repoName, remoteRepoId)
		// Unique IDs so the cursor returned by the service is non-nil.
		repos[i].Entity.ID = uuid.New()
	}

	scenarios := []struct {
		Name             string
		Request          *pb.ListRepositoriesRequest
		RepoServiceSetup repoMockBuilder
		ProviderSetup    func(ctrl *gomock.Controller, mgr *mockmanager.MockProviderManager)
		ExpectedCursor   bool // true = expect non-empty cursor
		ExpectedError    string
	}{
		{
			// When the service returns a full page (len == limit),
			// the handler must set a non-empty cursor so the client
			// knows there may be more results.
			Name:    "returns next cursor when page is full",
			Request: &pb.ListRepositoriesRequest{Limit: pageSize},
			RepoServiceSetup: rf.NewRepoService(
				rf.WithSuccessfulListRepositories(repos...),
			),
			ProviderSetup: func(ctrl *gomock.Controller, mgr *mockmanager.MockProviderManager) {
				prov := newGitHub(func(mock githubMock) {
					mock.EXPECT().
						PropertiesToProtoMessage(pb.Entity_ENTITY_REPOSITORIES, gomock.Any()).
						Return(&pb.Repository{Name: repoName, RepoId: remoteRepoId}, nil).
						Times(int(pageSize))
				})(ctrl)
				mgr.EXPECT().InstantiateFromID(gomock.Any(), uuid.Nil).
					Return(prov, nil).
					Times(int(pageSize))
			},
			ExpectedCursor: true,
		},
		{
			// When the service returns fewer results than the limit,
			// the handler must return an empty cursor — we are on the
			// last page and there is nothing more to fetch.
			Name:    "no cursor on last page",
			Request: &pb.ListRepositoriesRequest{Limit: pageSize},
			RepoServiceSetup: rf.NewRepoService(
				rf.WithSuccessfulListRepositories(
					simpleDbRepository(repoName, remoteRepoId),
					simpleDbRepository(repoName2, remoteRepoId2),
				),
			),
			ProviderSetup: func(ctrl *gomock.Controller, mgr *mockmanager.MockProviderManager) {
				prov := newGitHub(func(mock githubMock) {
					mock.EXPECT().
						PropertiesToProtoMessage(pb.Entity_ENTITY_REPOSITORIES, gomock.Any()).
						Return(&pb.Repository{Name: repoName, RepoId: remoteRepoId}, nil).AnyTimes()
				})(ctrl)
				mgr.EXPECT().InstantiateFromID(gomock.Any(), uuid.Nil).
					Return(prov, nil).AnyTimes()
			},
			ExpectedCursor: false,
		},
		{
			// A corrupt or tampered cursor value must be rejected with
			// InvalidArgument before any DB call is made.
			Name: "invalid cursor returns error",
			Request: &pb.ListRepositoriesRequest{
				Cursor: "not-valid-base64!!!",
			},
			RepoServiceSetup: rf.NewRepoService(),
			ExpectedError:    "invalid cursor",
		},
		{
			// A valid base64 string that does not decode to a UUID must
			// also be rejected, prevents passing arbitrary IDs.
			Name: "cursor that is base64 but not a UUID returns error",
			Request: &pb.ListRepositoriesRequest{
				Cursor: cursor.EncodeValue("not-a-uuid"),
			},
			RepoServiceSetup: rf.NewRepoService(),
			ExpectedError:    "invalid cursor",
		},
		{
			// Empty cursor string means "start from the beginning" —
			// must not be treated as an error.
			Name:    "empty cursor is valid first page request",
			Request: &pb.ListRepositoriesRequest{},
			RepoServiceSetup: rf.NewRepoService(
				rf.WithSuccessfulListRepositories(),
			),
			ExpectedCursor: false,
		},
	}

	for _, scenario := range scenarios {
		t.Run(scenario.Name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			ctx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
				Provider: engcontext.Provider{Name: ghprovider.Github},
				Project:  engcontext.Project{ID: projectID},
			})

			mgr := mockmanager.NewMockProviderManager(ctrl)
			if scenario.ProviderSetup != nil {
				scenario.ProviderSetup(ctrl, mgr)
			}

			server := createServer(ctrl, scenario.RepoServiceSetup, false, mgr)

			res, err := server.ListRepositories(ctx, scenario.Request)
			if scenario.ExpectedError != "" {
				require.Error(t, err)
				require.Contains(t, err.Error(), scenario.ExpectedError)
				require.Nil(t, res)
				return
			}

			require.NoError(t, err)
			require.NotNil(t, res)

			if scenario.ExpectedCursor {
				require.NotEmpty(t, res.Cursor,
					"expected a non-empty cursor when page is full")

				// Verify the cursor decodes back to a valid UUID —
				// proving the encode/decode round-trip is correct.
				decoded, decErr := cursor.NewEntityCursor(res.Cursor)
				require.NoError(t, decErr, "cursor must be decodeable")
				require.NotEqual(t, uuid.Nil, decoded.ID, "cursor must decode to a non-nil UUID")
			} else {
				require.Empty(t, res.Cursor,
					"expected empty cursor on last page")
			}
		})
	}
}

func TestFetchRepositoriesForProvider_PaginatesAllPages(t *testing.T) {
	t.Parallel()

	pageSize := 10
	const totalRepos = 25
	partialSize := totalRepos - 2*pageSize // 5

	// Each repo gets a distinct UUID so we can verify the cursor advances.
	makePage := func(n int) []*models.EntityWithProperties {
		page := make([]*models.EntityWithProperties, n)
		for i := range page {
			page[i] = simpleDbRepository(repoName, remoteRepoId)
			// Assign a unique ID per entity so cursors differ across pages.
			page[i].Entity.ID = uuid.New()
		}
		return page
	}

	page1 := makePage(pageSize)
	page2 := makePage(pageSize)
	page3 := makePage(partialSize)

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	ctx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
		Project: engcontext.Project{ID: projectID},
	})

	prov := newGitHub(withSuccessfulListAllRepositories)(ctrl)
	mgr := mockmanager.NewMockProviderManager(ctrl)
	mgr.EXPECT().BulkInstantiateByTrait(
		gomock.Any(),
		gomock.Eq(projectID),
		gomock.Eq(db.ProviderTypeRepoLister),
		gomock.Eq(""),
	).Return(map[uuid.UUID]manager.NameProviderTuple{
		provider.ID: {Name: provider.Name, Provider: prov},
	}, []string{}, nil)

	// Track which cursors the loop passes on each call.
	// Call 1: cursor must be uuid.Nil (start of list).
	// Call 2: cursor must equal the ID of the last entity on page1.
	// Call 3: cursor must equal the ID of the last entity on page2.
	expectedCursors := []uuid.UUID{
		uuid.Nil,
		page1[len(page1)-1].Entity.ID,
		page2[len(page2)-1].Entity.ID,
	}
	callCount := 0
	allCollected := make([]*models.EntityWithProperties, 0, totalRepos)

	mockSvc := mockrepo.NewMockRepositoryService(ctrl)
	pages := [][]*models.EntityWithProperties{page1, page2, page3}
	for i, page := range pages {
		p := page
		expCursor := expectedCursors[i]
		mockSvc.EXPECT().
			ListRepositories(
				gomock.Any(),
				gomock.Any(),
				gomock.Any(),
				// Verify the cursor matches the last ID of the previous page.
				gomock.Cond(func(c any) bool {
					return c.(uuid.UUID) == expCursor
				}),

				gomock.Any(),
			).
			DoAndReturn(func(_ context.Context, _, _, _ uuid.UUID, _ int) ([]*models.EntityWithProperties, uuid.UUID, error) {
				callCount++
				allCollected = append(allCollected, p...)
				// Return uuid.Nil on the last page (fewer rows than limit).
				// This matches what the real service does.
				var nextID uuid.UUID
				if i < len(pages)-1 {
					nextID = p[len(p)-1].Entity.ID
				}
				return p, nextID, nil
			}).
			Times(1)
	}

	store := mockdb.NewMockStore(ctrl)
	store.EXPECT().GetParentProjects(gomock.Any(), projectID).Return([]uuid.UUID{projectID}, nil).AnyTimes()
	store.EXPECT().GetFeatureInProject(gomock.Any(), gomock.Any()).Return(json.RawMessage{}, nil).AnyTimes()
	store.EXPECT().GetProviderByID(gomock.Any(), gomock.Any()).Return(provider, nil).AnyTimes()
	store.EXPECT().FindProviders(gomock.Any(), gomock.Any()).Return([]db.Provider{provider}, nil).AnyTimes()
	store.EXPECT().GetAccessTokenByProjectID(gomock.Any(), gomock.Any()).Return(db.ProviderAccessToken{
		EncryptedAccessToken: pqtype.NullRawMessage{Valid: true, RawMessage: make(json.RawMessage, 16)},
	}, nil).AnyTimes()

	srv := &Server{
		store:           store,
		repos:           mockSvc,
		cfg:             &server.Config{},
		providerStore:   providers.NewProviderStore(store),
		providerManager: mgr,
		props:           propService.NewPropertiesService(store),
	}

	projectIDStr := projectID.String()
	res, err := srv.ListRemoteRepositoriesFromProvider(ctx,
		&pb.ListRemoteRepositoriesFromProviderRequest{
			Context: &pb.Context{Project: &projectIDStr},
		},
	)

	require.NoError(t, err)
	require.NotNil(t, res)

	// The loop made exactly 3 calls (two full pages + one partial).
	require.Equal(t, 3, callCount,
		"expected exactly 3 ListRepositories calls for %d repos at page size %d", totalRepos, pageSize)

	// All repos were collected across the 3 pages.
	require.Len(t, allCollected, totalRepos,
		"expected all %d repositories to be collected, got %d", totalRepos, len(allCollected))

	// The cursor on each call matched the last entity ID of the previous page,
	//  proving the loop advances the cursor correctly and does not repeat pages.
}
