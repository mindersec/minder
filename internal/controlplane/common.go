// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package controlplane

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/engine/engcontext"
	entmodels "github.com/mindersec/minder/internal/entities/models"
	"github.com/mindersec/minder/internal/providers"
	"github.com/mindersec/minder/internal/providers/github/clients"
	ghprop "github.com/mindersec/minder/internal/providers/github/properties"
	"github.com/mindersec/minder/internal/util"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

const (
	defaultProvider = clients.Github
	githubURL       = "https://github.com"
)

var validRepoSlugRe = regexp.MustCompile(`(?i)^[-a-z0-9_\.]+\/[-a-z0-9_\.]+$`)

var (
	// ErrNoProjectInContext is returned when no project is found in the context
	ErrNoProjectInContext = errors.New("no project found in context")
)

// ProviderGetter is an interface that can be implemented by a context,
// since both the context V1 and V2 have a provider field
type ProviderGetter interface {
	GetProvider() string
}

// HasProtoContextV2 is an interface that can be implemented by a request
type HasProtoContextV2 interface {
	GetContext() *pb.ContextV2
}

// HasProtoContext is an interface that can be implemented by a request
type HasProtoContext interface {
	GetContext() *pb.Context
}

// providerError wraps an error with a user visible error message
func providerError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return util.UserVisibleError(codes.NotFound, "provider not found")
	}
	return fmt.Errorf("provider error: %w", err)
}

// getProviderByName resolves a provider in the project hierarchy and maps lookup
// failures (ErrProviderNotFoundBy and user-visible ambiguity errors) to gRPC errors.
func (s *Server) getProviderByName(
	ctx context.Context, projectID uuid.UUID, providerName string,
) (*db.Provider, error) {
	provider, err := s.providerStore.GetByName(ctx, projectID, providerName)
	if err == nil {
		return provider, nil
	}
	if _, ok := errors.AsType[providers.ErrProviderNotFoundBy](err); ok {
		return nil, util.UserVisibleError(codes.NotFound, "provider not found")
	}
	if niceErr, ok := errors.AsType[*util.NiceStatus](err); ok {
		return nil, niceErr
	}
	return nil, status.Errorf(codes.Internal, "cannot get provider: %v", err)
}

// getRemediationURLFromMetadata returns the "remediation URL". For now, this is
// the URL link to the PR
func getRemediationURLFromMetadata(data []byte, repoSlug string) (string, error) {
	// If no data, it means no PR is tracked.
	// So no error and we return an empty string.
	if len(data) == 0 {
		return "", nil
	}

	prData := &struct {
		Number int `json:"pr_number"`
	}{}

	if err := json.Unmarshal(data, prData); err != nil {
		return "", fmt.Errorf("unmarshalling pull request metadata: %w", err)
	}

	// Return before validating repoSlug: non-PR remediations (and non-GitHub
	// repos whose names do not match owner/repo) have no PR URL to format.
	if prData.Number <= 0 {
		return "", nil
	}

	if !validRepoSlugRe.MatchString(repoSlug) {
		return "", fmt.Errorf("invalid repository slug")
	}

	return fmt.Sprintf("%s/%s/pull/%d", githubURL, repoSlug, prData.Number), nil
}

// alertRepoSlug returns the "owner/repo" of the repository that a security
// advisory alert for efp is opened in, or "" when the entity type has no
// repository. For an artifact or a pull request that is the repository it
// belongs to, which its name does not give: an artifact is named after its
// package, and a pull request's name ends in its number.
func alertRepoSlug(efp *entmodels.EntityWithProperties) string {
	var owner, name string
	switch efp.Entity.Type {
	case pb.Entity_ENTITY_REPOSITORIES:
		owner = efp.Properties.GetProperty(ghprop.RepoPropertyOwner).GetString()
		name = efp.Properties.GetProperty(ghprop.RepoPropertyName).GetString()
		if owner == "" || name == "" {
			// A repository's name is its owner/repo.
			return efp.Entity.Name
		}
	case pb.Entity_ENTITY_ARTIFACTS:
		owner = efp.Properties.GetProperty(ghprop.ArtifactPropertyRepoOwner).GetString()
		name = efp.Properties.GetProperty(ghprop.ArtifactPropertyRepoName).GetString()
	case pb.Entity_ENTITY_PULL_REQUESTS:
		owner = efp.Properties.GetProperty(ghprop.PullPropertyRepoOwner).GetString()
		name = efp.Properties.GetProperty(ghprop.PullPropertyRepoName).GetString()
	case pb.Entity_ENTITY_UNSPECIFIED, pb.Entity_ENTITY_BUILD_ENVIRONMENTS, pb.Entity_ENTITY_RELEASE,
		pb.Entity_ENTITY_PIPELINE_RUN, pb.Entity_ENTITY_TASK_RUN, pb.Entity_ENTITY_BUILD:
		// These have no repository, so owner and name stay empty.
	}
	if owner == "" || name == "" {
		return ""
	}
	return owner + "/" + name
}

// getAlertURLFromMetadata is a helper function to get the alert URL from the alert metadata
func getAlertURLFromMetadata(data []byte, repoSlug string) (string, error) {
	// If there is no metadata, we know there is no alert
	if len(data) == 0 {
		return "", nil
	}

	// Define a struct to match the JSON structure
	jsonMeta := struct {
		GhsaId string `json:"ghsa_id"`
	}{}

	if err := json.Unmarshal(data, &jsonMeta); err != nil {
		return "", err
	}

	// Return before validating repoSlug: non-GHSA alerts have no advisory URL.
	if jsonMeta.GhsaId == "" {
		return "", nil
	}

	if !validRepoSlugRe.MatchString(repoSlug) {
		return "", fmt.Errorf("invalid repository slug")
	}

	return fmt.Sprintf(
		"%s/%s/security/advisories/%s", githubURL, repoSlug, jsonMeta.GhsaId,
	), nil
}

// GetProjectID retrieves the project ID from the request context.
func GetProjectID(ctx context.Context) uuid.UUID {
	entityCtx := engcontext.EntityFromContext(ctx)
	return entityCtx.Project.ID
}

// GetProviderName retrieves the provider name from the request context.
func GetProviderName(ctx context.Context) string {
	entityCtx := engcontext.EntityFromContext(ctx)
	return entityCtx.Provider.Name
}
