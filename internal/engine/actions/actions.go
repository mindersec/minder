// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package actions provide necessary interfaces and implementations for
// processing actions, such as remediation and alerts.
package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime/debug"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
	"google.golang.org/protobuf/reflect/protoreflect"

	dbadapter "github.com/mindersec/minder/internal/adapters/db"
	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/engine/actions/alert"
	"github.com/mindersec/minder/internal/engine/actions/remediate"
	"github.com/mindersec/minder/internal/engine/actions/remediate/pull_request"
	engif "github.com/mindersec/minder/internal/engine/interfaces"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	enginerr "github.com/mindersec/minder/pkg/engine/errors"
	"github.com/mindersec/minder/pkg/engine/v1/interfaces"
	"github.com/mindersec/minder/pkg/profiles/models"
	provinfv1 "github.com/mindersec/minder/pkg/providers/v1"
)

const remediationRetryCooloff = 5 * time.Minute

var (
	remediationCooloffHits metric.Int64Counter
	actionMetricsInit      sync.Once
)

// RuleActionsEngine is the engine responsible for processing all actions i.e., remediation and alerts
type RuleActionsEngine struct {
	actions map[engif.ActionType]engif.Action
}

// NewRuleActions creates a new rule actions engine
func NewRuleActions(
	ctx context.Context,
	ruletype *minderv1.RuleType,
	provider provinfv1.Provider,
	actionConfig *models.ActionConfiguration,
) (*RuleActionsEngine, error) {
	actionMetricsInit.Do(func() {
		var err error
		remediationCooloffHits, err = otel.Meter("minder").Int64Counter(
			"actions.remediation_cooloff_hits",
			metric.WithDescription("Number of remediation retries skipped during the cooloff period"),
			metric.WithUnit("count"),
		)
		if err != nil {
			zerolog.Ctx(context.Background()).Warn().Err(err).Msg("Creating counter for remediation cooloff hits failed")
		}
	})

	// Create the remediation engine
	remEngine, err := remediate.NewRuleRemediator(ruletype, provider, actionConfig.Remediate)
	if errors.Is(err, engif.ErrActionUnsupportedByProvider) {
		remEngine = &unsupportedAction{
			class:   remediate.ActionType,
			subtype: ruletype.GetDef().GetRemediate().GetType(),
			setting: actionConfig.Remediate,
			reason:  err,
		}
	} else if err != nil {
		return nil, fmt.Errorf("cannot create rule remediator: %w", err)
	}

	// Create the alert engine
	alertEngine, err := alert.NewRuleAlert(ctx, ruletype, provider, actionConfig.Alert)
	if errors.Is(err, engif.ErrActionUnsupportedByProvider) {
		alertEngine = &unsupportedAction{
			class:   alert.ActionType,
			subtype: ruletype.GetDef().GetAlert().GetType(),
			setting: actionConfig.Alert,
			reason:  err,
		}
	} else if err != nil {
		return nil, fmt.Errorf("cannot create rule alerter: %w", err)
	}

	return &RuleActionsEngine{
		actions: map[engif.ActionType]engif.Action{
			remEngine.Class():   remEngine,
			alertEngine.Class(): alertEngine,
		},
	}, nil
}

// DoActions processes all actions i.e., remediation and alerts
func (rae *RuleActionsEngine) DoActions(
	ctx context.Context,
	ent protoreflect.ProtoMessage,
	params engif.ActionsParams,
) enginerr.ActionsError {
	// Get logger
	logger := zerolog.Ctx(ctx)

	// Default to skipping all actions
	result := getDefaultResult(ctx)
	skipRemediate := true
	skipAlert := true

	// Verify the remediate action engine is available and get its status - on/off/dry-run
	remediateEngine, ok := rae.actions[remediate.ActionType]
	if !ok {
		logger.Error().Str("action_type", string(remediate.ActionType)).Msg("not found")
		result.RemediateErr = fmt.Errorf("%s:%w", remediate.ActionType, enginerr.ErrActionNotAvailable)
	} else {
		skipRemediate = rae.isSkippable(ctx, remediate.ActionType, params.GetEvalErr())
	}

	// Verify the alert action engine is available and get its status - on/off/dry-run
	_, ok = rae.actions[alert.ActionType]
	if !ok {
		logger.Error().Str("action_type", string(alert.ActionType)).Msg("not found")
		result.AlertErr = fmt.Errorf("%s:%w", alert.ActionType, enginerr.ErrActionNotAvailable)
	} else {
		skipAlert = rae.isSkippable(ctx, alert.ActionType, params.GetEvalErr())
	}

	var prev *previousEval

	if row := params.GetEvalStatusFromDb(); row != nil {
		prev = &previousEval{
			RemediationStatus:      RemediationStatus(row.RemStatus),
			RemediationLastUpdated: row.RemLastUpdated,
			AlertStatus:            AlertStatus(row.AlertStatus),
			RemediationMeta:        row.RemMetadata,
			AlertMeta:              row.AlertMetadata,
		}
	}
	status := mapEvalStatus(params.GetEvalErr())

	// Try remediating
	if !skipRemediate {
		// Decide if we should remediate
		cmd, cooloffHit := shouldRemediate(prev, status, time.Now())
		if cooloffHit && remediationCooloffHits != nil {
			remediationCooloffHits.Add(ctx, 1)
		}
		// Run remediation
		result.RemediateMeta, result.RemediateErr = rae.processAction(ctx, remediate.ActionType, cmd, ent, params,
			getRemediationMeta(prev))
	}

	// Try alerting
	if !skipAlert {
		// Decide if we should alert
		cmd := shouldAlert(prev, status, result.RemediateErr, remediateEngine.Type())
		// Run alerting
		result.AlertMeta, result.AlertErr = rae.processAction(ctx, alert.ActionType, cmd, ent, params,
			getAlertMeta(prev))
	}
	return result
}

// processAction runs the action engine for the given action type, and also sanity checks the result of the action
func (rae *RuleActionsEngine) processAction(
	ctx context.Context,
	actionType engif.ActionType,
	cmd engif.ActionCmd,
	ent protoreflect.ProtoMessage,
	params engif.ActionsParams,
	metadata *json.RawMessage,
) (jmsg json.RawMessage, finalErr error) {
	defer func() {
		if r := recover(); r != nil {
			zerolog.Ctx(ctx).Error().Interface("recovered", r).
				Bytes("stack", debug.Stack()).
				Msg("panic in action execution")
			finalErr = enginerr.ErrInternal
		}
	}()
	zerolog.Ctx(ctx).Debug().Str("action", string(actionType)).Str("cmd", string(cmd)).Msg("invoking action")
	// Get action engine
	action := rae.actions[actionType]
	// Return the result of the action
	return action.Do(ctx, cmd, ent, params, metadata)
}

// shouldRemediate returns the action command for remediation taking into account previous evaluations
func shouldRemediate(prevEval *previousEval, evalStatus EvalStatus, now time.Time) (engif.ActionCmd, bool) {
	// Get previous Remediation status
	prevRemediation := RemediationStatusSkipped
	if prevEval != nil {
		prevRemediation = prevEval.RemediationStatus
	}

	// Start evaluation scenarios

	// Case 1 - Do not try to be smart about it by doing nothing if the evaluation status has not changed

	// Proceed with use cases where the evaluation changed
	switch evalStatus {
	case EvalStatusError, EvalStatusSuccess:
		// Case 2 - Evaluation changed from something else to ERROR -> Remediation should be OFF
		// Case 3 - Evaluation changed from something else to PASSING -> Remediation should be OFF
		// The Remediation should be OFF (if it wasn't already)
		if RemediationStatusSkipped != prevRemediation {
			return engif.ActionCmdOff, false
		}
		// We should do nothing if remediation was already skipped
		return engif.ActionCmdDoNothing, false
	case EvalStatusFailure:
		// Case 4 - Evaluation has changed from something else to FAILED -> Remediation should be ON
		if RemediationStatusSkipped == prevRemediation {
			return engif.ActionCmdOn, false
		}
		// Retry failed remediations after a cooloff so immediate re-evaluations cannot busy-loop.
		if RemediationStatusError == prevRemediation {
			if now.Before(prevEval.RemediationLastUpdated.Add(remediationRetryCooloff)) {
				return engif.ActionCmdDoNothing, true
			}
			return engif.ActionCmdOn, false
		}
		// Do nothing while remediation is pending or after it has completed.
		return engif.ActionCmdDoNothing, false
	case EvalStatusSkipped:
	case EvalStatusPending:
		return engif.ActionCmdDoNothing, false
	}

	// Default to do nothing
	return engif.ActionCmdDoNothing, false
}

// shouldAlert returns the action command for alerting taking into account previous evaluations
func shouldAlert(
	prevEval *previousEval,
	evalStatus EvalStatus,
	remErr error,
	remType string,
) engif.ActionCmd {
	// Get previous Alert status
	prevAlert := AlertStatusSkipped
	if prevEval != nil {
		prevAlert = prevEval.AlertStatus
	}

	// Start evaluation scenarios

	// Case 1 - Successful remediation of a type that is not PR is considered instant.
	if remType != pull_request.RemediateType && remErr == nil {
		// If this is the case either skip alerting or turn it off if it was on
		if prevAlert != AlertStatusOff {
			return engif.ActionCmdOff
		}
		return engif.ActionCmdDoNothing
	}

	// Case 2 - Do not try to be smart about it by doing nothing if the evaluation status has not changed

	// Proceed with use cases where the evaluation changed
	switch evalStatus {
	case EvalStatusError, EvalStatusFailure:
		// Case 3 - Evaluation changed from something else to ERROR -> Alert should be ON
		// Case 4 - Evaluation has changed from something else to FAILED -> Alert should be ON
		// The Alert should be on (if it wasn't already)
		if AlertStatusOn != prevAlert {
			return engif.ActionCmdOn
		}
		// We should do nothing if alert was already turned on
		return engif.ActionCmdDoNothing
	case EvalStatusSuccess:
		// Case 5 - Evaluation changed from something else to PASSING -> Alert should be OFF
		// The Alert should be turned OFF (if it wasn't already)
		if AlertStatusOff != prevAlert {
			return engif.ActionCmdOff
		}
		// We should do nothing if the Alert is already OFF
		return engif.ActionCmdDoNothing
	case EvalStatusSkipped:
	case EvalStatusPending:
		return engif.ActionCmdDoNothing
	}

	// Default to do nothing
	return engif.ActionCmdDoNothing
}

// isSkippable returns true if the action should be skipped
func (rae *RuleActionsEngine) isSkippable(ctx context.Context, actionType engif.ActionType, evalErr error) bool {
	var skipAction bool

	logger := zerolog.Ctx(ctx).Info().
		Str("eval_status", string(mapEvalStatus(evalErr))).
		Str("action", string(actionType))

	// Get the profile option set for this action type
	action, ok := rae.actions[actionType]
	if !ok {
		// If the action is not found, definitely skip it
		logger.Msg("action type not found, skipping")
		return true
	}
	// Check the action option
	switch action.GetOnOffState() {
	case models.ActionOptOff:
		// Action is off, skip
		logger.Msg("action is off, skipping")
		return true
	case models.ActionOptUnknown:
		// Action is unknown, skip
		logger.Msg("unknown action option, skipping")
		return true
	case models.ActionOptDryRun, models.ActionOptOn:
		// Action is on or dry-run, do not skip yet. Check the evaluation error
		skipAction =
			// rule evaluation was skipped, skip action too
			errors.Is(evalErr, interfaces.ErrEvaluationSkipped) ||
				// rule evaluation was skipped silently, skip action
				errors.Is(evalErr, enginerr.ErrEvaluationSkipSilently)
	}
	logger.Bool("skip_action", skipAction).Msg("action skip decision")
	// Everything else, do not skip
	return skipAction
}

// getRemediationMeta returns the json.RawMessage from the previous evaluation, empty if not valid
func getRemediationMeta(prevEval *previousEval) *json.RawMessage {
	if prevEval != nil {
		return &prevEval.RemediationMeta
	}
	return nil
}

// getAlertMeta returns the json.RawMessage from the previous evaluation, empty if not valid
func getAlertMeta(prevEval *previousEval) *json.RawMessage {
	if prevEval != nil {
		return &prevEval.AlertMeta
	}
	return nil
}

// getDefaultResult returns the default result for the action engine
func getDefaultResult(ctx context.Context) enginerr.ActionsError {
	// Get logger
	logger := zerolog.Ctx(ctx)

	// Even though meta is an empty json struct by default, there's no risk of overwriting
	// any existing meta entry since we don't upsert in case of conflict while skipping
	m, err := json.Marshal(&map[string]any{})
	if err != nil {
		logger.Error().Err(err).Msg("error marshaling empty json.RawMessage")
	}

	return enginerr.ActionsError{
		RemediateErr:  enginerr.ErrActionSkipped,
		AlertErr:      enginerr.ErrActionSkipped,
		RemediateMeta: m,
		AlertMeta:     m,
	}
}
func mapEvalStatus(err error) EvalStatus {
	if err == nil {
		return EvalStatusSuccess
	}

	if errors.Is(err, enginerr.ErrEvaluationSkipSilently) ||
		errors.Is(err, interfaces.ErrEvaluationSkipped) {
		return EvalStatusSkipped
	}

	if errors.Is(err, interfaces.ErrEvaluationFailed) {
		return EvalStatusFailure
	}

	return EvalStatusError
}

// unsupportedAction defers a provider capability mismatch until an enabled
// action actually needs to change state.
type unsupportedAction struct {
	class   engif.ActionType
	subtype string
	setting models.ActionOpt
	reason  error
}

func (a *unsupportedAction) Class() engif.ActionType { return a.class }
func (a *unsupportedAction) Type() string            { return a.subtype }
func (a *unsupportedAction) GetOnOffState() models.ActionOpt {
	return models.ActionOptOrDefault(a.setting, models.ActionOptOff)
}

func (a *unsupportedAction) Do(
	_ context.Context,
	cmd engif.ActionCmd,
	_ protoreflect.ProtoMessage,
	params engif.ActionsParams,
	_ *json.RawMessage,
) (json.RawMessage, error) {
	var prev *db.ListRuleEvaluationsByProfileIdRow
	if params != nil {
		prev = params.GetEvalStatusFromDb()
	}

	switch cmd {
	case engif.ActionCmdOn:
		return nil, a.fail()
	case engif.ActionCmdOff:
		return a.doOff(prev)
	case engif.ActionCmdDoNothing:
		return a.doNothing(prev)
	default:
		return nil, enginerr.ErrActionSkipped
	}
}

func (a *unsupportedAction) fail() error {
	return fmt.Errorf("%w: %w", enginerr.ErrActionFailed, a.reason)
}

func (a *unsupportedAction) doOff(prev *db.ListRuleEvaluationsByProfileIdRow) (json.RawMessage, error) {
	if a.class == alert.ActionType {
		if prev != nil && prev.AlertStatus == db.AlertStatusTypesOn {
			return prev.AlertMetadata, a.fail()
		}
		return nil, enginerr.ErrActionTurnedOff
	}
	if prev != nil && (prev.RemStatus == db.RemediationStatusTypesSuccess ||
		prev.RemStatus == db.RemediationStatusTypesPending) {
		return prev.RemMetadata, a.fail()
	}
	return nil, enginerr.ErrActionSkipped
}

func (a *unsupportedAction) doNothing(prev *db.ListRuleEvaluationsByProfileIdRow) (json.RawMessage, error) {
	if prev == nil {
		return nil, enginerr.ErrActionSkipped
	}
	if a.class == alert.ActionType {
		if prev.AlertStatus == "" {
			return nil, enginerr.ErrActionSkipped
		}
		if prev.AlertStatus == db.AlertStatusTypesError {
			return prev.AlertMetadata, a.fail()
		}
		return prev.AlertMetadata, dbadapter.AlertStatusAsError(prev)
	}
	if prev.RemStatus == "" {
		return nil, enginerr.ErrActionSkipped
	}
	if prev.RemStatus == db.RemediationStatusTypesFailure || prev.RemStatus == db.RemediationStatusTypesError {
		return prev.RemMetadata, a.fail()
	}
	return prev.RemMetadata, dbadapter.RemediationStatusAsError(prev)
}
