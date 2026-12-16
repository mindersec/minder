// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package reconcilers

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/ThreeDotsLabs/watermill/message"
	"github.com/go-playground/validator/v10"
	"github.com/google/go-github/v63/github"
	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/mindersec/minder/internal/db"
	entityMessage "github.com/mindersec/minder/internal/entities/handlers/message"
	ghprop "github.com/mindersec/minder/internal/providers/github/properties"
	"github.com/mindersec/minder/internal/reconcilers/messages"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/entities/properties"
	"github.com/mindersec/minder/pkg/eventer/constants"
	providerv1 "github.com/mindersec/minder/pkg/providers/v1"
)

// handleRepoReconcilerEvent handles events coming from the reconciler topic
func (r *Reconciler) handleRepoReconcilerEvent(msg *message.Message) error {
	var evt messages.RepoReconcilerEvent
	if err := json.Unmarshal(msg.Payload, &evt); err != nil {
		// We don't return the event since there's no use
		// retrying it if it's invalid.
		log.Printf("error unmarshalling event: %v", err)
		return nil
	}

	// validate event
	validate := validator.New()
	if err := validate.Struct(&evt); err != nil {
		// We don't return the event since there's no use
		// retrying it if it's invalid.
		log.Printf("error validating event: %v", err)
		return nil
	}

	ctx := msg.Context()
	log.Printf("handling reconciler event for project %s and repository %s", evt.Project.String(), evt.EntityID.String())
	return r.handleRepositoryReconcilerEvent(ctx, &evt)
}

// handleRepositoryReconcilerEvent refreshes a repository and discovers its open pull requests.
func (r *Reconciler) handleRepositoryReconcilerEvent(ctx context.Context, evt *messages.RepoReconcilerEvent) error {
	entRefresh := entityMessage.NewEntityRefreshAndDoMessage().
		WithEntityID(evt.EntityID)

	m := message.NewMessage(uuid.New().String(), nil)
	if err := entRefresh.ToMessage(m); err != nil {
		zerolog.Ctx(ctx).Error().Err(err).Msg("error marshalling message")
		// no point in retrying, so we return nil
		return nil
	}

	if evt.EntityID == uuid.Nil {
		// this might happen if we process old messages during an upgrade, but there's no point in retrying
		zerolog.Ctx(ctx).Error().Msg("entityID is nil")
		return nil
	}

	m.SetContext(ctx)
	if err := r.evt.Publish(constants.TopicQueueRefreshEntityByIDAndEvaluate, m); err != nil {
		// we retry in case watermill is having a bad day
		return fmt.Errorf("error publishing message: %w", err)
	}

	if evt.DiscoverPullRequests {
		return r.reconcileOpenPullRequests(ctx, evt)
	}
	return nil
}

// reconcileOpenPullRequests registers pull requests that predate the repository webhook.
func (r *Reconciler) reconcileOpenPullRequests(ctx context.Context, evt *messages.RepoReconcilerEvent) error {
	provider, err := r.providerManager.InstantiateFromID(ctx, evt.Provider)
	if err != nil {
		return fmt.Errorf("error instantiating provider: %w", err)
	}
	gh, ok := provider.(providerv1.GitHub)
	if !ok {
		return nil
	}

	repo, err := r.repos.GetRepositoryById(ctx, evt.EntityID, evt.Project)
	if err != nil {
		return fmt.Errorf("error fetching repository: %w", err)
	}

	repoProps := properties.NewProperties(map[string]any{
		properties.PropertyUpstreamID: properties.NumericalValueToUpstreamID(repo.GetRepoId()),
	})
	pullFetcher := ghprop.NewPullRequestFetcher()
	const perPage = 100
	for page := 1; ; page++ {
		prs, err := gh.ListPullRequests(ctx, repo.GetOwner(), repo.GetName(), &github.PullRequestListOptions{
			State:       "open",
			ListOptions: github.ListOptions{Page: page, PerPage: perPage},
		})
		if err != nil {
			return fmt.Errorf("error listing open pull requests: %w", err)
		}

		for _, pr := range prs {
			pullProps := properties.NewProperties(map[string]any{
				properties.PropertyUpstreamID: properties.NumericalValueToUpstreamID(pr.GetID()),
				ghprop.PullPropertyRepoName:   repo.GetName(),
				ghprop.PullPropertyRepoOwner:  repo.GetOwner(),
				ghprop.PullPropertyNumber:     int64(pr.GetNumber()),
				ghprop.PullPropertyAction:     "opened",
			})
			name, err := pullFetcher.GetName(pullProps)
			if err != nil {
				return fmt.Errorf("error naming pull request: %w", err)
			}
			nameProp, err := properties.NewProperty(name)
			if err != nil {
				return fmt.Errorf("error creating pull request name: %w", err)
			}
			pullProps.SetProperty(properties.PropertyName, nameProp)

			prMsg := entityMessage.NewEntityRefreshAndDoMessage().
				WithEntity(pb.Entity_ENTITY_PULL_REQUESTS, pullProps).
				WithOriginator(pb.Entity_ENTITY_REPOSITORIES, repoProps).
				WithProviderImplementsHint(string(db.ProviderTypeGithub))
			m := message.NewMessage(uuid.New().String(), nil)
			if err := prMsg.ToMessage(m); err != nil {
				return fmt.Errorf("error marshalling pull request message: %w", err)
			}
			m.SetContext(ctx)
			if err := r.evt.Publish(constants.TopicQueueOriginatingEntityAdd, m); err != nil {
				return fmt.Errorf("error publishing pull request message: %w", err)
			}
		}
		if len(prs) < perPage {
			return nil
		}
	}
}
