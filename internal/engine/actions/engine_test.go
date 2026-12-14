// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/engine/actions/alert"
	alertnoop "github.com/mindersec/minder/internal/engine/actions/alert/noop"
	"github.com/mindersec/minder/internal/engine/actions/alert/pull_request_comment"
	"github.com/mindersec/minder/internal/engine/actions/alert/security_advisory"
	"github.com/mindersec/minder/internal/engine/actions/remediate"
	remnoop "github.com/mindersec/minder/internal/engine/actions/remediate/noop"
	"github.com/mindersec/minder/internal/engine/actions/remediate/pull_request"
	"github.com/mindersec/minder/internal/engine/actions/remediate/rest"
	engif "github.com/mindersec/minder/internal/engine/interfaces"
	"github.com/mindersec/minder/internal/providers/credentials"
	"github.com/mindersec/minder/internal/providers/testproviders"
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

	tests := []struct {
		name      string
		remediate *minderv1.RuleType_Definition_Remediate
		alert     *minderv1.RuleType_Definition_Alert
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
			remediate:       &minderv1.RuleType_Definition_Remediate{Type: "carrier_pigeon"},
			alert:           securityAdvisory,
			wantErrContains: "cannot create rule remediator: unknown remediation type: carrier_pigeon",
		},
		{
			name:            "alert that cannot be built fails the engine",
			remediate:       restRemediation,
			alert:           &minderv1.RuleType_Definition_Alert{Type: "carrier_pigeon"},
			wantErrContains: "cannot create rule alerter: unknown alert type: carrier_pigeon",
		},
		{
			name:                "rule type without remediation or alert registers two noop actions",
			wantRemediator:      &remnoop.Remediator{},
			wantRemediatorState: models.ActionOptOff,
			wantAlert:           &alertnoop.Alert{},
			wantAlertState:      models.ActionOptOff,
		},
		{
			name:                "rule type with remediation and alert registers both with their settings",
			remediate:           restRemediation,
			alert:               securityAdvisory,
			wantRemediator:      &rest.Remediator{},
			wantRemediatorState: models.ActionOptOn,
			wantAlert:           &security_advisory.Alert{},
			wantAlertState:      models.ActionOptDryRun,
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
			actionConfig := &models.ActionConfiguration{
				Remediate: models.ActionOptOn,
				Alert:     models.ActionOptDryRun,
			}

			engine, err := NewRuleActions(context.Background(), ruleType, provider, actionConfig)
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

func TestRuleActionsEngineUnsupportedProvider(t *testing.T) {
	t.Parallel()

	evalFailed := enginerr.NewErrEvaluationFailed("rule failed")
	ruleType := &minderv1.RuleType{
		Name:                "dependabot_configured",
		ShortFailureMessage: "Dependabot is not configured",
		Def: &minderv1.RuleType_Definition{
			Remediate: &minderv1.RuleType_Definition_Remediate{
				Type: pull_request.RemediateType,
				PullRequest: &minderv1.RuleType_Definition_Remediate_PullRequestRemediation{
					Title: "Add dependabot", Body: "Adds dependabot config",
				},
			},
			Alert: &minderv1.RuleType_Definition_Alert{
				Type: security_advisory.AlertType,
				SecurityAdvisory: &minderv1.RuleType_Definition_Alert_AlertTypeSA{
					Severity: minderv1.Severity_VALUE_HIGH.String(),
				},
			},
		},
	}

	gitOnly := testproviders.NewGitProvider(credentials.NewEmptyCredential())
	prMeta := json.RawMessage(`{"pr_number":42}`)
	alertMeta := json.RawMessage(`{"ghsa_id":"GHSA-xxxx-yyyy-zzzz"}`)

	tests := []struct {
		name          string
		opt           models.ActionOpt
		evalErr       error
		prev          *db.ListRuleEvaluationsByProfileIdRow
		wantRemErr    error
		wantAlertErr  error
		wantFatal     bool
		wantRemMeta   json.RawMessage
		wantAlertMeta json.RawMessage
	}{
		{
			name:         "actions off skip without error when rule fails",
			opt:          models.ActionOptOff,
			evalErr:      evalFailed,
			wantRemErr:   enginerr.ErrActionSkipped,
			wantAlertErr: enginerr.ErrActionSkipped,
		},
		{
			name:         "actions on do not error when rule passes with no active state",
			opt:          models.ActionOptOn,
			wantRemErr:   enginerr.ErrActionSkipped,
			wantAlertErr: enginerr.ErrActionTurnedOff,
		},
		{
			name:         "actions on fail with provider reason when rule fails",
			opt:          models.ActionOptOn,
			evalErr:      evalFailed,
			wantRemErr:   enginerr.ErrActionFailed,
			wantAlertErr: enginerr.ErrActionFailed,
			wantFatal:    true,
		},
		{
			name:         "dry-run fails with provider reason when rule fails",
			opt:          models.ActionOptDryRun,
			evalErr:      evalFailed,
			wantRemErr:   enginerr.ErrActionFailed,
			wantAlertErr: enginerr.ErrActionFailed,
			wantFatal:    true,
		},
		{
			name:         "repeated failure preserves failure state without flapping",
			opt:          models.ActionOptOn,
			evalErr:      evalFailed,
			prev:         &db.ListRuleEvaluationsByProfileIdRow{RemStatus: db.RemediationStatusTypesFailure, AlertStatus: db.AlertStatusTypesError},
			wantRemErr:   enginerr.ErrActionFailed,
			wantAlertErr: enginerr.ErrActionFailed,
			wantFatal:    true,
		},
		{
			name:         "passing rule clears prior failed actions when nothing was active",
			opt:          models.ActionOptOn,
			prev:         &db.ListRuleEvaluationsByProfileIdRow{RemStatus: db.RemediationStatusTypesFailure, AlertStatus: db.AlertStatusTypesError},
			wantRemErr:   enginerr.ErrActionSkipped,
			wantAlertErr: enginerr.ErrActionTurnedOff,
		},
		{
			name: "passing rule errors and keeps metadata when closing previously active actions",
			opt:  models.ActionOptOn,
			prev: &db.ListRuleEvaluationsByProfileIdRow{
				RemStatus: db.RemediationStatusTypesPending, RemMetadata: prMeta,
				AlertStatus: db.AlertStatusTypesOn, AlertMetadata: alertMeta,
			},
			wantRemErr:    enginerr.ErrActionFailed,
			wantAlertErr:  enginerr.ErrActionFailed,
			wantFatal:     true,
			wantRemMeta:   prMeta,
			wantAlertMeta: alertMeta,
		},
		{
			name:         "partial db row with empty alert status skips cleanly",
			opt:          models.ActionOptOn,
			prev:         &db.ListRuleEvaluationsByProfileIdRow{RemStatus: db.RemediationStatusTypesSkipped},
			wantRemErr:   enginerr.ErrActionSkipped,
			wantAlertErr: enginerr.ErrActionTurnedOff,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg := &models.ActionConfiguration{Remediate: tt.opt, Alert: tt.opt}
			engine, err := NewRuleActions(context.Background(), ruleType, gitOnly, cfg)
			require.NoError(t, err)
			require.Equal(t, pull_request.RemediateType, engine.actions[remediate.ActionType].Type())
			require.Equal(t, security_advisory.AlertType, engine.actions[alert.ActionType].Type())

			params := &engif.EvalStatusParams{EvalStatusFromDb: tt.prev}
			params.SetEvalErr(tt.evalErr)
			res := engine.DoActions(context.Background(), &minderv1.Repository{}, params)

			require.ErrorIs(t, res.RemediateErr, tt.wantRemErr)
			require.ErrorIs(t, res.AlertErr, tt.wantAlertErr)
			if tt.wantFatal {
				for _, actionErr := range []error{res.RemediateErr, res.AlertErr} {
					require.ErrorIs(t, actionErr, engif.ErrActionUnsupportedByProvider)
					require.ErrorContains(t, actionErr, "provider is not a GitHub provider")
					require.True(t, enginerr.IsActionFatalError(actionErr))
				}
			}
			if tt.wantRemMeta != nil {
				require.Equal(t, tt.wantRemMeta, res.RemediateMeta)
			}
			if tt.wantAlertMeta != nil {
				require.Equal(t, tt.wantAlertMeta, res.AlertMeta)
			}
		})
	}
}

func TestRuleActionsEngineMixedSupportedAndUnsupported(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	ruleType := &minderv1.RuleType{
		Name: "mixed_rule",
		Def: &minderv1.RuleType_Definition{
			Remediate: &minderv1.RuleType_Definition_Remediate{
				Type:        pull_request.RemediateType,
				PullRequest: &minderv1.RuleType_Definition_Remediate_PullRequestRemediation{Title: "Fix", Body: "Fix"},
			},
			Alert: &minderv1.RuleType_Definition_Alert{
				Type:               pull_request_comment.AlertType,
				PullRequestComment: &minderv1.RuleType_Definition_Alert_AlertTypePRComment{ReviewMessage: "Fix"},
			},
		},
	}

	cfg := &models.ActionConfiguration{Remediate: models.ActionOptOn, Alert: models.ActionOptOn}
	engine, err := NewRuleActions(context.Background(), ruleType, mockprovifv1.NewMockReviewPublisher(ctrl), cfg)
	require.NoError(t, err)
	require.IsType(t, &unsupportedAction{}, engine.actions[remediate.ActionType])
	require.IsType(t, &pull_request_comment.Alert{}, engine.actions[alert.ActionType])

	healthyAlert := &fakeAction{setting: models.ActionOptOn, meta: json.RawMessage(`{"review_id":"1"}`)}
	engine.actions[alert.ActionType] = healthyAlert

	params := &engif.EvalStatusParams{}
	params.SetEvalErr(enginerr.NewErrEvaluationFailed("rule failed"))
	res := engine.DoActions(context.Background(), &minderv1.Repository{}, params)

	require.ErrorIs(t, res.RemediateErr, enginerr.ErrActionFailed)
	require.ErrorIs(t, res.RemediateErr, engif.ErrActionUnsupportedByProvider)
	require.NoError(t, res.AlertErr)
	require.True(t, healthyAlert.called)
	require.Equal(t, engif.ActionCmdOn, healthyAlert.gotCmd)
}
