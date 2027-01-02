// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"context"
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

func TestExecutorEventHandler_WaitDrainInFlight(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	started := make(chan struct{})
	release := make(chan struct{})

	execcutor := mockengine.NewMockExecutor(ctrl)

	execcutor.EXPECT().
		EvalEntityEvent(gomock.Any(), gomock.Any()).
		DoAndReturn(func(context.Context, *entities.EntityInfoWrapper) error {
			close(started)
			<-release
			return nil
		})

	evt := mockevents.NewMockPublisher(ctrl)
	evt.EXPECT().Publish(gomock.Any(), gomock.Any()).Return(nil)

	handler := engine.NewExecutorEventHandler(
		context.Background(),
		evt,
		[]message.HandlerMiddleware{},
		execcutor,
		5*time.Minute,
	)

	eiw := entities.NewEntityInfoWrapper().
		WithProviderID(uuid.New()).
		WithProjectID(uuid.New()).
		WithRepository(&minderv1.Repository{Name: "test", RepoId: 123}).
		WithID(uuid.New()).
		WithExecutionID(uuid.New())

	msg, err := eiw.BuildMessage()
	require.NoError(t, err)
	require.NoError(t, handler.HandleEntityEvent(msg))
	<-started

	done := make(chan struct{})
	go func() {
		handler.Wait()
		close(done)
	}()

	select {
	case <-done:
		t.Fatal("Wait returned while evaluation still in flight.")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Wait did not return after evaluation finished")
	}
}
