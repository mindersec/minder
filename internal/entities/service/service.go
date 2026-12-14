// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package service contains the service layer for entity instances
package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/engine/entities"
	"github.com/mindersec/minder/internal/entities/models"
	propService "github.com/mindersec/minder/internal/entities/properties/service"
	"github.com/mindersec/minder/internal/providers/manager"
	"github.com/mindersec/minder/internal/util"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	provifv1 "github.com/mindersec/minder/pkg/providers/v1"
)

//go:generate go run go.uber.org/mock/mockgen -package mock_$GOPACKAGE -destination=./mock/$GOFILE -source=./$GOFILE

// ErrEntityNotFound is returned when an entity is not found
var ErrEntityNotFound = errors.New("entity not found")

// EntityService encapsulates logic related to entity instances
type EntityService interface {
	// ListEntities retrieves all entities for the specific project and provider
	ListEntities(
		ctx context.Context,
		projectID uuid.UUID,
		providerID uuid.UUID,
		entityType pb.Entity,
		cursor string,
		limit int64,
	) ([]*pb.EntityInstance, string, error)

	// GetEntityByID retrieves an entity by its ID
	GetEntityByID(
		ctx context.Context,
		entityID uuid.UUID,
		projectID uuid.UUID,
	) (*pb.EntityInstance, error)

	// GetEntityByName retrieves an entity by its name
	GetEntityByName(
		ctx context.Context,
		name string,
		projectID uuid.UUID,
		providerID uuid.UUID,
		entityType pb.Entity,
	) (*pb.EntityInstance, error)

	// DeleteEntityByID deletes an entity by its ID
	DeleteEntityByID(
		ctx context.Context,
		entityID uuid.UUID,
		projectID uuid.UUID,
	) error
}

type entityService struct {
	store           db.Store
	propSvc         propService.PropertiesService
	providerManager manager.ProviderManager
}

// NewEntityService creates a new instance of the EntityService interface
func NewEntityService(
	store db.Store,
	propSvc propService.PropertiesService,
	providerManager manager.ProviderManager,
) EntityService {
	return &entityService{
		store:           store,
		propSvc:         propSvc,
		providerManager: providerManager,
	}
}

// ListEntities retrieves entities for the specific project and provider.
// If entityType is unspecified, all entity types will be returned.
// Pagination is supported via the cursor and limit parameters; an empty
// input cursor will return the first page, and an empty next cursor
// indicates the end of the list.
func (s *entityService) ListEntities(
	ctx context.Context,
	projectID uuid.UUID,
	providerID uuid.UUID,
	entityType pb.Entity,
	cursor string,
	limit int64,
) ([]*pb.EntityInstance, string, error) {
	l := zerolog.Ctx(ctx).With().
		Str("projectID", projectID.String()).
		Str("providerID", providerID.String()).
		Str("entityType", entityType.String()).
		Logger()

	var err error
	dbEntityType := db.NullEntities{
		Valid: false,
	}
	if entityType != pb.Entity_ENTITY_UNSPECIFIED {
		dbEntityType.Valid = true
		// Convert pb.Entity to db.Entities
		dbEntityType.Entities, err = entities.EntityTypeToDBType(entityType)
		if err != nil {
			return nil, "", fmt.Errorf("failed to convert entity type: %w", err)
		}
	}

	// Parse cursor if provided
	firstElement := uuid.Nil
	if cursor != "" {
		firstElement, err = uuid.Parse(cursor)
		if err != nil {
			return nil, "", util.UserVisibleError(codes.InvalidArgument, "invalid cursor format")
		}
	}

	// Set up query parameters
	const maxFetchLimit = 100
	if limit <= 0 {
		limit = maxFetchLimit
	}
	if limit > maxFetchLimit {
		return nil, "", util.UserVisibleError(codes.InvalidArgument, "limit too high, max is %d", maxFetchLimit)
	}

	// Get entities from database
	tx, err := s.store.BeginTransaction()
	if err != nil {
		return nil, "", fmt.Errorf("error starting transaction: %w", err)
	}
	defer func() {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			l.Error().Err(err).Msg("error rolling back transaction")
		}
	}()

	qtx := s.store.GetQuerierWithTransaction(tx)

	found, err := qtx.GetEntitiesWithProps(ctx, db.GetEntitiesWithPropsParams{
		EntityType: dbEntityType,
		ProviderID: providerID,
		Projects:   []uuid.UUID{projectID},
		Cursor:     firstElement,
		Limit:      limit + 1,
	})
	if err != nil {
		return nil, "", fmt.Errorf("error fetching entities: %w", err)
	}

	// Convert to EntityWithProperties and fetch properties
	var results []*pb.EntityInstance
	var nextCursor string

	// We fetch one extra row so that we can determine if there are more results
	// This saves the client from doing a zero-row fetch later, at a cost of slightly
	// more row fetches.
	if len(found) > int(limit) {
		nextCursor = found[limit].ID.String()
		found = found[:limit]
	}

	for i, entity := range found {
		ei := db.EntityInstance{
			ID:             entity.ID,
			EntityType:     entity.EntityType,
			Name:           entity.Name,
			ProjectID:      entity.ProjectID,
			ProviderID:     entity.ProviderID,
			CreatedAt:      entity.CreatedAt,
			OriginatedFrom: entity.OriginatedFrom,
		}
		ewp, err := s.propSvc.PropertiesFromJSON(ei, found[i].Properties, propService.CallBuilder().WithStoreOrTransaction(qtx))
		if err != nil {
			return nil, "", fmt.Errorf("error fetching properties for entity: %w", err)
		}
		// Convert to protobuf
		pbEntity := entityInstanceToProto(ewp)
		pbEntity.Context.Provider = entity.ProviderName.String // If null, will store empty string, which is fine

		results = append(results, pbEntity)
	}

	return results, nextCursor, nil
}

func (s *entityService) GetEntityByID(
	ctx context.Context,
	entityID uuid.UUID,
	projectID uuid.UUID,
) (*pb.EntityInstance, error) {
	// Get entity from database, scoped to the project.
	// TODO(#4419): EntityWithPropertiesByID below fetches the entity again.
	// Collapse this into a single project-scoped fetch once it takes a project.
	_, err := s.store.GetEntityByIDAndProject(ctx, db.GetEntityByIDAndProjectParams{
		ID:        entityID,
		ProjectID: projectID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, status.Errorf(codes.NotFound, "entity not found")
		}
		return nil, fmt.Errorf("error fetching entity: %w", err)
	}

	// Get properties
	ewp, err := s.propSvc.EntityWithPropertiesByID(ctx, entityID, nil)
	if err != nil {
		return nil, fmt.Errorf("error fetching properties for entity: %w", err)
	}

	if err := s.propSvc.RetrieveAllPropertiesForEntity(ctx, ewp, s.providerManager,
		propService.ReadBuilder().TolerateStaleData()); err != nil {
		return nil, fmt.Errorf("error fetching properties for entity: %w", err)
	}

	// Convert to protobuf
	return entityInstanceToProto(ewp), nil
}

func (s *entityService) GetEntityByName(
	ctx context.Context,
	name string,
	projectID uuid.UUID,
	providerID uuid.UUID,
	entityType pb.Entity,
) (*pb.EntityInstance, error) {
	// Convert pb.Entity to db.Entities
	dbEntityType, err := entities.EntityTypeToDBType(entityType)
	if err != nil {
		return nil, fmt.Errorf("failed to convert entity type: %w", err)
	}

	// Get entity from database
	entity, err := s.store.GetEntityByName(ctx, db.GetEntityByNameParams{
		Name:       name,
		ProjectID:  projectID,
		ProviderID: providerID,
		EntityType: dbEntityType,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, status.Errorf(codes.NotFound, "entity not found")
		}
		return nil, fmt.Errorf("error fetching entity: %w", err)
	}

	// Get properties
	ewp, err := s.propSvc.EntityWithPropertiesByID(ctx, entity.ID, nil)
	if err != nil {
		return nil, fmt.Errorf("error fetching properties for entity: %w", err)
	}

	if err := s.propSvc.RetrieveAllPropertiesForEntity(ctx, ewp, s.providerManager,
		propService.ReadBuilder().TolerateStaleData()); err != nil {
		return nil, fmt.Errorf("error fetching properties for entity: %w", err)
	}

	// Convert to protobuf
	return entityInstanceToProto(ewp), nil
}

// DeregisterAndDeleteEntity deregisters an entity from its provider and deletes it from the database.
// Deregistration failures are logged rather than aborting the database deletion.
func DeregisterAndDeleteEntity(
	ctx context.Context,
	store db.Store,
	client provifv1.Provider,
	ent *models.EntityWithProperties,
) error {
	if client != nil {
		if err := client.DeregisterEntity(ctx, ent.Entity.Type, ent.Properties); err != nil {
			zerolog.Ctx(ctx).Error().
				Dict("properties", ent.Properties.ToLogDict()).
				Err(err).Msg("error deregistering entity")
		}
	}

	_, err := db.WithTransaction(store, func(t db.ExtendQuerier) (struct{}, error) {
		if err := t.DeleteEntity(ctx, db.DeleteEntityParams{
			ID:        ent.Entity.ID,
			ProjectID: ent.Entity.ProjectID,
		}); err != nil {
			return struct{}{}, fmt.Errorf("error deleting entity from DB: %w", err)
		}

		return struct{}{}, nil
	})
	if err != nil {
		return fmt.Errorf("error deleting entity: %w", err)
	}

	return nil
}

func (s *entityService) DeleteEntityByID(
	ctx context.Context,
	entityID uuid.UUID,
	projectID uuid.UUID,
) error {
	// Get entity to verify it exists and belongs to the project
	entity, err := s.store.GetEntityByIDAndProject(ctx, db.GetEntityByIDAndProjectParams{
		ID:        entityID,
		ProjectID: projectID,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return status.Errorf(codes.NotFound, "entity not found")
		}
		return fmt.Errorf("error fetching entity: %w", err)
	}

	ewp, err := s.propSvc.EntityWithPropertiesByID(ctx, entity.ID, nil)
	if err != nil {
		return fmt.Errorf("error fetching properties for entity: %w", err)
	}

	prov, err := s.providerManager.InstantiateFromID(ctx, entity.ProviderID)
	if err != nil {
		zerolog.Ctx(ctx).Error().
			Str("provider_id", entity.ProviderID.String()).
			Str("entity_id", entity.ID.String()).
			Err(err).Msg("error instantiating provider during entity deletion")
		prov = nil
	}

	return DeregisterAndDeleteEntity(ctx, s.store, prov, ewp)
}

// Helper functions

// entityInstanceToProto converts an EntityWithProperties to a pb.EntityInstance
func entityInstanceToProto(ewp *models.EntityWithProperties) *pb.EntityInstance {
	// Convert properties to structpb.Struct
	propsStruct := ewp.Properties.ToProtoStruct()

	return &pb.EntityInstance{
		Id: ewp.Entity.ID.String(),
		Context: &pb.ContextV2{
			ProjectId: ewp.Entity.ProjectID.String(),
			// Provider:  "", // This would need to be filled in from the provider name
		},
		Name:          ewp.Entity.Name,
		Type:          ewp.Entity.Type,
		Properties:    propsStruct,
		OriginatingId: ewp.Entity.OriginatedFrom.String(),
	}
}
