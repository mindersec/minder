// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package repositories contains logic relating to the management of repos
package repositories

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"google.golang.org/grpc/codes"

	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/entities/models"
	"github.com/mindersec/minder/internal/entities/properties/service"
	entityService "github.com/mindersec/minder/internal/entities/service"
	"github.com/mindersec/minder/internal/entities/service/validators"
	"github.com/mindersec/minder/internal/logger"
	"github.com/mindersec/minder/internal/providers/manager"
	"github.com/mindersec/minder/internal/util"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/entities/properties"
	"github.com/mindersec/minder/pkg/eventer/interfaces"
	provifv1 "github.com/mindersec/minder/pkg/providers/v1"
)

//go:generate go run go.uber.org/mock/mockgen -package mock_$GOPACKAGE -destination=./mock/$GOFILE -source=./$GOFILE

// ErrRepoNotFound is returned when a repository is not found
var ErrRepoNotFound = errors.New("repository not found")

// RepositoryService encapsulates logic related to registering and deleting repos
// TODO: get rid of the github client from this interface
type RepositoryService interface {
	// CreateRepository registers a GitHub repository, including creating
	// a webhook in the repo in GitHub.
	CreateRepository(
		ctx context.Context,
		// TODO: this should just be ProviderID
		// Switch once we get rid of provider names from the repo table
		provider *db.Provider,
		projectID uuid.UUID,
		fetchByProps *properties.Properties,
	) (*pb.Repository, error)
	// DeleteByID removes the webhook and deletes the repo from the database.
	DeleteByID(
		ctx context.Context,
		repoID uuid.UUID,
		projectID uuid.UUID,
	) error
	// DeleteByName removes the webhook and deletes the repo from the database.
	// Ideally, we would take provider ID instead of name. Name is used for
	// backwards compatibility with the API endpoint which calls it.
	DeleteByName(
		ctx context.Context,
		repoOwner string,
		repoName string,
		projectID uuid.UUID,
		providerName string,
	) error

	// ListRepositories retrieves a page of repositories for the
	// specific provider and project, with cursor-based pagination.
	// cursor is the UUID of the last seen entity (uuid.Nil = first page).
	// limit defaults to RepoPageSize when 0 and is capped at RepoPageSize.
	// Returns the entities and the cursor to pass for the next page (uuid.Nil = last page).
	ListRepositories(
		ctx context.Context,
		projectID uuid.UUID,
		providerID uuid.UUID,
		cursor uuid.UUID,
		limit int,
	) ([]*models.EntityWithProperties, uuid.UUID, error)

	// GetRepositoryById retrieves a repository by its ID and project.
	GetRepositoryById(ctx context.Context, repositoryID uuid.UUID, projectID uuid.UUID) (*pb.Repository, error)
	// GetRepositoryByName retrieves a repository by its name, owner, project and provider (if specified).
	GetRepositoryByName(
		ctx context.Context,
		repoOwner string,
		repoName string,
		projectID uuid.UUID,
		providerName string,
	) (*pb.Repository, error)
}

var (
	// ErrPrivateRepoForbidden is returned when creation fails due to an
	// attempt to register a private repo in a project which does not allow
	// private repos
	ErrPrivateRepoForbidden = validators.ErrPrivateRepoForbidden
	// ErrArchivedRepoForbidden is returned when creation fails due to an
	// attempt to register an archived repo
	ErrArchivedRepoForbidden = validators.ErrArchivedRepoForbidden
)

// ambiguousRepoNameError is returned when a lookup by name matches more than
// one repository, e.g. when no provider is specified and the same repository
// name is registered with multiple providers in the project.
func ambiguousRepoNameError(fullName string) error {
	return util.UserVisibleError(codes.InvalidArgument,
		"repository %q matches more than one registered repository; please specify a provider", fullName)
}

type repositoryService struct {
	store           db.Store
	eventProducer   interfaces.Publisher
	providerManager manager.ProviderManager
	propSvc         service.PropertiesService
	entityCreator   entityService.EntityCreator
}

// NewRepositoryService creates an instance of the RepositoryService interface
func NewRepositoryService(
	store db.Store,
	propSvc service.PropertiesService,
	eventProducer interfaces.Publisher,
	providerManager manager.ProviderManager,
	entityCreator entityService.EntityCreator,
) RepositoryService {
	return &repositoryService{
		store:           store,
		eventProducer:   eventProducer,
		providerManager: providerManager,
		propSvc:         propSvc,
		entityCreator:   entityCreator,
	}
}

func (r *repositoryService) CreateRepository(
	ctx context.Context,
	provider *db.Provider,
	projectID uuid.UUID,
	fetchByProps *properties.Properties,
) (*pb.Repository, error) {
	// Use the EntityCreator service to create the repository entity
	ewp, err := r.entityCreator.CreateEntity(ctx, provider, projectID,
		pb.Entity_ENTITY_REPOSITORIES, fetchByProps, &entityService.EntityCreationOptions{
			RegisterWithProvider:       true, // Create webhook
			PublishReconciliationEvent: true, // Publish reconciliation event
		})
	if err != nil {
		if errors.Is(err, validators.ErrPrivateRepoForbidden) ||
			errors.Is(err, validators.ErrArchivedRepoForbidden) {
			return nil, err
		}
		return nil, fmt.Errorf("error creating repository: %w", err)
	}

	// Convert to protobuf
	somePB, err := r.propSvc.EntityWithPropertiesAsProto(ctx, ewp, r.providerManager)
	if err != nil {
		return nil, fmt.Errorf("error converting entity to protobuf: %w", err)
	}

	pbRepo, ok := somePB.(*pb.Repository)
	if !ok {
		return nil, fmt.Errorf("couldn't convert to protobuf. unexpected type: %T", somePB)
	}

	// Telemetry logging
	logger.BusinessRecord(ctx).ProviderID = provider.ID
	logger.BusinessRecord(ctx).Project = projectID
	logger.BusinessRecord(ctx).Repository = ewp.Entity.ID

	return pbRepo, nil
}

// RepoPageSize is the default and maximum page size for listing repositories.
const RepoPageSize = 100

func (r *repositoryService) ListRepositories(
	ctx context.Context,
	projectID uuid.UUID,
	providerID uuid.UUID,
	cursor uuid.UUID,
	limit int,
) (ents []*models.EntityWithProperties, nextCursor uuid.UUID, outErr error) {
	if limit <= 0 {
		limit = RepoPageSize
	}
	if limit > RepoPageSize {
		limit = RepoPageSize
	}
	tx, err := r.store.BeginTransaction()
	if err != nil {
		return nil, uuid.Nil, fmt.Errorf("error starting transaction: %w", err)
	}

	defer func() {
		if outErr != nil {
			if err := tx.Rollback(); err != nil {
				log.Printf("error rolling back transaction: %v", err)
			}
		}
	}()

	qtx := r.store.GetQuerierWithTransaction(tx)

	// Fetch limit+1 rows to detect whether a next page exists
	// without returning an empty final page.
	repoEnts, err := qtx.GetEntitiesByTypePaginated(ctx, db.GetEntitiesByTypePaginatedParams{
		EntityType: db.EntitiesRepository,
		ProviderID: providerID,
		Projects:   []uuid.UUID{projectID},
		Cursor:     cursor,
		PageSize:   int32(limit + 1),
	})
	if err != nil {
		return nil, uuid.Nil, fmt.Errorf("error fetching repositories: %w", err)
	}

	ents = make([]*models.EntityWithProperties, 0, len(repoEnts))
	for _, ent := range repoEnts {
		ewp, err := r.propSvc.EntityWithPropertiesByID(ctx, ent.ID, projectID,
			service.CallBuilder().WithStoreOrTransaction(qtx))
		if err != nil {
			return nil, uuid.Nil, fmt.Errorf("error fetching properties for repository: %w", err)
		}

		if err := r.propSvc.RetrieveAllPropertiesForEntity(ctx, ewp, r.providerManager,
			service.ReadBuilder().WithStoreOrTransaction(qtx).TolerateStaleData()); err != nil {
			return nil, uuid.Nil, fmt.Errorf("error fetching properties for repository: %w", err)
		}

		ents = append(ents, ewp)
	}

	// We care about commiting the transaction since the `RetrieveAllPropertiesForEntity`
	// call above may have modified the properties of the entities
	if err := tx.Commit(); err != nil {
		return nil, uuid.Nil, fmt.Errorf("error committing transaction: %w", err)
	}

	// If we got limit+1 results, there is a next page. Trim the extra row.
	if len(ents) > limit {
		ents = ents[:limit]
		nextCursor = ents[len(ents)-1].Entity.ID
	}
	return ents, nextCursor, nil
}

func (r *repositoryService) GetRepositoryById(
	ctx context.Context,
	repositoryID uuid.UUID,
	projectID uuid.UUID,
) (*pb.Repository, error) {
	ewp, err := r.propSvc.EntityWithPropertiesByID(ctx, repositoryID, projectID, nil)
	if err != nil {
		return nil, fmt.Errorf("error fetching repository: %w", err)
	}

	// Verify the entity belongs to the correct project
	if ewp.Entity.ProjectID != projectID {
		return nil, sql.ErrNoRows
	}

	// Verify it's a repository entity
	if ewp.Entity.Type != pb.Entity_ENTITY_REPOSITORIES {
		return nil, fmt.Errorf("entity is not a repository")
	}

	// Retrieve all properties from provider
	if err := r.propSvc.RetrieveAllPropertiesForEntity(ctx, ewp, r.providerManager, nil); err != nil {
		return nil, fmt.Errorf("error fetching properties for repository: %w", err)
	}

	// Convert to protobuf
	somePB, err := r.propSvc.EntityWithPropertiesAsProto(ctx, ewp, r.providerManager)
	if err != nil {
		return nil, fmt.Errorf("error converting entity to protobuf: %w", err)
	}

	pbRepo, ok := somePB.(*pb.Repository)
	if !ok {
		return nil, fmt.Errorf("unexpected type: %T", somePB)
	}

	return pbRepo, nil
}

func (r *repositoryService) GetRepositoryByName(
	ctx context.Context,
	repoOwner string,
	repoName string,
	projectID uuid.UUID,
	providerName string,
) (*pb.Repository, error) {
	// Build the full repository name
	fullName := fmt.Sprintf("%s/%s", repoOwner, repoName)

	// Get provider ID from name if specified
	var providerID uuid.UUID
	if providerName != "" {
		prov, err := r.store.GetProviderByName(ctx, db.GetProviderByNameParams{
			Name:     providerName,
			Projects: []uuid.UUID{projectID},
		})
		if err != nil {
			return nil, fmt.Errorf("error fetching provider: %w", err)
		}
		providerID = prov.ID
	}

	// Search for repository by name property using V1 helper
	entities, err := r.store.GetTypedEntitiesByPropertyV1(
		ctx,
		db.EntitiesRepository,
		properties.PropertyName,
		fullName,
		db.GetTypedEntitiesOptions{
			ProjectID:  projectID,
			ProviderID: providerID,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("error searching for repository: %w", err)
	}

	if len(entities) == 0 {
		return nil, sql.ErrNoRows
	}
	if len(entities) > 1 {
		return nil, ambiguousRepoNameError(fullName)
	}

	ewp, err := r.propSvc.EntityWithPropertiesByID(ctx, entities[0].ID, projectID, nil)
	if err != nil {
		return nil, fmt.Errorf("error fetching repository: %w", err)
	}

	// Retrieve all properties from provider
	if err := r.propSvc.RetrieveAllPropertiesForEntity(ctx, ewp, r.providerManager, nil); err != nil {
		return nil, fmt.Errorf("error fetching properties for repository: %w", err)
	}

	// Convert to protobuf
	somePB, err := r.propSvc.EntityWithPropertiesAsProto(ctx, ewp, r.providerManager)
	if err != nil {
		return nil, fmt.Errorf("error converting entity to protobuf: %w", err)
	}

	pbRepo, ok := somePB.(*pb.Repository)
	if !ok {
		return nil, fmt.Errorf("unexpected type: %T", somePB)
	}

	return pbRepo, nil
}

func (r *repositoryService) DeleteByID(ctx context.Context, repositoryID uuid.UUID, projectID uuid.UUID) error {
	logger.BusinessRecord(ctx).Project = projectID
	logger.BusinessRecord(ctx).Repository = repositoryID

	ent, err := r.propSvc.EntityWithPropertiesByID(ctx, repositoryID, projectID, nil)
	if err != nil {
		return fmt.Errorf("error fetching repository: %w", err)
	}

	logger.BusinessRecord(ctx).ProviderID = ent.Entity.ProviderID

	prov, err := r.providerManager.InstantiateFromID(ctx, ent.Entity.ProviderID)
	if err != nil {
		return fmt.Errorf("error instantiating provider: %w", err)
	}

	return r.deleteRepository(ctx, prov, ent)
}

func (r *repositoryService) DeleteByName(
	ctx context.Context,
	repoOwner string,
	repoName string,
	projectID uuid.UUID,
	providerName string,
) error {
	logger.BusinessRecord(ctx).Project = projectID

	// Build the full repository name
	fullName := fmt.Sprintf("%s/%s", repoOwner, repoName)

	// Get provider ID from name if specified
	var providerID uuid.UUID
	if providerName != "" {
		prov, err := r.store.GetProviderByName(ctx, db.GetProviderByNameParams{
			Name:     providerName,
			Projects: []uuid.UUID{projectID},
		})
		if err != nil {
			return fmt.Errorf("error fetching provider: %w", err)
		}
		providerID = prov.ID
	}

	// Search for repository by name property using V1 helper
	entities, err := r.store.GetTypedEntitiesByPropertyV1(
		ctx,
		db.EntitiesRepository,
		properties.PropertyName,
		fullName,
		db.GetTypedEntitiesOptions{
			ProjectID:  projectID,
			ProviderID: providerID,
		},
	)
	if err != nil {
		return fmt.Errorf("error searching for repository: %w", err)
	}

	if len(entities) == 0 {
		return fmt.Errorf("error retrieving repository %s/%s in project %s: %w", repoOwner, repoName, projectID, sql.ErrNoRows)
	}
	if len(entities) > 1 {
		return ambiguousRepoNameError(fullName)
	}

	// Fetch the entity with properties
	ent, err := r.propSvc.EntityWithPropertiesByID(ctx, entities[0].ID, projectID, nil)
	if err != nil {
		return fmt.Errorf("error fetching repository: %w", err)
	}

	logger.BusinessRecord(ctx).Repository = ent.Entity.ID

	prov, err := r.providerManager.InstantiateFromID(ctx, ent.Entity.ProviderID)
	if err != nil {
		return fmt.Errorf("error instantiating provider: %w", err)
	}

	return r.deleteRepository(ctx, prov, ent)
}

func (r *repositoryService) deleteRepository(
	ctx context.Context, client provifv1.Provider, repo *models.EntityWithProperties,
) error {
	var err error

	err = client.DeregisterEntity(ctx, pb.Entity_ENTITY_REPOSITORIES, repo.Properties)
	if err != nil {
		zerolog.Ctx(ctx).Error().
			Dict("properties", repo.Properties.ToLogDict()).
			Err(err).Msg("error deregistering repo")
	}

	_, err = db.WithTransaction(r.store, func(t db.ExtendQuerier) (*pb.Repository, error) {
		// Remove the entity from the DB
		if err := t.DeleteEntity(ctx, db.DeleteEntityParams{
			ID:        repo.Entity.ID,
			ProjectID: repo.Entity.ProjectID,
		}); err != nil {
			return nil, fmt.Errorf("error deleting entity from DB: %w", err)
		}

		return nil, nil
	})

	if err != nil {
		return fmt.Errorf("error deleting repository: %w", err)
	}

	return nil
}
