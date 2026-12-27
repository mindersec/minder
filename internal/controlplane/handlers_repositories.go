// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package controlplane

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/engine/engcontext"
	"github.com/mindersec/minder/internal/entities/models"
	propsvc "github.com/mindersec/minder/internal/entities/properties/service"
	"github.com/mindersec/minder/internal/logger"
	"github.com/mindersec/minder/internal/projects/features"
	"github.com/mindersec/minder/internal/providers"
	"github.com/mindersec/minder/internal/providers/github"
	"github.com/mindersec/minder/internal/repositories"
	"github.com/mindersec/minder/internal/util"
	"github.com/mindersec/minder/internal/util/cursor"
	"github.com/mindersec/minder/internal/util/ptr"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/entities/properties"
	v1 "github.com/mindersec/minder/pkg/providers/v1"
)

// RegisterRepository adds repositories to the database and registers a webhook
// Once a user had enrolled in a project (they have a valid token), they can register
// repositories to be monitored by the minder by provisioning a webhook on the
// repository(ies).
func (s *Server) RegisterRepository(
	ctx context.Context,
	in *pb.RegisterRepositoryRequest,
) (*pb.RegisterRepositoryResponse, error) {
	projectID := GetProjectID(ctx)
	providerName := GetProviderName(ctx)

	var fetchByProps *properties.Properties
	var provider *db.Provider
	var err error
	if in.GetEntity() != nil {
		fetchByProps, provider, err = s.repoCreateInfoFromUpstreamEntityRef(
			ctx, projectID, providerName, in.GetEntity())
	} else if in.GetRepository() != nil {
		fetchByProps, provider, err = s.repoCreateInfoFromUpstreamRepositoryRef(
			ctx, projectID, providerName, in.GetRepository())
	} else {
		return nil, util.UserVisibleError(codes.InvalidArgument, "missing entity or repository field")
	}

	if err != nil {
		return nil, err
	}

	l := zerolog.Ctx(ctx).With().
		Dict("properties", fetchByProps.ToLogDict()).
		Str("projectID", projectID.String()).
		Logger()
	ctx = l.WithContext(ctx)

	newRepo, err := s.repos.CreateRepository(ctx, provider, projectID, fetchByProps)
	if err != nil {
		if errors.Is(err, repositories.ErrPrivateRepoForbidden) || errors.Is(err, repositories.ErrArchivedRepoForbidden) {
			return nil, util.UserVisibleError(codes.InvalidArgument, "%s", err.Error())
		}
		return nil, util.UserVisibleError(codes.Internal, "unable to register repository: %v", err)
	}

	return &pb.RegisterRepositoryResponse{
		Result: &pb.RegisterRepoResult{
			Status: &pb.RegisterRepoResult_Status{
				Success: true,
			},
			Repository: newRepo,
		},
	}, nil
}

func (s *Server) repoCreateInfoFromUpstreamRepositoryRef(
	ctx context.Context,
	projectID uuid.UUID,
	providerName string,
	rep *pb.UpstreamRepositoryRef,
) (*properties.Properties, *db.Provider, error) {
	// If the repo owner is missing, GitHub will assume a default value based
	// on the user's credentials. An explicit check for owner is left out to
	// avoid breaking backwards compatibility.
	if rep.GetName() == "" {
		return nil, nil, util.UserVisibleError(codes.InvalidArgument, "missing repository name")
	}

	fetchByProps := properties.NewProperties(map[string]any{
		properties.PropertyUpstreamID: fmt.Sprintf("%d", rep.GetRepoId()),
		properties.PropertyName:       fmt.Sprintf("%s/%s", rep.GetOwner(), rep.GetName()),
	})

	provider, err := s.inferProviderByOwner(ctx, rep.GetOwner(), projectID, providerName)
	if err != nil {
		pErr := providers.ErrProviderNotFoundBy{}
		if errors.As(err, &pErr) {
			return nil, nil, util.UserVisibleError(codes.NotFound, "no suitable provider found, please enroll a provider")
		}
		return nil, nil, status.Errorf(codes.Internal, "cannot get provider: %v", err)
	}

	return fetchByProps, provider, nil
}

func (s *Server) repoCreateInfoFromUpstreamEntityRef(
	ctx context.Context,
	projectID uuid.UUID,
	providerName string,
	entity *pb.UpstreamEntityRef,
) (*properties.Properties, *db.Provider, error) {
	inPropsMap := entity.GetProperties().AsMap()
	fetchByProps := properties.NewProperties(inPropsMap)

	provider, err := s.repoProviderFromName(ctx, projectID, providerName)
	if err != nil {
		return nil, nil, err
	}

	return fetchByProps, provider, nil
}

// repoProviderFromName returns the provider to register a repository with:
// the named provider, which must be able to list repositories, or, when no
// name is given, the only provider in the project that can, rather than one
// of several.
func (s *Server) repoProviderFromName(
	ctx context.Context,
	projectID uuid.UUID,
	providerName string,
) (*db.Provider, error) {
	provs, err := s.providerStore.GetByTraitInHierarchy(ctx, projectID, providerName, db.ProviderTypeRepoLister)
	if err != nil {
		// The error names the filters, e.g. "provider not found with filters:
		// name: foo, trait: repo-lister", which tells the user what kind of
		// provider is needed.
		if pErr, ok := errors.AsType[providers.ErrProviderNotFoundBy](err); ok {
			return nil, util.UserVisibleError(codes.NotFound, "%s; please enroll a provider that can list repositories", pErr.Error())
		}
		return nil, status.Errorf(codes.Internal, "cannot get provider: %v", err)
	}
	switch {
	case len(provs) == 0:
		// GetByTraitInHierarchy returns an error rather than an empty list,
		// but don't rely on that to avoid indexing an empty slice.
		return nil, util.UserVisibleError(codes.NotFound, "no suitable provider found, please enroll a provider")
	case len(provs) > 1:
		return nil, util.UserVisibleError(codes.InvalidArgument,
			"more than one provider can register repositories in this project; please specify a provider")
	}
	return &provs[0], nil
}

// ListRepositories returns a list of repositories for a given project
// This function will typically be called by the client to get a list of
// repositories that are registered present in the minder database
func (s *Server) ListRepositories(ctx context.Context,
	in *pb.ListRepositoriesRequest) (*pb.ListRepositoriesResponse, error) {
	entityCtx := engcontext.EntityFromContext(ctx)
	projectID := entityCtx.Project.ID
	providerName := entityCtx.Provider.Name

	logger.BusinessRecord(ctx).Provider = providerName
	logger.BusinessRecord(ctx).Project = projectID

	// When no provider is specified, list repositories across all providers
	// in the project rather than picking one of them. A nil provider ID
	// matches every provider in the query.
	providerID := uuid.Nil
	providerNames := map[uuid.UUID]string{}
	if providerName != "" {
		provider, err := s.providerStore.GetByName(ctx, projectID, providerName)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, util.UserVisibleError(codes.NotFound, "provider not found")
			}
			return nil, status.Errorf(codes.Internal, "cannot get provider: %v", err)
		}
		providerID = provider.ID
		providerNames[provider.ID] = provider.Name
	}

	// Decode cursor
	entityCursor, err := cursor.NewEntityCursor(in.GetCursor())
	if err != nil {
		return nil, util.UserVisibleError(codes.InvalidArgument, "invalid cursor: %v", err)
	}

	// Clamp the requested page size; the service enforces the cap internally.
	reqLimit := int(in.GetLimit())
	if reqLimit <= 0 {
		reqLimit = repositories.RepoPageSize
	}

	repoEntities, lastCursorID, err := s.repos.ListRepositories(ctx, projectID, providerID, entityCursor.ID, reqLimit)
	if err != nil {
		return nil, err
	}

	var resp pb.ListRepositoriesResponse
	var results []*pb.Repository

	// Convert each entity to protobuf
	for _, ewp := range repoEntities {
		somePB, err := s.props.EntityWithPropertiesAsProto(ctx, ewp, s.providerManager)
		if err != nil {
			zerolog.Ctx(ctx).Error().Err(err).
				Str("entity_id", ewp.Entity.ID.String()).
				Msg("error converting entity to protobuf")
			continue
		}

		pbRepo, ok := somePB.(*pb.Repository)
		if !ok {
			zerolog.Ctx(ctx).Error().
				Str("entity_id", ewp.Entity.ID.String()).
				Msgf("unexpected type: %T", somePB)
			continue
		}

		// Repositories contain a Context field which is not based on the entity properties,
		// fill it.
		entProviderName, ok := providerNames[ewp.Entity.ProviderID]
		if !ok {
			entProvider, err := s.providerStore.GetByID(ctx, ewp.Entity.ProviderID)
			if err != nil {
				return nil, status.Errorf(codes.Internal, "cannot get provider: %v", err)
			}
			entProviderName = entProvider.Name
			providerNames[ewp.Entity.ProviderID] = entProviderName
		}
		pbRepo.Context = &pb.Context{
			Provider: ptr.Ptr(entProviderName),
			Project:  ptr.Ptr(projectID.String()),
		}

		results = append(results, pbRepo)
	}

	resp.Results = results
	if lastCursorID != uuid.Nil {
		resp.Cursor = cursor.EntityCursor{ID: lastCursorID}.String()
	}

	return &resp, nil
}

// GetRepositoryById returns a repository for a given repository id
func (s *Server) GetRepositoryById(ctx context.Context,
	in *pb.GetRepositoryByIdRequest) (*pb.GetRepositoryByIdResponse, error) {
	parsedRepositoryID, err := uuid.Parse(in.RepositoryId)
	if err != nil {
		return nil, util.UserVisibleError(codes.InvalidArgument, "invalid repository ID")
	}
	projectID := GetProjectID(ctx)

	// read the repository using the service
	repo, err := s.repos.GetRepositoryById(ctx, parsedRepositoryID, projectID)
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, propsvc.ErrEntityNotFound) {
		return nil, util.UserVisibleError(codes.NotFound, "repository not found")
	} else if err != nil {
		return nil, status.Errorf(codes.Internal, "cannot read repository: %v", err)
	}

	// Telemetry logging
	repoID, _ := uuid.Parse(repo.GetId())
	providerID, _ := uuid.Parse(repo.Context.GetProvider())
	logger.BusinessRecord(ctx).ProviderID = providerID
	logger.BusinessRecord(ctx).Project = projectID
	logger.BusinessRecord(ctx).Repository = repoID

	return &pb.GetRepositoryByIdResponse{Repository: repo}, nil
}

// GetRepositoryByName returns information about a repository.
// This function will typically be called by the client to get a
// repository which is already registered and present in the minder database
// The API is called with a project id
func (s *Server) GetRepositoryByName(ctx context.Context,
	in *pb.GetRepositoryByNameRequest) (*pb.GetRepositoryByNameResponse, error) {
	// split repo name in owner and name
	fragments := strings.Split(in.Name, "/")
	if len(fragments) != 2 {
		return nil, util.UserVisibleError(codes.InvalidArgument, "invalid repository name, needs to have the format: owner/name")
	}

	entityCtx := engcontext.EntityFromContext(ctx)
	projectID := entityCtx.Project.ID
	providerName := entityCtx.Provider.Name

	// Use the service to fetch the repository
	repo, err := s.repos.GetRepositoryByName(ctx, fragments[0], fragments[1], projectID, providerName)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, util.UserVisibleError(codes.NotFound, "repository not found")
	} else if err != nil {
		return nil, err
	}

	// Telemetry logging
	repoID, _ := uuid.Parse(repo.GetId())
	providerID, _ := uuid.Parse(repo.Context.GetProvider())
	logger.BusinessRecord(ctx).ProviderID = providerID
	logger.BusinessRecord(ctx).Project = projectID
	logger.BusinessRecord(ctx).Repository = repoID

	return &pb.GetRepositoryByNameResponse{Repository: repo}, nil
}

// DeleteRepositoryById deletes a repository by its UUID
func (s *Server) DeleteRepositoryById(
	ctx context.Context,
	in *pb.DeleteRepositoryByIdRequest,
) (*pb.DeleteRepositoryByIdResponse, error) {
	parsedRepositoryID, err := uuid.Parse(in.RepositoryId)
	if err != nil {
		return nil, util.UserVisibleError(codes.InvalidArgument, "invalid repository ID")
	}

	projectID := GetProjectID(ctx)

	err = s.repos.DeleteByID(ctx, parsedRepositoryID, projectID)
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, propsvc.ErrEntityNotFound) {
		return nil, util.UserVisibleError(codes.NotFound, "repository not found")
	} else if err != nil {
		// Pass the error through unwrapped: UserVisibleErrors reach the user,
		// and the middleware sanitizes anything else.
		return nil, err
	}

	// return the response with the id of the deleted repository
	return &pb.DeleteRepositoryByIdResponse{
		RepositoryId: in.RepositoryId,
	}, nil
}

// DeleteRepositoryByName deletes a repository by name
func (s *Server) DeleteRepositoryByName(
	ctx context.Context,
	in *pb.DeleteRepositoryByNameRequest,
) (*pb.DeleteRepositoryByNameResponse, error) {
	// split repo name in owner and name
	fragments := strings.Split(in.Name, "/")
	if len(fragments) != 2 {
		return nil, util.UserVisibleError(codes.InvalidArgument, "invalid repository name, needs to have the format: owner/name")
	}

	projectID := GetProjectID(ctx)
	providerName := GetProviderName(ctx)

	err := s.repos.DeleteByName(ctx, fragments[0], fragments[1], projectID, providerName)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, util.UserVisibleError(codes.NotFound, "repository not found")
	} else if err != nil {
		// Pass the error through unwrapped: UserVisibleErrors reach the user,
		// and the middleware sanitizes anything else.
		return nil, err
	}

	// return the response with the name of the deleted repository
	return &pb.DeleteRepositoryByNameResponse{
		Name: in.Name,
	}, nil
}

// ListRemoteRepositoriesFromProvider returns a list of repositories from a provider
func (s *Server) ListRemoteRepositoriesFromProvider(
	ctx context.Context,
	in *pb.ListRemoteRepositoriesFromProviderRequest,
) (*pb.ListRemoteRepositoriesFromProviderResponse, error) {
	entityCtx := engcontext.EntityFromContext(ctx)
	projectID := entityCtx.Project.ID

	// Telemetry logging
	logger.BusinessRecord(ctx).Project = projectID

	providerName := in.GetContext().GetProvider()
	provs, errorProvs, err := s.providerManager.BulkInstantiateByTrait(
		ctx, projectID, db.ProviderTypeRepoLister, providerName)
	if err != nil {
		pErr := providers.ErrProviderNotFoundBy{}
		if errors.As(err, &pErr) {
			return nil, util.UserVisibleError(codes.NotFound, "no suitable provider found, please enroll a provider")
		}
		return nil, providerError(err)
	}

	out := &pb.ListRemoteRepositoriesFromProviderResponse{
		Results:                    []*pb.UpstreamRepositoryRef{},
		Entities:                   []*pb.RegistrableUpstreamEntityRef{},
		PrivateRepositoriesInfoUrl: s.cfg.Features.PrivateRepositoriesInfoURL,
	}

	for providerID, providerT := range provs {
		results, filtered, err := s.fetchRepositoriesForProvider(
			ctx, projectID, providerID, providerT.Name, providerT.Provider)
		if err != nil {
			zerolog.Ctx(ctx).Error().Err(err).
				Msgf("error listing repositories for provider %s in project %s", providerT.Name, projectID)
			errorProvs = append(errorProvs, providerT.Name)
			continue
		}
		out.FilteredPrivateRepositoryCount += filtered
		for _, result := range results {
			out.Results = append(out.Results, result.Repo)
			out.Entities = append(out.Entities, result.Entity)
		}
	}

	// A provider that returned only filtered repositories still supplied a count for the CLI.
	if len(errorProvs) > 0 && len(out.Results) == 0 && out.FilteredPrivateRepositoryCount == 0 {
		return nil, util.UserVisibleError(codes.Internal, "cannot list repositories for providers: %v", errorProvs)
	}

	return out, nil
}

// fetchRepositoriesForProvider fetches repositories for a given provider
//
// Returns registration status for visible repositories and the number of private repositories filtered out.
func (s *Server) fetchRepositoriesForProvider(
	ctx context.Context,
	projectID uuid.UUID,
	providerID uuid.UUID,
	providerName string,
	provider v1.Provider,
) ([]*UpstreamRepoAndEntityRef, int32, error) {
	zerolog.Ctx(ctx).Trace().
		Str("provider_id", providerID.String()).
		Str("project_id", projectID.String()).
		Msg("listing repositories")

	repoLister, err := v1.As[v1.RepoLister](provider)
	if err != nil {
		zerolog.Ctx(ctx).Error().Err(err).Msg("error instantiating repo lister")
		return nil, 0, err
	}

	results, filtered, err := s.listRemoteRepositoriesForProvider(ctx, providerName, repoLister, projectID)
	if err != nil {
		zerolog.Ctx(ctx).Error().Err(err).Msg("cannot list repositories for provider")
		return nil, 0, err
	}

	// Paginate through all registered repos.
	var registeredRepos []*models.EntityWithProperties
	cursorID := uuid.Nil
	for {
		var page []*models.EntityWithProperties
		page, cursorID, err = s.repos.ListRepositories(
			ctx,
			projectID,
			providerID,
			cursorID,
			repositories.RepoPageSize,
		)
		if err != nil {
			return nil, 0, status.Errorf(codes.Internal, "cannot list registered repositories: %v", err)
		}
		registeredRepos = append(registeredRepos, page...)
		if cursorID == uuid.Nil {
			break
		}
	}

	registered := make(map[string]bool)
	for _, repo := range registeredRepos {
		uidP := repo.Properties.GetProperty(properties.PropertyUpstreamID)
		if uidP == nil {
			zerolog.Ctx(ctx).Warn().
				Str("entity_id", repo.Entity.ID.String()).
				Str("entity_name", repo.Entity.Name).
				Str("provider_id", providerID.String()).
				Str("project_id", projectID.String()).
				Msg("repository has no upstream ID")
			continue
		}
		registered[uidP.GetString()] = true
	}

	for _, result := range results {
		uprops := result.Entity.GetEntity().GetProperties()
		upropsMap := uprops.AsMap()
		if upropsMap == nil {
			zerolog.Ctx(ctx).Warn().
				Str("provider_id", providerID.String()).
				Str("project_id", projectID.String()).
				Msg("upstream repository entry has no properties")
			continue
		}
		uidAny, ok := upropsMap[properties.PropertyUpstreamID]
		if !ok {
			zerolog.Ctx(ctx).Warn().
				Str("provider_id", providerID.String()).
				Str("project_id", projectID.String()).
				Msg("upstream repository entry has no upstream ID")
			continue
		}

		uid, ok := uidAny.(string)
		if !ok {
			zerolog.Ctx(ctx).Warn().
				Str("provider_id", providerID.String()).
				Str("project_id", projectID.String()).
				Msg("upstream repository entry has invalid upstream ID")
			continue
		}

		result.Repo.Registered = registered[uid]
		result.Entity.Registered = registered[uid]
	}

	return results, filtered, nil
}

func (s *Server) listRemoteRepositoriesForProvider(
	ctx context.Context,
	provName string,
	repoLister v1.RepoLister,
	projectID uuid.UUID,
) ([]*UpstreamRepoAndEntityRef, int32, error) {
	tmoutCtx, cancel := context.WithTimeout(ctx, github.ExpensiveRestCallTimeout)
	defer cancel()

	remoteRepos, err := repoLister.ListAllRepositories(tmoutCtx)
	if err != nil {
		return nil, 0, fmt.Errorf("cannot list repositories: %v", err)
	}

	allowsPrivateRepos := features.ProjectAllowsPrivateRepos(ctx, s.store, projectID)
	if !allowsPrivateRepos {
		zerolog.Ctx(ctx).Info().Msg("filtering out private repositories")
	} else {
		zerolog.Ctx(ctx).Info().Msg("including private repositories")
	}

	var filtered int32
	results := make([]*UpstreamRepoAndEntityRef, 0, len(remoteRepos))

	for idx, rem := range remoteRepos {
		// Skip private repositories
		if rem.IsPrivate && !allowsPrivateRepos {
			filtered++
			continue
		}
		remoteRepo := remoteRepos[idx]

		var props *structpb.Struct
		if remoteRepo.Properties != nil {
			props = remoteRepo.Properties
		}

		repo := &UpstreamRepoAndEntityRef{
			Repo: &pb.UpstreamRepositoryRef{
				Context: &pb.Context{
					Provider: &provName,
					Project:  ptr.Ptr(projectID.String()),
				},
				Owner:  remoteRepo.Owner,
				Name:   remoteRepo.Name,
				RepoId: remoteRepo.RepoId,
			},
			Entity: &pb.RegistrableUpstreamEntityRef{
				Entity: &pb.UpstreamEntityRef{
					Context: &pb.ContextV2{
						Provider:  provName,
						ProjectId: projectID.String(),
					},
					Type:       pb.Entity_ENTITY_REPOSITORIES,
					Properties: props,
				},
			},
		}
		results = append(results, repo)
	}

	return results, filtered, nil
}

// TODO: move out of controlplane
// inferProviderByOwner returns the provider to use for a given repo owner
func (s *Server) inferProviderByOwner(ctx context.Context, owner string, projectID uuid.UUID, providerName string,
) (*db.Provider, error) {
	if providerName != "" {
		return s.providerStore.GetByName(ctx, projectID, providerName)
	}
	opts, err := s.providerStore.GetByTraitInHierarchy(ctx, projectID, providerName, db.ProviderTypeGithub)
	if err != nil {
		return nil, fmt.Errorf("error getting providers: %v", err)
	}

	slices.SortFunc(opts, func(a, b db.Provider) int {
		// Sort GitHub OAuth provider after all GitHub App providers
		if a.Class == db.ProviderClassGithub && b.Class == db.ProviderClassGithubApp {
			return 1
		}
		if a.Class == db.ProviderClassGithubApp && b.Class == db.ProviderClassGithub {
			return -1
		}
		return 0
	})

	for _, prov := range opts {
		if github.CanHandleOwner(ctx, prov, owner) {
			return &prov, nil
		}
	}

	return nil, fmt.Errorf("no providers can handle repo owned by %s", owner)
}

// UpstreamRepoAndEntityRef is a pair of upstream repository and entity references
type UpstreamRepoAndEntityRef struct {
	Repo   *pb.UpstreamRepositoryRef
	Entity *pb.RegistrableUpstreamEntityRef
}
