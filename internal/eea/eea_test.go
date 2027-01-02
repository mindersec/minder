// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package eea_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ThreeDotsLabs/watermill/message"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	mockdb "github.com/mindersec/minder/database/mock"
	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/db/embedded"
	"github.com/mindersec/minder/internal/eea"
	"github.com/mindersec/minder/internal/engine/entities"
	"github.com/mindersec/minder/internal/entities/models"
	psvc "github.com/mindersec/minder/internal/entities/properties/service"
	propsvcmock "github.com/mindersec/minder/internal/entities/properties/service/mock"
	pbinternal "github.com/mindersec/minder/internal/proto"
	mockmanager "github.com/mindersec/minder/internal/providers/manager/mock"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	serverconfig "github.com/mindersec/minder/pkg/config/server"
	"github.com/mindersec/minder/pkg/entities/properties"
	"github.com/mindersec/minder/pkg/eventer"
	"github.com/mindersec/minder/pkg/eventer/constants"
	eventmock "github.com/mindersec/minder/pkg/eventer/interfaces/mock"
)

const (
	providerName = "test-provider"
)

var (
	providerID = uuid.New()
)

func TestAggregator(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	testQueries, td, err := embedded.GetFakeStore()
	require.NoError(t, err, "expected no error when creating embedded store")
	t.Cleanup(td)

	var concurrentEvents int64 = 100

	projectID, repoID := createNeededEntities(ctx, t, testQueries)

	evt, err := eventer.New(ctx, nil, &serverconfig.EventConfig{
		Driver: "go-channel",
		GoChannel: serverconfig.GoChannelEventConfig{
			BufferSize:                     concurrentEvents,
			BlockPublishUntilSubscriberAck: true,
		},
	})
	require.NoError(t, err)

	// we'll wait 2 seconds for the lock to be available
	var eventThreshold int64 = 2

	aggr := eea.NewEEA(testQueries, evt, &serverconfig.AggregatorConfig{
		LockInterval: eventThreshold,
	},
		// we don't need the properties service for this test. These are only needed
		// for flushing all
		nil, nil)

	rateLimitedMessages := newTestPubSub()
	flushedMessages := newTestPubSub()

	rateLimitedMessageTopic := t.Name()

	// This tests that the middleware works as expected
	evt.Register(rateLimitedMessageTopic, rateLimitedMessages.Add, aggr.AggregateMiddleware)

	// This tests that flushing works as expected
	aggr.Register(evt)

	// This tests that flushing sends messages to the executor engine
	evt.Register(constants.TopicQueueEntityEvaluate, flushedMessages.Add, aggr.AggregateMiddleware)

	runErr := make(chan error, 1)
	go func() {
		runErr <- evt.Run(ctx)
	}()
	defer func() {
		require.NoError(t, evt.Close())
		require.NoError(t, <-runErr)
	}()

	inf := entities.NewEntityInfoWrapper().
		WithRepository(&minderv1.Repository{}).
		WithID(repoID).
		WithProjectID(projectID).
		WithProviderID(providerID)
	msg, err := inf.BuildMessage()
	require.NoError(t, err, "expected no error when building message")

	<-evt.Running()
	t.Log("Running eventer")

	t.Log("Publishing events")
	var wg sync.WaitGroup
	for i := 0; i < int(concurrentEvents); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := evt.Publish(rateLimitedMessageTopic, msg.Copy())
			require.NoError(t, err, "expected no error when publishing message")
		}()
	}

	wg.Wait()
	rateLimitedMessages.Wait()

	assert.Equal(t, int32(1), rateLimitedMessages.count.Load(), "expected only one message to be published")

	t.Log("Waiting for lock to be available")
	time.Sleep(time.Duration(eventThreshold) * time.Second)

	t.Log("Publishing flush events")
	var flushWg sync.WaitGroup
	for i := 0; i < int(concurrentEvents); i++ {
		flushWg.Add(1)
		go func() {
			defer flushWg.Done()
			msg, err := inf.BuildMessage()
			require.NoError(t, err, "expected no error when building message")

			err = evt.Publish(constants.TopicQueueEntityFlush, msg.Copy())
			require.NoError(t, err, "expected no error when publishing message")
		}()
	}

	flushWg.Wait()
	flushedMessages.Wait()

	// flushing should only happen once
	assert.Equal(t, int32(1), flushedMessages.count.Load(), "expected only one message to be published")
}

func createNeededEntities(ctx context.Context, t *testing.T, testQueries db.Store) (projID uuid.UUID, repoID uuid.UUID) {
	t.Helper()

	// setup project
	proj, err := testQueries.CreateProject(ctx, db.CreateProjectParams{
		Name:     "test-project",
		Metadata: json.RawMessage("{}"),
	})
	require.NoError(t, err, "expected no error when creating project")

	// setup provider
	prov, err := testQueries.CreateProvider(ctx, db.CreateProviderParams{
		Name:       providerName,
		ProjectID:  proj.ID,
		Class:      db.ProviderClassGithub,
		Implements: []db.ProviderType{db.ProviderTypeRest},
		AuthFlows:  []db.AuthorizationFlow{db.AuthorizationFlowUserInput},
		Definition: json.RawMessage(`{}`),
	})
	require.NoError(t, err, "expected no error when creating provider")

	// setup repo
	repo, err := testQueries.CreateEntity(ctx, db.CreateEntityParams{
		EntityType: db.EntitiesRepository,
		Name:       "test-repo",
		ProjectID:  proj.ID,
		ProviderID: prov.ID,
	})
	require.NoError(t, err, "expected no error when creating repo")

	return proj.ID, repo.ID
}

func TestFlushAll(t *testing.T) {
	t.Parallel()

	repoID := uuid.New()
	artID := uuid.New()
	prID := uuid.New()
	projectID := uuid.New()
	providerID := uuid.New()

	tests := []struct {
		name             string
		mockDBSetup      func(context.Context, *mockdb.MockStore)
		mockPropSvcSetup func(*propsvcmock.MockPropertiesService)
	}{
		{
			name: "flushes one repo",
			mockDBSetup: func(ctx context.Context, mockStore *mockdb.MockStore) {
				mockStore.EXPECT().ListFlushCache(ctx).
					Return([]db.FlushCache{
						{
							ID:               uuid.New(),
							Entity:           db.EntitiesRepository,
							QueuedAt:         time.Now(),
							ProjectID:        projectID,
							EntityInstanceID: repoID,
						},
					}, nil)

				// There should be one flush in the end
				mockStore.EXPECT().FlushCache(ctx, gomock.Any()).Times(1)
			},
			mockPropSvcSetup: func(mockPropSvc *propsvcmock.MockPropertiesService) {
				mockPropSvc.EXPECT().EntityWithPropertiesByID(gomock.Any(), gomock.Eq(repoID), gomock.Eq(projectID), gomock.Nil()).
					Return(&models.EntityWithProperties{
						Entity: models.EntityInstance{
							ID:         repoID,
							Type:       minderv1.Entity_ENTITY_REPOSITORIES,
							ProjectID:  projectID,
							ProviderID: providerID,
						},
						Properties: &properties.Properties{},
					}, nil)

				mockPropSvc.EXPECT().EntityWithPropertiesAsProto(gomock.Any(), gomock.Any(), gomock.Any()).
					Return(&minderv1.Repository{}, nil)
			},
		},
		{
			name: "flushes one artifact with repo",
			mockDBSetup: func(ctx context.Context, mockStore *mockdb.MockStore) {
				mockStore.EXPECT().ListFlushCache(ctx).
					Return([]db.FlushCache{
						{
							ID:               uuid.New(),
							Entity:           db.EntitiesArtifact,
							QueuedAt:         time.Now(),
							ProjectID:        projectID,
							EntityInstanceID: artID,
						},
					}, nil)

				// There should be one flush in the end
				mockStore.EXPECT().FlushCache(ctx, gomock.Any()).Times(1)
			},
			mockPropSvcSetup: func(mockPropSvc *propsvcmock.MockPropertiesService) {
				mockPropSvc.EXPECT().EntityWithPropertiesByID(gomock.Any(), gomock.Eq(artID), gomock.Eq(projectID), gomock.Nil()).
					Return(&models.EntityWithProperties{
						Entity: models.EntityInstance{
							ID:             artID,
							Type:           minderv1.Entity_ENTITY_ARTIFACTS,
							ProjectID:      projectID,
							ProviderID:     providerID,
							OriginatedFrom: repoID,
						},
						Properties: &properties.Properties{},
					}, nil)

				mockPropSvc.EXPECT().EntityWithPropertiesAsProto(gomock.Any(), gomock.Any(), gomock.Any()).
					Return(&minderv1.Artifact{}, nil)
			},
		},
		{
			name: "flushes one artifact with no repo",
			mockDBSetup: func(ctx context.Context, mockStore *mockdb.MockStore) {
				mockStore.EXPECT().ListFlushCache(ctx).
					Return([]db.FlushCache{
						{
							ID:               uuid.New(),
							Entity:           db.EntitiesArtifact,
							QueuedAt:         time.Now(),
							ProjectID:        projectID,
							EntityInstanceID: artID,
						},
					}, nil)

				// There should be one flush in the end
				mockStore.EXPECT().FlushCache(ctx, gomock.Any()).Times(1)
			},
			mockPropSvcSetup: func(mockPropSvc *propsvcmock.MockPropertiesService) {
				mockPropSvc.EXPECT().EntityWithPropertiesByID(gomock.Any(), gomock.Eq(artID), gomock.Eq(projectID), gomock.Nil()).
					Return(&models.EntityWithProperties{
						Entity: models.EntityInstance{
							ID:         artID,
							Type:       minderv1.Entity_ENTITY_ARTIFACTS,
							ProjectID:  projectID,
							ProviderID: providerID,
						},
						Properties: &properties.Properties{},
					}, nil)

				mockPropSvc.EXPECT().EntityWithPropertiesAsProto(gomock.Any(), gomock.Any(), gomock.Any()).
					Return(&minderv1.Artifact{}, nil)
			},
		},
		{
			name: "flushes one PR",
			mockDBSetup: func(ctx context.Context, mockStore *mockdb.MockStore) {
				mockStore.EXPECT().ListFlushCache(ctx).
					Return([]db.FlushCache{
						{
							ID:               uuid.New(),
							Entity:           db.EntitiesPullRequest,
							ProjectID:        projectID,
							EntityInstanceID: prID,
							QueuedAt:         time.Now(),
						},
					}, nil)

				// There should be one flush in the end
				mockStore.EXPECT().FlushCache(ctx, gomock.Any()).Times(1)
			},
			mockPropSvcSetup: func(mockPropSvc *propsvcmock.MockPropertiesService) {
				mockPropSvc.EXPECT().EntityWithPropertiesByID(gomock.Any(), gomock.Eq(prID), gomock.Eq(projectID), gomock.Nil()).
					Return(&models.EntityWithProperties{
						Entity: models.EntityInstance{
							ID:             prID,
							Type:           minderv1.Entity_ENTITY_PULL_REQUESTS,
							ProjectID:      projectID,
							ProviderID:     providerID,
							OriginatedFrom: repoID,
						},
						Properties: &properties.Properties{},
					}, nil)

				mockPropSvc.EXPECT().EntityWithPropertiesAsProto(gomock.Any(), gomock.Any(), gomock.Any()).
					Return(&pbinternal.PullRequest{}, nil)
			},
		},
	}

	for _, tt := range tests {

		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			mockStore := mockdb.NewMockStore(ctrl)

			propsvc := propsvcmock.NewMockPropertiesService(ctrl)
			provman := mockmanager.NewMockProviderManager(ctrl)

			evt, err := eventer.New(ctx, nil, &serverconfig.EventConfig{
				Driver:    "go-channel",
				GoChannel: serverconfig.GoChannelEventConfig{},
			})
			require.NoError(t, err)

			flushedMessages := newTestPubSub()
			evt.Register(constants.TopicQueueEntityEvaluate, flushedMessages.Add)

			runErr := make(chan error, 1)
			go func() {
				runErr <- evt.Run(ctx)
			}()

			<-evt.Running()

			// minimum wait
			var eventThreshold int64 = 1
			aggr := eea.NewEEA(mockStore, evt, &serverconfig.AggregatorConfig{
				LockInterval: eventThreshold,
			}, propsvc, provman)

			mockStore.EXPECT().WithTransactionErr(gomock.Any()).DoAndReturn(func(fn func(db.ExtendQuerier) error) error {
				return fn(mockStore)
			})
			tt.mockDBSetup(ctx, mockStore)
			tt.mockPropSvcSetup(propsvc)

			flushErr := make(chan error, 1)
			go func() {
				flushErr <- aggr.FlushAll(ctx)
			}()

			t.Log("Waiting for flush")
			flushedMessages.Wait()
			require.NoError(t, <-flushErr)

			assert.Equal(t, int32(1), flushedMessages.count.Load(), "expected one message")

			// Cancel now so evt.Run sees ctx.Done() and returns -- otherwise
			// receiving from runErr below would block forever.
			cancel()
			require.NoError(t, <-runErr)
		})
	}
}

func TestFlushAllListFlushIsEmpty(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	testQueries, td, err := embedded.GetFakeStore()
	require.NoError(t, err, "expected no error when creating embedded store")
	t.Cleanup(td)

	evt, err := eventer.New(ctx, nil, &serverconfig.EventConfig{
		Driver:    "go-channel",
		GoChannel: serverconfig.GoChannelEventConfig{},
	})
	require.NoError(t, err)

	// we'll wait 1 second for the lock to be available
	var eventThreshold int64 = 1
	// use in-memory postgres for this test
	aggr := eea.NewEEA(testQueries, evt, &serverconfig.AggregatorConfig{
		LockInterval: eventThreshold,
	},
		// These are not used since we're not flushing any entities
		nil, nil)

	flushedMessages := newTestPubSub()

	// This tests that flushing sends messages to the executor engine
	evt.Register(constants.TopicQueueEntityEvaluate, flushedMessages.Add, aggr.AggregateMiddleware)

	t.Log("Flushing all")
	require.NoError(t, aggr.FlushAll(ctx), "expected no error")

	assert.Equal(t, int32(0), flushedMessages.count.Load(), "expected no messages")
}

func TestFlushAllListFlushFails(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockStore := mockdb.NewMockStore(ctrl)

	flushedMessages := newTestPubSub()

	evt, err := eventer.New(ctx, nil, &serverconfig.EventConfig{
		Driver:    "go-channel",
		GoChannel: serverconfig.GoChannelEventConfig{},
	})
	require.NoError(t, err)

	// This tests that flushing sends messages to the executor engine
	evt.Register(constants.TopicQueueEntityEvaluate, flushedMessages.Add)

	runErr := make(chan error, 1)
	go func() {
		runErr <- evt.Run(ctx)
	}()
	defer func() {
		cancel()
		require.NoError(t, <-runErr, "expected no error when running eventer")
	}()
	<-evt.Running()

	// we'll wait 1 second for the lock to be available
	var eventThreshold int64 = 1
	aggr := eea.NewEEA(mockStore, evt, &serverconfig.AggregatorConfig{
		LockInterval: eventThreshold,
	},
		// These are not used since we're not flushing any entities
		nil, nil)

	mockStore.EXPECT().ListFlushCache(ctx).
		Return(nil, fmt.Errorf("expected error"))

	t.Log("Flushing all")
	require.ErrorContains(t, aggr.FlushAll(ctx), "expected error")

	assert.Equal(t, int32(0), flushedMessages.count.Load(), "expected no messages")
}

// This scenario represents the case where the `ListFlushCache` has
// returned a repository that has been deleted. This should not cause
// the flush to fail and should just skip the flush for that repository.
func TestFlushAllListFlushListsARepoThatGetsDeletedLater(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockStore := mockdb.NewMockStore(ctrl)
	propsvc := propsvcmock.NewMockPropertiesService(ctrl)
	provman := mockmanager.NewMockProviderManager(ctrl)

	flushedMessages := newTestPubSub()

	evt, err := eventer.New(ctx, nil, &serverconfig.EventConfig{
		Driver:    "go-channel",
		GoChannel: serverconfig.GoChannelEventConfig{},
	})
	require.NoError(t, err)

	// This tests that flushing sends messages to the executor engine
	evt.Register(constants.TopicQueueEntityEvaluate, flushedMessages.Add)

	runErr := make(chan error, 1)
	go func() {
		runErr <- evt.Run(ctx)
	}()
	defer func() {
		cancel()
		require.NoError(t, <-runErr, "expected no error when running eventer")
	}()
	<-evt.Running()

	// we'll wait 1 second for the lock to be available
	var eventThreshold int64 = 1
	aggr := eea.NewEEA(mockStore, evt, &serverconfig.AggregatorConfig{
		LockInterval: eventThreshold,
	}, propsvc, provman)

	repoID := uuid.New()
	projID := uuid.New()

	// initial list flush
	mockStore.EXPECT().ListFlushCache(ctx).
		Return([]db.FlushCache{
			{
				ID:               uuid.New(),
				Entity:           db.EntitiesRepository,
				ProjectID:        projID,
				EntityInstanceID: repoID,
				QueuedAt:         time.Now(),
			},
		}, nil)

	propsvc.EXPECT().EntityWithPropertiesByID(gomock.Any(), gomock.Eq(repoID), gomock.Eq(projID), gomock.Nil()).
		Return(nil, psvc.ErrEntityNotFound)

	t.Log("Flushing all")
	require.NoError(t, aggr.FlushAll(ctx), "expected no error")

	assert.Equal(t, int32(0), flushedMessages.count.Load(), "expected no messages")
}

// This scenario represents a flush_cache row that can't be rebuilt into an
// event (here, the provider fails to convert the entity). The row should be
// deleted from the cache and the remaining rows should still be flushed.
func TestFlushAllDropsRowThatCannotBeRebuilt(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockStore := mockdb.NewMockStore(ctrl)
	propsvc := propsvcmock.NewMockPropertiesService(ctrl)
	provman := mockmanager.NewMockProviderManager(ctrl)

	flushedMessages := newTestPubSub()

	evt, err := eventer.New(ctx, nil, &serverconfig.EventConfig{
		Driver:    "go-channel",
		GoChannel: serverconfig.GoChannelEventConfig{},
	})
	require.NoError(t, err)

	evt.Register(constants.TopicQueueEntityEvaluate, flushedMessages.Add)

	runErr := make(chan error, 1)
	go func() {
		runErr <- evt.Run(ctx)
	}()

	<-evt.Running()

	var eventThreshold int64 = 1
	aggr := eea.NewEEA(mockStore, evt, &serverconfig.AggregatorConfig{
		LockInterval: eventThreshold,
	}, propsvc, provman)

	projID := uuid.New()
	brokenRepoID := uuid.New()
	releaseID := uuid.New()

	mockStore.EXPECT().ListFlushCache(ctx).
		Return([]db.FlushCache{
			{
				ID:               uuid.New(),
				Entity:           db.EntitiesRepository,
				ProjectID:        projID,
				EntityInstanceID: brokenRepoID,
				QueuedAt:         time.Now(),
			},
			{
				ID:               uuid.New(),
				Entity:           db.EntitiesRelease,
				ProjectID:        projID,
				EntityInstanceID: releaseID,
				QueuedAt:         time.Now(),
			},
		}, nil)

	// the row that can't be rebuilt
	propsvc.EXPECT().EntityWithPropertiesByID(gomock.Any(), gomock.Eq(brokenRepoID), gomock.Eq(projID), gomock.Nil()).
		Return(&models.EntityWithProperties{
			Entity: models.EntityInstance{
				ID:         brokenRepoID,
				Type:       minderv1.Entity_ENTITY_REPOSITORIES,
				ProjectID:  projID,
				ProviderID: providerID,
			},
			Properties: &properties.Properties{},
		}, nil)
	propsvc.EXPECT().EntityWithPropertiesAsProto(gomock.Any(),
		entityWithID(brokenRepoID), gomock.Any()).
		Return(nil, fmt.Errorf("provider not available"))
	// it is deleted from the cache
	mockStore.EXPECT().FlushCache(ctx, brokenRepoID).Times(1)

	// the row after it is still flushed
	propsvc.EXPECT().EntityWithPropertiesByID(gomock.Any(), gomock.Eq(releaseID), gomock.Eq(projID), gomock.Nil()).
		Return(&models.EntityWithProperties{
			Entity: models.EntityInstance{
				ID:         releaseID,
				Type:       minderv1.Entity_ENTITY_RELEASE,
				ProjectID:  projID,
				ProviderID: providerID,
			},
			Properties: &properties.Properties{},
		}, nil)
	propsvc.EXPECT().EntityWithPropertiesAsProto(gomock.Any(),
		entityWithID(releaseID), gomock.Any()).
		Return(&minderv1.EntityInstance{}, nil)
	mockStore.EXPECT().WithTransactionErr(gomock.Any()).DoAndReturn(func(fn func(db.ExtendQuerier) error) error {
		return fn(mockStore)
	})
	mockStore.EXPECT().FlushCache(ctx, releaseID).Times(1)

	t.Log("Flushing all")
	require.NoError(t, aggr.FlushAll(ctx), "expected no error")

	flushedMessages.Wait()
	assert.Equal(t, int32(1), flushedMessages.count.Load(), "expected one message")

	cancel()
	require.NoError(t, <-runErr)
}

// entityWithID matches a *models.EntityWithProperties with the given entity ID.
func entityWithID(id uuid.UUID) gomock.Matcher {
	return gomock.Cond(func(x any) bool {
		ewp, ok := x.(*models.EntityWithProperties)
		return ok && ewp.Entity.ID == id
	})
}

type testPubSub struct {
	// counts the number of messages added
	count            *atomic.Int32
	firstMessageOnce *sync.Once
	// allows us to wait for the first message to be added
	firstMessage chan struct{}
}

func newTestPubSub() *testPubSub {
	var count atomic.Int32
	return &testPubSub{
		count:            &count,
		firstMessage:     make(chan struct{}),
		firstMessageOnce: &sync.Once{},
	}
}

func (t *testPubSub) Wait() {
	<-t.firstMessage
}

func (t *testPubSub) Add(_ *message.Message) error {
	t.count.Add(1)
	t.firstMessageOnce.Do(func() {
		t.firstMessage <- struct{}{}
	})
	return nil
}

func TestFlushMessageHandlerRetriesFailedPublish(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	store, cleanup, err := embedded.GetFakeStore()
	require.NoError(t, err)
	t.Cleanup(cleanup)
	projectID, repoID := createNeededEntities(ctx, t, store)
	queued, err := store.EnqueueFlush(ctx, db.EnqueueFlushParams{
		Entity: db.EntitiesRepository, ProjectID: projectID, EntityInstanceID: repoID,
	})
	require.NoError(t, err)
	msg, err := entities.NewEntityInfoWrapper().WithRepository(&minderv1.Repository{}).
		WithID(repoID).WithProjectID(projectID).WithProviderID(providerID).BuildMessage()
	require.NoError(t, err)
	msg.SetContext(ctx)

	publisher := eventmock.NewMockPublisher(gomock.NewController(t))
	publishErr := fmt.Errorf("publisher unavailable")
	gomock.InOrder(
		publisher.EXPECT().Publish(constants.TopicQueueEntityEvaluate, gomock.Any()).Return(publishErr),
		publisher.EXPECT().Publish(constants.TopicQueueEntityEvaluate, gomock.Any()).Return(nil),
	)
	aggr := eea.NewEEA(store, publisher, nil, nil, nil)
	require.ErrorIs(t, aggr.FlushMessageHandler(msg), publishErr)
	remaining, err := store.ListFlushCache(ctx)
	require.NoError(t, err)
	require.Equal(t, []db.FlushCache{queued}, remaining)

	require.NoError(t, aggr.FlushMessageHandler(msg))
	remaining, err = store.ListFlushCache(ctx)
	require.NoError(t, err)
	require.Empty(t, remaining)
	// A duplicate flush after success must not publish again.
	require.NoError(t, aggr.FlushMessageHandler(msg))
}
