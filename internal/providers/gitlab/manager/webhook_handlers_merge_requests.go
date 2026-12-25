// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package manager

import (
	"fmt"
	"net/http"

	"github.com/ThreeDotsLabs/watermill/message"
	"github.com/google/uuid"
	"github.com/rs/zerolog"
	gitlablib "gitlab.com/gitlab-org/api/client-go"

	entmsg "github.com/mindersec/minder/internal/entities/handlers/message"
	"github.com/mindersec/minder/internal/providers/gitlab"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/entities/properties"
	"github.com/mindersec/minder/pkg/eventer/constants"
)

func (m *providerClassManager) handleMergeRequest(l zerolog.Logger, r *http.Request) error {
	l.Debug().Msg("handling merge request event")

	mergeRequestEvent := gitlablib.MergeEvent{}
	if err := decodeJSONSafe(r.Body, &mergeRequestEvent); err != nil {
		l.Error().Err(err).Msg("error decoding merge request event")
		return fmt.Errorf("error decoding merge request event: %w", err)
	}

	if mergeRequestEvent.ObjectAttributes.ID == 0 {
		return fmt.Errorf("merge request event missing ID")
	}

	if mergeRequestEvent.ObjectAttributes.IID == 0 {
		return fmt.Errorf("merge request event missing IID")
	}

	if mergeRequestEvent.Project.ID == 0 {
		return fmt.Errorf("merge request event missing project ID")
	}

	var topic string
	switch mergeRequestEvent.ObjectAttributes.Action {
	case "open", "reopen":
		topic = constants.TopicQueueOriginatingEntityAdd
	// GitLab sends "merge" rather than "close" when a merge request is merged
	case "close", "merge":
		topic = constants.TopicQueueOriginatingEntityDelete
	case "update":
		topic = constants.TopicQueueRefreshEntityAndEvaluate
	default:
		return nil
	}
	return m.publishMergeRequestMessage(&mergeRequestEvent, topic)
}

func (m *providerClassManager) publishMergeRequestMessage(event *gitlablib.MergeEvent, queueTopic string) error {
	mrUpstreamID := gitlab.FormatPullRequestUpstreamID(event.ObjectAttributes.ID)
	mrformattedIID := gitlab.FormatPullRequestUpstreamID(event.ObjectAttributes.IID)
	mrProjectID := gitlab.FormatRepositoryUpstreamID(event.Project.ID)

	// Form identifying properties
	identifyingProps := properties.NewProperties(map[string]any{
		properties.PropertyUpstreamID: mrUpstreamID,
		gitlab.PullRequestNumber:      mrformattedIID,
		gitlab.PullRequestProjectID:   mrProjectID,
	})

	repoIdentifyingProps := properties.NewProperties(map[string]any{
		properties.PropertyUpstreamID: mrProjectID,
	})

	// Form message to publish
	outm := entmsg.NewEntityRefreshAndDoMessage()
	outm.WithEntity(minderv1.Entity_ENTITY_PULL_REQUESTS, identifyingProps)
	outm.WithOriginator(minderv1.Entity_ENTITY_REPOSITORIES, repoIdentifyingProps)
	outm.WithProviderClassHint(gitlab.Class)

	// GitLab also sends updates for metadata edits. Only code changes include oldrev.
	if event.ObjectAttributes.Action == "update" && event.ObjectAttributes.OldRev != "" {
		outm.Entity.GetByProps[properties.PullRequestRegisterIfOpen] = true
	}

	// Convert message for publishing
	msgID := uuid.New().String()
	msg := message.NewMessage(msgID, nil)
	if err := outm.ToMessage(msg); err != nil {
		return fmt.Errorf("error converting message to protobuf: %w", err)
	}

	// Publish message
	if err := m.pub.Publish(queueTopic, msg); err != nil {
		return fmt.Errorf("error publishing refresh and eval message: %w", err)
	}

	return nil
}
