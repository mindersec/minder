// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package engine_test

import (
	"context"
	"testing"

	"github.com/ThreeDotsLabs/watermill/message"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/mindersec/minder/internal/engine"
	"github.com/mindersec/minder/internal/engine/entities"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

// Measure the handler through flush publication, excluding provider I/O and policy evaluation.
func BenchmarkHandleEntityEvent(b *testing.B) {
	msg, err := entities.NewEntityInfoWrapper().
		WithProjectID(uuid.New()).
		WithProviderID(uuid.New()).
		WithRepository(&minderv1.Repository{Name: "example", RepoId: 123}).
		WithID(uuid.New()).
		WithExecutionID(uuid.New()).
		BuildMessage()
	require.NoError(b, err)

	b.Run("Sequential", func(b *testing.B) {
		flushed := make(benchmarkPublisher)
		handler := engine.NewExecutorEventHandler(b.Context(), flushed, nil, benchmarkExecutor{}, 0)
		b.ReportAllocs()
		for b.Loop() {
			if err := handler.HandleEntityEvent(msg); err != nil {
				b.Fatal(err)
			}
			<-flushed
			handler.Wait()
		}
	})

	b.Run("Parallel", func(b *testing.B) {
		flushed := make(benchmarkPublisher)
		handler := engine.NewExecutorEventHandler(b.Context(), flushed, nil, benchmarkExecutor{}, 0)
		b.ReportAllocs()
		b.ResetTimer()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				if err := handler.HandleEntityEvent(msg); err != nil {
					b.Error(err)
					return
				}
				// Bound outstanding evaluations to one per worker. Wait must
				// only run once all workers have stopped submitting events.
				<-flushed
			}
		})
		handler.Wait()
	})
}

type benchmarkExecutor struct{}

func (benchmarkExecutor) EvalEntityEvent(context.Context, *entities.EntityInfoWrapper) error {
	return nil
}

type benchmarkPublisher chan struct{}

func (p benchmarkPublisher) Publish(_ string, _ ...*message.Message) error {
	p <- struct{}{}
	return nil
}
