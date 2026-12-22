// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package entity

import (
	"context"
	"errors"
	"fmt"

	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/entities/handlers/message"
	"github.com/mindersec/minder/internal/entities/handlers/strategies"
	"github.com/mindersec/minder/internal/entities/models"
	propertyService "github.com/mindersec/minder/internal/entities/properties/service"
	"github.com/mindersec/minder/internal/providers/manager"
	v1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/entities/properties"
)

// ErrUntrackedPullRequest distinguishes a missing local PR from a provider lookup failure.
var ErrUntrackedPullRequest = errors.New("pull request is not tracked")

type refreshEntityByUpstreamIDStrategy struct {
	propSvc propertyService.PropertiesService
	provMgr manager.ProviderManager
	store   db.Store
}

// NewRefreshEntityByUpstreamPropsStrategy creates a new refreshEntityByUpstreamIDStrategy.
func NewRefreshEntityByUpstreamPropsStrategy(
	propSvc propertyService.PropertiesService,
	provMgr manager.ProviderManager,
	store db.Store,
) strategies.GetEntityStrategy {
	return &refreshEntityByUpstreamIDStrategy{
		propSvc: propSvc,
		provMgr: provMgr,
		store:   store,
	}
}

// GetEntity refreshes an entity by its upstream ID.
func (r *refreshEntityByUpstreamIDStrategy) GetEntity(
	ctx context.Context, entMsg *message.HandleEntityAndDoMessage,
) (*models.EntityWithProperties, error) {
	getEnt, err := db.WithTransaction(r.store, func(t db.ExtendQuerier) (*models.EntityWithProperties, error) {
		ewp, err := getEntityInner(
			ctx,
			entMsg.Entity.Type, entMsg.Entity.GetByProps, entMsg.Hint,
			r.propSvc, propertyService.CallBuilder().WithStoreOrTransaction(t))
		if errors.Is(err, propertyService.ErrEntityNotFound) &&
			entMsg.Entity.Type == v1.Entity_ENTITY_PULL_REQUESTS && entMsg.Originator.Type == v1.Entity_ENTITY_REPOSITORIES &&
			entMsg.Entity.GetByProps[properties.PullRequestRegisterIfOpen] == true {
			return nil, ErrUntrackedPullRequest
		}
		if err != nil {
			return nil, fmt.Errorf("error getting entity: %w", err)
		}

		err = r.propSvc.RetrieveAllPropertiesForEntity(
			ctx, ewp, r.provMgr,
			propertyService.ReadBuilder().WithStoreOrTransaction(t))
		if err != nil {
			return nil, fmt.Errorf("error fetching entity: %w", err)
		}
		return ewp, nil
	})
	if err != nil {
		return nil, fmt.Errorf("error refreshing entity: %w", err)
	}

	return getEnt, nil
}

// GetName returns the name of the strategy. Used for debugging
func (*refreshEntityByUpstreamIDStrategy) GetName() string {
	return "refreshEntityByUpstreamIDStrategy"
}
