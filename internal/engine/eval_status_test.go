// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/metric/noop"
	"go.uber.org/mock/gomock"

	mockdb "github.com/mindersec/minder/database/mock"
	"github.com/mindersec/minder/internal/db"
	engif "github.com/mindersec/minder/internal/engine/interfaces"
	mockhistory "github.com/mindersec/minder/internal/history/mock"
	enginerr "github.com/mindersec/minder/pkg/engine/errors"
	"github.com/mindersec/minder/pkg/profiles/models"
)

func TestErrorAsActionDetails(t *testing.T) {
	t.Parallel()

	err := &enginerr.ActionNotAvailableError{Reason: "private repository"}
	wrapped := fmt.Errorf("internal context: %w", err)
	require.Equal(t, err.Reason, errorAsActionDetails(wrapped))
	require.False(t, enginerr.IsActionFatalError(wrapped))

	for _, other := range []error{
		nil,
		enginerr.ErrActionNotAvailable,
		fmt.Errorf("alert: %w", enginerr.ErrActionNotAvailable),
		enginerr.ErrActionSkipped,
		enginerr.ErrActionTurnedOff,
		enginerr.ErrActionPending,
	} {
		require.Empty(t, errorAsActionDetails(other), "unexpected details for %v", other)
	}

	failed := enginerr.NewErrActionFailed("request failed")
	require.Equal(t, failed.Error(), errorAsActionDetails(failed))
}

func TestCreateOrUpdateEvalStatusPreservesRemediationAttemptTime(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	store := mockdb.NewMockStore(ctrl)
	history := mockhistory.NewMockEvaluationHistoryService(ctrl)
	metrics, err := NewExecutorMetrics(noop.NewMeterProvider())
	require.NoError(t, err)

	ruleID, profileID, entityID, evalID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	lastAttempt := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)

	params := &engif.EvalStatusParams{
		Rule: &models.RuleInstance{
			ID:         ruleID,
			Name:       "failing-rule",
			RuleTypeID: uuid.New(),
		},
		Profile:     &models.ProfileAggregate{ID: profileID},
		EntityType:  db.EntitiesRepository,
		EntityID:    entityID,
		ProjectID:   uuid.New(),
		ExecutionID: uuid.New(),
	}
	params.SetEvalErr(enginerr.NewErrEvaluationFailed("rule still fails"))
	params.SetActionsErr(context.Background(), enginerr.ActionsError{
		RemediateErr:         errors.New("earlier failure"),
		RemediateMeta:        json.RawMessage(`{"previous":true}`),
		RemediateLastUpdated: lastAttempt,
		AlertErr:             enginerr.ErrActionSkipped,
		AlertMeta:            json.RawMessage(`{}`),
	})

	store.EXPECT().WithTransactionErr(gomock.Any()).DoAndReturn(
		func(fn func(db.ExtendQuerier) error) error { return fn(store) },
	)
	history.EXPECT().StoreEvaluationStatus(
		gomock.Any(), store, ruleID, profileID, db.EntitiesRepository, entityID,
		gomock.Any(), gomock.Any(), gomock.Any(),
	).Return(evalID, nil)
	store.EXPECT().InsertRemediationEvent(gomock.Any(), db.InsertRemediationEventParams{
		EvaluationID: evalID,
		Status:       db.RemediationStatusTypesError,
		Details:      "earlier failure",
		Metadata:     json.RawMessage(`{"previous":true}`),
		CreatedAt:    sql.NullTime{Time: lastAttempt, Valid: true},
	}).Return(nil)
	store.EXPECT().InsertAlertEvent(gomock.Any(), db.InsertAlertEventParams{
		EvaluationID: evalID,
		Status:       db.AlertStatusTypesSkipped,
		Details:      "",
		Metadata:     json.RawMessage(`{}`),
	}).Return(nil)

	exec := &executor{
		querier:        store,
		metrics:        metrics,
		historyService: history,
	}
	require.NoError(t, exec.createOrUpdateEvalStatus(context.Background(), params))
}
