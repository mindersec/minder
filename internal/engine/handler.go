// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/ThreeDotsLabs/watermill/message"
	"github.com/rs/zerolog"

	"github.com/mindersec/minder/internal/engine/engcontext"
	"github.com/mindersec/minder/internal/engine/entities"
	minderlogger "github.com/mindersec/minder/internal/logger"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/eventer/constants"
	"github.com/mindersec/minder/pkg/eventer/interfaces"
)

const (
	// defaultExecutionTimeout is the timeout for execution of a set of
	// profiles on an entity when no positive timeout is supplied.
	defaultExecutionTimeout = 5 * time.Minute
	// ArtifactSignatureWaitPeriod is the waiting period for potential artifact signature to be available
	// before proceeding with evaluation.
	ArtifactSignatureWaitPeriod = 10 * time.Second
	// defaultMaxConcurrentEvaluations bounds concurrent entity evaluations when
	// no positive limit is supplied.
	defaultMaxConcurrentEvaluations = 50
)

// ExecutorEventHandler is responsible for consuming entity events, passing
// entities to the executor, and then publishing the results.
type ExecutorEventHandler struct {
	evt                    interfaces.Publisher
	handlerMiddleware      []message.HandlerMiddleware
	wgEntityEventExecution *sync.WaitGroup
	executor               Executor
	executionTimeout       time.Duration
	// cancels are a set of cancel functions for current entity events in flight.
	// This allows us to cancel rule evaluation directly when terminationContext
	// is cancelled.
	cancels []*context.CancelFunc
	lock    sync.Mutex
	closed  bool
	// sem is a counting semaphore (buffered channel) that bounds in-flight
	// evaluations and provides backpressure to the message handler.
	sem chan struct{}
}

// ExecutorEventHandlerOption configures an ExecutorEventHandler.
type ExecutorEventHandlerOption func(*ExecutorEventHandler)

// WithMaxConcurrentEvaluations sets the maximum number of concurrent evaluations.
// Values <= 0 are ignored and the default is kept.
func WithMaxConcurrentEvaluations(n int) ExecutorEventHandlerOption {
	return func(eh *ExecutorEventHandler) {
		if n > 0 {
			eh.sem = make(chan struct{}, n)
		}
	}
}

// NewExecutorEventHandler creates the event handler for the executor
func NewExecutorEventHandler(
	ctx context.Context,
	evt interfaces.Publisher,
	handlerMiddleware []message.HandlerMiddleware,
	executor Executor,
	executionTimeout time.Duration,
	opts ...ExecutorEventHandlerOption,
) *ExecutorEventHandler {
	if executionTimeout <= 0 {
		executionTimeout = defaultExecutionTimeout
	}

	eh := &ExecutorEventHandler{
		evt:                    evt,
		wgEntityEventExecution: &sync.WaitGroup{},
		handlerMiddleware:      handlerMiddleware,
		executor:               executor,
		executionTimeout:       executionTimeout,
		sem:                    make(chan struct{}, defaultMaxConcurrentEvaluations),
	}
	for _, opt := range opts {
		opt(eh)
	}
	go func() {
		<-ctx.Done()
		eh.lock.Lock()
		defer eh.lock.Unlock()

		eh.closed = true

		for _, cancel := range eh.cancels {
			(*cancel)()
		}
	}()

	return eh
}

// Register implements the Consumer interface.
func (e *ExecutorEventHandler) Register(r interfaces.Registrar) {
	r.Register(constants.TopicQueueEntityEvaluate, e.HandleEntityEvent, e.handlerMiddleware...)
}

// Wait waits for all the entity executions to finish.
func (e *ExecutorEventHandler) Wait() {
	e.wgEntityEventExecution.Wait()
}

// HandleEntityEvent handles events coming from webhooks/signals
// as well as the init event.
func (e *ExecutorEventHandler) HandleEntityEvent(msg *message.Message) error {

	// NOTE: we're _deliberately_ "escaping" from the parent context's Cancel/Done
	// completion, because the default watermill behavior for both Go channels and
	// SQL is to process messages sequentially, but we need additional parallelism
	// beyond that.  When we switch to a different message processing system, we
	// should aim to remove this goroutine altogether and have the messaging system
	// provide the parallelism.
	// We _do_ still want to cancel on shutdown, however.
	msgCtx := context.WithoutCancel(msg.Context())
	//nolint:gosec // this is called when we iterate over e.cancels
	msgCtx, shutdownCancel := context.WithCancel(msgCtx)

	e.lock.Lock()
	if e.closed {
		e.lock.Unlock()
		e.removeCancel(&shutdownCancel)
		shutdownCancel()
		return nil
	}
	e.cancels = append(e.cancels, &shutdownCancel)
	e.lock.Unlock()

	reqCtx := msg.Context()
	// Let's not share memory with the caller.  Note that this does not copy Context
	msg = msg.Copy()

	inf, err := entities.ParseEntityEvent(msg)
	if err != nil {
		// Don't leak the cancel func into e.cancels on a malformed message.
		e.removeCancel(&shutdownCancel)
		shutdownCancel()
		return fmt.Errorf("error unmarshalling payload: %w", err)
	}

	// Account for the handler before waiting for a slot, so Wait() also waits
	// for handlers that are blocked on the semaphore.
	e.wgEntityEventExecution.Add(1)
	finishWaiting := func() {
		e.wgEntityEventExecution.Done()
		e.removeCancel(&shutdownCancel)
		shutdownCancel()
	}

	// Block until a slot is free, applying backpressure to the messaging
	// system instead of spawning unbounded goroutines. Waiting stops on
	// shutdown (msgCtx is cancelled via e.cancels) and when the message
	// context ends (e.g. the SQL driver's ack_deadline), so a message that
	// may already be redelivered does not keep waiting or hold resources.
	select {
	case e.sem <- struct{}{}:
	case <-msgCtx.Done():
		finishWaiting()
		return nil
	case <-reqCtx.Done():
		// nil avoids a dead-letter copy. At SQL's ack_deadline the driver has
		// stopped waiting for this ack and redelivers. This context also ends
		// on shutdown, where a waiting event can be dropped.
		finishWaiting()
		return nil
	}

	// If shutdown raced with a slot freeing, select may have taken the
	// slot anyway. Re-check and give it back instead of evaluating
	// during shutdown.
	e.lock.Lock()
	closed := e.closed
	e.lock.Unlock()
	if closed {
		<-e.sem
		finishWaiting()
		return nil
	}
	go func() {
		defer e.wgEntityEventExecution.Done()
		defer e.removeCancel(&shutdownCancel)
		release := sync.OnceFunc(func() { <-e.sem })
		defer release() // covers early returns
		if inf.Type == pb.Entity_ENTITY_ARTIFACTS {
			// Wait for artifact signatures, but allow early exit on shutdown
			select {
			case <-time.After(ArtifactSignatureWaitPeriod):
			case <-msgCtx.Done():
				// stop waiting early, but continue execution
			}
		}

		ctx, cancel := context.WithTimeout(msgCtx, e.executionTimeout)
		defer cancel()

		ctx = engcontext.WithEntityContext(ctx, &engcontext.EntityContext{
			Project: engcontext.Project{ID: inf.ProjectID},
			// TODO: extract Provider name from ProviderID?
		})

		ts := minderlogger.BusinessRecord(ctx)
		ctx = ts.WithTelemetry(ctx)

		logger := zerolog.Ctx(ctx)
		if err := inf.WithExecutionIDFromMessage(msg); err != nil {
			logger.Info().
				Str("message_id", msg.UUID).
				Msg("message does not contain execution ID, skipping")
			return
		}

		err := e.executor.EvalEntityEvent(ctx, inf)
		release()
		// record telemetry regardless of error. We explicitly record telemetry
		// here even though we also record it in the middleware because the evaluation
		// is done in a separate goroutine which usually still runs after the middleware
		// had already recorded the telemetry.
		logMsg := logger.Info()
		if err != nil {
			logMsg = logger.Error()
		}
		ts.Record(logMsg).Send()

		if err != nil {
			logger.Info().
				Str("project", inf.ProjectID.String()).
				Str("provider_id", inf.ProviderID.String()).
				Str("entity", inf.Type.String()).
				Str("entity_id", inf.EntityID.String()).
				Err(err).Msg("got error while evaluating entity event")
		}

		// We don't need to unset the execution ID because the event is going to be
		// deleted from the database anyway. The aggregator will take care of that.
		msg, err := inf.BuildMessage()
		if err != nil {
			logger.Err(err).Msg("error building message")
			return
		}

		// Publish the result of the entity evaluation
		if err := e.evt.Publish(constants.TopicQueueEntityFlush, msg); err != nil {
			logger.Err(err).Msg("error publishing flush event")
		}
	}()

	return nil
}

func (e *ExecutorEventHandler) removeCancel(cf *context.CancelFunc) {
	e.lock.Lock()
	defer e.lock.Unlock()
	e.cancels = slices.DeleteFunc(e.cancels, func(c *context.CancelFunc) bool {
		return c == cf
	})
}
