// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/go-github/v63/github"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/protobuf/reflect/protoreflect"

	dbadapter "github.com/mindersec/minder/internal/adapters/db"
	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/engine/actions/alert"
	alertnoop "github.com/mindersec/minder/internal/engine/actions/alert/noop"
	"github.com/mindersec/minder/internal/engine/actions/alert/pull_request_comment"
	"github.com/mindersec/minder/internal/engine/actions/alert/security_advisory"
	"github.com/mindersec/minder/internal/engine/actions/remediate"
	remnoop "github.com/mindersec/minder/internal/engine/actions/remediate/noop"
	"github.com/mindersec/minder/internal/engine/actions/remediate/rest"
	engif "github.com/mindersec/minder/internal/engine/interfaces"
	pbinternal "github.com/mindersec/minder/internal/proto"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	enginerr "github.com/mindersec/minder/pkg/engine/errors"
	"github.com/mindersec/minder/pkg/engine/v1/interfaces"
	"github.com/mindersec/minder/pkg/profiles/models"
	mockprovifv1 "github.com/mindersec/minder/pkg/providers/v1/mock"
)

// fakeAction records what it was called with, and returns or panics as configured.
type fakeAction struct {
	setting    models.ActionOpt
	meta       json.RawMessage
	err        error
	panicValue any

	called      bool
	gotCmd      engif.ActionCmd
	gotMetadata *json.RawMessage
}

func (*fakeAction) Class() engif.ActionType { return alert.ActionType }

func (*fakeAction) Type() string { return "fake" }

func (f *fakeAction) GetOnOffState() models.ActionOpt { return f.setting }

func (f *fakeAction) Do(
	_ context.Context,
	cmd engif.ActionCmd,
	_ protoreflect.ProtoMessage,
	_ engif.ActionsParams,
	metadata *json.RawMessage,
) (json.RawMessage, error) {
	f.called = true
	f.gotCmd = cmd
	f.gotMetadata = metadata
	if f.panicValue != nil {
		panic(f.panicValue)
	}
	return f.meta, f.err
}

// statefulAlert records when it is turned on or off and carries forward its
// previous status on do-nothing, like a real alert implementation.
type statefulAlert struct {
	opens  int
	closes int
}

func (*statefulAlert) Class() engif.ActionType { return alert.ActionType }

func (*statefulAlert) Type() string { return "fake" }

func (*statefulAlert) GetOnOffState() models.ActionOpt { return models.ActionOptOn }

func (a *statefulAlert) Do(
	_ context.Context,
	cmd engif.ActionCmd,
	_ protoreflect.ProtoMessage,
	params engif.ActionsParams,
	_ *json.RawMessage,
) (json.RawMessage, error) {
	switch cmd {
	case engif.ActionCmdOn:
		a.opens++
		return nil, nil
	case engif.ActionCmdOff:
		a.closes++
		return nil, enginerr.ErrActionTurnedOff
	case engif.ActionCmdDoNothing:
	}
	if prev := params.GetEvalStatusFromDb(); prev != nil {
		return nil, dbadapter.AlertStatusAsError(prev)
	}
	return nil, enginerr.ErrActionSkipped
}

func TestRemediationStatusDoesNotSuppressAlertAcrossEvaluations(t *testing.T) {
	t.Parallel()

	restRuleType := func() *minderv1.RuleType {
		return &minderv1.RuleType{
			Name: "rest-remediation",
			Def: &minderv1.RuleType_Definition{
				Remediate: &minderv1.RuleType_Definition_Remediate{
					Type: rest.RemediateType,
					Rest: &minderv1.RestType{
						Endpoint: "repos/{{.Entity.Owner}}/{{.Entity.Name}}",
					},
				},
			},
		}
	}
	newParams := func() *engif.EvalStatusParams {
		return &engif.EvalStatusParams{
			Rule: &models.RuleInstance{
				Name:   "failing-rule",
				Def:    map[string]any{},
				Params: map[string]any{},
			},
		}
	}
	entity := &minderv1.Repository{Owner: "org", Name: "repo", RepoId: 1}

	t.Run("remediate on keeps alert on while rule keeps failing", func(t *testing.T) {
		t.Parallel()

		ctrl := gomock.NewController(t)
		provider := mockprovifv1.NewMockREST(ctrl)
		req, err := http.NewRequest(http.MethodPatch, "https://api.example.com/repos/org/repo", nil)
		require.NoError(t, err)
		provider.EXPECT().
			NewRequest(http.MethodPatch, "repos/org/repo", gomock.Any()).
			Return(req, nil).
			Times(2)
		restCalls := 0
		provider.EXPECT().
			Do(gomock.Any(), req).
			DoAndReturn(func(_ context.Context, _ *http.Request) (*http.Response, error) {
				restCalls++
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader("{}")),
				}, nil
			}).
			Times(2)

		engine, err := NewRuleActions(t.Context(), restRuleType(), provider, &models.ActionConfiguration{
			Remediate: models.ActionOptOn,
			Alert:     models.ActionOptOn,
		})
		require.NoError(t, err)
		alerts := &statefulAlert{}
		engine.actions[alert.ActionType] = alerts

		params := newParams()
		var prevRow *db.ListRuleEvaluationsByProfileIdRow
		wantAlerts := []db.AlertStatusTypes{
			db.AlertStatusTypesOff,
			db.AlertStatusTypesOn,
			db.AlertStatusTypesOn,
			db.AlertStatusTypesOn,
			db.AlertStatusTypesOn,
		}
		wantRestCalls := []int{1, 1, 1, 1, 2}
		start := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
		evalTimes := []time.Time{
			start,
			start.Add(time.Minute),
			start.Add(2 * time.Minute),
			start.Add(4 * time.Minute),
			start.Add(remediationRetryCooloff),
		}
		current := start
		engine.now = func() time.Time { return current }
		var lastAttempt time.Time
		for i, wantAlert := range wantAlerts {
			current = evalTimes[i]
			params.EvalStatusFromDb = prevRow
			params.SetEvalErr(enginerr.NewErrEvaluationFailed("rule still fails"))
			res := engine.DoActions(t.Context(), entity, params)

			require.NoError(t, res.RemediateErr, "evaluation %d", i+1)
			require.Equal(t, db.RemediationStatusTypesSuccess,
				dbadapter.ErrorAsRemediationStatus(res.RemediateErr), "evaluation %d", i+1)
			require.Equal(t, wantAlert, dbadapter.ErrorAsAlertStatus(res.AlertErr), "evaluation %d", i+1)
			require.Equal(t, wantRestCalls[i], restCalls, "evaluation %d", i+1)

			if res.RemediateLastUpdated.IsZero() {
				lastAttempt = current
			} else {
				require.Equal(t, lastAttempt, res.RemediateLastUpdated, "evaluation %d", i+1)
			}
			prevRow = &db.ListRuleEvaluationsByProfileIdRow{
				RemStatus:      dbadapter.ErrorAsRemediationStatus(res.RemediateErr),
				RemMetadata:    res.RemediateMeta,
				RemLastUpdated: lastAttempt,
				AlertStatus:    dbadapter.ErrorAsAlertStatus(res.AlertErr),
				AlertMetadata:  res.AlertMeta,
			}
		}
		require.Equal(t, 1, alerts.opens)
		require.Equal(t, 1, alerts.closes)
	})

	t.Run("dry run with stored success turns alert on while rule keeps failing", func(t *testing.T) {
		t.Parallel()

		ctrl := gomock.NewController(t)
		provider := mockprovifv1.NewMockREST(ctrl)
		engine, err := NewRuleActions(t.Context(), restRuleType(), provider, &models.ActionConfiguration{
			Remediate: models.ActionOptDryRun,
			Alert:     models.ActionOptOn,
		})
		require.NoError(t, err)
		alerts := &statefulAlert{}
		engine.actions[alert.ActionType] = alerts

		params := newParams()
		lastAttempt := time.Date(2026, time.December, 1, 12, 0, 0, 0, time.UTC)
		engine.now = func() time.Time { return lastAttempt.Add(time.Minute) }
		prevRow := &db.ListRuleEvaluationsByProfileIdRow{
			RemStatus:      db.RemediationStatusTypesSuccess,
			RemMetadata:    json.RawMessage(`{"previous":true}`),
			RemLastUpdated: lastAttempt,
			AlertStatus:    db.AlertStatusTypesOff,
		}
		for i := range 3 {
			params.EvalStatusFromDb = prevRow
			params.SetEvalErr(enginerr.NewErrEvaluationFailed("rule still fails"))
			res := engine.DoActions(t.Context(), entity, params)

			require.NoError(t, res.RemediateErr, "evaluation %d", i+1)
			require.Equal(t, db.RemediationStatusTypesSuccess,
				dbadapter.ErrorAsRemediationStatus(res.RemediateErr), "evaluation %d", i+1)
			require.Equal(t, prevRow.RemMetadata, res.RemediateMeta, "evaluation %d", i+1)
			require.Equal(t, lastAttempt, res.RemediateLastUpdated, "evaluation %d", i+1)
			require.Equal(t, db.AlertStatusTypesOn,
				dbadapter.ErrorAsAlertStatus(res.AlertErr), "evaluation %d", i+1)

			prevRow = &db.ListRuleEvaluationsByProfileIdRow{
				RemStatus:      dbadapter.ErrorAsRemediationStatus(res.RemediateErr),
				RemMetadata:    res.RemediateMeta,
				RemLastUpdated: lastAttempt,
				AlertStatus:    dbadapter.ErrorAsAlertStatus(res.AlertErr),
				AlertMetadata:  res.AlertMeta,
			}
		}
		require.Equal(t, 1, alerts.opens)
		require.Zero(t, alerts.closes)
	})

	t.Run("pull_request_comment dry run does not suppress alert", func(t *testing.T) {
		t.Parallel()

		ctrl := gomock.NewController(t)
		provider := mockprovifv1.NewMockReviewPublisher(ctrl)
		rt := &minderv1.RuleType{
			Name: "pr-comment-remediation",
			Def: &minderv1.RuleType_Definition{
				Remediate: &minderv1.RuleType_Definition_Remediate{
					Type: pull_request_comment.AlertType,
					PullRequestComment: &minderv1.RuleType_Definition_Alert_AlertTypePRComment{
						ReviewMessage: "please fix this",
					},
				},
			},
		}
		engine, err := NewRuleActions(t.Context(), rt, provider, &models.ActionConfiguration{
			Remediate: models.ActionOptDryRun,
			Alert:     models.ActionOptOn,
		})
		require.NoError(t, err)
		alerts := &statefulAlert{}
		engine.actions[alert.ActionType] = alerts

		pr := &pbinternal.PullRequest{RepoOwner: "org", RepoName: "repo", Number: 7}
		params := newParams()
		var prevRow *db.ListRuleEvaluationsByProfileIdRow
		for i := range 3 {
			params.EvalStatusFromDb = prevRow
			params.SetEvalErr(enginerr.NewErrEvaluationFailed("rule still fails"))
			res := engine.DoActions(t.Context(), pr, params)

			require.ErrorIs(t, res.RemediateErr, enginerr.ErrActionSkipped, "evaluation %d", i+1)
			require.Equal(t, db.RemediationStatusTypesSkipped,
				dbadapter.ErrorAsRemediationStatus(res.RemediateErr), "evaluation %d", i+1)
			require.Equal(t, db.AlertStatusTypesOn,
				dbadapter.ErrorAsAlertStatus(res.AlertErr), "evaluation %d", i+1)

			prevRow = &db.ListRuleEvaluationsByProfileIdRow{
				RemStatus:     dbadapter.ErrorAsRemediationStatus(res.RemediateErr),
				RemMetadata:   res.RemediateMeta,
				AlertStatus:   dbadapter.ErrorAsAlertStatus(res.AlertErr),
				AlertMetadata: res.AlertMeta,
			}
		}
		require.Equal(t, 1, alerts.opens)
		require.Zero(t, alerts.closes)
	})
}

func TestNewRuleActions(t *testing.T) {
	t.Parallel()

	restRemediation := &minderv1.RuleType_Definition_Remediate{
		Type: rest.RemediateType,
		Rest: &minderv1.RestType{Endpoint: "repos/{{.Entity.Owner}}/{{.Entity.Name}}"},
	}
	securityAdvisory := &minderv1.RuleType_Definition_Alert{
		Type: security_advisory.AlertType,
		SecurityAdvisory: &minderv1.RuleType_Definition_Alert_AlertTypeSA{
			Severity: minderv1.Severity_VALUE_HIGH.String(),
		},
	}

	enabled := models.ActionConfiguration{Remediate: models.ActionOptOn, Alert: models.ActionOptDryRun}
	tests := []struct {
		name      string
		remediate *minderv1.RuleType_Definition_Remediate
		alert     *minderv1.RuleType_Definition_Alert
		config    models.ActionConfiguration
		// wantRemediator and wantAlert are the types of the registered actions;
		// unused when an error is expected
		wantRemediator      engif.Action
		wantRemediatorState models.ActionOpt
		wantAlert           engif.Action
		wantAlertState      models.ActionOpt
		wantErrContains     string
	}{
		{
			name:            "remediation that cannot be built fails the engine",
			config:          enabled,
			remediate:       &minderv1.RuleType_Definition_Remediate{Type: "carrier_pigeon"},
			alert:           securityAdvisory,
			wantErrContains: "cannot create rule remediator: unknown remediation type: carrier_pigeon",
		},
		{
			name:            "alert that cannot be built fails the engine",
			config:          enabled,
			remediate:       restRemediation,
			alert:           &minderv1.RuleType_Definition_Alert{Type: "carrier_pigeon"},
			wantErrContains: "cannot create rule alerter: unknown alert type: carrier_pigeon",
		},
		{
			name:                "rule type without remediation or alert registers two noop actions",
			config:              enabled,
			wantRemediator:      &remnoop.Remediator{},
			wantRemediatorState: models.ActionOptOff,
			wantAlert:           &alertnoop.Alert{},
			wantAlertState:      models.ActionOptOff,
		},
		{
			name:                "rule type with remediation and alert registers both with their settings",
			config:              enabled,
			remediate:           restRemediation,
			alert:               securityAdvisory,
			wantRemediator:      &rest.Remediator{},
			wantRemediatorState: models.ActionOptOn,
			wantAlert:           &security_advisory.Alert{},
			wantAlertState:      models.ActionOptDryRun,
		},
		{
			name:                "disabled remediation leaves the dry-run alert intact",
			config:              models.ActionConfiguration{Remediate: models.ActionOptOff, Alert: models.ActionOptDryRun},
			remediate:           restRemediation,
			alert:               securityAdvisory,
			wantRemediator:      &remnoop.Remediator{},
			wantRemediatorState: models.ActionOptOff,
			wantAlert:           &security_advisory.Alert{},
			wantAlertState:      models.ActionOptDryRun,
		},
		{
			name:                "disabled alert leaves the enabled remediation intact",
			config:              models.ActionConfiguration{Remediate: models.ActionOptOn, Alert: models.ActionOptOff},
			remediate:           restRemediation,
			alert:               securityAdvisory,
			wantRemediator:      &rest.Remediator{},
			wantRemediatorState: models.ActionOptOn,
			wantAlert:           &alertnoop.Alert{},
			wantAlertState:      models.ActionOptOff,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// No expectations: building the engine must not call the provider.
			ctrl := gomock.NewController(t)
			provider := mockprovifv1.NewMockGitHub(ctrl)

			ruleType := &minderv1.RuleType{
				Name: "rule_type_1",
				Def: &minderv1.RuleType_Definition{
					Remediate: tt.remediate,
					Alert:     tt.alert,
				},
			}
			engine, err := NewRuleActions(context.Background(), ruleType, provider, &tt.config)
			if tt.wantErrContains != "" {
				require.ErrorContains(t, err, tt.wantErrContains)
				require.Nil(t, engine)
				return
			}

			require.NoError(t, err)
			require.Len(t, engine.actions, 2)
			require.IsType(t, tt.wantRemediator, engine.actions[remediate.ActionType])
			require.Equal(t, tt.wantRemediatorState, engine.actions[remediate.ActionType].GetOnOffState())
			require.IsType(t, tt.wantAlert, engine.actions[alert.ActionType])
			require.Equal(t, tt.wantAlertState, engine.actions[alert.ActionType].GetOnOffState())
		})
	}
}

func TestUnsupportedActionsFollowCommands(t *testing.T) {
	t.Parallel()

	rt := &minderv1.RuleType{Def: &minderv1.RuleType_Definition{
		Remediate: &minderv1.RuleType_Definition_Remediate{
			Type: rest.RemediateType, Rest: &minderv1.RestType{Endpoint: "repos/test"},
		},
		Alert: &minderv1.RuleType_Definition_Alert{
			Type: security_advisory.AlertType, SecurityAdvisory: &minderv1.RuleType_Definition_Alert_AlertTypeSA{},
		},
	}}
	provider := mockprovifv1.NewMockGit(gomock.NewController(t))
	config := &models.ActionConfiguration{Remediate: models.ActionOptOn, Alert: models.ActionOptDryRun}
	engine, err := NewRuleActions(t.Context(), rt, provider, config)
	require.NoError(t, err)

	// A pass with no history requests no remediation, but does request alert Off.
	params := &engif.EvalStatusParams{}
	result := engine.DoActions(t.Context(), nil, params)
	require.ErrorIs(t, result.RemediateErr, enginerr.ErrActionSkipped)
	require.ErrorContains(t, result.AlertErr, "security_advisory requires a GitHub provider")

	// A pending remediation and an already-open alert both request DoNothing.
	prev := &db.ListRuleEvaluationsByProfileIdRow{
		RemStatus: db.RemediationStatusTypesPending, RemMetadata: json.RawMessage(`{"id":42}`),
		AlertStatus: db.AlertStatusTypesOn, AlertMetadata: json.RawMessage(`{"ghsa_id":"previous"}`),
	}
	params.EvalStatusFromDb = prev
	params.SetEvalErr(enginerr.NewErrEvaluationFailed("failed"))
	result = engine.DoActions(t.Context(), nil, params)
	require.ErrorIs(t, result.RemediateErr, enginerr.ErrActionPending)
	require.Equal(t, prev.RemMetadata, result.RemediateMeta)
	require.NoError(t, result.AlertErr)
	require.Equal(t, prev.AlertMetadata, result.AlertMeta)

	// A failed attempt still in its retry cooloff keeps its original error.
	prev.RemStatus = db.RemediationStatusTypesError
	prev.RemLastUpdated = time.Now()
	prev.RemDetails = "earlier failure"
	result = engine.DoActions(t.Context(), nil, params)
	require.EqualError(t, result.RemediateErr, prev.RemDetails)
	require.Equal(t, prev.RemLastUpdated, result.RemediateLastUpdated)

	// Turning the actions off fails without losing references to the earlier work.
	params.SetEvalErr(nil)
	result = engine.DoActions(t.Context(), nil, params)
	require.ErrorIs(t, result.RemediateErr, enginerr.ErrActionUnsupported)
	require.ErrorIs(t, result.AlertErr, enginerr.ErrActionUnsupported)
	require.Equal(t, prev.RemMetadata, result.RemediateMeta)
	require.Equal(t, prev.AlertMetadata, result.AlertMeta)

	// An unsupported remediation must not prevent a working alert from running.
	working := &fakeAction{setting: models.ActionOptOn}
	engine.actions[alert.ActionType] = working
	params.EvalStatusFromDb = nil
	params.SetEvalErr(enginerr.NewErrEvaluationFailed("failed"))
	result = engine.DoActions(t.Context(), nil, params)
	require.ErrorContains(t, result.RemediateErr, "rest requires a REST provider")
	require.Equal(t, engif.ActionCmdOn, working.gotCmd)
	require.NoError(t, result.AlertErr)
}

func TestUnsupportedProviderDoesNotMaskMissingConfig(t *testing.T) {
	t.Parallel()

	rt := &minderv1.RuleType{Def: &minderv1.RuleType_Definition{
		Remediate: &minderv1.RuleType_Definition_Remediate{Type: rest.RemediateType},
	}}
	provider := mockprovifv1.NewMockGit(gomock.NewController(t))
	config := &models.ActionConfiguration{Remediate: models.ActionOptOn}
	engine, err := NewRuleActions(t.Context(), rt, provider, config)
	require.ErrorContains(t, err, "missing rest configuration")
	require.Nil(t, engine)
}

type fakeReviewState struct {
	reviews   []*github.PullRequestReview
	nextID    int64
	listCalls int
}

func (s *fakeReviewState) activeCount() int {
	count := 0
	for _, r := range s.reviews {
		if r.GetState() != "DISMISSED" {
			count++
		}
	}
	return count
}

func newStatefulReviewPublisher(
	t *testing.T,
	ctrl *gomock.Controller,
) (*mockprovifv1.MockReviewPublisher, *fakeReviewState) {
	t.Helper()

	// minderUserID is the GitHub user that Minder posts its reviews as
	minderUserID := int64(42)
	state := &fakeReviewState{nextID: 456}
	provider := mockprovifv1.NewMockReviewPublisher(ctrl)

	provider.EXPECT().GetUserId(gomock.Any()).Return(minderUserID, nil).AnyTimes()
	provider.EXPECT().
		ListReviews(gomock.Any(), "org", "repo", 7, nil).
		DoAndReturn(func(context.Context, string, string, int, *github.ListOptions) ([]*github.PullRequestReview, error) {
			state.listCalls++
			out := make([]*github.PullRequestReview, len(state.reviews))
			copy(out, state.reviews)
			return out, nil
		}).AnyTimes()
	provider.EXPECT().
		CreateReview(gomock.Any(), "org", "repo", 7, gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, _ int, req *github.PullRequestReviewRequest) (*github.PullRequestReview, error) {
			r := &github.PullRequestReview{
				ID:    github.Int64(state.nextID),
				Body:  github.String(req.GetBody()),
				State: github.String("COMMENTED"),
				User:  &github.User{ID: github.Int64(minderUserID)},
			}
			state.nextID++
			state.reviews = append(state.reviews, r)
			return r, nil
		}).AnyTimes()
	provider.EXPECT().
		UpdateReview(gomock.Any(), "org", "repo", 7, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, _ int, reviewID int64, body string) (*github.PullRequestReview, error) {
			for _, r := range state.reviews {
				if r.GetID() == reviewID {
					r.Body = github.String(body)
					return r, nil
				}
			}
			return nil, enginerr.ErrNotFound
		}).AnyTimes()
	provider.EXPECT().
		DismissReview(gomock.Any(), "org", "repo", 7, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, _ int, reviewID int64, _ *github.PullRequestReviewDismissalRequest) (*github.PullRequestReview, error) {
			for _, r := range state.reviews {
				if r.GetID() == reviewID {
					r.State = github.String("DISMISSED")
					return r, nil
				}
			}
			return nil, enginerr.ErrNotFound
		}).AnyTimes()

	return provider, state
}

func TestPullRequestCommentRemediationLifecycle(t *testing.T) {
	t.Parallel()

	prCommentCfg := &minderv1.RuleType_Definition_Alert_AlertTypePRComment{
		ReviewMessage: "please fix this",
	}

	tests := []struct {
		name             string
		alertOn          bool
		wantFailingAlert db.AlertStatusTypes
		wantPassingAlert db.AlertStatusTypes
	}{
		{
			name:             "remediation only with alerts off",
			alertOn:          false,
			wantFailingAlert: db.AlertStatusTypesSkipped,
			wantPassingAlert: db.AlertStatusTypesSkipped,
		},
		{
			name:             "remediation and alert both using pull_request_comment",
			alertOn:          true,
			wantFailingAlert: db.AlertStatusTypesOn,
			wantPassingAlert: db.AlertStatusTypesOff,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			provider, state := newStatefulReviewPublisher(t, ctrl)

			rtDef := &minderv1.RuleType_Definition{
				Remediate: &minderv1.RuleType_Definition_Remediate{
					Type:               pull_request_comment.AlertType,
					PullRequestComment: prCommentCfg,
				},
			}
			alertOpt := models.ActionOptOff
			if tt.alertOn {
				rtDef.Alert = &minderv1.RuleType_Definition_Alert{
					Type:               pull_request_comment.AlertType,
					PullRequestComment: prCommentCfg,
				}
				alertOpt = models.ActionOptOn
			}

			engine, err := NewRuleActions(
				t.Context(),
				&minderv1.RuleType{Def: rtDef},
				provider,
				&models.ActionConfiguration{Remediate: models.ActionOptOn, Alert: alertOpt},
			)
			require.NoError(t, err)

			pr := &pbinternal.PullRequest{RepoOwner: "org", RepoName: "repo", Number: 7}
			params := &engif.EvalStatusParams{
				Rule: &models.RuleInstance{Name: "test-rule"},
			}

			// Run several failing evaluations: remediation stays pending, alert stays on (when enabled),
			// and exactly one active review remains throughout.
			var savedRemMeta json.RawMessage
			for i := range 3 {
				params.SetEvalErr(enginerr.NewErrEvaluationFailed("violation"))
				res := engine.DoActions(t.Context(), pr, params)

				require.ErrorIs(t, res.RemediateErr, enginerr.ErrActionPending)
				require.Equal(t, db.RemediationStatusTypesPending, dbadapter.ErrorAsRemediationStatus(res.RemediateErr))
				require.Equal(t, tt.wantFailingAlert, dbadapter.ErrorAsAlertStatus(res.AlertErr))
				require.Equal(t, 1, state.activeCount(), "expected one active review after failing eval %d", i+1)

				if i == 0 {
					savedRemMeta = res.RemediateMeta
					require.NotEmpty(t, savedRemMeta)
				} else {
					require.Equal(t, savedRemMeta, res.RemediateMeta)
				}

				params.EvalStatusFromDb = &db.ListRuleEvaluationsByProfileIdRow{
					RemStatus:     dbadapter.ErrorAsRemediationStatus(res.RemediateErr),
					RemMetadata:   res.RemediateMeta,
					AlertStatus:   dbadapter.ErrorAsAlertStatus(res.AlertErr),
					AlertMetadata: res.AlertMeta,
				}
			}

			// Once the PR passes, the active review is dismissed and remediation settles in skipped.
			params.SetEvalErr(nil)
			res := engine.DoActions(t.Context(), pr, params)
			require.ErrorIs(t, res.RemediateErr, enginerr.ErrActionSkipped)
			require.Equal(t, db.RemediationStatusTypesSkipped, dbadapter.ErrorAsRemediationStatus(res.RemediateErr))
			require.Equal(t, tt.wantPassingAlert, dbadapter.ErrorAsAlertStatus(res.AlertErr))
			require.Zero(t, state.activeCount(), "review should be dismissed once the PR passes")

			// A subsequent passing evaluation settles in DoNothing with no extra ListReviews calls.
			listCallsAfterDismiss := state.listCalls
			params.EvalStatusFromDb = &db.ListRuleEvaluationsByProfileIdRow{
				RemStatus:     dbadapter.ErrorAsRemediationStatus(res.RemediateErr),
				RemMetadata:   res.RemediateMeta,
				AlertStatus:   dbadapter.ErrorAsAlertStatus(res.AlertErr),
				AlertMetadata: res.AlertMeta,
			}
			res = engine.DoActions(t.Context(), pr, params)
			require.ErrorIs(t, res.RemediateErr, enginerr.ErrActionSkipped)
			require.Equal(t, db.RemediationStatusTypesSkipped, dbadapter.ErrorAsRemediationStatus(res.RemediateErr))
			require.Equal(t, tt.wantPassingAlert, dbadapter.ErrorAsAlertStatus(res.AlertErr))
			require.Equal(t, listCallsAfterDismiss, state.listCalls)
		})
	}
}

func TestIsSkippable(t *testing.T) {
	t.Parallel()

	evalFailed := enginerr.NewErrEvaluationFailed("rule failed")

	tests := []struct {
		name string
		// registered is false when the engine has no action of the requested type
		registered bool
		setting    models.ActionOpt
		evalErr    error
		want       bool
	}{
		{
			name:       "action that is not registered is skipped",
			registered: false,
			evalErr:    evalFailed,
			want:       true,
		},
		{
			name:       "action turned off is skipped even when the rule fails",
			registered: true,
			setting:    models.ActionOptOff,
			evalErr:    evalFailed,
			want:       true,
		},
		{
			name:       "action with an unknown setting is skipped",
			registered: true,
			setting:    models.ActionOptUnknown,
			evalErr:    evalFailed,
			want:       true,
		},
		{
			name:       "action turned on runs when the rule fails",
			registered: true,
			setting:    models.ActionOptOn,
			evalErr:    evalFailed,
			want:       false,
		},
		{
			name:       "action turned on runs when the rule passes so it can be turned off",
			registered: true,
			setting:    models.ActionOptOn,
			evalErr:    nil,
			want:       false,
		},
		{
			name:       "dry-run action runs when the rule fails",
			registered: true,
			setting:    models.ActionOptDryRun,
			evalErr:    evalFailed,
			want:       false,
		},
		{
			name:       "action runs when the evaluation errored",
			registered: true,
			setting:    models.ActionOptOn,
			evalErr:    errors.New("ingest failed"),
			want:       false,
		},
		{
			name:       "action is skipped when the evaluation was skipped",
			registered: true,
			setting:    models.ActionOptOn,
			evalErr:    interfaces.ErrEvaluationSkipped,
			want:       true,
		},
		{
			name:       "action is skipped when a wrapped evaluation skip is returned",
			registered: true,
			setting:    models.ActionOptOn,
			evalErr:    fmt.Errorf("rule not applicable: %w", interfaces.ErrEvaluationSkipped),
			want:       true,
		},
		{
			name:       "dry-run action is skipped when the evaluation was skipped silently",
			registered: true,
			setting:    models.ActionOptDryRun,
			evalErr:    enginerr.ErrEvaluationSkipSilently,
			want:       true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			engine := &RuleActionsEngine{actions: map[engif.ActionType]engif.Action{}}
			if tt.registered {
				engine.actions[alert.ActionType] = &fakeAction{setting: tt.setting}
			}

			require.Equal(t, tt.want, engine.isSkippable(context.Background(), alert.ActionType, tt.evalErr))
		})
	}
}

func TestProcessAction(t *testing.T) {
	t.Parallel()

	storedMetadata := json.RawMessage(`{"ghsa_id":"GHSA-xxxx-yyyy-zzzz"}`)

	tests := []struct {
		name string
		// registered is false when the engine has no action of the requested type
		registered bool
		action     *fakeAction
		cmd        engif.ActionCmd
		metadata   *json.RawMessage
		wantMeta   json.RawMessage
		wantErrIs  error
	}{
		{
			name:       "command and metadata are passed through to the action",
			registered: true,
			action:     &fakeAction{meta: json.RawMessage(`{"ghsa_id":"GHSA-new"}`)},
			cmd:        engif.ActionCmdOn,
			metadata:   &storedMetadata,
			wantMeta:   json.RawMessage(`{"ghsa_id":"GHSA-new"}`),
		},
		{
			name:       "action error is returned unchanged",
			registered: true,
			action:     &fakeAction{err: fmt.Errorf("closed: %w", enginerr.ErrActionTurnedOff)},
			cmd:        engif.ActionCmdOff,
			metadata:   &storedMetadata,
			wantErrIs:  enginerr.ErrActionTurnedOff,
		},
		{
			name:       "panicking action is reported as an internal error",
			registered: true,
			action:     &fakeAction{panicValue: "boom"},
			cmd:        engif.ActionCmdOn,
			metadata:   &storedMetadata,
			wantErrIs:  enginerr.ErrInternal,
		},
		{
			name:       "action type that is not registered is reported as an internal error",
			registered: false,
			cmd:        engif.ActionCmdOn,
			wantErrIs:  enginerr.ErrInternal,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			engine := &RuleActionsEngine{actions: map[engif.ActionType]engif.Action{}}
			if tt.registered {
				engine.actions[alert.ActionType] = tt.action
			}

			meta, err := engine.processAction(
				context.Background(), alert.ActionType, tt.cmd, &minderv1.Repository{}, nil, tt.metadata)
			if tt.wantErrIs != nil {
				require.ErrorIs(t, err, tt.wantErrIs)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tt.wantMeta, meta)

			if tt.registered {
				require.True(t, tt.action.called)
				require.Equal(t, tt.cmd, tt.action.gotCmd)
				require.Same(t, tt.metadata, tt.action.gotMetadata)
			}
		})
	}
}
