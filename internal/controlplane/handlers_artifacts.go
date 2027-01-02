// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package controlplane

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/engine/engcontext"
	propsvc "github.com/mindersec/minder/internal/entities/properties/service"
	"github.com/mindersec/minder/internal/logger"
	ghprops "github.com/mindersec/minder/internal/providers/github/properties"
	"github.com/mindersec/minder/internal/util"
	"github.com/mindersec/minder/internal/util/ptr"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/entities/properties"
	v1 "github.com/mindersec/minder/pkg/providers/v1"
)

// ListArtifacts lists all artifacts for a given project and provider
// nolint:gocyclo
func (s *Server) ListArtifacts(ctx context.Context, in *pb.ListArtifactsRequest) (*pb.ListArtifactsResponse, error) {
	entityCtx := engcontext.EntityFromContext(ctx)
	projectID := entityCtx.Project.ID
	providerName := entityCtx.Provider.Name

	// Telemetry logging
	logger.BusinessRecord(ctx).Provider = providerName
	logger.BusinessRecord(ctx).Project = projectID

	// Pass errors through unwrapped: UserVisibleErrors reach the user, and the
	// middleware sanitizes anything else.
	artifactFilter, err := parseArtifactListFrom(s.store, in.From)
	if err != nil {
		return nil, err
	}

	// getProviderByName also resolves an empty name and a provider that
	// belongs to a parent project.
	dbProvider, err := s.getProviderByName(ctx, projectID, providerName)
	if err != nil {
		return nil, err
	}

	artifacts, err := artifactFilter.listArtifacts(ctx, dbProvider, projectID)
	if err != nil {
		return nil, fmt.Errorf("failed to list artifacts: %w", err)
	}

	if len(artifacts) == 0 {
		return &pb.ListArtifactsResponse{}, nil
	}

	// All rows belong to the same provider. Convert the stored properties
	// without refreshing each artifact from the upstream registry.
	provider, err := s.providerManager.InstantiateFromID(ctx, artifacts[0].ProviderID)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		zerolog.Ctx(ctx).Error().Err(err).Str("provider_id", artifacts[0].ProviderID.String()).
			Msg("failed to load provider, listing artifacts with entity fields only")
		provider = nil
	}

	results := make([]*pb.Artifact, 0, len(artifacts))
	for _, ent := range artifacts {
		var artifact *pb.Artifact
		if provider != nil {
			artifact, err = artifactFromStoredProperties(provider, ent.Properties)
			if err != nil {
				zerolog.Ctx(ctx).Error().Err(err).Str("entity_id", ent.ID.String()).
					Msg("failed to load artifact properties, using entity fields only")
			}
		}
		if artifact == nil {
			artifact = &pb.Artifact{}
		}

		// Keep the entity UUID and registered name, including any image tag.
		artifact.ArtifactPk = ent.ID.String()
		artifact.Name = ent.Name
		artifact.Context = &pb.Context{Provider: &dbProvider.Name, Project: ptr.Ptr(projectID.String())}
		if artifact.CreatedAt == nil {
			// Docker Hub and Quay do not supply an artifact creation time.
			artifact.CreatedAt = timestamppb.New(ent.CreatedAt)
		}
		results = append(results, artifact)
	}
	return &pb.ListArtifactsResponse{Results: results}, nil
}

func artifactFromStoredProperties(provider v1.Provider, data json.RawMessage) (*pb.Artifact, error) {
	props, err := db.PropMapFromJSON(data)
	if err != nil {
		return nil, fmt.Errorf("failed to read properties: %w", err)
	}
	msg, err := provider.PropertiesToProtoMessage(pb.Entity_ENTITY_ARTIFACTS, properties.NewProperties(props))
	if err != nil {
		return nil, fmt.Errorf("failed to convert artifact: %w", err)
	}
	artifact, ok := msg.(*pb.Artifact)
	if !ok || artifact == nil {
		return nil, fmt.Errorf("expected a non-nil artifact, got %T", msg)
	}
	return artifact, nil
}

// GetArtifactByName gets an artifact by name
// nolint:gocyclo
func (s *Server) GetArtifactByName(ctx context.Context, in *pb.GetArtifactByNameRequest) (*pb.GetArtifactByNameResponse, error) {
	entityCtx := engcontext.EntityFromContext(ctx)
	projectID := entityCtx.Project.ID
	providerName := entityCtx.Provider.Name

	logger.BusinessRecord(ctx).Provider = providerName

	// Get provider ID from name
	provider, err := s.getProviderByName(ctx, projectID, providerName)
	if err != nil {
		return nil, err
	}

	lookupName, wantRepo, err := artifactLookupName(in.Name, provider.Class)
	if err != nil {
		return nil, err
	}

	entities, err := s.store.GetTypedEntitiesByPropertyV1(
		ctx,
		db.EntitiesArtifact,
		properties.PropertyName,
		lookupName,
		db.GetTypedEntitiesOptions{
			ProjectID:  projectID,
			ProviderID: provider.ID,
		},
	)
	if err != nil {
		return nil, status.Errorf(codes.Unknown, "failed to search artifact: %s", err)
	}

	if len(entities) == 0 {
		return nil, util.UserVisibleError(codes.NotFound, "artifact not found")
	}

	// Fetch the entity with properties
	ewp, err := s.props.EntityWithPropertiesByID(ctx, entities[0].ID, projectID, nil)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) || errors.Is(err, propsvc.ErrEntityNotFound) {
			return nil, util.UserVisibleError(codes.NotFound, "artifact not found")
		}
		return nil, status.Errorf(codes.Unknown, "failed to get artifact: %s", err)
	}

	// Validate the artifact belongs to the requested repository
	if wantRepo != "" {
		storedRepo := ewp.Properties.GetProperty(ghprops.ArtifactPropertyRepo).GetString()
		if storedRepo != "" && storedRepo != wantRepo {
			return nil, util.UserVisibleError(codes.NotFound, "artifact not found")
		}
	}

	// Retrieve all properties from provider
	if err := s.props.RetrieveAllPropertiesForEntity(ctx, ewp, s.providerManager, nil); err != nil {
		return nil, fmt.Errorf("error fetching properties for artifact: %w", err)
	}

	// Convert to protobuf
	somePB, err := s.props.EntityWithPropertiesAsProto(ctx, ewp, s.providerManager)
	if err != nil {
		return nil, fmt.Errorf("error converting entity to protobuf: %w", err)
	}

	pbArtifact, ok := somePB.(*pb.Artifact)
	if !ok {
		return nil, fmt.Errorf("unexpected type: %T", somePB)
	}
	pbArtifact.ArtifactPk = ewp.Entity.ID.String()

	// Telemetry logging
	logger.BusinessRecord(ctx).ProviderID = ewp.Entity.ProviderID
	logger.BusinessRecord(ctx).Project = ewp.Entity.ProjectID
	logger.BusinessRecord(ctx).Artifact = ewp.Entity.ID
	if ewp.Entity.OriginatedFrom != uuid.Nil {
		logger.BusinessRecord(ctx).Repository = ewp.Entity.OriginatedFrom
	}

	return &pb.GetArtifactByNameResponse{
		Artifact: pbArtifact,
		Versions: nil, // explicitly nil, will probably deprecate that field later
	}, nil
}

// artifactLookupName returns the PropertyName to look an artifact up by and,
// for GitHub-backed providers, the "owner/repo" the artifact must belong to.
func artifactLookupName(name string, class db.ProviderClass) (lookupName, wantRepo string, err error) {
	switch class {
	case db.ProviderClassGithub, db.ProviderClassGithubApp:
		// Requests use "owner/repo/name"; the PropertyName is stored as "owner/name".
		nameParts := strings.Split(name, "/")
		if len(nameParts) < 3 {
			return "", "", util.UserVisibleError(codes.InvalidArgument,
				"invalid artifact name user repoOwner/repoName/artifactName")
		}
		repoOwner := nameParts[0]
		return repoOwner + "/" + strings.Join(nameParts[2:], "/"), repoOwner + "/" + nameParts[1], nil
	case db.ProviderClassDockerhub, db.ProviderClassQuay:
		// Container registry providers store the name exactly as registered,
		// e.g. "alpine:latest".
		if name == "" {
			return "", "", util.UserVisibleError(codes.InvalidArgument, "artifact name is required")
		}
		return name, "", nil
	case db.ProviderClassGhcr, db.ProviderClassGitlab:
		// Listed so the exhaustive linter flags any newly added class.
		// Neither class supports looking artifacts up by name.
		fallthrough
	default:
		return "", "", util.UserVisibleError(codes.InvalidArgument,
			"looking up artifacts by name is not supported for provider class %q", class)
	}
}

// GetArtifactById gets an artifact by id
// nolint:gocyclo
func (s *Server) GetArtifactById(ctx context.Context, in *pb.GetArtifactByIdRequest) (*pb.GetArtifactByIdResponse, error) {
	entityCtx := engcontext.EntityFromContext(ctx)
	projectID := entityCtx.Project.ID

	parsedArtifactID, err := uuid.Parse(in.Id)
	if err != nil {
		return nil, util.UserVisibleError(codes.InvalidArgument, "invalid artifact ID")
	}

	// Fetch artifact entity
	ewp, err := s.props.EntityWithPropertiesByID(ctx, parsedArtifactID, projectID, nil)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) || errors.Is(err, propsvc.ErrEntityNotFound) {
			return nil, util.UserVisibleError(codes.NotFound, "artifact not found")
		}
		return nil, status.Errorf(codes.Unknown, "failed to get artifact: %s", err)
	}

	// Verify the entity belongs to the correct project
	if ewp.Entity.ProjectID != projectID {
		return nil, util.UserVisibleError(codes.NotFound, "artifact not found")
	}

	// Verify it's an artifact entity
	if ewp.Entity.Type != pb.Entity_ENTITY_ARTIFACTS {
		return nil, util.UserVisibleError(codes.InvalidArgument, "entity is not an artifact")
	}

	// Retrieve all properties from provider
	if err := s.props.RetrieveAllPropertiesForEntity(ctx, ewp, s.providerManager, nil); err != nil {
		return nil, fmt.Errorf("error fetching properties for artifact: %w", err)
	}

	// Convert to protobuf
	somePB, err := s.props.EntityWithPropertiesAsProto(ctx, ewp, s.providerManager)
	if err != nil {
		return nil, fmt.Errorf("error converting entity to protobuf: %w", err)
	}

	pbArtifact, ok := somePB.(*pb.Artifact)
	if !ok {
		return nil, fmt.Errorf("unexpected type: %T", somePB)
	}
	pbArtifact.ArtifactPk = ewp.Entity.ID.String()

	// Telemetry logging
	logger.BusinessRecord(ctx).ProviderID = ewp.Entity.ProviderID
	logger.BusinessRecord(ctx).Project = ewp.Entity.ProjectID
	logger.BusinessRecord(ctx).Artifact = ewp.Entity.ID
	if ewp.Entity.OriginatedFrom != uuid.Nil {
		logger.BusinessRecord(ctx).Repository = ewp.Entity.OriginatedFrom
	}

	return &pb.GetArtifactByIdResponse{
		Artifact: pbArtifact,
		Versions: nil, // explicitly nil, will probably deprecate that field later
	}, nil
}

type artifactSource string

const (
	artifactSourceRepo artifactSource = "repository"
)

type artifactListFilter struct {
	store db.Store

	repoSlugList []string
	source       artifactSource
	filter       string
}

func parseArtifactListFrom(store db.Store, from string) (*artifactListFilter, error) {
	if from == "" {
		return &artifactListFilter{
			store:  store,
			source: artifactSourceRepo,
		}, nil
	}

	parts := strings.Split(from, "=")
	if len(parts) != 2 {
		return nil, util.UserVisibleError(codes.InvalidArgument, "invalid filter, use format: <source>=<filter>")
	}

	source := parts[0]
	filter := parts[1]

	var repoSlugList []string

	switch source {
	case string(artifactSourceRepo):
		repoSlugList = strings.Split(filter, ",")
	default:
		return nil, util.UserVisibleError(codes.InvalidArgument, "invalid filter source, only repository is supported")
	}

	return &artifactListFilter{
		store:        store,
		source:       artifactSource(source),
		filter:       filter,
		repoSlugList: repoSlugList,
	}, nil
}

func (filter *artifactListFilter) listArtifacts(
	ctx context.Context, provider *db.Provider, projectID uuid.UUID,
) ([]db.GetEntitiesWithPropsRow, error) {
	if filter.source != artifactSourceRepo {
		// just repos are supported now and we should never get here
		// when we support more, we turn this into an if-else or a switch
		return nil, nil
	}

	// Get all artifact entities for this provider/project
	artifactEnts, err := filter.store.GetEntitiesWithProps(ctx, db.GetEntitiesWithPropsParams{
		EntityType: db.NullEntities{Entities: db.EntitiesArtifact, Valid: true},
		Limit:      math.MaxInt64, // ListArtifacts is not paginated.
		ProviderID: provider.ID,
		Projects:   []uuid.UUID{projectID},
	})
	if err != nil {
		return nil, fmt.Errorf("failed to get artifact entities: %w", err)
	}

	if len(filter.repoSlugList) == 0 {
		return artifactEnts, nil
	}

	// Resolve repo slugs to entity IDs once, before the loop.
	// repoSlugList contains GitHub repository slugs (owner/repo format).
	// Artifacts are included only if their OriginatedFrom repo matches one of
	// these slugs. This is a GitHub-specific concept; DockerHub and Quay.io
	// providers do not populate OriginatedFrom in the same way.
	allowedRepoIDs := make(map[uuid.UUID]struct{}, len(filter.repoSlugList))
	for _, slug := range filter.repoSlugList {
		repoEnt, err := filter.store.GetEntityByName(ctx, db.GetEntityByNameParams{
			ProjectID:  projectID,
			EntityType: db.EntitiesRepository,
			Name:       slug,
			ProviderID: provider.ID,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			return nil, fmt.Errorf("failed to look up repository %q: %w", slug, err)
		}
		allowedRepoIDs[repoEnt.ID] = struct{}{}
	}

	return slices.DeleteFunc(artifactEnts, func(ent db.GetEntitiesWithPropsRow) bool {
		_, allowed := allowedRepoIDs[ent.OriginatedFrom.UUID]
		return !ent.OriginatedFrom.Valid || !allowed
	}), nil
}
