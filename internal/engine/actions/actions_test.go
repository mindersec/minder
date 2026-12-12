// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package actions

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/mindersec/minder/internal/engine/actions/remediate/issue"
	"github.com/mindersec/minder/internal/engine/actions/remediate/pull_request"
	engif "github.com/mindersec/minder/internal/engine/interfaces"
	enginerr "github.com/mindersec/minder/pkg/engine/errors"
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
		remCmd    engif.ActionCmd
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
			remCmd:    engif.ActionCmdOn,
			prevAlert: AlertStatusOn,
			hasPrev:   true,
			evalErr:   enginerr.NewErrEvaluationFailed("failed"),
			remErr:    nil,
			remType:   "some-other-type",
			expected:  engif.ActionCmdOff,
		},
		{
			name:      "successful non-pr remediation, alert already off -> do nothing",
			remCmd:    engif.ActionCmdOn,
			prevAlert: AlertStatusOff,
			hasPrev:   true,
			evalErr:   enginerr.NewErrEvaluationFailed("failed"),
			remErr:    nil,
			remType:   "some-other-type",
			expected:  engif.ActionCmdDoNothing,
		},
		{
			name:      "earlier successful non-pr remediation, still failing -> on",
			prevAlert: AlertStatusOff,
			hasPrev:   true,
			evalErr:   enginerr.NewErrEvaluationFailed("failed"),
			remErr:    nil,
			remType:   "some-other-type",
			remCmd:    engif.ActionCmdDoNothing,
			expected:  engif.ActionCmdOn,
		},
		// Opening an issue does not fix the rule, so it must not suppress the alert
		{
			name:     "issue remediation just opened an issue -> on",
			evalErr:  enginerr.NewErrEvaluationFailed("failed"),
			remErr:   enginerr.ErrActionPending,
			remType:  issue.RemediateType,
			remCmd:   engif.ActionCmdOn,
			expected: engif.ActionCmdOn,
		},
		{
			// Dry runs used to be recorded as success
			name:      "issue remediation recorded as success earlier, still failing -> on",
			prevAlert: AlertStatusOff,
			hasPrev:   true,
			evalErr:   enginerr.NewErrEvaluationFailed("failed"),
			remErr:    nil,
			remType:   issue.RemediateType,
			remCmd:    engif.ActionCmdDoNothing,
			expected:  engif.ActionCmdOn,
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
			got := shouldAlert(prev, status, tt.remCmd, tt.remErr, tt.remType)
			assert.Equal(t, tt.expected, got)
		})
	}
}
