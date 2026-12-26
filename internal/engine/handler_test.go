// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ThreeDotsLabs/watermill/message"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/mindersec/minder/internal/engine"
	"github.com/mindersec/minder/internal/engine/entities"
	mockengine "github.com/mindersec/minder/internal/engine/mock"
	"github.com/mindersec/minder/internal/util/testqueue"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	serverconfig "github.com/mindersec/minder/pkg/config/server"
	"github.com/mindersec/minder/pkg/eventer"
	"github.com/mindersec/minder/pkg/eventer/constants"
	mockevents "github.com/mindersec/minder/pkg/eventer/interfaces/mock"
)

func TestExecutorEventHandler_handleEntityEvent(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	// declarations
	projectID := uuid.New()
	providerID := uuid.New()
	repositoryID := uuid.New()
	executionID := uuid.New()

	parallelOps := 2

	// -- end expectations

	evt, err := eventer.New(context.Background(), nil, &serverconfig.EventConfig{
		Driver: "go-channel",
		GoChannel: serverconfig.GoChannelEventConfig{
			BlockPublishUntilSubscriberAck: true,
		},
	})
	require.NoError(t, err, "failed to setup eventer")

	pq := testqueue.NewPassthroughQueue(t)
	queued := pq.GetQueue()

	go func() {
		t.Log("Running eventer")
		evt.Register(constants.TopicQueueEntityFlush, pq.Pass)
		err := evt.Run(context.Background())
		require.NoError(t, err, "failed to run eventer")
	}()

	testTimeout := 5 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()

	eiw := entities.NewEntityInfoWrapper().
		WithProviderID(providerID).
		WithProjectID(projectID).
		WithRepository(&minderv1.Repository{
			Name:     "test",
			RepoId:   123,
			CloneUrl: "github.com/foo/bar.git",
		}).WithID(repositoryID).
		WithExecutionID(executionID)

	executor := mockengine.NewMockExecutor(ctrl)
	for i := 0; i < parallelOps; i++ {
		executor.EXPECT().
			EvalEntityEvent(gomock.Any(), gomock.Eq(eiw)).
			Return(nil)
	}

	handler := engine.NewExecutorEventHandler(
		ctx,
		evt,
		[]message.HandlerMiddleware{},
		executor,
		5*time.Minute,
	)

	t.Log("waiting for eventer to start")
	<-evt.Running()

	msg, err := eiw.BuildMessage()
	require.NoError(t, err, "expected no error")

	// Run in the background, twice
	for i := 0; i < parallelOps; i++ {
		go func() {
			t.Log("Running entity event handler")
			require.NoError(t, handler.HandleEntityEvent(msg), "expected no error")
		}()
	}

	// expect flush
	for i := 0; i < parallelOps; i++ {
		t.Log("waiting for flush")
		result := <-queued
		require.NotNil(t, result)
		require.Equal(t, providerID.String(), msg.Metadata.Get(entities.ProviderIDEventKey))
		require.Equal(t, "repository", msg.Metadata.Get(entities.EntityTypeEventKey))
		require.Equal(t, projectID.String(), msg.Metadata.Get(entities.ProjectIDEventKey))
	}

	require.NoError(t, evt.Close(), "expected no error")

	t.Log("waiting for executor to finish")
	handler.Wait()
}

func TestExecutorEventHandler_ShutdownCancelsNewEvents(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	ctx, cancel := context.WithCancel(context.Background())

	executor := mockengine.NewMockExecutor(ctrl)

	executor.EXPECT().
		EvalEntityEvent(gomock.Any(), gomock.Any()).
		Times(0)

	handler := engine.NewExecutorEventHandler(
		ctx,
		nil,
		[]message.HandlerMiddleware{},
		executor,
		5*time.Minute,
	)

	// Trigger shutdown
	cancel()

	time.Sleep(10 * time.Millisecond)
	msg := message.NewMessage("1", []byte("{}"))

	// Call handler AFTER shutdown
	err := handler.HandleEntityEvent(msg)
	require.NoError(t, err)

	// Give time in case something incorrectly executes
	time.Sleep(50 * time.Millisecond)

	handler.Wait()
}

func TestExecutorEventHandler_ExecutionTimeout(t *testing.T) {
	t.Parallel()

	// deadlineTolerance allows for scheduling delays between the test reading
	// the clock and the handler creating the execution context.
	deadlineTolerance := 5 * time.Second

	tests := []struct {
		name    string
		timeout time.Duration
		// blockUntilDone makes the executor run until its context is done,
		// like an evaluation which takes longer than the timeout.
		blockUntilDone bool
		wantTimeout    time.Duration
		wantErr        error
	}{
		{
			name:           "custom timeout cancels a long evaluation",
			timeout:        1 * time.Second,
			blockUntilDone: true,
			wantTimeout:    1 * time.Second,
			wantErr:        context.DeadlineExceeded,
		},
		{
			name:        "zero timeout uses the default",
			timeout:     0,
			wantTimeout: 5 * time.Minute,
		},
		{
			name:        "negative timeout uses the default",
			timeout:     -1 * time.Second,
			wantTimeout: 5 * time.Minute,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			eiw := entities.NewEntityInfoWrapper().
				WithProviderID(uuid.New()).
				WithProjectID(uuid.New()).
				WithRepository(&minderv1.Repository{
					Name:     "test",
					RepoId:   123,
					CloneUrl: "github.com/foo/bar.git",
				}).WithID(uuid.New()).
				WithExecutionID(uuid.New())

			// These are written by the executor before it closes evalDone.
			var deadline time.Time
			var hasDeadline bool
			var evalErr error
			evalDone := make(chan struct{})

			executor := mockengine.NewMockExecutor(ctrl)
			executor.EXPECT().
				EvalEntityEvent(gomock.Any(), gomock.Any()).
				DoAndReturn(func(ctx context.Context, _ *entities.EntityInfoWrapper) error {
					defer close(evalDone)
					deadline, hasDeadline = ctx.Deadline()
					if tt.blockUntilDone {
						<-ctx.Done()
						evalErr = ctx.Err()
					}
					return evalErr
				})

			publisher := mockevents.NewMockPublisher(ctrl)
			publisher.EXPECT().
				Publish(constants.TopicQueueEntityFlush, gomock.Any()).
				Return(nil)

			handler := engine.NewExecutorEventHandler(
				ctx,
				publisher,
				[]message.HandlerMiddleware{},
				executor,
				tt.timeout,
			)

			msg, err := eiw.BuildMessage()
			require.NoError(t, err, "expected no error")

			start := time.Now()
			require.NoError(t, handler.HandleEntityEvent(msg), "expected no error")

			select {
			case <-evalDone:
			case <-time.After(5 * time.Second):
				t.Fatal("timed out waiting for the executor to return")
			}

			require.True(t, hasDeadline, "expected the execution context to have a deadline")
			require.WithinDuration(t, start.Add(tt.wantTimeout), deadline, deadlineTolerance)
			require.ErrorIs(t, evalErr, tt.wantErr)

			t.Log("waiting for executor to finish")
			handler.Wait()
		})
	}
}

func TestExecutorEventHandler_MaxConcurrentEvaluations(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	eiw := entities.NewEntityInfoWrapper().
		WithProviderID(uuid.New()).
		WithProjectID(uuid.New()).
		WithRepository(&minderv1.Repository{
			Name:     "test",
			RepoId:   123,
			CloneUrl: "github.com/foo/bar.git",
		}).WithID(uuid.New()).
		WithExecutionID(uuid.New())

	// started receives one value per evaluation that begins.
	// release blocks every evaluation until it is closed.
	started := make(chan struct{}, 2)
	release := make(chan struct{})

	executor := mockengine.NewMockExecutor(ctrl)
	executor.EXPECT().
		EvalEntityEvent(gomock.Any(), gomock.Any()).
		Times(2).
		DoAndReturn(func(context.Context, *entities.EntityInfoWrapper) error {
			started <- struct{}{}
			<-release
			return nil
		})

	publisher := mockevents.NewMockPublisher(ctrl)
	publisher.EXPECT().
		Publish(constants.TopicQueueEntityFlush, gomock.Any()).
		Times(2).
		Return(nil)

	// Limit of 1: only one evaluation may run at a time.
	handler := engine.NewExecutorEventHandler(
		ctx,
		publisher,
		[]message.HandlerMiddleware{},
		executor,
		5*time.Minute,
		engine.WithMaxConcurrentEvaluations(1), // maxConcurrentEvaluations
	)

	msg1, err := eiw.BuildMessage()
	require.NoError(t, err)
	msg2, err := eiw.BuildMessage()
	require.NoError(t, err)

	// First event: handler returns immediately, evaluation starts.
	require.NoError(t, handler.HandleEntityEvent(msg1))
	<-started

	// Second event: handler must block waiting for a slot,
	// so run it in a goroutine and observe that it does not return.
	secondReturned := make(chan error, 1)
	go func() {
		secondReturned <- handler.HandleEntityEvent(msg2)
	}()

	select {
	case <-secondReturned:
		t.Fatal("second handler returned while the only slot was taken")
	case <-time.After(100 * time.Millisecond):
		// Expected: still waiting for a slot.
	}

	// Also, the second evaluation must not have started.
	select {
	case <-started:
		t.Fatal("second evaluation started while the only slot was taken")
	default:
	}

	// Let the first evaluation finish; the second should now proceed.
	close(release)

	select {
	case err := <-secondReturned:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("second handler did not return after a slot freed")
	}

	handler.Wait()
}

func TestExecutorEventHandler_ShutdownUnblocksWaitingHandler(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	eiw := entities.NewEntityInfoWrapper().
		WithProviderID(uuid.New()).
		WithProjectID(uuid.New()).
		WithRepository(&minderv1.Repository{
			Name:     "test",
			RepoId:   123,
			CloneUrl: "github.com/foo/bar.git",
		}).WithID(uuid.New()).
		WithExecutionID(uuid.New())

	started := make(chan struct{}, 1)

	executor := mockengine.NewMockExecutor(ctrl)
	// Exactly one evaluation: the waiting handler must never reach
	// the executor after shutdown. It blocks until its context is
	// cancelled by the shutdown.
	executor.EXPECT().
		EvalEntityEvent(gomock.Any(), gomock.Any()).
		Times(1).
		DoAndReturn(func(ctx context.Context, _ *entities.EntityInfoWrapper) error {
			started <- struct{}{}
			<-ctx.Done()
			return ctx.Err()
		})

	publisher := mockevents.NewMockPublisher(ctrl)
	publisher.EXPECT().
		Publish(constants.TopicQueueEntityFlush, gomock.Any()).
		Times(1).
		Return(nil)

	handler := engine.NewExecutorEventHandler(
		ctx,
		publisher,
		[]message.HandlerMiddleware{},
		executor,
		5*time.Minute,
		engine.WithMaxConcurrentEvaluations(1), // maxConcurrentEvaluations
	)

	msg1, err := eiw.BuildMessage()
	require.NoError(t, err)
	msg2, err := eiw.BuildMessage()
	require.NoError(t, err)

	// First event takes the only slot and blocks in the executor.
	require.NoError(t, handler.HandleEntityEvent(msg1))
	<-started

	// Second event waits for a slot.
	secondReturned := make(chan error, 1)
	go func() {
		secondReturned <- handler.HandleEntityEvent(msg2)
	}()

	// Give the second handler time to reach the wait.
	time.Sleep(100 * time.Millisecond)

	// Shut down: the waiting handler must return instead of hanging.
	cancel()

	select {
	case err := <-secondReturned:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("waiting handler did not return on shutdown")
	}

	handler.Wait()
}

func TestExecutorEventHandler_BurstNeverExceedsLimit(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	eiw := entities.NewEntityInfoWrapper().
		WithProviderID(uuid.New()).
		WithProjectID(uuid.New()).
		WithRepository(&minderv1.Repository{
			Name:     "test",
			RepoId:   123,
			CloneUrl: "github.com/foo/bar.git",
		}).WithID(uuid.New()).
		WithExecutionID(uuid.New())

	const (
		limit  = 3
		events = 20
	)

	var running atomic.Int32
	var maxRunning atomic.Int32

	executor := mockengine.NewMockExecutor(ctrl)
	executor.EXPECT().
		EvalEntityEvent(gomock.Any(), gomock.Any()).
		Times(events).
		DoAndReturn(func(context.Context, *entities.EntityInfoWrapper) error {
			cur := running.Add(1)
			for {
				old := maxRunning.Load()
				if cur <= old || maxRunning.CompareAndSwap(old, cur) {
					break
				}
			}
			time.Sleep(10 * time.Millisecond)
			running.Add(-1)
			return nil
		})

	publisher := mockevents.NewMockPublisher(ctrl)
	publisher.EXPECT().
		Publish(constants.TopicQueueEntityFlush, gomock.Any()).
		Times(events).
		Return(nil)

	handler := engine.NewExecutorEventHandler(
		ctx, publisher, []message.HandlerMiddleware{}, executor,
		5*time.Minute, engine.WithMaxConcurrentEvaluations(limit),
	)

	// Fire all events at once, like a webhook burst. Handlers beyond
	// the limit block, so each call needs its own goroutine here
	// (in production the Watermill router provides the backpressure).
	// Build a separate message per event: sharing one message across
	// goroutines is not safe under the race detector.
	done := make(chan error, events)
	for range events {
		msg, err := eiw.BuildMessage()
		require.NoError(t, err)
		go func() { done <- handler.HandleEntityEvent(msg) }()
	}
	for range events {
		require.NoError(t, <-done)
	}

	handler.Wait()

	require.LessOrEqual(t, maxRunning.Load(), int32(limit),
		"more evaluations ran concurrently than the limit allows")
	// Note: don't assert maxRunning == limit; on a loaded CI machine
	// scheduling may never overlap all slots, and that would flake.
}

// A message that waits past its context deadline (the SQL driver sets
// msg.Context() to a context bounded by sql.ack_deadline) must stop waiting
// without leaking the semaphore slot or the shutdown cancel func, and without
// returning an error that would send it to the dead-letter queue while the
// driver redelivers it.
func TestExecutorEventHandler_MessageContextUnblocksWaitingHandler(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	eiw := entities.NewEntityInfoWrapper().
		WithProviderID(uuid.New()).
		WithProjectID(uuid.New()).
		WithRepository(&minderv1.Repository{
			Name:     "test",
			RepoId:   123,
			CloneUrl: "github.com/foo/bar.git",
		}).WithID(uuid.New()).
		WithExecutionID(uuid.New())

	started := make(chan struct{}, 2)
	release := make(chan struct{})

	executor := mockengine.NewMockExecutor(ctrl)
	executor.EXPECT().
		EvalEntityEvent(gomock.Any(), gomock.Any()).
		Times(2).
		DoAndReturn(func(context.Context, *entities.EntityInfoWrapper) error {
			started <- struct{}{}
			<-release
			return nil
		})

	publisher := mockevents.NewMockPublisher(ctrl)
	publisher.EXPECT().
		Publish(constants.TopicQueueEntityFlush, gomock.Any()).
		Times(2).
		Return(nil)

	handler := engine.NewExecutorEventHandler(
		ctx, publisher, []message.HandlerMiddleware{}, executor,
		5*time.Minute, engine.WithMaxConcurrentEvaluations(1),
	)

	msg1, err := eiw.BuildMessage()
	require.NoError(t, err)
	require.NoError(t, handler.HandleEntityEvent(msg1))
	<-started

	deadlineCtx, deadlineCancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer deadlineCancel()
	msg2, err := eiw.BuildMessage()
	require.NoError(t, err)
	msg2.SetContext(deadlineCtx)
	require.NoError(t, handler.HandleEntityEvent(msg2))

	// The slot and cancel func from the expired message must have been
	// released: a fresh message can take the slot once the first finishes.
	close(release)
	msg3, err := eiw.BuildMessage()
	require.NoError(t, err)
	require.NoError(t, handler.HandleEntityEvent(msg3))
	<-started

	handler.Wait()
}
