// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package security_advisory provides necessary interfaces and implementations for
// creating alerts of type security advisory.

package security_advisory

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/engine/interfaces"
	pbinternal "github.com/mindersec/minder/internal/proto"
	mockghclient "github.com/mindersec/minder/internal/providers/github/mock"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	enginerr "github.com/mindersec/minder/pkg/engine/errors"
	"github.com/mindersec/minder/pkg/profiles/models"
)

var TestActionTypeValid interfaces.ActionType = "alert-test"

func TestSecurityAdvisoryAlert(t *testing.T) {
	t.Parallel()

	saID := "123"

	tests := []struct {
		name             string
		actionType       interfaces.ActionType
		entity           protoreflect.ProtoMessage // defaults to an empty pull request
		mockSetup        func(*mockghclient.MockGitHub)
		expectedErr      error
		expectedMetadata json.RawMessage
	}{
		{
			name:       "create a security advisory",
			actionType: TestActionTypeValid,
			mockSetup: func(mockGitHub *mockghclient.MockGitHub) {
				mockGitHub.EXPECT().
					CreateSecurityAdvisory(gomock.Any(), gomock.Any(), gomock.Any(), pb.Severity_VALUE_HIGH.String(),
						gomock.Any(), gomock.Any(), gomock.Any()).
					Return(saID, nil)
			},
			expectedErr:      nil,
			expectedMetadata: json.RawMessage(fmt.Sprintf(`{"ghsa_id":"%s"}`, saID)),
		},
		{
			name:       "error from provider creating security advisory",
			actionType: TestActionTypeValid,
			mockSetup: func(mockGitHub *mockghclient.MockGitHub) {
				mockGitHub.EXPECT().
					CreateSecurityAdvisory(gomock.Any(), gomock.Any(), gomock.Any(), pb.Severity_VALUE_HIGH.String(),
						gomock.Any(), gomock.Any(), gomock.Any()).
					Return("", fmt.Errorf("failed to create security advisory"))
			},
			expectedErr:      enginerr.ErrActionFailed,
			expectedMetadata: json.RawMessage(nil),
		},
		{
			// No CreateSecurityAdvisory expectation: gomock fails the test if it is called.
			name:       "private repository on GitHub.com is not available",
			actionType: TestActionTypeValid,
			entity:     &pb.Repository{Owner: "test", Name: "sample", IsPrivate: true},
			mockSetup: func(mockGitHub *mockghclient.MockGitHub) {
				mockGitHub.EXPECT().GetBaseURL().Return("https://api.github.com/")
			},
			expectedErr:      enginerr.ErrActionNotAvailable,
			expectedMetadata: json.RawMessage(nil),
		},
		{
			name:       "404 for a public repository is still reported as a failure",
			actionType: TestActionTypeValid,
			entity:     &pb.Repository{Owner: "test", Name: "sample", IsPrivate: false},
			mockSetup: func(mockGitHub *mockghclient.MockGitHub) {
				mockGitHub.EXPECT().
					CreateSecurityAdvisory(gomock.Any(), "test", "sample", pb.Severity_VALUE_HIGH.String(),
						gomock.Any(), gomock.Any(), gomock.Any()).
					Return("", fmt.Errorf("404 Not Found"))
			},
			expectedErr:      enginerr.ErrActionFailed,
			expectedMetadata: json.RawMessage(nil),
		},
		{
			name:       "private repository on GitHub Enterprise Server still creates an advisory",
			actionType: TestActionTypeValid,
			entity:     &pb.Repository{Owner: "test", Name: "sample", IsPrivate: true},
			mockSetup: func(mockGitHub *mockghclient.MockGitHub) {
				mockGitHub.EXPECT().GetBaseURL().Return("https://ghe.example.com/api/v3/")
				mockGitHub.EXPECT().
					CreateSecurityAdvisory(gomock.Any(), "test", "sample", pb.Severity_VALUE_HIGH.String(),
						gomock.Any(), gomock.Any(), gomock.Any()).
					Return(saID, nil)
			},
			expectedErr:      nil,
			expectedMetadata: json.RawMessage(fmt.Sprintf(`{"ghsa_id":"%s"}`, saID)),
		},
	}

	for _, tt := range tests {

		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			t.Cleanup(func() {
				ctrl.Finish()
			})

			ruleType := pb.RuleType{
				Name:                "rule_type_1",
				ShortFailureMessage: "This is a failure message",
				Def: &pb.RuleType_Definition{
					Alert:     &pb.RuleType_Definition_Alert{},
					Remediate: &pb.RuleType_Definition_Remediate{},
				},
			}
			saCfg := pb.RuleType_Definition_Alert_AlertTypeSA{
				Severity: pb.Severity_VALUE_HIGH.String(),
			}

			mockClient := mockghclient.NewMockGitHub(ctrl)
			tt.mockSetup(mockClient)

			saAlert, err := NewSecurityAdvisoryAlert(
				tt.actionType, &ruleType, &saCfg, mockClient, models.ActionOptOn)
			require.NoError(t, err)
			require.NotNil(t, saAlert)

			evalParams := &interfaces.EvalStatusParams{
				EvalStatusFromDb: &db.ListRuleEvaluationsByProfileIdRow{},
				Profile:          &models.ProfileAggregate{},
				Rule:             &models.RuleInstance{},
			}

			entity := tt.entity
			if entity == nil {
				entity = &pbinternal.PullRequest{}
			}

			retMeta, err := saAlert.Do(
				context.Background(),
				interfaces.ActionCmdOn,
				entity,
				evalParams,
				nil,
			)
			require.ErrorIs(t, err, tt.expectedErr, "expected error")
			require.Equal(t, tt.expectedMetadata, retMeta)
		})
	}
}

func TestSecurityAdvisoryAlertClose(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name             string
		metadata         json.RawMessage
		closeErr         error
		expectedErr      error
		expectedMetadata json.RawMessage
	}{
		{
			name:             "close fails, GHSA_ID is kept for a retry",
			closeErr:         fmt.Errorf("%w: 502 Bad Gateway", enginerr.ErrServerError),
			expectedErr:      enginerr.ErrActionFailed,
			expectedMetadata: json.RawMessage(`{"ghsa_id":"GHSA-xxxx","close_attempts":1}`),
		},
		{
			name:             "close keeps failing, GHSA_ID is dropped after the last attempt",
			metadata:         json.RawMessage(`{"ghsa_id":"GHSA-xxxx","close_attempts":4}`),
			closeErr:         fmt.Errorf("%w: 502 Bad Gateway", enginerr.ErrServerError),
			expectedErr:      enginerr.ErrActionFailed,
			expectedMetadata: nil,
		},
		{
			name:             "close is rejected, GHSA_ID is dropped",
			closeErr:         fmt.Errorf("%w: 422 Unprocessable Entity", enginerr.ErrValidateOrSpammed),
			expectedErr:      enginerr.ErrActionFailed,
			expectedMetadata: nil,
		},
		{
			name:             "advisory no longer exists",
			closeErr:         fmt.Errorf("%w: 404 Not Found", enginerr.ErrNotFound),
			expectedErr:      enginerr.ErrActionTurnedOff,
			expectedMetadata: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			mockClient := mockghclient.NewMockGitHub(ctrl)
			mockClient.EXPECT().
				CloseSecurityAdvisory(gomock.Any(), gomock.Any(), gomock.Any(), "GHSA-xxxx").
				Return(tt.closeErr)

			ruleType := pb.RuleType{
				Name: "rule_type_1",
				Def: &pb.RuleType_Definition{
					Alert:     &pb.RuleType_Definition_Alert{},
					Remediate: &pb.RuleType_Definition_Remediate{},
				},
			}
			saCfg := pb.RuleType_Definition_Alert_AlertTypeSA{
				Severity: pb.Severity_VALUE_HIGH.String(),
			}
			saAlert, err := NewSecurityAdvisoryAlert(
				TestActionTypeValid, &ruleType, &saCfg, mockClient, models.ActionOptOn)
			require.NoError(t, err)

			evalParams := &interfaces.EvalStatusParams{
				EvalStatusFromDb: &db.ListRuleEvaluationsByProfileIdRow{},
				Profile:          &models.ProfileAggregate{},
				Rule:             &models.RuleInstance{},
			}
			meta := json.RawMessage(`{"ghsa_id":"GHSA-xxxx"}`)
			if tt.metadata != nil {
				meta = tt.metadata
			}

			retMeta, err := saAlert.Do(
				context.Background(),
				interfaces.ActionCmdOff,
				&pbinternal.PullRequest{},
				evalParams,
				&meta,
			)
			require.ErrorIs(t, err, tt.expectedErr)
			require.Equal(t, tt.expectedMetadata, retMeta)
		})
	}
}

func TestSecurityAdvisoryAlertDryRun(t *testing.T) {
	t.Parallel()

	storedMetadata := json.RawMessage(`{"ghsa_id":"GHSA-xxxx-yyyy-zzzz"}`)
	emptyMetadata := json.RawMessage(`{}`)

	tests := []struct {
		name             string
		cmd              interfaces.ActionCmd
		prevStatus       db.AlertStatusTypes
		prevMetadata     json.RawMessage
		mockSetup        func(*mockghclient.MockGitHub)
		expectedErr      error
		expectedMetadata json.RawMessage
	}{
		{
			name:         "turn_off with a stored GHSA ID keeps the previous status and metadata",
			cmd:          interfaces.ActionCmdOff,
			prevStatus:   db.AlertStatusTypesOn,
			prevMetadata: storedMetadata,
			mockSetup: func(mockGitHub *mockghclient.MockGitHub) {
				mockGitHub.EXPECT().GetBaseURL().Return("https://api.github.com/")
			},
			expectedErr:      nil,
			expectedMetadata: storedMetadata,
		},
		{
			name:         "turn_off with a stored GHSA ID keeps a previous error status",
			cmd:          interfaces.ActionCmdOff,
			prevStatus:   db.AlertStatusTypesError,
			prevMetadata: storedMetadata,
			mockSetup: func(mockGitHub *mockghclient.MockGitHub) {
				mockGitHub.EXPECT().GetBaseURL().Return("https://api.github.com/")
			},
			expectedErr:      enginerr.ErrActionFailed,
			expectedMetadata: storedMetadata,
		},
		{
			name:             "turn_off without a GHSA ID turns the alert off",
			cmd:              interfaces.ActionCmdOff,
			prevStatus:       db.AlertStatusTypesOn,
			prevMetadata:     emptyMetadata,
			mockSetup:        func(*mockghclient.MockGitHub) {},
			expectedErr:      enginerr.ErrActionTurnedOff,
			expectedMetadata: json.RawMessage(nil),
		},
		{
			name:         "turn_on only logs the request",
			cmd:          interfaces.ActionCmdOn,
			prevStatus:   db.AlertStatusTypesOff,
			prevMetadata: emptyMetadata,
			mockSetup: func(mockGitHub *mockghclient.MockGitHub) {
				mockGitHub.EXPECT().GetBaseURL().Return("https://api.github.com/")
			},
			expectedErr:      nil,
			expectedMetadata: json.RawMessage(nil),
		},
		{
			name:             "do_nothing keeps the previous status and metadata",
			cmd:              interfaces.ActionCmdDoNothing,
			prevStatus:       db.AlertStatusTypesOn,
			prevMetadata:     storedMetadata,
			mockSetup:        func(*mockghclient.MockGitHub) {},
			expectedErr:      nil,
			expectedMetadata: storedMetadata,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			t.Cleanup(func() {
				ctrl.Finish()
			})

			ruleType := pb.RuleType{
				Name:                "rule_type_1",
				ShortFailureMessage: "This is a failure message",
				Def: &pb.RuleType_Definition{
					Alert:     &pb.RuleType_Definition_Alert{},
					Remediate: &pb.RuleType_Definition_Remediate{},
				},
			}
			saCfg := pb.RuleType_Definition_Alert_AlertTypeSA{
				Severity: pb.Severity_VALUE_HIGH.String(),
			}

			// Any call not set up here, such as CloseSecurityAdvisory, fails the test.
			mockClient := mockghclient.NewMockGitHub(ctrl)
			tt.mockSetup(mockClient)

			saAlert, err := NewSecurityAdvisoryAlert(
				TestActionTypeValid, &ruleType, &saCfg, mockClient, models.ActionOptDryRun)
			require.NoError(t, err)

			evalParams := &interfaces.EvalStatusParams{
				EvalStatusFromDb: &db.ListRuleEvaluationsByProfileIdRow{
					AlertStatus:   tt.prevStatus,
					AlertMetadata: tt.prevMetadata,
				},
				Profile: &models.ProfileAggregate{},
				Rule:    &models.RuleInstance{},
			}

			retMeta, err := saAlert.Do(
				context.Background(),
				tt.cmd,
				&pbinternal.PullRequest{},
				evalParams,
				&tt.prevMetadata,
			)
			require.ErrorIs(t, err, tt.expectedErr, "expected error")
			require.Equal(t, tt.expectedMetadata, retMeta)
		})
	}
}

func TestGetSeverityString(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		saCfg    *pb.RuleType_Definition_Alert_AlertTypeSA
		ruleType *pb.RuleType
		want     string
	}{
		{
			name:     "saCfg info normalizes to low",
			saCfg:    &pb.RuleType_Definition_Alert_AlertTypeSA{Severity: "info"},
			ruleType: &pb.RuleType{Severity: &pb.Severity{Value: pb.Severity_VALUE_HIGH}},
			want:     "low",
		},
		{
			name:     "saCfg unknown normalizes to low",
			saCfg:    &pb.RuleType_Definition_Alert_AlertTypeSA{Severity: "unknown"},
			ruleType: &pb.RuleType{Severity: &pb.Severity{Value: pb.Severity_VALUE_HIGH}},
			want:     "low",
		},
		{
			name:     "saCfg explicit valid severity overrides ruleType",
			saCfg:    &pb.RuleType_Definition_Alert_AlertTypeSA{Severity: "critical"},
			ruleType: &pb.RuleType{Severity: &pb.Severity{Value: pb.Severity_VALUE_LOW}},
			want:     "critical",
		},
		{
			name:     "empty saCfg falls back to ruleType severity",
			saCfg:    &pb.RuleType_Definition_Alert_AlertTypeSA{},
			ruleType: &pb.RuleType{Severity: &pb.Severity{Value: pb.Severity_VALUE_MEDIUM}},
			want:     "medium",
		},
		{
			name:     "empty saCfg and ruleType info normalizes to low",
			saCfg:    &pb.RuleType_Definition_Alert_AlertTypeSA{},
			ruleType: &pb.RuleType{Severity: &pb.Severity{Value: pb.Severity_VALUE_INFO}},
			want:     "low",
		},
		{
			name:     "empty saCfg and ruleType unknown normalizes to low",
			saCfg:    &pb.RuleType_Definition_Alert_AlertTypeSA{},
			ruleType: &pb.RuleType{Severity: &pb.Severity{Value: pb.Severity_VALUE_UNKNOWN}},
			want:     "low",
		},
		{
			name:     "empty saCfg and ruleType unspecified normalizes to low",
			saCfg:    &pb.RuleType_Definition_Alert_AlertTypeSA{},
			ruleType: &pb.RuleType{Severity: &pb.Severity{Value: pb.Severity_VALUE_UNSPECIFIED}},
			want:     "low",
		},
		{
			name:     "nil saCfg and nil ruleType severity normalize to low",
			saCfg:    nil,
			ruleType: &pb.RuleType{},
			want:     "low",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			a := &Alert{
				saCfg:    tt.saCfg,
				ruleType: tt.ruleType,
			}
			require.Equal(t, tt.want, a.getSeverityString())
		})
	}
}
