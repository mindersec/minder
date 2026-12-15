// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package actions

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/engine/actions/alert"
	"github.com/mindersec/minder/internal/engine/actions/remediate"
	"github.com/mindersec/minder/internal/engine/actions/remediate/pull_request"
	engif "github.com/mindersec/minder/internal/engine/interfaces"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	enginerr "github.com/mindersec/minder/pkg/engine/errors"
	"github.com/mindersec/minder/pkg/profiles/models"
)

func TestShouldRemediate(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.August, 11, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name            string
		prevStatus      RemediationStatus
		lastUpdated     time.Time
		hasPrev         bool
		evalErr         error
		expected        engif.ActionCmd
		expectedCooloff bool
	}{
		// Happy path: eval success
		{
			name:       "eval success, prev success -> off",
			prevStatus: RemediationStatusSuccess,
			hasPrev:    true,
			evalErr:    nil,
			expected:   engif.ActionCmdOff,
		},
		{
			name:       "eval success, prev skipped -> do nothing",
			prevStatus: RemediationStatusSkipped,
			hasPrev:    true,
			evalErr:    nil,
			expected:   engif.ActionCmdDoNothing,
		},
		// Happy path: eval failure triggers remediation
		{
			name:       "eval failure, prev skipped -> on",
			prevStatus: RemediationStatusSkipped,
			hasPrev:    true,
			evalErr:    enginerr.NewErrEvaluationFailed("failed"),
			expected:   engif.ActionCmdOn,
		},
		{
			name:       "eval failure, prev success -> do nothing",
			prevStatus: RemediationStatusSuccess,
			hasPrev:    true,
			evalErr:    enginerr.NewErrEvaluationFailed("failed"),
			expected:   engif.ActionCmdDoNothing,
		},
		// Expected errors: eval error cases
		{
			name:       "eval error, prev skipped -> do nothing",
			prevStatus: RemediationStatusSkipped,
			hasPrev:    true,
			evalErr:    errors.New("random error"),
			expected:   engif.ActionCmdDoNothing,
		},
		{
			// Cancel remediation actions if rule evaluation has an error
			name:       "eval error, prev success -> off",
			prevStatus: RemediationStatusSuccess,
			hasPrev:    true,
			evalErr:    errors.New("random error"),
			expected:   engif.ActionCmdOff,
		},
		{
			name:            "eval failure, recent prev error -> do nothing",
			prevStatus:      RemediationStatusError,
			lastUpdated:     now.Add(-remediationRetryCooloff + time.Second),
			hasPrev:         true,
			evalErr:         enginerr.NewErrEvaluationFailed("failed"),
			expected:        engif.ActionCmdDoNothing,
			expectedCooloff: true,
		},
		{
			name:        "eval failure, prev error at cooloff boundary -> on",
			prevStatus:  RemediationStatusError,
			lastUpdated: now.Add(-remediationRetryCooloff),
			hasPrev:     true,
			evalErr:     enginerr.NewErrEvaluationFailed("failed"),
			expected:    engif.ActionCmdOn,
		},
		{
			name:       "eval error, prev error -> off",
			prevStatus: RemediationStatusError,
			hasPrev:    true,
			evalErr:    errors.New("random error"),
			expected:   engif.ActionCmdOff,
		},
		{
			name:       "eval error, prev failure -> off",
			prevStatus: RemediationStatusFailure,
			hasPrev:    true,
			evalErr:    errors.New("random error"),
			expected:   engif.ActionCmdOff,
		},
		// Edge cases
		{
			name:       "eval skipped -> do nothing",
			prevStatus: RemediationStatusSkipped,
			hasPrev:    true,
			evalErr:    enginerr.ErrEvaluationSkipSilently,
			expected:   engif.ActionCmdDoNothing,
		},
		{
			name:     "no previous eval, eval failure -> on",
			hasPrev:  false,
			evalErr:  enginerr.NewErrEvaluationFailed("failed"),
			expected: engif.ActionCmdOn,
		},
		{
			name:     "no previous eval, eval success -> do nothing",
			hasPrev:  false,
			evalErr:  nil,
			expected: engif.ActionCmdDoNothing,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var prev *previousEval
			if tt.hasPrev {
				prev = &previousEval{
					RemediationStatus:      tt.prevStatus,
					RemediationLastUpdated: tt.lastUpdated,
				}
			}
			status := mapEvalStatus(tt.evalErr)
			got, cooloffHit := shouldRemediate(prev, status, now)
			assert.Equal(t, tt.expected, got)
			assert.Equal(t, tt.expectedCooloff, cooloffHit)
		})
	}
}

func TestShouldAlert(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		prevAlert AlertStatus
		hasPrev   bool
		evalErr   error
		remErr    error
		remType   string
		expected  engif.ActionCmd
	}{
		// Happy path: eval success
		{
			name:      "eval success, alert on -> off",
			prevAlert: AlertStatusOn,
			hasPrev:   true,
			evalErr:   nil,
			remErr:    nil,
			// Using pull_request.RemediateType so we reach the switch instead of
			// hitting the early-return in Case 1 (non-PR successful remediation).
			remType:  pull_request.RemediateType,
			expected: engif.ActionCmdOff,
		},
		{
			name:      "eval success, alert already off -> do nothing",
			prevAlert: AlertStatusOff,
			hasPrev:   true,
			evalErr:   nil,
			remErr:    nil,
			remType:   pull_request.RemediateType,
			expected:  engif.ActionCmdDoNothing,
		},
		// Happy path: eval failure triggers alert
		{
			name:      "pr remediation eval failure, alert skipped -> on",
			prevAlert: AlertStatusSkipped,
			hasPrev:   true,
			evalErr:   enginerr.NewErrEvaluationFailed("failed"),
			remErr:    nil,
			remType:   pull_request.RemediateType,
			expected:  engif.ActionCmdOn,
		},
		{
			name:      "pr remediation eval failure, alert already on -> do nothing",
			prevAlert: AlertStatusOn,
			hasPrev:   true,
			evalErr:   enginerr.NewErrEvaluationFailed("failed"),
			remErr:    nil,
			remType:   pull_request.RemediateType,
			expected:  engif.ActionCmdDoNothing,
		},
		// Non-PR successful remediation (Case 1 early return)
		{
			name:      "successful non-pr remediation, alert on -> off",
			prevAlert: AlertStatusOn,
			hasPrev:   true,
			evalErr:   enginerr.NewErrEvaluationFailed("failed"),
			remErr:    nil,
			remType:   "some-other-type",
			expected:  engif.ActionCmdOff,
		},
		{
			name:      "successful non-pr remediation, alert already off -> do nothing",
			prevAlert: AlertStatusOff,
			hasPrev:   true,
			evalErr:   enginerr.NewErrEvaluationFailed("failed"),
			remErr:    nil,
			remType:   "some-other-type",
			expected:  engif.ActionCmdDoNothing,
		},
		// Expected errors
		{
			name:      "eval error, alert off -> on",
			prevAlert: AlertStatusOff,
			hasPrev:   true,
			evalErr:   errors.New("generic error"),
			remErr:    nil,
			remType:   pull_request.RemediateType,
			expected:  engif.ActionCmdOn,
		},
		// Edge cases
		{
			name:     "no previous eval, eval failure -> on",
			hasPrev:  false,
			evalErr:  enginerr.NewErrEvaluationFailed("failed"),
			remErr:   nil,
			remType:  pull_request.RemediateType,
			expected: engif.ActionCmdOn,
		},
		{
			name:     "no previous eval, eval success -> off",
			hasPrev:  false,
			evalErr:  nil,
			remErr:   nil,
			remType:  pull_request.RemediateType,
			expected: engif.ActionCmdOff,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var prev *previousEval
			if tt.hasPrev {
				prev = &previousEval{AlertStatus: tt.prevAlert}
			}
			status := mapEvalStatus(tt.evalErr)
			got := shouldAlert(prev, status, tt.remErr, tt.remType)
			assert.Equal(t, tt.expected, got)
		})
	}
}

// fakeParams is a minimal engif.ActionsParams. Embedding the interface means
// any method DoActions does not use will panic if it is ever called.
type fakeParams struct {
	engif.ActionsParams
	evalErr error
}

func (p *fakeParams) GetEvalErr() error { return p.evalErr }

func (*fakeParams) GetEvalStatusFromDb() *db.ListRuleEvaluationsByProfileIdRow { return nil }

func TestDoActionsMissingActionEngine(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name             string
		present          []engif.ActionType
		wantRemediateErr error
		wantAlertErr     error
	}{
		{
			name:             "remediation not registered, alert still runs",
			present:          []engif.ActionType{alert.ActionType},
			wantRemediateErr: enginerr.ErrActionNotAvailable,
		},
		{
			name:         "alert not registered, remediation still runs",
			present:      []engif.ActionType{remediate.ActionType},
			wantAlertErr: enginerr.ErrActionNotAvailable,
		},
		{
			name:             "nothing registered, nothing runs",
			wantRemediateErr: enginerr.ErrActionNotAvailable,
			wantAlertErr:     enginerr.ErrActionNotAvailable,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			action := &fakeAction{setting: models.ActionOptOn}
			registered := map[engif.ActionType]engif.Action{}
			for _, actionType := range tt.present {
				registered[actionType] = action
			}
			engine := &RuleActionsEngine{actions: registered}

			var result enginerr.ActionsError
			require.NotPanics(t, func() {
				result = engine.DoActions(
					context.Background(),
					&minderv1.Repository{},
					&fakeParams{evalErr: enginerr.NewErrEvaluationFailed("rule failed")},
				)
			})

			if tt.wantRemediateErr != nil {
				require.ErrorIs(t, result.RemediateErr, tt.wantRemediateErr)
			} else {
				require.NoError(t, result.RemediateErr)
			}
			if tt.wantAlertErr != nil {
				require.ErrorIs(t, result.AlertErr, tt.wantAlertErr)
			} else {
				require.NoError(t, result.AlertErr)
			}

			if len(tt.present) > 0 {
				require.True(t, action.called)
				require.Equal(t, engif.ActionCmdOn, action.gotCmd)
			} else {
				require.False(t, action.called)
			}
		})
	}
}
