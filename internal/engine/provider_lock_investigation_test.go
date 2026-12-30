// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"context"
	"testing"
	"time"

	"github.com/ThreeDotsLabs/watermill/message"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/metric/noop"

	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/db/embedded"
	"github.com/mindersec/minder/internal/eea"
	"github.com/mindersec/minder/internal/engine"
	"github.com/mindersec/minder/internal/engine/entities"
	stubeventer "github.com/mindersec/minder/internal/events/stubs"
	"github.com/mindersec/minder/internal/providers"
	"github.com/mindersec/minder/internal/providers/manager"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	serverconfig "github.com/mindersec/minder/pkg/config/server"
	"github.com/mindersec/minder/pkg/eventer/constants"
)

func TestProviderFailureReleasesExecutionLock(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	store, cleanup, err := embedded.GetFakeStore()
	if cleanup != nil {
		t.Cleanup(cleanup)
	}
	require.NoError(t, err)
	project, err := store.CreateProject(ctx, db.CreateProjectParams{Name: "provider-lock-investigation", Metadata: []byte(`{}`)})
	require.NoError(t, err)
	provider, err := store.CreateProvider(ctx, db.CreateProviderParams{
		Name: "unavailable-provider", ProjectID: project.ID, Class: db.ProviderClassGitlab,
		Definition: []byte(`{}`), Implements: []db.ProviderType{}, AuthFlows: []db.AuthorizationFlow{},
	})
	require.NoError(t, err)
	entity, err := store.CreateEntity(ctx, db.CreateEntityParams{
		EntityType: db.EntitiesRepository, Name: "example/repo", ProjectID: project.ID, ProviderID: provider.ID,
	})
	require.NoError(t, err)

	// Model a persisted provider whose class manager is disabled or unavailable.
	providerManager, closeManager, err := manager.NewProviderManager(ctx, providers.NewProviderStore(store))
	require.NoError(t, err)
	t.Cleanup(closeManager)
	metrics, err := engine.NewExecutorMetrics(noop.NewMeterProvider())
	require.NoError(t, err)
	executor := engine.NewExecutor(store, providerManager, metrics, nil, nil, nil, nil, nil)
	publisher := &stubeventer.StubEventer{}
	handler := engine.NewExecutorEventHandler(ctx, publisher, nil, executor, time.Minute)
	aggregator := eea.NewEEA(store, publisher, &serverconfig.AggregatorConfig{LockInterval: 30}, nil, nil)
	wrapped := aggregator.AggregateMiddleware(func(msg *message.Message) ([]*message.Message, error) {
		return nil, handler.HandleEntityEvent(msg)
	})
	newEvent := func() *message.Message {
		msg, err := entities.NewEntityInfoWrapper().WithProviderID(provider.ID).WithProjectID(project.ID).
			WithRepository(&pb.Repository{Owner: "example", Name: "repo"}).WithID(entity.ID).BuildMessage()
		require.NoError(t, err)
		return msg
	}

	// The first event acquires the execution lock and fails to instantiate the provider.
	_, err = wrapped(newEvent())
	require.NoError(t, err)
	handler.Wait()
	require.Equal(t, []string{constants.TopicQueueEntityFlush}, publisher.Topics)
	require.Len(t, publisher.Sent, 1)
	require.NoError(t, aggregator.FlushMessageHandler(publisher.Sent[0]))

	// A second event within the lock interval can execute instead of being queued.
	_, err = wrapped(newEvent())
	require.NoError(t, err)
	handler.Wait()
	require.Equal(t, []string{constants.TopicQueueEntityFlush}, publisher.Topics)
	require.Len(t, publisher.Sent, 2)
	queued, err := store.ListFlushCache(ctx)
	require.NoError(t, err)
	require.Empty(t, queued)
	_, err = store.LockIfThresholdNotExceeded(ctx, db.LockIfThresholdNotExceededParams{
		Entity: db.EntitiesRepository, ProjectID: project.ID, EntityInstanceID: entity.ID, Interval: "30",
	})
	require.NoError(t, err)
}
