// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package controlplane

import (
	"context"
	"database/sql"
	"errors"

	"github.com/ThreeDotsLabs/watermill/message"
	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/engine/engcontext"
	"github.com/mindersec/minder/internal/logger"
	reconcilers "github.com/mindersec/minder/internal/reconcilers/messages"
	"github.com/mindersec/minder/internal/util"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/eventer/constants"
)

// CreateEntityReconciliationTask creates a task to reconcile the state of an entity
func (s *Server) CreateEntityReconciliationTask(ctx context.Context,
	in *pb.CreateEntityReconciliationTaskRequest) (
	*pb.CreateEntityReconciliationTaskResponse, error,
) {
	// Populated by EntityContextProjectInterceptor using incoming request
	entityCtx := engcontext.EntityFromContext(ctx)
	dbProvider, err := entityCtx.Validate(ctx, s.store, s.providerStore)
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "error in entity context: %v", err)
	}

	entity := in.GetEntity()

	if entity == nil {
		return nil, util.UserVisibleError(codes.InvalidArgument, "entity is required")
	}

	var entityType db.Entities

	switch entity.GetType() {
	case pb.Entity_ENTITY_REPOSITORIES:
		entityType = db.EntitiesRepository
	case pb.Entity_ENTITY_ARTIFACTS:
		entityType = db.EntitiesArtifact
	case pb.Entity_ENTITY_PULL_REQUESTS:
		entityType = db.EntitiesPullRequest
	case pb.Entity_ENTITY_UNSPECIFIED,
		pb.Entity_ENTITY_BUILD_ENVIRONMENTS,
		pb.Entity_ENTITY_RELEASE,
		pb.Entity_ENTITY_PIPELINE_RUN,
		pb.Entity_ENTITY_TASK_RUN,
		pb.Entity_ENTITY_BUILD:
		return nil, util.UserVisibleError(codes.InvalidArgument, "entity type %s is not supported", entity.GetType())
	default:
		return nil, util.UserVisibleError(codes.InvalidArgument, "entity type %s is not supported", entity.GetType())
	}

	if entity.GetId() == "" {
		// Look up ID given name
		dbEntity, err := s.store.GetEntityByName(ctx, db.GetEntityByNameParams{
			ProjectID:  entityCtx.Project.ID,
			EntityType: entityType,
			Name:       entity.GetName(),
			ProviderID: dbProvider.ID,
		})
		if err != nil {
			return nil, util.UserVisibleError(codes.NotFound,
				"Unable to find entity %q of type %s in provider %s",
				entity.GetName(),
				entityType,
				entityCtx.Provider.Name,
			)
		}
		entity.Id = dbEntity.ID.String()
	}

	msg, err := getEntityReconciliationMessage(ctx, s.store, entity.GetId(), entityType, entityCtx)
	if err != nil {
		return nil, err
	}

	// This is a non-fatal error, so we'll just log it and continue with the next ones
	if err := s.evt.Publish(constants.TopicQueueReconcileRepoInit, msg); err != nil {
		zerolog.Ctx(ctx).Error().Err(err).Msg("error publishing reconciler event")
	}

	return &pb.CreateEntityReconciliationTaskResponse{}, nil
}

func getEntityReconciliationMessage(ctx context.Context, store db.Store,
	entityIdString string, entityType db.Entities, entityCtx engcontext.EntityContext) (*message.Message, error) {
	entityUUID, err := uuid.Parse(entityIdString)
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "error parsing entity id: %v", err)
	}

	// Fetch entity by ID, scoped to the project
	ent, err := store.GetEntityByIDAndProject(ctx, db.GetEntityByIDAndProjectParams{
		ID:        entityUUID,
		ProjectID: entityCtx.Project.ID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, util.UserVisibleError(codes.NotFound, "entity not found")
	} else if err != nil {
		return nil, status.Errorf(codes.Internal, "cannot read entity: %v", err)
	}

	// Verify the entity matches the requested type, otherwise a request for
	// one entity type could be routed as another.
	if ent.EntityType != entityType {
		return nil, util.UserVisibleError(codes.NotFound, "entity not found")
	}

	// Telemetry logging
	logger.BusinessRecord(ctx).ProviderID = ent.ProviderID
	logger.BusinessRecord(ctx).Project = ent.ProjectID
	logger.BusinessRecord(ctx).Entity = ent.ID
	if ent.EntityType == db.EntitiesRepository {
		logger.BusinessRecord(ctx).Repository = ent.ID
	}

	// This message and topic are type-agnostic: the reconciler forwards the
	// entity ID to the refresh-and-evaluate handler for any entity type.
	msg, err := reconcilers.NewRepoReconcilerMessage(ent.ProviderID, ent.ID, ent.ProjectID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "error getting reconciler message: %v", err)
	}
	return msg, nil
}
